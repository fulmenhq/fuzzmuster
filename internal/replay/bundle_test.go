package replay

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fulmenhq/fuzzmuster/internal/records"
	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

func loadToygoPlan(t *testing.T) (*records.Plan, string, []byte) {
	t.Helper()
	raw, err := os.ReadFile(toygoPlan)
	if err != nil {
		t.Fatal(err)
	}
	p, d, err := verify.LoadPlan(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p, d, raw
}

// verdict writes a bundle for the given per-job facts and returns what
// verify reports for it.
func verdict(t *testing.T, facts map[string]*Facts) (*verify.Report, string) {
	t.Helper()
	p, d, raw := loadToygoPlan(t)
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	in := bundleInput{plan: p, planDigest: d, goos: "linux", goarch: "amd64", tool: "fuzzmuster test", closedAt: at}
	for _, j := range p.Jobs {
		r := jobRun{job: j, binary: fakeBinaryDigest(j.JobID), started: at, ended: at.Add(time.Second)}
		if f := facts[j.JobID]; f != nil {
			f.Expected, f.PlanSeeds = j.ExpectedCases, j.Seeds.ManifestDigest
			if f.SeedsBefore == "" {
				f.SeedsBefore = f.PlanSeeds
			}
			if f.SeedsAfter == "" {
				f.SeedsAfter = f.PlanSeeds
			}
			o := Classify(*f)
			r.outcome = &o
		}
		in.runs = append(in.runs, r)
	}
	out := filepath.Join(t.TempDir(), "bundle")
	if err := writeBundle(out, in); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	rep, err := verify.Verify(verify.DirFS(root), raw)
	if err != nil {
		t.Fatal(err)
	}
	return rep, out
}

func fakeBinaryDigest(s string) string {
	return "sha256:" + hexOf(mustDigest(map[string]any{"binary": s}))
}

func ran(n int64) *Facts { return &Facts{Final: FinalPass, Run: n} }

func TestBundleVerifies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts map[string]*Facts
		code  int
	}{
		{"complete", map[string]*Facts{"parse": ran(12), "render": ran(3)}, 0},
		{"short count", map[string]*Facts{"parse": ran(11), "render": ran(3)}, 93},
		{"failed case", map[string]*Facts{
			"parse":  {Final: FinalFail, ExitCode: 1, Run: 12, Failed: 1, FailNames: []string{"seed#4"}},
			"render": ran(3),
		}, 91},
		{"interrupted, one job never started", map[string]*Facts{
			"parse": {Stop: StopInterrupt, ExitCode: -1, Run: 5, Running: []string{"seed#5"}},
		}, 93},
		{"interrupted after a failed case", map[string]*Facts{
			"parse": {Stop: StopInterrupt, ExitCode: -1, Run: 5, Failed: 1, FailNames: []string{"seed#2"}, Running: []string{"seed#5"}},
		}, 91},
		{"seeds changed before the run", map[string]*Facts{
			"parse": {SeedsBefore: unreadableDigest}, "render": ran(3),
		}, 93},
	} {
		rep, out := verdict(t, tc.facts)
		if rep.ExitCode != tc.code || rep.Validity.Status != "valid" {
			t.Errorf("%s: exit %d, validity %s, problems %+v", tc.name, rep.ExitCode, rep.Validity.Status, rep.Validity.Problems)
		}
		// No bodies, no logs: only bundle.json and records.
		entries, _ := os.ReadDir(out)
		for _, e := range entries {
			if e.Name() != "bundle.json" && e.Name() != "records" {
				t.Errorf("%s: unexpected bundle entry %s", tc.name, e.Name())
			}
		}
	}
}

// The writer never replaces an existing --out.
func TestBundleDoesNotReplace(t *testing.T) {
	p, d, _ := loadToygoPlan(t)
	out := filepath.Join(t.TempDir(), "bundle")
	if err := os.MkdirAll(filepath.Join(out, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := writeBundle(out, bundleInput{plan: p, planDigest: d, goos: "linux", goarch: "amd64", tool: "t"})
	wantRefusal(t, err, OutUnwritable, "--out")
	if _, err := os.Stat(filepath.Join(out, "keep")); err != nil {
		t.Fatal("existing --out was replaced")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), ".fuzzmuster-replay-*"))
	if len(left) != 0 {
		t.Fatalf("temporary directory left behind: %v", left)
	}
}
