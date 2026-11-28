package verify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/records"
)

var fixtures = filepath.Join("..", "..", "testdata", "fixtures", "v0")

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func decode(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// runCase verifies a case's bundle, opened as the command opens it, against
// the plan its case.json names.
func runCase(t *testing.T, dir string) *Report {
	t.Helper()
	var meta struct {
		Plan string `json:"plan"`
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(dir, "case.json")), &meta); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(dir, "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	r, err := Verify(DirFS(root), readFile(t, filepath.Join(dir, filepath.FromSlash(meta.Plan))))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Every case's report equals its hand-written expected.json as decoded JSON
// values, exit code included, and validates against the report schema. The
// expectations are never edited to make this pass.
func TestCasesMatchHandWrittenExpectations(t *testing.T) {
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	dirs, _ := filepath.Glob(filepath.Join(fixtures, "cases", "*"))
	if len(dirs) != 21 {
		t.Fatalf("found %d cases, want 21", len(dirs))
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			r := runCase(t, dir)
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			got := decode(t, raw)
			if err := val.Validate(records.SchemaReport, got); err != nil {
				t.Errorf("report does not validate: %v", err)
			}
			want := decode(t, readFile(t, filepath.Join(dir, "expected.json")))
			if !reflect.DeepEqual(got, want) {
				g, _ := json.MarshalIndent(got, "", "  ")
				w, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("report differs\n got: %s\nwant: %s", g, w)
			}
		})
	}
}
