package plan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fulmenhq/fuzzmuster/internal/project"
)

// replayable makes the example's replay profile plannable: a toolchain, a
// deadline requirement, and a reviewed case count on every target.
func replayable(t *testing.T, dir string) {
	t.Helper()
	editProject(t, dir, "    mode: replay\n", "    mode: replay\n    toolchain:\n      rust: nightly-2026-11-01\n"+deadlineReq)
	for _, s := range []string{"parse_record", "parse_stream", "render_record"} {
		editProject(t, dir, "    seeds: fuzz/seeds/"+s+"\n", "    seeds: fuzz/seeds/"+s+"\n    expected_cases: 7\n")
	}
}

func TestReplayPlan(t *testing.T) {
	dir := copyExample(t)
	replayable(t, dir)
	r, err := derive(t, dir, "public", Options{})
	if err != nil {
		t.Fatal(err)
	}
	d := decode(t, r.Plan).(map[string]any)
	if _, ok := d["budget"]; ok {
		t.Fatalf("replay plan has a budget: %v", d["budget"])
	}
	if _, ok := d["platform"]; ok {
		t.Fatalf("replay plan without a platform in its profile has one: %v", d["platform"])
	}
	if d["profile"].(map[string]any)["mode"] != "replay" {
		t.Fatalf("profile %v", d["profile"])
	}
	for _, j := range d["jobs"].([]any) {
		job := j.(map[string]any)
		if _, ok := job["budget"]; ok || job["expected_cases"] != 7.0 {
			t.Fatalf("job %v", job)
		}
	}

	// The same seeds give the same manifests as the mutate plan.
	m, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Manifests, m.Manifests) {
		t.Fatal("replay and mutate plans pin different manifests for the same seeds")
	}
	for _, j := range decode(t, m.Plan).(map[string]any)["jobs"].([]any) {
		if _, ok := j.(map[string]any)["expected_cases"]; ok {
			t.Fatalf("mutate job carries expected_cases: %v", j)
		}
	}
}

// A replay profile with a platform carries it into the plan.
func TestReplayPlanPlatform(t *testing.T) {
	dir := copyExample(t)
	replayable(t, dir)
	editProject(t, dir, "    mode: replay\n", "    mode: replay\n    platform:\n      os: darwin\n      arch: arm64\n")
	r, err := derive(t, dir, "public", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, r.Plan).(map[string]any)["platform"]; !reflect.DeepEqual(got, map[string]any{"os": "darwin", "arch": "arm64"}) {
		t.Fatalf("platform %v", got)
	}
}

func TestReplayRefusals(t *testing.T) {
	dir := copyExample(t)
	replayable(t, dir)
	if _, err := derive(t, dir, "public", Options{Budget: "PT1H"}); err == nil {
		t.Fatal("a budget override was accepted for a replay profile")
	} else {
		wantKind(t, err, Invalid, "mutate profiles only")
	}

	dir = copyExample(t)
	replayable(t, dir)
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n    expected_cases: 7\n", "    seeds: fuzz/seeds/parse_stream\n")
	_, err := derive(t, dir, "public", Options{})
	wantKind(t, err, Invalid, "target parse_stream declares no expected_cases")

	// A replay never runs without a deadline: a replay profile that does not
	// require worker_deadline_kill is refused, with no requirements or with
	// other requirements only.
	for _, reqs := range []string{"", "    requires:\n      - control: outputs_outside_worktree\n"} {
		dir = copyExample(t)
		replayable(t, dir)
		editProject(t, dir, deadlineReq, reqs)
		_, err = derive(t, dir, "public", Options{})
		wantKind(t, err, Invalid, "without a worker_deadline_kill requirement")
	}
}

// A starter replay profile lists every gap in one refusal: here the
// example's public profile, as checked in, before replayable completes it.
func TestReplayGapsAreListedTogether(t *testing.T) {
	_, err := derive(t, copyExample(t), "public", Options{})
	want := "profile public cannot be planned until all of these are fixed:\n" +
		"  profile public has no toolchain; a plan needs one\n" +
		"  profile public is a replay profile without a worker_deadline_kill requirement; a replay never runs a target without a deadline\n" +
		"  profile public is a replay profile, and target parse_record declares no expected_cases; a replay plan needs the reviewed case count\n" +
		"  profile public is a replay profile, and target parse_stream declares no expected_cases; a replay plan needs the reviewed case count\n" +
		"  profile public is a replay profile, and target render_record declares no expected_cases; a replay plan needs the reviewed case count"
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != Invalid || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

// deadlineReq is the requires block replayable adds to the replay profile.
const deadlineReq = "    requires:\n      - control: worker_deadline_kill\n        duration: PT5M\n"

// The project schema bounds expected_cases.
func TestExpectedCasesBounds(t *testing.T) {
	for _, n := range []string{"0", "1000001", "-1", "\"7\""} {
		dir := copyExample(t)
		editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: fuzz/seeds/parse_stream\n    expected_cases: "+n+"\n")
		if _, err := project.Parse(read(t, filepath.Join(dir, "fuzzmuster.yaml"))); err == nil {
			t.Errorf("expected_cases %s was accepted", n)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The list form pins files and directories, with paths relative to the
// project root.
func TestSeedSources(t *testing.T) {
	dir := copyExample(t)
	writeFile(t, filepath.Join(dir, "vectors", "cases.jsonl"), "{\"input\":\"a=1\"}\n")
	writeFile(t, filepath.Join(dir, "wire", "one.json"), "{}")
	writeFile(t, filepath.Join(dir, "wire", "nested", "two.json"), "[]")
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: [wire, vectors/cases.jsonl]\n")
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := decode(t, r.Manifests["parse_stream"]).(map[string]any)["entries"].([]any)
	var paths []string
	for _, e := range got {
		paths = append(paths, e.(map[string]any)["path"].(string))
	}
	if want := []string{"vectors/cases.jsonl", "wire/nested/two.json", "wire/one.json"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths %v, want %v", paths, want)
	}
	// The one-directory form is unchanged: other targets reproduce the
	// fixture manifests.
	want := read(t, filepath.Join(fixtures, "seed-manifests", "parse_record.json"))
	if !reflect.DeepEqual(decode(t, r.Manifests["parse_record"]), decode(t, want)) {
		t.Fatal("the directory form's manifest changed")
	}
}

func TestSeedSourceRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		seeds string
		setup func(dir string)
		kind  Kind
		want  string
	}{
		"missing file":   {"[wire, nope.jsonl]", nil, MissingSeedDir, "seed source nope.jsonl does not exist"},
		"missing parent": {"[nope/cases.jsonl]", nil, MissingSeedDir, "does not exist"},
		"file as parent": {"[wire/one.json/x]", nil, Invalid, "is not a directory"},
		"hidden file below a directory": {"[wire]", func(d string) {
			writeFile(t, filepath.Join(d, "wire", ".keep"), "")
		}, Invalid, "must not start with '.'"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyExample(t)
			writeFile(t, filepath.Join(dir, "wire", "one.json"), "{}")
			if tc.setup != nil {
				tc.setup(dir)
			}
			editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: "+tc.seeds+"\n")
			_, err := derive(t, dir, "linux-mutate", Options{})
			wantKind(t, err, tc.kind, tc.want)
		})
	}
}

// The list form's entry paths include the source, and are held to the
// 256-byte limit with it.
func TestSeedSourcePathLimit(t *testing.T) {
	dir := copyExample(t)
	src := strings.Repeat("s", 100)
	writeFile(t, filepath.Join(dir, src, strings.Repeat("f", 150)), "x")
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: ["+src+"]\n")
	if _, err := derive(t, dir, "linux-mutate", Options{}); err != nil {
		t.Fatal(err) // 100 + 1 + 150 bytes
	}
	dir = copyExample(t)
	writeFile(t, filepath.Join(dir, src, strings.Repeat("f", 160)), "x")
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: ["+src+"]\n")
	_, err := derive(t, dir, "linux-mutate", Options{})
	wantKind(t, err, Invalid, "paths are at most 256 bytes")
}

// A link given as a source is refused, not followed.
func TestSeedSourceLinkRefused(t *testing.T) {
	dir := copyExample(t)
	writeFile(t, filepath.Join(dir, "real.jsonl"), "{}\n")
	if err := os.Symlink("real.jsonl", filepath.Join(dir, "link.jsonl")); err != nil {
		t.Skip("cannot create a link:", err)
	}
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: [link.jsonl]\n")
	_, err := derive(t, dir, "linux-mutate", Options{})
	wantKind(t, err, Invalid, "links are refused")
}

// A source inside another source of the same target is refused by the
// project file, so no file is listed twice.
func TestNestedSeedSourcesRefused(t *testing.T) {
	for _, seeds := range []string{"[wire, wire/one.json]", "[wire/one.json, wire]"} {
		dir := copyExample(t)
		editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: "+seeds+"\n")
		_, err := project.Parse(read(t, filepath.Join(dir, "fuzzmuster.yaml")))
		if err == nil || !strings.Contains(err.Error(), "is inside seed source wire") {
			t.Errorf("%s: err = %v", seeds, err)
		}
	}
}

// Sibling names that share a prefix are not nested.
func TestSeedSourcePrefixNotNested(t *testing.T) {
	dir := copyExample(t)
	writeFile(t, filepath.Join(dir, "wire", "one.json"), "{}")
	writeFile(t, filepath.Join(dir, "wire2", "two.json"), "[]")
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: [wire, wire2]\n")
	if _, err := derive(t, dir, "linux-mutate", Options{}); err != nil {
		t.Fatal(err)
	}
}

// The schema bounds the list form.
func TestSeedSourceSchema(t *testing.T) {
	many := make([]string, 65)
	for i := range many {
		many[i] = "s" + strings.Repeat("x", i)
	}
	for _, seeds := range []string{"[]", "[wire, wire]", "[../x]", "[.hidden]", "[" + strings.Join(many, ", ") + "]"} {
		dir := copyExample(t)
		editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "    seeds: "+seeds+"\n")
		if _, err := project.Parse(read(t, filepath.Join(dir, "fuzzmuster.yaml"))); err == nil {
			t.Errorf("seeds %s was accepted", seeds)
		}
	}
}

// Two sources that name one directory, by case on a file system that folds
// it, are refused as they are where case matters: one project file never
// gives two plans.
func TestSeedSourceCaseVariantRefused(t *testing.T) {
	dir := copyExample(t)
	writeFile(t, filepath.Join(dir, "wire", "one.json"), "{}")
	if _, err := os.Lstat(filepath.Join(dir, "WIRE")); err != nil {
		t.Skip("the file system distinguishes case")
	}
	for _, seeds := range []string{"[wire, WIRE]", "[wire, WIRE/one.json]"} {
		editProjectFresh(t, dir, seeds)
		_, err := derive(t, dir, "linux-mutate", Options{})
		var pe *Error
		if !errors.As(err, &pe) || pe.Kind != Invalid ||
			!strings.Contains(err.Error(), "is the same file as seed source") && !strings.Contains(err.Error(), "is inside seed source") {
			t.Errorf("%s: err = %v", seeds, err)
		}
	}
}

// A hard link to a source file is the same file under another name.
func TestSeedSourceHardLinkRefused(t *testing.T) {
	dir := copyExample(t)
	writeFile(t, filepath.Join(dir, "a.jsonl"), "{}\n")
	if err := os.Link(filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")); err != nil {
		t.Skip("cannot create a hard link:", err)
	}
	editProjectFresh(t, dir, "[a.jsonl, b.jsonl]")
	_, err := derive(t, dir, "linux-mutate", Options{})
	wantKind(t, err, Invalid, "is the same file as seed source")
}

// editProjectFresh sets parse_stream's seeds, whatever they are now.
func editProjectFresh(t *testing.T, dir, seeds string) {
	t.Helper()
	p := filepath.Join(dir, "fuzzmuster.yaml")
	lines := strings.Split(string(read(t, p)), "\n")
	inStream := false
	for i, l := range lines {
		if strings.HasPrefix(l, "  - name: ") {
			inStream = l == "  - name: parse_stream"
		}
		if inStream && strings.HasPrefix(l, "    seeds: ") {
			lines[i] = "    seeds: " + seeds
		}
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A profile with one gap keeps the single refusal it had before gaps were
// listed together.
func TestSingleGapMessageIsUnchanged(t *testing.T) {
	dir := copyExample(t)
	replayable(t, dir)
	editProject(t, dir, "    toolchain:\n      rust: nightly-2026-11-01\n"+deadlineReq, deadlineReq)
	_, err := derive(t, dir, "public", Options{})
	if want := "profile public has no toolchain; a plan needs one"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// One refusal lists at most maxGaps gaps, then how many more there are.
func TestGapListIsCapped(t *testing.T) {
	p := &project.Project{Profiles: map[string]project.Profile{"public": {Mode: "replay"}}}
	for i := range 25 {
		p.Targets = append(p.Targets, project.Target{Name: fmt.Sprintf("t%02d", i), Adapter: "go-native", Path: "p", Entry: "FuzzX"})
	}
	_, err := Select(p, "public")
	if err == nil {
		t.Fatal("a profile with 27 gaps was accepted")
	}
	lines := strings.Split(err.Error(), "\n")
	// The heading, 20 gaps, and the count of the 7 not listed.
	if len(lines) != 22 || lines[21] != "  and 7 more" || !strings.Contains(lines[20], "target t17 declares no expected_cases") {
		t.Fatalf("%d lines:\n%s", len(lines), err)
	}
}

// Targets of more than one adapter are reported once, and no toolchain
// mismatch is reported for a profile that has no single adapter.
func TestMixedAdaptersReportedOnce(t *testing.T) {
	p := &project.Project{
		Targets: []project.Target{
			{Name: "a", Adapter: "go-native", Path: "p", Entry: "FuzzA"},
			{Name: "b", Adapter: "cargo-fuzz", Path: "fuzz", Entry: "b"},
			{Name: "c", Adapter: "go-native", Path: "p", Entry: "FuzzC"},
			{Name: "d", Adapter: "cargo-fuzz", Path: "fuzz", Entry: "d"},
		},
		Profiles: map[string]project.Profile{"m": {Mode: "mutate", Platform: &struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		}{"linux", "amd64"}, Toolchain: &struct {
			Rust      string `json:"rust"`
			Go        string `json:"go"`
			Sanitizer string `json:"sanitizer"`
		}{Go: "go1.26.11"}}},
	}
	_, err := Select(p, "m")
	if want := "profile m mixes the go-native and cargo-fuzz adapters; a plan has one toolchain"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}
