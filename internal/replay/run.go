package replay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/plan"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/records"
	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

// Options is one replay.
type Options struct {
	PlanRaw     []byte
	ProjectPath string
	Root        string // the directory target paths and seeds resolve against
	Out         string
	Interrupt   <-chan struct{} // closed on the first SIGINT or SIGTERM
	Tool        string          // provenance tool, e.g. "fuzzmuster 0.1.0"
	Now         func() time.Time

	// Test-only settings, not flags: buildCache replaces the private build
	// cache so the golden runs share one warmed cache, and buildLimit bounds
	// each go command instead of the plan's deadline, so a golden run can
	// use a deadline too short for a build.
	buildCache string
	buildLimit time.Duration
}

// JobSummary is one job's line on the console.
type JobSummary struct {
	JobID    string
	Outcome  string // "" for a job that never started
	Cases    records.Cases
	Started  bool
	Expected int64
}

// Result is a replay that wrote a bundle.
type Result struct {
	PlanDigest  string
	Bundle      string
	Jobs        []JobSummary
	Report      *verify.Report
	KeptDir     string // the private directory, kept because a job did not pass cleanly
	Interrupted bool
}

// ErrInterrupted reports an interrupt before any bundle existed.
var ErrInterrupted = errInterrupted

// supportedControls are the controls replay can demonstrate.
var supportedControls = map[string]bool{"worker_deadline_kill": true, "outputs_outside_worktree": true}

// Run replays the plan and writes the bundle (design § Stages).
func Run(o Options) (res *Result, err error) {
	if o.Now == nil {
		o.Now = time.Now
	}

	// 1. Admit.
	p, planDigest, lerr := verify.LoadPlan(o.PlanRaw)
	err = lerr
	if err != nil {
		var pe *verify.PlanError
		if errors.As(err, &pe) {
			return nil, refuse(PlanUnsupported, "%v", pe)
		}
		return nil, err
	}
	if p.Profile.Mode != "replay" || p.Toolchain.Adapter != "go-native" {
		return nil, refuse(PlanUnsupported, "the plan is not a replay plan for the go-native adapter")
	}
	// Only what replay demonstrates is admitted, so the bundle never claims
	// an engine or instrumentation the build did not use.
	if p.Toolchain.Engine != "go-fuzz-native" {
		return nil, refuse(PlanUnsupported, "the plan names engine %s; replay runs go-fuzz-native only", quoteVal(p.Toolchain.Engine))
	}
	if san := p.Toolchain.Sanitizer; san != "" && san != "none" {
		return nil, refuse(PlanUnsupported, "the plan requires sanitizer %s; replay builds without instrumentation", quoteVal(san))
	}
	named := map[string]bool{}
	for _, c := range p.RequiredControls {
		if named[c.Control] {
			return nil, refuse(PlanUnsupported, "the plan names control %s twice", quoteVal(c.Control))
		}
		named[c.Control] = true
	}
	var deadline time.Duration
	for _, c := range p.RequiredControls {
		if c.Control == "worker_deadline_kill" {
			us, err := records.Micros(c.Duration)
			if err != nil || us <= 0 {
				return nil, refuse(PlanUnsupported, "the plan's worker_deadline_kill has no usable duration")
			}
			deadline = time.Duration(us) * time.Microsecond
		}
	}
	if deadline == 0 {
		return nil, refuse(PlanUnsupported, "the plan does not require worker_deadline_kill; replay never runs a target without a deadline")
	}
	buildLimit := deadline
	if o.buildLimit > 0 {
		buildLimit = o.buildLimit
	}
	projectDir, targets, err := admitProject(o.ProjectPath, o.Root, p)
	if err != nil {
		return nil, err
	}
	if err := admitOut(o.Out); err != nil {
		return nil, err
	}

	// 2. Host.
	if p.Platform != nil && p.Platform.ImageDigest != "" {
		return nil, refuse(HostInvalid, "the plan pins a container image; replay runs on this host and cannot demonstrate it")
	}
	for _, c := range p.RequiredControls {
		if !supportedControls[c.Control] {
			return nil, refuse(HostInvalid, "replay cannot demonstrate the required control %s", c.Control)
		}
	}
	if !groupKillSupported {
		return nil, refuse(HostInvalid, "replay is not supported on this host: %v", ErrUnsupported)
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil, refuse(MissingTool, "no go command on PATH; the plan pins %s", p.Toolchain.Toolchain)
	}
	roots, err := enclosingCheckouts(projectDir)
	if err != nil {
		return nil, refuse(HostInvalid, "cannot find the checkouts around the project directory")
	}
	if err := checkOutside(roots, map[string]string{"private directory": os.TempDir()}); err != nil {
		return nil, err
	}
	private, err := os.MkdirTemp("", "fuzzmuster-replay-")
	if err != nil {
		return nil, err
	}
	// keep is set as soon as a job does not pass cleanly, so the log that
	// explains it survives any later failure too.
	keep := false
	defer func() {
		var e *Error
		isErr := errors.As(err, &e)
		if err != nil && (keep || (isErr && e.keepLog)) {
			keep = true
			if !isErr {
				e = &Error{Kind: Failed, Msg: "replay failed after a job ran: " + err.Error(), err: err}
				err = e
			}
			e.KeptDir = private
		}
		if !keep {
			_ = os.RemoveAll(private)
		}
	}()
	// Snapshots are made and removed through a handle on the private
	// directory taken before anything runs, so a harness that renames it
	// and leaves a link or a FIFO in its place redirects nothing and blocks
	// nothing.
	privRoot, err := os.OpenRoot(private)
	if err != nil {
		return nil, err
	}
	defer func() { _ = privRoot.Close() }()
	// Seeds are read through a handle on the project directory taken
	// before anything runs, for the same reason.
	projRoot, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = projRoot.Close() }()
	for _, d := range []string{"home", "tmp", "gocache", "runcache", "bin"} {
		if err := os.Mkdir(filepath.Join(private, d), 0o700); err != nil {
			return nil, err
		}
	}
	if err := disableGoTelemetry(private); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(filepath.Join(private, "replay.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { _ = logFile.Close() }()
	log := newCapWriter(logFile, MaxLogBytes)

	callerEnv := append(os.Environ(), "GOTOOLCHAIN=local")
	caller, err := goEnv(goBin, projectDir, callerEnv, callerVars, log, buildLimit, o.Interrupt)
	if err != nil {
		return nil, err
	}
	if err := checkProxy(caller["GOPROXY"]); err != nil {
		return nil, err
	}
	if err := checkSumDB(caller["GOSUMDB"]); err != nil {
		return nil, err
	}
	env := buildEnv(private, caller)
	if o.buildCache != "" {
		env = append(env, "GOCACHE="+o.buildCache)
	}

	// Per package: the effective settings, the module and its checkouts.
	type pkg struct {
		dir, modRoot, bin, digest string
		seedDirs                  []string
	}
	pkgs := map[string]*pkg{}
	var order []string
	var goos, goarch string
	for _, j := range p.Jobs {
		t := targets[j.JobID]
		dir := filepath.Join(projectDir, filepath.FromSlash(t.Path))
		if pk, ok := pkgs[dir]; ok {
			pk.seedDirs = append(pk.seedDirs, seedPaths(projectDir, t.Seeds)...)
			continue
		}
		m, err := goEnv(goBin, dir, env, effectiveVars, log, buildLimit, o.Interrupt)
		if err != nil {
			return nil, err
		}
		var planOS, planArch string
		if p.Platform != nil {
			planOS, planArch = p.Platform.OS, p.Platform.Arch
		}
		if goos, goarch, err = checkEffective(m, p.Toolchain.Toolchain, planOS, planArch); err != nil {
			return nil, err
		}
		gomod := m["GOMOD"]
		if gomod == "" || gomod == os.DevNull || filepath.Base(gomod) != "go.mod" {
			return nil, refuse(PlanUnsupported, "target %s is not inside a Go module", t.Name)
		}
		pkgs[dir] = &pkg{dir: dir, modRoot: filepath.Dir(gomod), seedDirs: seedPaths(projectDir, t.Seeds)}
		order = append(order, dir)
	}
	cache := caller["GOMODCACHE"]
	for _, dir := range order {
		more, err := enclosingCheckouts(pkgs[dir].modRoot)
		if err != nil {
			return nil, refuse(HostInvalid, "cannot find the checkouts around the module")
		}
		roots = append(roots, more...)
	}
	if err := checkOutside(roots, map[string]string{"private directory": private, "module cache": cache}); err != nil {
		return nil, err
	}

	// 3. Build. The module mode is set explicitly, so it is the one that
	// go mod verify's skip assumes: vendor mode exactly when the module root
	// holds vendor/modules.txt (an inconsistent vendor directory then fails
	// the build), otherwise the module cache, verified first.
	modFlag := map[string]string{}
	for i, dir := range order {
		pk := pkgs[dir]
		if _, done := modFlag[pk.modRoot]; !done {
			modFlag[pk.modRoot] = "-mod=readonly"
			if _, err := os.Stat(filepath.Join(pk.modRoot, "vendor", "modules.txt")); err == nil {
				modFlag[pk.modRoot] = "-mod=vendor"
			} else if err := goRun(goBin, pk.modRoot, env, log, buildLimit, o.Interrupt, "mod", "verify"); err != nil {
				return nil, err
			}
		}
		mod := modFlag[pk.modRoot]
		if err := checkEmbeds(goBin, pk.dir, env, mod, log, buildLimit, o.Interrupt, pk.seedDirs); err != nil {
			return nil, err
		}
		pk.bin = filepath.Join(private, "bin", fmt.Sprintf("%d.test", i))
		if err := goRun(goBin, pk.dir, env, log, buildLimit, o.Interrupt,
			"test", "-c", mod, "-buildvcs=false", "-trimpath", "-o", pk.bin, "."); err != nil {
			return nil, err
		}
		if pk.digest, err = fileDigest(pk.bin); err != nil {
			return nil, refuse(BuildFailed, "the package at %s has no test binary", relTo(projectDir, dir))
		}
	}

	// 4. Run.
	res = &Result{PlanDigest: planDigest, Bundle: o.Out}
	var runs []jobRun
	clean := true
	for i, j := range p.Jobs {
		t := targets[j.JobID]
		pk := pkgs[filepath.Join(projectDir, filepath.FromSlash(t.Path))]
		r := jobRun{job: j, binary: pk.digest}
		if res.Interrupted || interrupted(o.Interrupt) {
			res.Interrupted = true
			runs = append(runs, r)
			res.Jobs = append(res.Jobs, JobSummary{JobID: j.JobID, Expected: j.ExpectedCases})
			continue
		}
		f, e, err := runJob(pk.bin, private, privRoot, projRoot, i, t, j, log, deadline, o.Interrupt)
		if err != nil {
			return nil, err
		}
		stop := e.Stop
		if f == nil { // interrupted while its snapshot was prepared
			res.Interrupted = true
			runs = append(runs, r)
			res.Jobs = append(res.Jobs, JobSummary{JobID: j.JobID, Expected: j.ExpectedCases})
			continue
		}
		r.started, r.ended = e.Started, e.Ended
		out := Classify(*f)
		r.outcome = &out
		runs = append(runs, r)
		res.Jobs = append(res.Jobs, JobSummary{JobID: j.JobID, Outcome: out.Code, Cases: out.Cases, Started: true, Expected: j.ExpectedCases})
		if out.Code != "cases_ran" || len(out.Cases.Failures) > 0 {
			clean, keep = false, true
		}
		if stop == StopInterrupt {
			res.Interrupted = true
		}
	}
	if res.Interrupted {
		clean, keep = false, true
	}

	// 5. Write, then verify what was written.
	if err := writeBundle(o.Out, bundleInput{
		plan: p, planDigest: planDigest, goos: goos, goarch: goarch, tool: o.Tool, runs: runs, closedAt: o.Now(),
	}); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(o.Out)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if res.Report, err = verify.Verify(verify.DirFS(root), o.PlanRaw); err != nil {
		return nil, err
	}
	if !clean {
		keep = true
		res.KeptDir = private
	}
	return res, nil
}

func interrupted(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// admitProject reads the project file the plan pins and maps each job to
// its target.
func admitProject(path, root string, p *records.Plan) (string, map[string]project.Target, error) {
	b, err := readBounded(path, project.MaxBytes)
	if err != nil {
		return "", nil, refuse(PlanUnsupported, "cannot read the project file: %v", err)
	}
	if canonjson.ByteDigest(b) != p.Project.FileDigest {
		return "", nil, refuse(PlanUnsupported, "the project file is not the one the plan pins")
	}
	proj, err := project.Parse(b)
	if err != nil {
		return "", nil, refuse(PlanUnsupported, "the project file is invalid: %v", err)
	}
	byName := map[string]project.Target{}
	for _, t := range proj.Targets {
		byName[t.Name] = t
	}
	targets := map[string]project.Target{}
	for _, j := range p.Jobs {
		t, ok := byName[j.Target]
		if !ok || t.Entry != j.Entry || t.Adapter != "go-native" {
			return "", nil, refuse(PlanUnsupported, "job %s does not match a go-native target in the project file", j.JobID)
		}
		targets[j.JobID] = t
	}
	if root == "" {
		root = filepath.Dir(path)
	}
	dir, err := filepath.Abs(root)
	return dir, targets, err
}

// readBounded reads a regular file of at most max bytes. The open does not
// block on a FIFO; a link to the file is followed.
func readBounded(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err == nil && int64(len(b)) > max {
		err = errors.New("larger than the limit")
	}
	return b, err
}

// admitOut checks that --out does not exist and that its parent can hold a
// new directory.
func admitOut(out string) error {
	if _, err := os.Lstat(out); err == nil {
		return refuse(OutUnwritable, "--out already exists; replay never replaces it")
	} else if !errors.Is(err, os.ErrNotExist) {
		return refuse(OutUnwritable, "cannot check --out")
	}
	probe, err := os.MkdirTemp(filepath.Dir(out), ".fuzzmuster-replay-*")
	if err != nil {
		return refuse(OutUnwritable, "the directory that would hold --out cannot be written")
	}
	return os.Remove(probe)
}

// goRun runs a go command under supervision. Its output goes to the log
// only; a failure is a build failure that quotes none of it.
func goRun(goBin, dir string, env []string, log io.Writer, limit time.Duration, interrupt <-chan struct{}, args ...string) error {
	cmd := exec.Command(goBin, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, log, log
	e, err := supervise(cmd, limit, interrupt)
	if err != nil {
		return err
	}
	switch {
	case e.Stop == StopInterrupt:
		return errInterrupted
	case e.Stop == StopDeadline:
		return refuseLog(BuildFailed, "go %s did not finish within the deadline", args[0])
	case e.ExitCode != 0:
		return refuseLog(BuildFailed, "go %s failed; its output is in the kept log", strings.Join(args[:min(2, len(args))], " "))
	}
	return nil
}

// maxGoListOutput bounds what is read from go list -deps.
const maxGoListOutput = 16 << 20

// checkEmbeds refuses a package whose build embeds a seed file: through its
// own files, its test files or any package it imports. go list resolves
// test embeds only with -test, and lists imported packages with -deps.
// Embedded files are compared with the seed sources by location, and with
// every seed file by identity, so a hard link to a seed is found too.
func checkEmbeds(goBin, dir string, env []string, mod string, log io.Writer, limit time.Duration, interrupt <-chan struct{}, seeds []string) error {
	var out bytes.Buffer
	cmd := exec.Command(goBin, "list", "-test", "-deps", mod, "-json=Dir,EmbedFiles,TestEmbedFiles,XTestEmbedFiles", ".")
	cw := newCapWriter(&out, maxGoListOutput)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, cw, log
	e, err := supervise(cmd, limit, interrupt)
	if err != nil {
		return err
	}
	if e.Stop == StopInterrupt {
		return errInterrupted
	}
	if e.Stop != StopNone || e.ExitCode != 0 {
		return refuseLog(BuildFailed, "go list failed; its output is in the kept log")
	}
	if cw.n >= cw.max {
		return refuse(BuildFailed, "go list gave more output than replay reads")
	}
	var embedded []string
	dec := json.NewDecoder(&out)
	for {
		var pkg struct {
			Dir                                         string
			EmbedFiles, TestEmbedFiles, XTestEmbedFiles []string
		}
		if err := dec.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			return refuse(BuildFailed, "go list gave output that could not be read")
		}
		for _, f := range slices.Concat(pkg.EmbedFiles, pkg.TestEmbedFiles, pkg.XTestEmbedFiles) {
			embedded = append(embedded, filepath.Join(pkg.Dir, f))
		}
	}
	if len(embedded) == 0 {
		return nil
	}
	// A seed source that is missing now is left to the seed check.
	var present []string
	for _, s := range seeds {
		if _, err := os.Stat(s); err == nil {
			present = append(present, s)
		}
	}
	keys, err := seedFileKeys(present)
	if err != nil {
		return err
	}
	for _, f := range embedded {
		in, err := within(f, present)
		if err != nil {
			return refuse(HostInvalid, "cannot compare the embedded files with the seed sources")
		}
		if fi, serr := os.Stat(f); serr == nil {
			if k, ok := keyOf(fi); ok && keys[k] {
				in = true
			}
		}
		if in {
			return refuse(PlanUnsupported, "the package embeds a seed file; embedded seeds would bypass the snapshot")
		}
	}
	return nil
}

// seedFileKeys identifies every regular file under the seed sources,
// without following links. A source shared by several jobs is read once,
// and the sources themselves are not counted, as when the plan was made;
// past the plan's seed entry limit the seeds have changed since planning.
func seedFileKeys(sources []string) (map[fileKey]bool, error) {
	keys := map[fileKey]bool{}
	n := 0
	for _, src := range slices.Compact(slices.Sorted(slices.Values(sources))) {
		err := walk(src, func(p string, d fs.DirEntry) error {
			if p != src {
				if n++; n > seedEntryLimit {
					return errTooManySeeds
				}
			}
			if d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					if k, ok := keyOf(fi); ok {
						keys[k] = true
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, refuse(HostInvalid, "cannot list the seed files to compare with the embedded files")
		}
	}
	return keys, nil
}

var errTooManySeeds = errors.New("too many seed entries")

// seedEntryLimit is the plan's seed entry limit; tests lower it.
var seedEntryLimit = plan.MaxSeedEntries

// seedPaths are a target's seed sources as absolute paths.
func seedPaths(projectDir string, s project.Seeds) []string {
	var out []string
	for _, src := range append(append([]string(nil), s.Sources...), s.Dir) {
		if src != "" {
			out = append(out, filepath.Join(projectDir, filepath.FromSlash(src)))
		}
	}
	return out
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func relTo(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return filepath.ToSlash(r)
	}
	return "the target's package"
}

// runJob runs one job from its snapshot and returns its facts, or nil
// facts when an interrupt came while the snapshot was prepared.
func runJob(bin, private string, privRoot, projRoot *os.Root, i int, t project.Target, j records.PlanJob,
	log io.Writer, limit time.Duration, interrupt <-chan struct{}) (*Facts, Exit, error) {
	s, source, err := takeSnapshot(projRoot, privRoot, fmt.Sprintf("snapshot-%d", i), t)
	if err != nil {
		return nil, Exit{}, err
	}
	defer func() { _ = s.remove() }()
	f := &Facts{Expected: j.ExpectedCases, PlanSeeds: j.Seeds.ManifestDigest}
	before := source
	if before == f.PlanSeeds {
		before = s.hash()
	}
	f.SeedsBefore, f.SeedsAfter = before, before
	if before != f.PlanSeeds {
		// The binary is not run; the attempt's times are the check's.
		now := time.Now()
		return f, Exit{Started: now, Ended: now}, nil
	}
	if interrupted(interrupt) {
		return nil, Exit{Stop: StopInterrupt}, nil
	}
	if err := s.setReadOnly(true); err != nil {
		return nil, Exit{}, err
	}
	st := NewStream(t.Entry)
	cmd := exec.Command(bin, "-test.run", "^"+t.Entry+"$", "-test.v=test2json",
		"-test.paniconexit0", "-test.timeout=0", "-test.parallel=1")
	cmd.Dir, cmd.Env = s.workDir, runEnv(private)
	cmd.Stdout, cmd.Stderr = io.MultiWriter(st, log), log
	e, err := supervise(cmd, limit, interrupt)
	if err != nil {
		return nil, Exit{}, err
	}
	st.Close()
	sf := st.Facts()
	sf.Expected, sf.PlanSeeds, sf.SeedsBefore = f.Expected, f.PlanSeeds, before
	sf.Stop, sf.ExitCode, sf.Signaled = e.Stop, e.ExitCode, e.Signaled
	sf.SeedsAfter = s.hash()
	return &sf, e, nil
}
