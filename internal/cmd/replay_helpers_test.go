package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// replayProject writes a one-target Go module whose fuzz test runs body on
// three f.Add seeds, derives its replay plan with the plan command and
// returns the project file and plan paths.
func replayProject(t *testing.T, imports, body string) (string, string) {
	t.Helper()
	version, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		t.Skip("no go toolchain")
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":              "module golden\n\ngo 1.26\n",
		"p/p.go":              "package p\n",
		"testdata/unused.txt": "x",
		"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n" + imports + ")\n\n" +
			"func FuzzX(f *testing.F) {\n\tfor i := 0; i < 3; i++ {\n\t\tf.Add(i)\n\t}\n" +
			"\tf.Fuzz(func(t *testing.T, i int) {\n" + body + "\n\t})\n}\n",
		"fuzzmuster.yaml": "version: 0\nproject: golden\ntargets:\n  - name: x\n    adapter: go-native\n    path: p\n" +
			"    entry: FuzzX\n    seeds: [testdata/unused.txt]\n    expected_cases: 3\nprofiles:\n  public:\n    mode: replay\n" +
			"    toolchain:\n      go: " + strings.TrimSpace(string(version)) + "\n    requires:\n" +
			"      - control: worker_deadline_kill\n        duration: PT2M\n      - control: outputs_outside_worktree\n",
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
	project := filepath.Join(dir, "fuzzmuster.yaml")
	plan := filepath.Join(t.TempDir(), "plan.json")
	if r := runWith(t, fixtureInfo(), nil, "plan", "--profile", "public", "--project", project, "--out", plan, "--revision", fixtureRevision); r.code != 0 {
		t.Fatalf("plan: %d %v", r.code, r.err)
	}
	return project, plan
}

func keptDir(t *testing.T, stderr string) string {
	t.Helper()
	for _, l := range strings.Split(stderr, "\n") {
		if q, ok := strings.CutPrefix(l, "kept: "); ok {
			var p string
			if err := json.Unmarshal([]byte(q), &p); err != nil {
				t.Fatalf("kept line %q", l)
			}
			t.Cleanup(func() { _ = os.RemoveAll(p) })
			return p
		}
	}
	return ""
}

func validReplayDoc(t *testing.T, stdout string) map[string]any {
	t.Helper()
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout %q: %v", stdout, err)
	}
	if err := val.Validate(records.SchemaReplayOutput, doc); err != nil {
		t.Fatalf("output does not validate: %v", err)
	}
	return doc
}

// A signal that arrives after the last job, while the bundle is written
// and checked, still decides the exit code.
func TestReplayExit(t *testing.T) {
	for _, tc := range []struct {
		verdict, sig int
		ran          bool
		want         int
	}{
		{0, 0, false, 0},
		{91, 0, false, 91},
		{0, 143, false, 143},
		{91, 130, false, 130},
		{93, 143, true, 143},
		{93, 0, true, 130},
	} {
		if got, interrupted := replayExit(tc.verdict, tc.ran, tc.sig); got != tc.want || interrupted != (tc.want >= 128) {
			t.Errorf("%+v: exit %d interrupted %v", tc, got, interrupted)
		}
	}
}
