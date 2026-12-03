package replay

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// The CI project file declares exactly the example's targets, so a CI
// replay exercises what the contract fixtures describe.
func TestCIProjectMatchesExample(t *testing.T) {
	parse := func(name string) *project.Project {
		b, err := os.ReadFile(filepath.Join(toygoDir, name))
		if err != nil {
			t.Fatal(err)
		}
		p, err := project.Parse(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return p
	}
	example, ci := parse("fuzzmuster.yaml"), parse("fuzzmuster.ci.yaml")
	if !reflect.DeepEqual(example.Targets, ci.Targets) {
		t.Fatal("fuzzmuster.ci.yaml declares other targets than fuzzmuster.yaml")
	}
	prof, ok := ci.Profiles["ci"]
	if !ok || prof.Mode != "replay" {
		t.Fatal("fuzzmuster.ci.yaml has no ci replay profile")
	}
}
