//go:build linux || darwin

package replay

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/plan"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

// marker is printed, with its input, by every harness that fails, so the
// hygiene checks can look for it.
const leak = "LEAK-MARKER-7f3a"

// sharedCache is one build cache for all golden runs.
var sharedCache string

func goVersion(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		t.Skip("no go toolchain")
	}
	return strings.TrimSpace(string(out))
}

// module is a golden project: a Go module with one package "p", its
// fuzz test, seed files and a project file.
type module struct {
	test     string            // p/p_test.go body after the package clause and imports
	imports  string            // extra imports for p_test.go
	files    map[string]string // other files, relative to the module root
	seeds    string            // the target's seeds value in YAML
	expected int
	deadline string // worker_deadline_kill duration, default PT2M
	gomod    string // extra go.mod lines
}

func (m module) write(t *testing.T, toolchain string) string {
	t.Helper()
	dir := t.TempDir()
	deadline := m.deadline
	if deadline == "" {
		deadline = "PT2M"
	}
	seedFiles := map[string]string{}
	if m.seeds == "" {
		// Seeds are required; a target whose cases are all f.Add calls
		// declares one unused file.
		m.seeds, seedFiles["testdata/unused.txt"] = "[testdata/unused.txt]", "x"
	}
	files := map[string]string{
		"go.mod":      "module golden\n\ngo 1.26\n" + m.gomod,
		"p/p.go":      "package p\n",
		"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n" + m.imports + ")\n\n" + m.test,
		"fuzzmuster.yaml": "version: 0\nproject: golden\ntargets:\n  - name: x\n    adapter: go-native\n    path: p\n    entry: FuzzX\n" +
			"    seeds: " + m.seeds + "\n    expected_cases: " + strconv.Itoa(m.expected) + "\n" +
			"profiles:\n  public:\n    mode: replay\n    toolchain:\n      go: " + toolchain + "\n" +
			"    requires:\n      - control: worker_deadline_kill\n        duration: " + deadline + "\n      - control: outputs_outside_worktree\n",
	}
	maps.Copy(files, seedFiles)
	for k, v := range m.files {
		files[k] = v
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// derive writes the plan for dir's project and returns its bytes.
func derive(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "fuzzmuster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := plan.Select(p, "public")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	res, err := sel.Build(&plan.DirSeeds{Root: root}, plan.Options{
		FileDigest: canonjson.ByteDigest(raw), Revision: strings.Repeat("ab", 20),
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.Plan
}

type golden struct {
	code     string   // outcome code
	entries  []string // failure entries as kind[:label]
	exit     int      // verify's exit code for the bundle
	evidence string   // "per_case" unless stated
}

// replayModule derives the plan, optionally changes the project after
// planning, runs the replay and checks it against want.
func replayModule(t *testing.T, m module, after func(dir string), want golden) *Result {
	t.Helper()
	dir := m.write(t, goVersion(t))
	raw := derive(t, dir)
	if after != nil {
		after(dir)
	}
	out := filepath.Join(t.TempDir(), "bundle")
	res, err := Run(Options{
		PlanRaw: raw, ProjectPath: filepath.Join(dir, "fuzzmuster.yaml"), Out: out, Tool: "fuzzmuster test",
		buildCache: sharedCache, buildLimit: 5 * time.Minute,
	})
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.KeptDir != "" {
			log, _ := os.ReadFile(filepath.Join(e.KeptDir, "replay.log"))
			t.Logf("kept log:\n%s", log)
			_ = os.RemoveAll(e.KeptDir)
		}
		t.Fatalf("replay: %v", err)
	}
	t.Cleanup(func() {
		if res.KeptDir != "" {
			_ = os.RemoveAll(res.KeptDir)
		}
	})
	if len(res.Jobs) != 1 {
		t.Fatalf("jobs %+v", res.Jobs)
	}
	j := res.Jobs[0]
	var got []string
	for _, e := range j.Cases.Failures {
		s := e.Kind
		if e.Label != "" {
			s += ":" + e.Label
		}
		got = append(got, s)
	}
	evidence := want.evidence
	if evidence == "" {
		evidence = "per_case"
	}
	if j.Outcome != want.code || strings.Join(got, ",") != strings.Join(want.entries, ",") || j.Cases.Evidence != evidence {
		t.Errorf("outcome %s %v evidence %s, want %s %v %s", j.Outcome, got, j.Cases.Evidence, want.code, want.entries, evidence)
	}
	// replay's verdict is verify's for the bundle, independently checked.
	root, err := os.OpenRoot(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	rep, err := verify.Verify(verify.DirFS(root), raw)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ExitCode != want.exit || res.Report.ExitCode != rep.ExitCode || rep.Validity.Status != "valid" {
		t.Errorf("verify exit %d (replay's %d), validity %s %+v; want %d", rep.ExitCode, res.Report.ExitCode,
			rep.Validity.Status, rep.Validity.Problems, want.exit)
	}
	// Hygiene: nothing a harness printed reaches the bundle.
	_ = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(leak)) {
				t.Errorf("harness output reached the bundle in %s", p)
			}
		}
		return nil
	})
	// The private directory is kept exactly when the job did not pass cleanly.
	if clean := want.code == "cases_ran" && len(want.entries) == 0; clean != (res.KeptDir == "") {
		t.Errorf("kept directory %q for a clean=%v run", res.KeptDir, clean)
	}
	return res
}

// seedsN is a fuzz test that adds n seeds and runs body on each.
func seedsN(n int, body string) string {
	return "func FuzzX(f *testing.F) {\n\tfor i := 0; i < " + strconv.Itoa(n) + "; i++ {\n\t\tf.Add(i)\n\t}\n" +
		"\tf.Fuzz(func(t *testing.T, i int) {\n" + body + "\n\t})\n}\n"
}

func TestGoldenComplete(t *testing.T) {
	replayModule(t, module{test: seedsN(3, "\t\t_ = i"), expected: 3}, nil,
		golden{code: "cases_ran", exit: 0})
}

func TestGoldenCountDiffers(t *testing.T) {
	replayModule(t, module{test: seedsN(3, "\t\t_ = i"), expected: 4}, nil,
		golden{code: "case_count_differs", exit: 93})
}

func TestGoldenFailingSeed(t *testing.T) {
	replayModule(t, module{test: seedsN(3, "\t\tif i == 1 {\n\t\t\tt.Fatalf(\""+leak+" %d\", i)\n\t\t}"), expected: 3},
		nil, golden{code: "cases_ran", entries: []string{"fail:seed#1"}, exit: 91})
}

func TestGoldenPanic(t *testing.T) {
	replayModule(t, module{test: seedsN(3, "\t\tif i == 1 {\n\t\t\tpanic(\""+leak+"\")\n\t\t}"), expected: 3},
		nil, golden{code: "harness_aborted", entries: []string{"fail:seed#1"}, exit: 91})
}

func TestGoldenExitInCase(t *testing.T) {
	for _, code := range []string{"0", "1"} {
		replayModule(t, module{
			imports:  "\t\"os\"\n",
			test:     seedsN(3, "\t\tif i == 1 {\n\t\t\tprintln(\""+leak+"\")\n\t\t\tos.Exit("+code+")\n\t\t}"),
			expected: 3,
		}, nil, golden{code: "harness_aborted", entries: []string{"fail:seed#1"}, exit: 91})
	}
}

func TestGoldenDeadlineInCase(t *testing.T) {
	replayModule(t, module{
		imports:  "\t\"time\"\n",
		test:     seedsN(3, "\t\tif i == 1 {\n\t\t\ttime.Sleep(time.Hour)\n\t\t}"),
		expected: 3, deadline: "PT2S",
	}, nil, golden{code: "deadline", entries: []string{"deadline:seed#1"}, exit: 93})
}

func TestGoldenDeadlineAddingSeeds(t *testing.T) {
	replayModule(t, module{
		imports:  "\t\"time\"\n",
		test:     "func FuzzX(f *testing.F) {\n\ttime.Sleep(time.Hour)\n\tf.Fuzz(func(t *testing.T, i int) {})\n}\n",
		expected: 1, deadline: "PT2S",
	}, nil, golden{code: "deadline", entries: []string{"deadline"}, exit: 93})
}

// A harness reading a file that is not among its declared seeds fails,
// because the file is not in the snapshot.
func TestGoldenUndeclaredRead(t *testing.T) {
	replayModule(t, module{
		imports: "\t\"os\"\n",
		test: "func FuzzX(f *testing.F) {\n\tif _, err := os.ReadFile(\"../testdata/extra.txt\"); err != nil {\n\t\tf.Fatal(\"" + leak + "\", err)\n\t}\n" +
			"\tf.Add(1)\n\tf.Fuzz(func(t *testing.T, i int) {})\n}\n",
		files:    map[string]string{"testdata/extra.txt": "x"},
		expected: 1,
	}, nil, golden{code: "evidence_unavailable", entries: []string{"fail"}, exit: 91, evidence: "unavailable"})
}

// Declared seeds are read from the snapshot.
func TestGoldenDeclaredSeeds(t *testing.T) {
	replayModule(t, module{
		imports: "\t\"os\"\n\t\"strings\"\n",
		test: "func FuzzX(f *testing.F) {\n\tb, err := os.ReadFile(\"../testdata/cases.txt\")\n\tif err != nil {\n\t\tf.Fatal(err)\n\t}\n" +
			"\tfor _, l := range strings.Fields(string(b)) {\n\t\tf.Add(l)\n\t}\n\tf.Fuzz(func(t *testing.T, s string) {})\n}\n",
		files: map[string]string{"testdata/cases.txt": "a b c d\n"},
		seeds: "[testdata/cases.txt]", expected: 4,
	}, nil, golden{code: "cases_ran", exit: 0})
}

func TestGoldenNoNewline(t *testing.T) {
	replayModule(t, module{imports: "\t\"fmt\"\n", test: seedsN(3, "\t\tfmt.Print(\"partial\")"), expected: 3},
		nil, golden{code: "cases_ran", exit: 0})
}

func TestGoldenSeedChangedAfterPlanning(t *testing.T) {
	replayModule(t, module{test: seedsN(1, "\t\t_ = i"), files: map[string]string{"testdata/s.txt": "a"}, seeds: "[testdata/s.txt]", expected: 1},
		func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "testdata", "s.txt"), []byte("b"), 0o644); err != nil {
				panic(err)
			}
		}, golden{code: "seeds_changed", exit: 93, evidence: "unavailable"})
}

// A harness that makes a seed writable again and changes it, then fails a
// case: seeds_changed, the fail entry kept.
func TestGoldenSeedChangedDuringRun(t *testing.T) {
	replayModule(t, module{
		imports: "\t\"os\"\n",
		test: "func FuzzX(f *testing.F) {\n\tf.Add(0)\n\tf.Add(1)\n\tf.Fuzz(func(t *testing.T, i int) {\n" +
			"\t\tif i == 1 {\n\t\t\t_ = os.Chmod(\"../testdata\", 0o700)\n\t\t\t_ = os.Chmod(\"../testdata/s.txt\", 0o600)\n" +
			"\t\t\t_ = os.WriteFile(\"../testdata/s.txt\", []byte(\"changed\"), 0o600)\n\t\t\tt.Fatal(\"" + leak + "\")\n\t\t}\n\t})\n}\n",
		files: map[string]string{"testdata/s.txt": "a"},
		seeds: "[testdata/s.txt]", expected: 2,
	}, nil, golden{code: "seeds_changed", entries: []string{"fail:seed#1"}, exit: 91})
}

func corpusFile(v int) string { return "go test fuzz v1\nint(" + strconv.Itoa(v) + ")\n" }

func TestGoldenTestMainExitsZero(t *testing.T) {
	replayModule(t, module{
		imports:  "\t\"os\"\n",
		test:     "func TestMain(m *testing.M) {\n\tos.Exit(0)\n}\n\n" + seedsN(2, "\t\t_ = i"),
		expected: 2,
	}, nil, golden{code: "evidence_unavailable", entries: []string{"fail"}, exit: 91, evidence: "unavailable"})
}

func TestGoldenFSkip(t *testing.T) {
	replayModule(t, module{test: "func FuzzX(f *testing.F) {\n\tf.Skip(\"skipped\")\n}\n", expected: 1},
		nil, golden{code: "case_count_differs", exit: 93})
}

func TestGoldenManyFailures(t *testing.T) {
	res := replayModule(t, module{test: seedsN(1200, "\t\tt.Fail()"), expected: 1200}, nil,
		golden{code: "cases_ran", entries: failEntries(1000), exit: 91})
	if c := res.Jobs[0].Cases; *c.Failed != 1200 || *c.Run != 1200 {
		t.Fatalf("run %d failed %d", *c.Run, *c.Failed)
	}
}

func failEntries(n int) []string {
	var out []string
	for i := range n {
		out = append(out, "fail:seed#"+strconv.Itoa(i))
	}
	return out
}

// Corpus file names are not published ordinals, so their labels are
// withheld.
func TestGoldenWithheldLabels(t *testing.T) {
	replayModule(t, module{
		test: "func FuzzX(f *testing.F) {\n\tf.Fuzz(func(t *testing.T, i int) {\n\t\tt.Fatal(\"" + leak + "\")\n\t})\n}\n",
		files: map[string]string{
			"p/testdata/fuzz/FuzzX/a": corpusFile(1),
			"p/testdata/fuzz/FuzzX/b": corpusFile(2),
		},
		seeds: "[p/testdata/fuzz/FuzzX]", expected: 2,
	}, nil, golden{code: "cases_ran", entries: []string{"fail", "fail"}, exit: 91})
}

// A dotted module path: go mod verify fails a directory replacement of a
// path without a dot.
func TestGoldenLocalReplace(t *testing.T) {
	replayModule(t, module{
		imports: "\t\"example.com/dep\"\n",
		test:    seedsN(2, "\t\t_ = dep.Double(i)"),
		files: map[string]string{
			"dep/go.mod": "module example.com/dep\n\ngo 1.26\n",
			"dep/dep.go": "package dep\n\nfunc Double(i int) int { return 2 * i }\n",
		},
		gomod:    "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		expected: 2,
	}, nil, golden{code: "cases_ran", exit: 0})
}

// A vendored module builds with an empty module cache and no proxy, and
// go mod verify is not run.
func TestGoldenVendored(t *testing.T) {
	m := module{
		imports: "\t\"example.com/dep\"\n",
		test:    seedsN(2, "\t\t_ = dep.Double(i)"),
		files: map[string]string{
			"depsrc/go.mod": "module example.com/dep\n\ngo 1.26\n",
			"depsrc/dep.go": "package dep\n\nfunc Double(i int) int { return 2 * i }\n",
		},
		gomod:    "\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./depsrc\n",
		expected: 2,
	}
	dir := m.write(t, goVersion(t))
	vendor := exec.Command("go", "mod", "vendor")
	vendor.Dir = dir
	vendor.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := vendor.CombinedOutput(); err != nil {
		t.Fatalf("go mod vendor: %v\n%s", err, out)
	}
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	// Writing the module again would lose vendor/; replay the written one.
	raw := derive(t, dir)
	res, err := Run(Options{
		PlanRaw: raw, ProjectPath: filepath.Join(dir, "fuzzmuster.yaml"), Out: filepath.Join(t.TempDir(), "b"),
		Tool: "t", buildCache: sharedCache, buildLimit: 5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Jobs[0].Outcome != "cases_ran" || res.Report.ExitCode != 0 {
		t.Fatalf("%+v exit %d", res.Jobs[0], res.Report.ExitCode)
	}
}

func TestGoldenParallelDeadline(t *testing.T) {
	replayModule(t, module{
		imports:  "\t\"time\"\n",
		test:     seedsN(3, "\t\tt.Parallel()\n\t\tif i == 0 {\n\t\t\ttime.Sleep(time.Hour)\n\t\t}"),
		expected: 3, deadline: "PT2S",
	}, nil, golden{code: "deadline", entries: []string{"deadline:seed#0"}, exit: 93})
}

// With the project file kept outside the tree, Root names the tree: the
// replay builds and reads seeds there and passes. Without Root, the file's
// own directory holds no package, and nothing passes.
func TestReplayWithRoot(t *testing.T) {
	m := module{test: seedsN(3, "\t\t_ = i"), expected: 3}
	dir := m.write(t, goVersion(t))
	raw := derive(t, dir)
	outside := filepath.Join(t.TempDir(), "fuzzmuster.yaml")
	if err := os.Rename(filepath.Join(dir, "fuzzmuster.yaml"), outside); err != nil {
		t.Fatal(err)
	}
	run := func(root string) (*Result, error) {
		res, err := Run(Options{
			PlanRaw: raw, ProjectPath: outside, Root: root, Out: filepath.Join(t.TempDir(), "bundle"), Tool: "fuzzmuster test",
			buildCache: sharedCache, buildLimit: 5 * time.Minute,
		})
		var e *Error
		if errors.As(err, &e) && e.KeptDir != "" {
			_ = os.RemoveAll(e.KeptDir)
		}
		if res != nil && res.KeptDir != "" {
			_ = os.RemoveAll(res.KeptDir)
		}
		return res, err
	}
	res, err := run(dir)
	if err != nil {
		t.Fatalf("replay with Root: %v", err)
	}
	if len(res.Jobs) != 1 || res.Jobs[0].Outcome != "cases_ran" || res.Report.ExitCode != 0 {
		t.Fatalf("replay with Root: jobs %+v, exit %d", res.Jobs, res.Report.ExitCode)
	}
	res, err = run("")
	if err == nil && res.Report.ExitCode == 0 {
		t.Fatal("replay without Root passed with the project file outside the tree")
	}
}
