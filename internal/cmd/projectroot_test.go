package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/doctor"
)

// outsideProject copies the synthetic project's sources, without its
// project file, and puts the reviewed project file in another directory.
func outsideProject(t *testing.T) (tree, projectFile string) {
	t.Helper()
	tree = freshToyparse(t)
	reviewed, err := os.ReadFile(filepath.Join(example, "fuzzmuster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	projectFile = filepath.Join(t.TempDir(), "fuzzmuster.yaml")
	if err := os.WriteFile(projectFile, reviewed, 0o644); err != nil {
		t.Fatal(err)
	}
	return tree, projectFile
}

// init --out writes the starter outside the scanned tree, never replacing
// a file, and names the --project and --root pair to use from then on.
func TestInitOut(t *testing.T) {
	tree := freshToyparse(t)
	out := filepath.Join(t.TempDir(), "starter.yaml")
	r := runWith(t, fixtureInfo(), nil, "init", tree, "--out", out)
	if r.code != 0 || r.stdout != out+"\n" {
		t.Fatalf("exit %d, stdout %q, err %v", r.code, r.stdout, r.err)
	}
	if want := "pass --project " + quoted(out) + " --root " + quoted(tree) + " to doctor, plan and replay"; !strings.Contains(r.stderr, want) {
		t.Fatalf("stderr %q lacks %q", r.stderr, want)
	}
	if _, err := os.Stat(filepath.Join(tree, "fuzzmuster.yaml")); err == nil {
		t.Fatal("init --out also wrote into the tree")
	}
	if p := loadProjectFile(t, out); p.Name != "toyparse" || len(p.Targets) != 3 || p.Targets[0].Path != "fuzz" {
		t.Fatalf("project %+v", p)
	}

	r = runWith(t, fixtureInfo(), nil, "init", tree, "--out", out)
	if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "already exists") {
		t.Fatalf("second init: exit %d, err %v", r.code, r.err)
	}
	r = runWith(t, fixtureInfo(), nil, "init", tree, "--out", "")
	if r.code != foundry.ExitUsage || !strings.Contains(r.err.Error(), "--out") {
		t.Fatalf("empty --out: exit %d, err %v", r.code, r.err)
	}
	// Without --out, nothing about --root is said.
	r = runWith(t, fixtureInfo(), nil, "init", freshToyparse(t))
	if r.code != 0 || strings.Contains(r.stderr, "--root") {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
}

// From the tree itself, with relative paths, the --out hint still names
// absolute ones, so it works from any directory.
func TestInitOutHintIsAbsolute(t *testing.T) {
	tree := freshToyparse(t)
	t.Chdir(tree)
	r := runWith(t, fixtureInfo(), nil, "init", ".", "--out", "rel.yaml", "--name", "toyparse")
	abs, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if want := "pass --project " + quoted(filepath.Join(abs, "rel.yaml")) + " --root " + quoted(abs) + " to"; r.code != 0 || !strings.Contains(r.stderr, want) {
		t.Fatalf("exit %d, stderr %q lacks %q", r.code, r.stderr, want)
	}
}

// With the project file outside the tree, plan --root plans the same
// fixture as from inside it. Without --root, the missing seed directory
// refusal points at --root.
func TestPlanRoot(t *testing.T) {
	tree, projectFile := outsideProject(t)
	want := decodeFile(t, filepath.Join(plans, "toyparse-linux-mutate.plan.json"))
	args := func(extra ...string) []string {
		return append([]string{"plan", "--profile", "linux-mutate", "--project", projectFile,
			"--out", filepath.Join(t.TempDir(), "plan.json"), "--revision", fixtureRevision, "--adapter-version", "0.12.0"}, extra...)
	}
	a := args("--root", tree)
	r := runWith(t, fixtureInfo(), nil, a...)
	if r.code != 0 {
		t.Fatalf("plan --root: exit %d, err %v", r.code, r.err)
	}
	if !reflect.DeepEqual(decodeFile(t, a[6]), want) {
		t.Fatal("the plan with --root differs from the fixture")
	}

	r = runWith(t, fixtureInfo(), nil, args()...)
	if r.code != foundry.ExitDirectoryNotFound || !strings.Contains(r.err.Error(), "holds none of the target paths: if the file is kept outside the tree, pass --root") {
		t.Fatalf("plan without --root: exit %d, err %v", r.code, r.err)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		root string
		code int
	}{
		"empty":       {"", foundry.ExitUsage},
		"missing":     {filepath.Join(tree, "absent"), foundry.ExitDirectoryNotFound},
		"not a dir":   {file, foundry.ExitDirectoryNotFound},
		"wrong tree":  {t.TempDir(), foundry.ExitDirectoryNotFound},
		"tree itself": {tree, foundry.ExitSuccess},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, fixtureInfo(), nil, args("--root", tc.root)...)
			if r.code != tc.code {
				t.Fatalf("exit %d, err %v", r.code, r.err)
			}
			// An explicit --root is never second-guessed with a hint.
			if r.err != nil && strings.Contains(r.err.Error(), "pass --root") {
				t.Fatalf("hint with an explicit --root: %v", r.err)
			}
		})
	}
}

// A project file beside the tree's targets gets no hint, even when a seed
// directory is missing.
func TestPlanNoHintInsideTheTree(t *testing.T) {
	tree, projectFile := outsideProject(t)
	inside := filepath.Join(tree, "fuzzmuster.yaml")
	raw, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(tree, "fuzz", "seeds", "parse_record")); err != nil {
		t.Fatal(err)
	}
	r := runWith(t, fixtureInfo(), nil, "plan", "--profile", "linux-mutate", "--project", inside,
		"--out", filepath.Join(t.TempDir(), "plan.json"), "--revision", fixtureRevision)
	if r.code != foundry.ExitDirectoryNotFound || strings.Contains(r.err.Error(), "--root") {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
}

// The hint is added only to a missing directory refusal (52).
func TestRootHintOnlyForMissingDirectories(t *testing.T) {
	p := loadProjectFile(t, filepath.Join(example, "fuzzmuster.yaml"))
	empty := t.TempDir()
	for code, hinted := range map[int]bool{
		foundry.ExitDirectoryNotFound: true,
		foundry.ExitDataInvalid:       false,
		foundry.ExitFileNotFound:      false,
	} {
		err := withRootHint(&InputError{code, errors.New("refused")}, empty, false, p)
		if got := strings.Contains(err.Error(), "pass --root"); got != hinted {
			t.Errorf("code %d: hint %v, want %v: %v", code, got, hinted, err)
		}
		if ExitCode(err) != code {
			t.Errorf("code %d became %d", code, ExitCode(err))
		}
	}
	if err := withRootHint(errors.New("plain"), empty, false, p); err.Error() != "plain" {
		t.Errorf("a plain error changed: %v", err)
	}
}

// doctor --root checks the seeds in the tree; without it, the seeds check
// fails with the --root hint.
func TestDoctorRoot(t *testing.T) {
	tree, projectFile := outsideProject(t)
	pathWith(t, "cargo")
	r, rep := doctorJSON(t, "--project", projectFile, "--root", tree, "--profile", "linux-mutate")
	if r.code != 0 {
		t.Fatalf("doctor --root: exit %d: %s", r.code, r.stdout)
	}
	wantStatus(t, rep, doctor.Seeds, doctor.OK, 0, "per-plan limits for mutate profiles linux-mutate")

	r, rep = doctorJSON(t, "--project", projectFile, "--profile", "linux-mutate")
	if r.code != foundry.ExitDirectoryNotFound {
		t.Fatalf("doctor without --root: exit %d: %s", r.code, r.stdout)
	}
	wantStatus(t, rep, doctor.Seeds, doctor.Fail, foundry.ExitDirectoryNotFound, "pass --root")

	r = runWith(t, fixtureInfo(), nil, "doctor", "--project", projectFile, "--root", "")
	if r.code != foundry.ExitUsage {
		t.Fatalf("empty --root: exit %d, err %v", r.code, r.err)
	}
}
