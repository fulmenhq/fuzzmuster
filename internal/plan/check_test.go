package plan

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// mutate is a v0-plannable mutate profile over the named targets.
func mutate(name string, targets ...string) string {
	return fmt.Sprintf("  %s:\n    mode: mutate\n    targets: [%s]\n    platform: {os: linux, arch: amd64}\n"+
		"    toolchain: {rust: nightly-2026-11-01}\n    budget: {per_target: PT1H}\n", name, strings.Join(targets, ", "))
}

// projectOf declares targets a, b and c over seedTree's seeds, other and
// elsewhere (3, 1 and 2 entries; 26, 11 and 19 bytes), any extra targets,
// a replay profile, and mutate profiles pa over a and pb over b and c.
func projectOf(extraTargets string, extraProfiles ...string) string {
	return `version: 0
project: demo
targets:
  - {name: a, adapter: cargo-fuzz, path: fuzz, entry: a, seeds: seeds}
  - {name: b, adapter: cargo-fuzz, path: fuzz, entry: b, seeds: other}
  - {name: c, adapter: cargo-fuzz, path: fuzz, entry: c, seeds: elsewhere}
` + extraTargets + `profiles:
  public: {mode: replay}
` + mutate("pa", "a") + mutate("pb", "b", "c") + strings.Join(extraProfiles, "")
}

func checkSeeds(t *testing.T, body string) (*SeedCheck, error) {
	t.Helper()
	p, err := project.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(seedTree(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	return CheckSeeds(p, r)
}

func lower(t *testing.T, entries int, bytes int64) {
	t.Helper()
	savedE, savedB := entryLimit, byteLimit
	entryLimit, byteLimit = entries, bytes
	t.Cleanup(func() { entryLimit, byteLimit = savedE, savedB })
}

// The per-plan limits hold each mutate profile's seeds, not every target's
// at once: here all targets together exceed both limits, and no profile
// does.
func TestCheckSeedsLimitsPerProfile(t *testing.T) {
	lower(t, 3, 30)
	c, err := checkSeeds(t, projectOf(""))
	if err != nil {
		t.Fatal(err)
	}
	if c.Roots != 3 || c.Files != 4 || !slices.Equal(c.Profiles, []string{"pa", "pb"}) {
		t.Fatalf("%+v", c)
	}
}

func TestCheckSeedsProfileOverLimit(t *testing.T) {
	all := projectOf("", mutate("pall", "a", "b", "c"))
	t.Run("entries", func(t *testing.T) {
		lower(t, 5, 1000)
		_, err := checkSeeds(t, all)
		wantKind(t, err, Invalid, "profile pall: more than 5 seed files and directories, the limit per plan")
	})
	t.Run("bytes", func(t *testing.T) {
		lower(t, 1000, 55)
		_, err := checkSeeds(t, all)
		wantKind(t, err, Invalid, "profile pall: seeds exceed 55 bytes, the limit per plan")
	})
	t.Run("at the limits", func(t *testing.T) {
		lower(t, 6, 56)
		if _, err := checkSeeds(t, all); err != nil {
			t.Fatal(err)
		}
	})
}

// Every declared target's seeds are walked, including those of a target no
// profile selects; a root shared by targets is walked and counted once.
func TestCheckSeedsEveryTarget(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		_, err := checkSeeds(t, projectOf("  - {name: z, adapter: cargo-fuzz, path: fuzz, entry: z, seeds: nowhere}\n"))
		wantKind(t, err, MissingSeedDir, "target z: seed directory nowhere does not exist")
	})
	t.Run("shared root", func(t *testing.T) {
		lower(t, 3, 30)
		c, err := checkSeeds(t, projectOf("  - {name: d, adapter: cargo-fuzz, path: fuzz, entry: d, seeds: seeds}\n", mutate("pd", "a", "d")))
		if err != nil {
			t.Fatal(err)
		}
		if c.Roots != 3 || c.Files != 4 || !slices.Equal(c.Profiles, []string{"pa", "pb", "pd"}) {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("a mutate profile a plan refuses is left to the profile check", func(t *testing.T) {
		c, err := checkSeeds(t, projectOf("", "  bad:\n    mode: mutate\n    targets: [a]\n    budget: {per_target: PT1H}\n"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(c.Profiles, []string{"pa", "pb"}) {
			t.Fatalf("%+v", c)
		}
	})
}
