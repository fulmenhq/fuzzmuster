package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/doctor"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// freshToyparse copies the synthetic project's sources, without its
// project file, into a directory named toyparse.
func freshToyparse(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "toyparse")
	err := filepath.WalkDir(example, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(example, p)
		if rel == "fuzzmuster.yaml" {
			return nil
		}
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func loadProjectFile(t *testing.T, path string) *project.Project {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := project.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// From a fresh copy of the synthetic project, init lists the targets its
// checked-in project file declares, and doctor accepts the result.
func TestInitOnTheSyntheticProject(t *testing.T) {
	dir := freshToyparse(t)
	r := runWith(t, fixtureInfo(), nil, "init", dir)
	out := filepath.Join(dir, "fuzzmuster.yaml")
	if r.code != 0 || r.stdout != out+"\n" {
		t.Fatalf("exit %d, stdout %q, err %v", r.code, r.stdout, r.err)
	}
	got, want := loadProjectFile(t, out), loadProjectFile(t, filepath.Join(example, "fuzzmuster.yaml"))
	if got.Name != "toyparse" || len(got.Targets) != len(want.Targets) {
		t.Fatalf("project %s with %d targets", got.Name, len(got.Targets))
	}
	for i, tg := range got.Targets {
		w := want.Targets[i]
		if tg.Name != w.Name || tg.Adapter != w.Adapter || tg.Path != w.Path || tg.Entry != w.Entry || !tg.Seeds.None() {
			t.Errorf("target %d: %+v, want %+v without seeds", i, tg, w)
		}
	}
	if len(got.Profiles) != 1 || got.Profiles["public"].Mode != "replay" {
		t.Errorf("profiles %+v", got.Profiles)
	}
	pathWith(t, "cargo")
	r2, rep := doctorJSON(t, "--project", out)
	if r2.code != 0 {
		t.Fatalf("doctor exit %d: %s", r2.code, r2.stdout)
	}
	wantStatus(t, rep, doctor.Seeds, doctor.OK, 0, "no target declares seeds")
}

func TestInitJSONValidates(t *testing.T) {
	dir := freshToyparse(t)
	r := runWith(t, fixtureInfo(), nil, "init", dir, "--format", "json", "--name", "renamed", "--adapter", "cargo-fuzz")
	if r.code != 0 {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	var doc any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	if err := val.Validate(records.SchemaInitOutput, doc); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if p := loadProjectFile(t, filepath.Join(dir, "fuzzmuster.yaml")); p.Name != "renamed" {
		t.Fatalf("project %q", p.Name)
	}
}

// Names that YAML would read as numbers or null stay strings.
func TestInitQuotesEveryValue(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "null")
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package p\nimport \"testing\"\nfunc Fuzz123(f *testing.F) {}\nfunc FuzzNull(f *testing.F) {}\nfunc FuzzTrue(f *testing.F) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "pkg", "p_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := runWith(t, fixtureInfo(), nil, "init", dir); r.code != 0 {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	p := loadProjectFile(t, filepath.Join(dir, "fuzzmuster.yaml"))
	var names []string
	for _, tg := range p.Targets {
		names = append(names, tg.Name)
	}
	if p.Name != "null" || strings.Join(names, " ") != "123 null true" {
		t.Fatalf("project %q, targets %v", p.Name, names)
	}
}

func TestInitNeverReplaces(t *testing.T) {
	dir := freshToyparse(t)
	out := filepath.Join(dir, "fuzzmuster.yaml")
	if err := os.WriteFile(out, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runWith(t, fixtureInfo(), nil, "init", dir)
	if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "already exists") {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if got, _ := os.ReadFile(out); string(got) != "mine" {
		t.Fatal("the existing file was replaced")
	}
}

func TestInitRefusals(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	badName := filepath.Join(t.TempDir(), "My Project")
	if err := os.Mkdir(badName, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		code int
		says string
	}{
		"no targets":      {[]string{empty}, foundry.ExitDataInvalid, "no fuzz targets found"},
		"missing dir":     {[]string{filepath.Join(empty, "absent")}, foundry.ExitDirectoryNotFound, ""},
		"not a dir":       {[]string{file}, foundry.ExitDirectoryNotFound, "not a directory"},
		"dir name":        {[]string{badName}, foundry.ExitUsage, "pass --name"},
		"bad --name":      {[]string{empty, "--name", "Bad"}, foundry.ExitUsage, "--name"},
		"empty --name":    {[]string{empty, "--name", ""}, foundry.ExitUsage, "--name"},
		"bad --adapter":   {[]string{empty, "--adapter", "afl"}, foundry.ExitUsage, "--adapter"},
		"bad --format":    {[]string{empty, "--format", "yaml"}, foundry.ExitUsage, "--format"},
		"two directories": {[]string{empty, empty}, foundry.ExitUsage, "at most one directory"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, fixtureInfo(), nil, append([]string{"init"}, tc.args...)...)
			if r.code != tc.code || r.stdout != "" || !strings.Contains(r.err.Error(), tc.says) {
				t.Fatalf("exit %d, stdout %q, err %v", r.code, r.stdout, r.err)
			}
			if entries, _ := os.ReadDir(empty); len(entries) != 0 {
				t.Fatal("a file was written")
			}
		})
	}
}

// The acceptance path from a fresh checkout of the synthetic project: init
// writes a starter file that doctor accepts; the reviewed project file, with
// its seeds and its reviewed mutate profile, then passes doctor and plans to
// the fixture.
func TestFreshCheckoutInitDoctorPlan(t *testing.T) {
	dir := freshToyparse(t)
	pathWith(t, "cargo")
	starter := filepath.Join(dir, "fuzzmuster.yaml")
	if r := runWith(t, fixtureInfo(), nil, "init", dir); r.code != 0 {
		t.Fatalf("init exit %d: %v", r.code, r.err)
	}
	if r, _ := doctorJSON(t, "--project", starter); r.code != 0 {
		t.Fatalf("doctor on the starter: exit %d: %s", r.code, r.stdout)
	}

	reviewed, err := os.ReadFile(filepath.Join(example, "fuzzmuster.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(starter, reviewed, 0o644); err != nil {
		t.Fatal(err)
	}
	r, rep := doctorJSON(t, "--project", starter, "--profile", "linux-mutate")
	if r.code != 0 {
		t.Fatalf("doctor on the reviewed file: exit %d: %s", r.code, r.stdout)
	}
	wantStatus(t, rep, doctor.Seeds, doctor.OK, 0, "per-plan limits for mutate profiles linux-mutate")

	want := decodeFile(t, filepath.Join(plans, "toyparse-linux-mutate.plan.json"))
	out := filepath.Join(t.TempDir(), "plan.json")
	r = runWith(t, fixtureInfo(), nil, "plan", "--profile", "linux-mutate", "--project", starter, "--out", out,
		"--revision", fixtureRevision, "--adapter-version", "0.12.0")
	if r.code != 0 {
		t.Fatalf("plan exit %d: %v", r.code, r.err)
	}
	if !reflect.DeepEqual(decodeFile(t, out), want) {
		t.Fatal("the plan from a fresh checkout differs from the fixture")
	}
}

// writeTree writes files below a new directory named name.
func writeTree(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// pairedFiles lays out a library with paired targets: cargo-fuzz targets
// under fuzz/ and Go fuzz tests of the same names in package yaml.
func pairedFiles() map[string]string {
	files := map[string]string{"fuzz/Cargo.toml": ""}
	goSrc := "package yaml\nimport \"testing\"\n"
	for stem, fn := range map[string]string{"load": "Load", "decode_wire": "DecodeWire", "emit_round_trip": "EmitRoundTrip", "lint_yaml11": "LintYAML11", "encode": "Encode"} {
		files["fuzz/fuzz_targets/"+stem+".rs"] = ""
		goSrc += "func Fuzz" + fn + "(f *testing.F) {}\n"
	}
	files["yaml/fuzz_test.go"] = goSrc
	return files
}

// With paired Rust and Go targets, init lists all ten under prefixed names
// and writes a replay profile per toolchain; plan then lists every gap in
// one refusal, and doctor accepts the file.
func TestInitPairedTargets(t *testing.T) {
	dir := writeTree(t, "paired", pairedFiles())
	r := runWith(t, fixtureInfo(), nil, "init", dir)
	if r.code != 0 || !strings.Contains(r.stderr, "target names are suggestions") {
		t.Fatalf("exit %d, stderr %q, err %v", r.code, r.stderr, r.err)
	}
	out := filepath.Join(dir, "fuzzmuster.yaml")
	p := loadProjectFile(t, out)
	var got []string
	for _, tg := range p.Targets {
		got = append(got, tg.Adapter+":"+tg.Name)
	}
	want := "go-native:go.decode_wire go-native:go.emit_round_trip go-native:go.encode go-native:go.lint_yaml11 go-native:go.load " +
		"cargo-fuzz:rust.decode_wire cargo-fuzz:rust.emit_round_trip cargo-fuzz:rust.encode cargo-fuzz:rust.lint_yaml11 cargo-fuzz:rust.load"
	if strings.Join(got, " ") != want {
		t.Fatalf("targets %s\nwant    %s", strings.Join(got, " "), want)
	}
	if len(p.Profiles) != 2 {
		t.Fatalf("profiles %+v", p.Profiles)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if g, r := strings.Index(string(raw), "\n  go.public:\n"), strings.Index(string(raw), "\n  rust.public:\n"); g < 0 || r < g {
		t.Fatalf("profiles not written go first, then rust:\n%s", raw)
	}
	for name, tgs := range map[string]string{
		"go.public":   "go.decode_wire go.emit_round_trip go.encode go.lint_yaml11 go.load",
		"rust.public": "rust.decode_wire rust.emit_round_trip rust.encode rust.lint_yaml11 rust.load",
	} {
		if pr := p.Profiles[name]; pr.Mode != "replay" || strings.Join(pr.Targets, " ") != tgs {
			t.Errorf("profile %s: %+v", name, pr)
		}
	}

	pathWith(t, "cargo", "go")
	if r, _ := doctorJSON(t, "--project", out); r.code != 0 {
		t.Fatalf("doctor exit %d: %s", r.code, r.stdout)
	}

	r = runWith(t, fixtureInfo(), nil, "plan", "--profile", "go.public", "--project", out,
		"--out", filepath.Join(t.TempDir(), "plan.json"), "--revision", fixtureRevision)
	wantGaps := "profile go.public cannot be planned until all of these are fixed:\n" +
		"  profile go.public has no toolchain; a plan needs one\n" +
		"  profile go.public is a replay profile without a worker_deadline_kill requirement; a replay never runs a target without a deadline\n"
	for _, n := range []string{"go.decode_wire", "go.emit_round_trip", "go.encode", "go.lint_yaml11", "go.load"} {
		wantGaps += "  profile go.public is a replay profile, and target " + n + " declares no expected_cases; a replay plan needs the reviewed case count\n"
	}
	if r.code != foundry.ExitDataInvalid || !strings.Contains(r.err.Error()+"\n", wantGaps) {
		t.Fatalf("plan exit %d, err %v\nwant %s", r.code, r.err, wantGaps)
	}
}

// Names stay stable once written: a project started with one adapter keeps
// its bare names when a second adapter's targets are added, because init
// never rewrites an existing file.
func TestInitKeepsNamesOnceWritten(t *testing.T) {
	files := pairedFiles()
	goOnly := map[string]string{"yaml/fuzz_test.go": files["yaml/fuzz_test.go"]}
	dir := writeTree(t, "paired", goOnly)
	if r := runWith(t, fixtureInfo(), nil, "init", dir); r.code != 0 {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	out := filepath.Join(dir, "fuzzmuster.yaml")
	before, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if p := loadProjectFile(t, out); p.Targets[0].Name != "decode_wire" || p.Profiles["public"].Mode != "replay" {
		t.Fatalf("one adapter: %+v", p)
	}
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := runWith(t, fixtureInfo(), nil, "init", dir)
	if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "already exists") {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if after, _ := os.ReadFile(out); string(after) != string(before) {
		t.Fatal("init changed an existing project file")
	}
}
