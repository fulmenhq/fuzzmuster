package plan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/project"
	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

var (
	example  = filepath.Join("..", "..", "examples", "toyparse")
	fixtures = filepath.Join("..", "..", "testdata", "fixtures", "v0", "plans")
)

const fixtureRevision = "0123456789abcdef0123456789abcdef01234567"

func read(t *testing.T, path string) []byte {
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

// derive builds a plan from a project directory.
func derive(t *testing.T, dir, profile string, o Options) (*Result, error) {
	t.Helper()
	raw := read(t, filepath.Join(dir, "fuzzmuster.yaml"))
	p, err := project.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sel, err := Select(p, profile)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if o.FileDigest == "" {
		o.FileDigest = canonjson.ByteDigest(raw)
	}
	if o.Revision == "" {
		o.Revision = fixtureRevision
	}
	return sel.Build(&DirSeeds{Root: root}, o)
}

// The synthetic project reproduces each hand-built fixture plan: the same
// decoded JSON and the same plan digest. The fixture is the expectation;
// the derivation is never adjusted to the fixture's bytes.
func TestReproducesFixturePlans(t *testing.T) {
	for fixture, o := range map[string]Options{
		"toyparse-linux-mutate.plan.json":     {AdapterVersion: "0.12.0"},
		"toyparse-linux-mutate-30m.plan.json": {AdapterVersion: "0.12.0", Budget: "PT30M"},
	} {
		t.Run(fixture, func(t *testing.T) {
			r, err := derive(t, example, "linux-mutate", o)
			if err != nil {
				t.Fatal(err)
			}
			want := read(t, filepath.Join(fixtures, fixture))
			if !reflect.DeepEqual(decode(t, r.Plan), decode(t, want)) {
				t.Errorf("plan differs\n got: %s\nwant: %s", r.Plan, want)
			}
			wantDigest, err := canonjson.Digest(decode(t, want))
			if err != nil {
				t.Fatal(err)
			}
			if r.Digest != wantDigest {
				t.Errorf("digest %s, want %s", r.Digest, wantDigest)
			}
		})
	}
}

// The toygo example reproduces the replay fixture plan and its manifests,
// which the fixture builder derives independently.
func TestReproducesReplayFixturePlan(t *testing.T) {
	r, err := derive(t, filepath.Join("..", "..", "examples", "toygo"), "public", Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := read(t, filepath.Join(fixtures, "toygo-public.plan.json"))
	if !reflect.DeepEqual(decode(t, r.Plan), decode(t, want)) {
		t.Errorf("plan differs\n got: %s\nwant: %s", r.Plan, want)
	}
	for id, got := range r.Manifests {
		want := read(t, filepath.Join(fixtures, "seed-manifests-toygo", id+".json"))
		if !reflect.DeepEqual(decode(t, got), decode(t, want)) {
			t.Errorf("%s manifest differs\n got: %s\nwant: %s", id, got, want)
		}
	}
}

// The mutate plan digests are pinned: every hand-written expectation names
// them, so a change that moves one must fail here first.
func TestMutatePlanDigestsPinned(t *testing.T) {
	for fixture, want := range map[string]string{
		"toyparse-linux-mutate.plan.json":     "sha256:68e2335305acfa9cd3e28fa04ea8d79d0f55bab6b61541323d6561cb680d0f17",
		"toyparse-linux-mutate-30m.plan.json": "sha256:0716fea3cd5bc65081ad1aa29e7a942e37e306cc3b65156caaf16acbbfb2b63f",
	} {
		d, err := canonjson.Digest(decode(t, read(t, filepath.Join(fixtures, fixture))))
		if err != nil {
			t.Fatal(err)
		}
		if d != want {
			t.Errorf("%s: digest %s, want %s", fixture, d, want)
		}
	}
}

// The manifests match the fixture manifests, and their digests are the ones
// the plan pins.
func TestManifestsMatchFixtures(t *testing.T) {
	r, err := derive(t, example, "linux-mutate", Options{AdapterVersion: "0.12.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Manifests) != 3 {
		t.Fatalf("%d manifests", len(r.Manifests))
	}
	jobs := decode(t, r.Plan).(map[string]any)["jobs"].([]any)
	for _, j := range jobs {
		j := j.(map[string]any)
		id := j["job_id"].(string)
		got := r.Manifests[id]
		want := read(t, filepath.Join(fixtures, "seed-manifests", id+".json"))
		if !reflect.DeepEqual(decode(t, got), decode(t, want)) {
			t.Errorf("%s manifest differs\n got: %s\nwant: %s", id, got, want)
		}
		d, _ := canonjson.Digest(decode(t, got))
		if d != j["seeds"].(map[string]any)["manifest_digest"] {
			t.Errorf("%s: plan pins %v, manifest digest %s", id, j["seeds"], d)
		}
	}
}

// Without --adapter-version the plan has no adapter_version.
func TestAdapterVersionOnlyWhenGiven(t *testing.T) {
	r, err := derive(t, example, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	tc := decode(t, r.Plan).(map[string]any)["toolchain"].(map[string]any)
	if _, ok := tc["adapter_version"]; ok {
		t.Fatalf("toolchain %v", tc)
	}
}

func TestMultiply(t *testing.T) {
	for _, tc := range []struct {
		per  string
		n    int64
		want string
	}{
		{"PT1H", 3, "PT3H"},
		{"PT30M", 3, "PT90M"},
		{"PT1H30M", 3, "PT270M"},
		{"PT10S", 1, "PT10S"},
		{"PT0.5S", 3, "PT1.5S"},
		{"PT0.000001S", 7, "PT0.000007S"},
		{"PT0.25S", 4, "PT1S"},
		{"P1D", 2, "P2D"},
		{"P1DT1H", 2, "PT50H"},
		{"P1W", 1024, "P1024W"},
	} {
		got, err := multiply(tc.per, tc.n)
		if err != nil || got != tc.want {
			t.Errorf("multiply(%s, %d) = %q, %v; want %q", tc.per, tc.n, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		per string
		n   int64
	}{
		{"P9999999W", 2},
		{"bad", 1},
		{"PT1H", 0},
	} {
		if got, err := multiply(tc.per, tc.n); err == nil {
			t.Errorf("multiply(%s, %d) = %q, want an error", tc.per, tc.n, got)
		}
	}
	// The ceiling is inclusive: (2^53 - 1) microseconds is admitted.
	if got, err := multiply("PT9007199254.740991S", 1); err != nil || got != "PT9007199254.740991S" {
		t.Errorf("at the ceiling: %q, %v", got, err)
	}
	if _, err := multiply("PT4503599627.370496S", 2); err == nil {
		t.Error("one microsecond over the ceiling was admitted")
	}
}

// copyExample copies the synthetic project into a temporary directory, for
// tests that edit it.
func copyExample(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(example, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(example, p)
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

func editProject(t *testing.T, dir, old, new string) {
	t.Helper()
	p := filepath.Join(dir, "fuzzmuster.yaml")
	raw := string(read(t, p))
	if !strings.Contains(raw, old) {
		t.Fatalf("project file has no %q", old)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(raw, old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantKind(t *testing.T, err error, kind Kind, mention string) {
	t.Helper()
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != kind || !strings.Contains(err.Error(), mention) {
		t.Fatalf("err = %v, want kind %d mentioning %q", err, kind, mention)
	}
}

func TestProfileRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		edit    func(dir string)
		profile string
		want    string
	}{
		"unknown profile":                  {func(string) {}, "nope", "not defined"},
		"replay profile without toolchain": {func(string) {}, "public", "no toolchain"},
		"no platform": {func(d string) {
			editProject(t, d, "    platform:\n      os: linux\n      arch: amd64\n", "")
		}, "linux-mutate", "no platform"},
		"no toolchain": {func(d string) {
			editProject(t, d, "    toolchain:\n      rust: nightly-2026-11-01\n      sanitizer: address\n", "")
		}, "linux-mutate", "no toolchain"},
		"go toolchain for cargo-fuzz": {func(d string) {
			editProject(t, d, "rust: nightly-2026-11-01", "go: go1.26.9")
		}, "linux-mutate", "must name rust"},
		"both toolchains": {func(d string) {
			editProject(t, d, "      rust: nightly-2026-11-01\n", "      rust: nightly-2026-11-01\n      go: go1.26.9\n")
		}, "linux-mutate", "must name rust"},
		"mixed adapters": {func(d string) {
			editProject(t, d, "  - name: parse_stream\n    adapter: cargo-fuzz", "  - name: parse_stream\n    adapter: go-native")
		}, "linux-mutate", "mixes"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := copyExample(t)
			tc.edit(dir)
			_, err := derive(t, dir, tc.profile, Options{})
			wantKind(t, err, Invalid, tc.want)
		})
	}
}

// A profile's target subset gives one job per selected target, sorted, and
// the total covers only those.
func TestProfileTargetSubset(t *testing.T) {
	dir := copyExample(t)
	editProject(t, dir, "    mode: mutate\n", "    mode: mutate\n    targets: [render_record, parse_record]\n")
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	d := decode(t, r.Plan).(map[string]any)
	var ids []string
	for _, j := range d["jobs"].([]any) {
		ids = append(ids, j.(map[string]any)["job_id"].(string))
	}
	if !reflect.DeepEqual(ids, []string{"parse_record", "render_record"}) || d["budget"].(map[string]any)["total"] != "PT2H" {
		t.Fatalf("jobs %v, budget %v", ids, d["budget"])
	}
}

// Required controls are sorted by name whatever their order in the file.
func TestControlsSorted(t *testing.T) {
	dir := copyExample(t)
	editProject(t, dir, "      - control: engine_input_timeout\n        duration: PT10S\n", "")
	editProject(t, dir, "      - control: outputs_outside_worktree\n", "      - control: outputs_outside_worktree\n      - control: engine_input_timeout\n        duration: PT10S\n")
	r, err := derive(t, dir, "linux-mutate", Options{AdapterVersion: "0.12.0"})
	if err != nil {
		t.Fatal(err)
	}
	want := decode(t, read(t, filepath.Join(fixtures, "toyparse-linux-mutate.plan.json"))).(map[string]any)["required_controls"]
	if got := decode(t, r.Plan).(map[string]any)["required_controls"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("controls %v, want %v", got, want)
	}
}

func TestTargetWithoutSeedsHasEmptyManifest(t *testing.T) {
	dir := copyExample(t)
	editProject(t, dir, "    seeds: fuzz/seeds/parse_stream\n", "")
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	var empty string
	empty, _ = canonjson.Digest(map[string]any{"v": 0, "entries": []any{}})
	for _, j := range decode(t, r.Plan).(map[string]any)["jobs"].([]any) {
		j := j.(map[string]any)
		if j["job_id"] == "parse_stream" {
			s := j["seeds"].(map[string]any)
			if s["count"] != float64(0) || s["manifest_digest"] != empty {
				t.Fatalf("seeds %v", s)
			}
		}
	}
}

func TestSeedRefusals(t *testing.T) {
	seeds := func(d string) string { return filepath.Join(d, "fuzz", "seeds", "parse_stream") }
	cases := map[string]struct {
		edit func(dir string) error
		kind Kind
		want string
	}{
		"missing seed directory": {func(d string) error { return os.RemoveAll(seeds(d)) }, MissingSeedDir, "does not exist"},
		"seed root is a file": {func(d string) error {
			if err := os.RemoveAll(seeds(d)); err != nil {
				return err
			}
			return os.WriteFile(seeds(d), []byte("x"), 0o644)
		}, Invalid, "not a directory"},
		"dot-named seed": {func(d string) error {
			return os.WriteFile(filepath.Join(seeds(d), ".gitkeep"), nil, 0o644)
		}, Invalid, "must not start with '.'"},
		"dot-named directory": {func(d string) error {
			return os.MkdirAll(filepath.Join(seeds(d), ".hidden"), 0o755)
		}, Invalid, "must not start with '.'"},
		"space in name": {func(d string) error {
			return os.WriteFile(filepath.Join(seeds(d), "a b"), nil, 0o644)
		}, Invalid, "names must use"},
	}
	if runtime.GOOS != "windows" {
		cases["link to a file"] = struct {
			edit func(dir string) error
			kind Kind
			want string
		}{func(d string) error {
			return os.Symlink("two-records.txt", filepath.Join(seeds(d), "link.txt"))
		}, Invalid, "links and special files are refused"}
		cases["seed root is a link"] = struct {
			edit func(dir string) error
			kind Kind
			want string
		}{func(d string) error {
			if err := os.Rename(seeds(d), seeds(d)+"-real"); err != nil {
				return err
			}
			return os.Symlink("parse_stream-real", seeds(d))
		}, Invalid, "links are refused"}
		cases["fifo"] = struct {
			edit func(dir string) error
			kind Kind
			want string
		}{func(d string) error { return mkfifo(filepath.Join(seeds(d), "pipe")) }, Invalid, "special files"}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := copyExample(t)
			if err := tc.edit(dir); err != nil {
				t.Skip("cannot set up: ", err)
			}
			_, err := derive(t, dir, "linux-mutate", Options{})
			wantKind(t, err, tc.kind, tc.want)
		})
	}
}

// Nested seed directories give slash-separated paths, sorted.
func TestNestedSeeds(t *testing.T) {
	dir := copyExample(t)
	sub := filepath.Join(dir, "fuzz", "seeds", "parse_stream", "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "deep.txt"), []byte("k=v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range decode(t, r.Manifests["parse_stream"]).(map[string]any)["entries"].([]any) {
		paths = append(paths, e.(map[string]any)["path"].(string))
	}
	if !reflect.DeepEqual(paths, []string{"blank-lines.txt", "nested/deep.txt", "two-records.txt"}) {
		t.Fatalf("paths %v", paths)
	}
}

// A go-native profile maps the go toolchain and the native engine, and a
// profile without a sanitizer has none in the plan.
func TestGoNativeWithoutSanitizer(t *testing.T) {
	dir := copyExample(t)
	for _, name := range []string{"parse_record", "parse_stream", "render_record"} {
		editProject(t, dir, "  - name: "+name+"\n    adapter: cargo-fuzz", "  - name: "+name+"\n    adapter: go-native")
	}
	editProject(t, dir, "      rust: nightly-2026-11-01\n      sanitizer: address\n", "      go: go1.26.9\n")
	editProject(t, dir, "    entry: parse_record\n", "    entry: FuzzParseRecord\n")
	r, err := derive(t, dir, "linux-mutate", Options{})
	if err != nil {
		t.Fatal(err)
	}
	d := decode(t, r.Plan).(map[string]any)
	tc := d["toolchain"].(map[string]any)
	want := map[string]any{"adapter": "go-native", "engine": "go-fuzz-native", "toolchain": "go1.26.9"}
	if !reflect.DeepEqual(tc, want) {
		t.Fatalf("toolchain %v, want %v", tc, want)
	}
	if e := d["jobs"].([]any)[0].(map[string]any)["entry"]; e != "FuzzParseRecord" {
		t.Fatalf("entry %v", e)
	}
}

// A control duration past the durable-runner ceiling is refused, so plan
// never writes a plan that verify would refuse.
func TestControlDurationOutOfRange(t *testing.T) {
	dir := copyExample(t)
	editProject(t, dir, "duration: PT10S", "duration: PT9007199255S")
	_, err := derive(t, dir, "linux-mutate", Options{})
	wantKind(t, err, Invalid, "control engine_input_timeout")
}

// Every plan this package writes is one verify accepts as a trusted plan.
func TestPlansAreUsableByVerify(t *testing.T) {
	for _, o := range []Options{{}, {AdapterVersion: "0.12.0"}, {Budget: "PT0.5S"}, {Budget: "P1DT1H"}} {
		r, err := derive(t, example, "linux-mutate", o)
		if err != nil {
			t.Fatal(err)
		}
		var pe *verify.PlanError
		if _, err := verify.Verify(fstest.MapFS{}, r.Plan); errors.As(err, &pe) {
			t.Fatalf("%+v: verify refuses the plan: %v", o, err)
		}
	}
}

// Refusals quote the value they refuse, cut to a bounded length.
func TestRefusalMessages(t *testing.T) {
	for _, tc := range []struct {
		per  string
		n    int64
		want string
	}{
		// Admitted alone, past the ceiling once multiplied.
		{"PT4503599627.370496S", 2, `budget "PT4503599627.370496S" for 2 jobs exceeds 2^53 - 1 microseconds`},
		{"bad", 1, `budget: not a durable-runner/v0 duration: "bad"`},
	} {
		if _, err := multiply(tc.per, tc.n); err == nil || err.Error() != tc.want {
			t.Errorf("multiply(%s, %d): %v, want %q", tc.per, tc.n, err, tc.want)
		}
	}
	long := strings.Repeat("x", 300)
	_, err := derive(t, example, long, Options{})
	if want := `profile "` + long[:maxQuoted] + `..." is not defined in the project file`; err == nil || err.Error() != want {
		t.Errorf("long profile name: %v", err)
	}
	// The plan schema bounds adapter_version; the command refuses a long
	// one first, so only the planner's own check is reached here.
	_, err = derive(t, example, "linux-mutate", Options{AdapterVersion: strings.Repeat("v", 5000)})
	wantKind(t, err, Invalid, `derived plan does not match the plan schema: "`)
	if len(err.Error()) > len(`derived plan does not match the plan schema: ""...`)+maxQuoted {
		t.Errorf("schema refusal of %d bytes", len(err.Error()))
	}
}
