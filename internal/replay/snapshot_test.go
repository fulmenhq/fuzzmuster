package replay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// The toygo example and its committed replay plan.
const (
	toygoDir  = "../../examples/toygo"
	toygoPlan = "../../testdata/fixtures/v0/plans/toygo-public.plan.json"
)

func toygoTargets(t *testing.T) map[string]project.Target {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(toygoDir, "fuzzmuster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]project.Target{}
	for _, tg := range p.Targets {
		m[tg.Name] = tg
	}
	return m
}

func toygoPlanDigests(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(toygoPlan)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Jobs []struct {
			JobID string `json:"job_id"`
			Seeds struct {
				ManifestDigest string `json:"manifest_digest"`
			} `json:"seeds"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, j := range p.Jobs {
		m[j.JobID] = j.Seeds.ManifestDigest
	}
	return m
}

// projectRoot is a handle on the project directory dir, closed at the end
// of the test.
func projectRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// privateRoot is a handle on a new private directory, closed at the end of
// the test.
func privateRoot(t *testing.T) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// The copy hashes to the plan's manifest digest, in both the list form
// (parse) and the one-directory form (render), and the harness's relative
// reads resolve inside it.
func TestSnapshotMatchesPlan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	want := toygoPlanDigests(t)
	for name, tg := range toygoTargets(t) {
		s, source, err := takeSnapshot(projectRoot(t, toygoDir), privateRoot(t), "snap", tg)
		if err != nil {
			t.Fatal(err)
		}
		if source != want[name] {
			t.Fatalf("%s: source digest %s, plan %s", name, source, want[name])
		}
		if got := s.hash(); got != want[name] {
			t.Fatalf("%s: copy digest %s, plan %s", name, got, want[name])
		}
		rel := "../testdata/render/simple.txt"
		if name == "parse" {
			rel = "../testdata/cases.jsonl"
		}
		if _, err := os.Stat(filepath.Join(s.workDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s: %s not reachable from the package directory: %v", name, rel, err)
		}
		// Only declared seeds are copied.
		other := "../testdata/cases.jsonl"
		if name == "parse" {
			other = "../testdata/render/simple.txt"
		}
		if _, err := os.Stat(filepath.Join(s.workDir, filepath.FromSlash(other))); err == nil {
			t.Fatalf("%s: undeclared %s was copied", name, other)
		}
		if err := s.setReadOnly(true); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			if err := os.WriteFile(filepath.Join(s.workDir, "new"), nil, 0o600); err == nil {
				t.Fatalf("%s: the read-only copy accepted a write", name)
			}
		}
		if got := s.hash(); got != want[name] {
			t.Fatalf("%s: read-only copy digest %s", name, got)
		}
		if err := s.remove(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
			t.Fatalf("%s: copy not removed", name)
		}
	}
}

// A seed that changed since planning gives a different digest; a missing
// one gives the unreadable digest.
func TestSnapshotChangedSeeds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	proj := t.TempDir()
	if err := os.CopyFS(proj, os.DirFS(toygoDir)); err != nil {
		t.Fatal(err)
	}
	want := toygoPlanDigests(t)
	tg := toygoTargets(t)["render"]
	if err := os.WriteFile(filepath.Join(proj, "testdata", "render", "simple.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, source, err := takeSnapshot(projectRoot(t, proj), privateRoot(t), "s", tg)
	if err != nil {
		t.Fatal(err)
	}
	if source == want["render"] || source == unreadableDigest {
		t.Fatalf("changed seed digest %s", source)
	}
	if err := os.RemoveAll(filepath.Join(proj, "testdata", "render")); err != nil {
		t.Fatal(err)
	}
	if _, source, _ = takeSnapshot(projectRoot(t, proj), privateRoot(t), "s", tg); source != unreadableDigest {
		t.Fatalf("missing seed directory digest %s", source)
	}
}
