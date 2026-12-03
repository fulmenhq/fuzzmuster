//go:build linux || darwin

package replay

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// attempt writes m, derives its plan, lets edit change the project or the
// options, and runs the replay.
func attempt(t *testing.T, m module, toolchain string, edit func(dir string, o *Options)) (*Result, error) {
	t.Helper()
	if toolchain == "" {
		toolchain = goVersion(t)
	}
	dir := m.write(t, toolchain)
	o := Options{
		PlanRaw: derive(t, dir), ProjectPath: filepath.Join(dir, "fuzzmuster.yaml"),
		Out: filepath.Join(t.TempDir(), "bundle"), Tool: "t", buildCache: sharedCache, buildLimit: 5 * time.Minute,
	}
	if edit != nil {
		edit(dir, &o)
	}
	_, existed := os.Stat(o.Out)
	res, err := Run(o)
	if res != nil && res.KeptDir != "" {
		t.Cleanup(func() { _ = os.RemoveAll(res.KeptDir) })
	}
	var e *Error
	if errors.As(err, &e) && e.KeptDir != "" {
		t.Cleanup(func() { _ = os.RemoveAll(e.KeptDir) })
	}
	if err != nil && existed != nil {
		if _, serr := os.Stat(filepath.Join(o.Out, "bundle.json")); serr == nil {
			t.Errorf("a refused replay wrote a bundle")
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(o.Out), ".fuzzmuster-replay-*")); len(left) != 0 {
			t.Errorf("a refused replay left %v", left)
		}
	}
	return res, err
}

var plain = module{test: seedsN(2, "\t\t_ = i"), expected: 2}

func TestRefuseNotReplayPlan(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/fixtures/v0/plans/toyparse-linux-mutate.plan.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = attempt(t, plain, "", func(_ string, o *Options) { o.PlanRaw = raw })
	wantRefusal(t, err, PlanUnsupported, "not a replay plan")
}

func TestRefuseProjectChanged(t *testing.T) {
	_, err := attempt(t, plain, "", func(dir string, _ *Options) {
		f, _ := os.OpenFile(filepath.Join(dir, "fuzzmuster.yaml"), os.O_APPEND|os.O_WRONLY, 0)
		_, _ = f.WriteString("# edited\n")
		_ = f.Close()
	})
	wantRefusal(t, err, PlanUnsupported, "not the one the plan pins")
}

func TestRefuseEmbeddedSeeds(t *testing.T) {
	_, err := attempt(t, module{
		imports: "\t_ \"embed\"\n",
		test:    "//go:embed testdata/fuzz/FuzzX/a\nvar embedded string\n\n" + seedsN(1, "\t\t_ = embedded"),
		files:   map[string]string{"p/testdata/fuzz/FuzzX/a": corpusFile(1)},
		seeds:   "[p/testdata/fuzz/FuzzX]", expected: 2,
	}, "", nil)
	wantRefusal(t, err, PlanUnsupported, "embeds a seed file")

	// The package's own files too.
	_, err = attempt(t, module{
		test: seedsN(1, "\t\t_ = i"),
		files: map[string]string{
			"p/p.go":                  "package p\n\nimport \"embed\"\n\n//go:embed testdata/fuzz/FuzzX\nvar corpus embed.FS\n",
			"p/testdata/fuzz/FuzzX/a": corpusFile(1),
		},
		seeds: "[p/testdata/fuzz/FuzzX]", expected: 2,
	}, "", nil)
	wantRefusal(t, err, PlanUnsupported, "embeds a seed file")

	// An embed outside the seed sources is fine.
	res, err := attempt(t, module{
		imports:  "\t_ \"embed\"\n",
		test:     "//go:embed testdata/other.txt\nvar other string\n\n" + seedsN(2, "\t\t_ = other"),
		files:    map[string]string{"p/testdata/other.txt": "x"},
		expected: 2,
	}, "", nil)
	if err != nil || res.Jobs[0].Outcome != "cases_ran" {
		t.Fatalf("embed outside the seeds: %v", err)
	}
}

func TestRefuseOutExists(t *testing.T) {
	_, err := attempt(t, plain, "", func(_ string, o *Options) {
		if err := os.Mkdir(o.Out, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	wantRefusal(t, err, OutUnwritable, "already exists")
}

func TestRefuseNoGo(t *testing.T) {
	version := goVersion(t)
	t.Setenv("PATH", t.TempDir())
	_, err := attempt(t, plain, version, nil)
	wantRefusal(t, err, MissingTool, "no go command")
}

func TestRefuseOtherToolchain(t *testing.T) {
	_, err := attempt(t, plain, "go1.26.0-other", nil)
	wantRefusal(t, err, HostInvalid, "the plan pins")
}

func TestRefuseProxyCredentials(t *testing.T) {
	t.Setenv("GOPROXY", "https://user:"+leak+"@proxy.example")
	_, err := attempt(t, plain, "", nil)
	wantRefusal(t, err, HostInvalid, "credentials")
	if strings.Contains(err.Error(), leak) {
		t.Fatal("the refusal repeats the credential")
	}
}

func TestRefuseSumDBCredentials(t *testing.T) {
	t.Setenv("GOSUMDB", "sum.golang.org https://user:"+leak+"@sumdb.example")
	_, err := attempt(t, plain, "", nil)
	wantRefusal(t, err, HostInvalid, "GOSUMDB")
	if strings.Contains(err.Error(), leak) {
		t.Fatal("the refusal repeats the credential")
	}
}

// A package that does not compile is refused, with the compiler output in
// the kept log and nowhere in the message.
func TestRefuseBuildFailed(t *testing.T) {
	_, err := attempt(t, module{test: seedsN(1, "\t\tundefined"+leak[:4]+"()"), expected: 1}, "", nil)
	wantRefusal(t, err, BuildFailed, "kept log")
	var e *Error
	errors.As(err, &e)
	if e.KeptDir == "" {
		t.Fatal("no kept directory")
	}
	log, rerr := os.ReadFile(filepath.Join(e.KeptDir, "replay.log"))
	if rerr != nil || !strings.Contains(string(log), "undefined") {
		t.Fatalf("kept log %q, %v", log, rerr)
	}
	if strings.Contains(e.Msg, "undefined") {
		t.Fatal("compiler output in the refusal")
	}
}

// An interrupt before any bundle exists gives no bundle.
func TestInterruptBeforeRun(t *testing.T) {
	ch := make(chan struct{})
	close(ch)
	_, err := attempt(t, plain, "", func(_ string, o *Options) { o.Interrupt = ch })
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("err = %v, want ErrInterrupted", err)
	}
}

// An interrupt while a case runs stops the job and still writes a bundle,
// which verifies as incomplete.
func TestInterruptDuringCase(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	ch := make(chan struct{})
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				close(ch)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	res, err := attempt(t, module{
		imports: "\t\"os\"\n\t\"time\"\n",
		test: seedsN(3, "\t\tif i == 1 {\n\t\t\t_ = os.WriteFile(\""+started+"\", nil, 0o600)\n"+
			"\t\t\ttime.Sleep(time.Hour)\n\t\t}"),
		expected: 3,
	}, "", func(_ string, o *Options) { o.Interrupt = ch })
	if err != nil {
		t.Fatal(err)
	}
	j := res.Jobs[0]
	if !res.Interrupted || j.Outcome != "interrupted" || res.Report.ExitCode != 93 || res.KeptDir == "" {
		t.Fatalf("interrupted %v outcome %s exit %d kept %q", res.Interrupted, j.Outcome, res.Report.ExitCode, res.KeptDir)
	}
	if f := j.Cases.Failures; len(f) != 1 || f[0].Kind != "interrupt" || f[0].Label != "seed#1" {
		t.Fatalf("failures %+v", f)
	}
}

// editPlan changes a derived plan's JSON.
func editPlan(t *testing.T, edit func(p map[string]any)) func(string, *Options) {
	return func(_ string, o *Options) {
		var p map[string]any
		if err := json.Unmarshal(o.PlanRaw, &p); err != nil {
			t.Fatal(err)
		}
		edit(p)
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		o.PlanRaw = b
	}
}

// Replay admits only what it demonstrates.
func TestRefuseUndemonstrableClaims(t *testing.T) {
	tc := func(p map[string]any) map[string]any { return p["toolchain"].(map[string]any) }
	_, err := attempt(t, plain, "", editPlan(t, func(p map[string]any) { tc(p)["engine"] = "libfuzzer" }))
	wantRefusal(t, err, PlanUnsupported, "go-fuzz-native")
	_, err = attempt(t, plain, "", editPlan(t, func(p map[string]any) { tc(p)["sanitizer"] = "address" }))
	wantRefusal(t, err, PlanUnsupported, "sanitizer")
	_, err = attempt(t, plain, "", editPlan(t, func(p map[string]any) { tc(p)["sanitizer"] = "none" }))
	if err != nil {
		t.Fatalf("sanitizer none: %v", err)
	}
	_, err = attempt(t, plain, "", editPlan(t, func(p map[string]any) {
		c := p["required_controls"].([]any)
		first := map[string]any{"control": "worker_deadline_kill", "duration": "PT1S"}
		p["required_controls"] = append([]any{first}, c...)
	}))
	wantRefusal(t, err, PlanUnsupported, "twice")
	_, err = attempt(t, plain, "", editPlan(t, func(p map[string]any) {
		p["platform"] = map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "image_digest": "sha256:" + strings.Repeat("a", 64)}
	}))
	wantRefusal(t, err, HostInvalid, "container image")
}

// A seed embedded by an imported package, or through a hard link, is found.
func TestRefuseEmbeddedSeedsIndirect(t *testing.T) {
	_, err := attempt(t, module{
		imports: "\t\"golden/helper\"\n",
		test:    seedsN(1, "\t\t_ = helper.Data"),
		files: map[string]string{
			"helper/helper.go":        "package helper\n\nimport \"embed\"\n\n//go:embed testdata\nvar Data embed.FS\n",
			"helper/testdata/x":       "x",
			"p/testdata/fuzz/FuzzX/a": corpusFile(1),
		},
		seeds: "[p/testdata/fuzz/FuzzX, helper/testdata]", expected: 2,
	}, "", nil)
	wantRefusal(t, err, PlanUnsupported, "embeds a seed file")

	_, err = attempt(t, module{
		imports: "\t_ \"embed\"\n",
		test:    "//go:embed testdata/copy\nvar copied string\n\n" + seedsN(1, "\t\t_ = copied"),
		files:   map[string]string{"testdata/s.txt": "seed"},
		seeds:   "[testdata/s.txt]", expected: 1,
	}, "", func(dir string, _ *Options) {
		if err := os.MkdirAll(filepath.Join(dir, "p", "testdata"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(dir, "testdata", "s.txt"), filepath.Join(dir, "p", "testdata", "copy")); err != nil {
			t.Fatal(err)
		}
	})
	wantRefusal(t, err, PlanUnsupported, "embeds a seed file")
}

// A module whose go.mod predates default vendoring still builds in vendor
// mode, so skipping go mod verify never means building from the cache.
func TestVendoredOldGoDirective(t *testing.T) {
	m := module{
		imports: "\t\"example.com/dep\"\n",
		// The vendored copy differs from the source, so only a vendor-mode
		// build passes.
		test: seedsN(2, "\t\tif dep.Double(1) != 3 {\n\t\t\tt.Fatal(\"not built from vendor\")\n\t\t}"),
		files: map[string]string{
			"depsrc/go.mod": "module example.com/dep\n\ngo 1.13\n",
			"depsrc/dep.go": "package dep\n\nfunc Double(i int) int { return 2 * i }\n",
		},
		gomod:    "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./depsrc\n",
		expected: 2,
	}
	res, err := attempt(t, m, "", func(dir string, o *Options) {
		gomod := filepath.Join(dir, "go.mod")
		b, _ := os.ReadFile(gomod)
		if err := os.WriteFile(gomod, []byte(strings.Replace(string(b), "go 1.26", "go 1.13", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		vendor := exec.Command("go", "mod", "vendor")
		vendor.Dir = dir
		vendor.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
		if out, err := vendor.CombinedOutput(); err != nil {
			t.Fatalf("go mod vendor: %v\n%s", err, out)
		}
		vendored := filepath.Join(dir, "vendor", "example.com", "dep", "dep.go")
		if err := os.WriteFile(vendored, []byte("package dep\n\nfunc Double(i int) int { return 3 * i }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Unchanged project file, so the plan still matches.
		t.Setenv("GOMODCACHE", t.TempDir())
		t.Setenv("GOPROXY", "off")
	})
	if err != nil {
		t.Fatal(err)
	}
	if j := res.Jobs[0]; j.Outcome != "cases_ran" || len(j.Cases.Failures) != 0 {
		t.Fatalf("%s %+v", j.Outcome, j.Cases.Failures)
	}
}

// A project file replaced by a FIFO is refused without blocking.
func TestRefuseProjectFIFO(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		_, err := attempt(t, plain, "", func(dir string, _ *Options) {
			p := filepath.Join(dir, "fuzzmuster.yaml")
			_ = os.Remove(p)
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Error(err)
			}
		})
		done <- err
	}()
	select {
	case err := <-done:
		wantRefusal(t, err, PlanUnsupported, "project file")
	case <-time.After(30 * time.Second):
		t.Fatal("admission blocked on a FIFO project file")
	}
}

// When a job failed and the bundle then cannot be written, the private
// directory with the log is kept and named.
func TestKeptWhenBundleFailsAfterFailedJob(t *testing.T) {
	_, err := attempt(t, module{test: seedsN(2, "\t\tif i == 1 {\n\t\t\tt.Fatal(\"x\")\n\t\t}"), expected: 2}, "",
		func(_ string, o *Options) {
			out := o.Out
			o.Now = func() time.Time {
				// --out appears, not empty, just before the bundle is written.
				_ = os.MkdirAll(filepath.Join(out, "taken"), 0o755)
				return time.Now()
			}
		})
	wantRefusal(t, err, OutUnwritable, "--out")
	var e *Error
	errors.As(err, &e)
	if e.KeptDir == "" {
		t.Fatal("the private directory was not kept")
	}
	if _, serr := os.Stat(filepath.Join(e.KeptDir, "replay.log")); serr != nil {
		t.Fatalf("kept directory has no log: %v", serr)
	}
}
