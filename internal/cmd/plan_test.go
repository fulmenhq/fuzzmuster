package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/canonjson"
	"github.com/fulmenhq/fuzzmuster/internal/outfile"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

var example = filepath.Join("..", "..", "examples", "toyparse")

const fixtureRevision = "0123456789abcdef0123456789abcdef01234567"

func planArgs(out string, extra ...string) []string {
	return append([]string{"plan", "--profile", "linux-mutate", "--project", filepath.Join(example, "fuzzmuster.yaml"), "--out", out}, extra...)
}

func decodeFile(t *testing.T, path string) any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The command writes the fixture plan and prints its digest alone; --format
// json prints a document that validates against plan-output.schema.json.
func TestPlanWritesFixtureAndDigest(t *testing.T) {
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(plans, "toyparse-linux-mutate.plan.json")
	want := decodeFile(t, fixture)
	digest, _ := canonjson.Digest(want)

	out := filepath.Join(t.TempDir(), "plan.json")
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--adapter-version", "0.12.0")...)
	if r.code != foundry.ExitSuccess || r.stdout != digest+"\n" {
		t.Fatalf("exit %d, stdout %q, err %v", r.code, r.stdout, r.err)
	}
	if !reflect.DeepEqual(decodeFile(t, out), want) {
		t.Fatal("plan differs from the fixture")
	}

	out = filepath.Join(t.TempDir(), "plan.json")
	r = runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--adapter-version", "0.12.0", "--format", "json")...)
	var doc any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 0 {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	if err := val.Validate(records.SchemaPlanOutput, doc); err != nil {
		t.Errorf("output does not validate: %v", err)
	}
	if doc.(map[string]any)["plan_digest"] != digest {
		t.Errorf("output %v, want %s", doc, digest)
	}
	for _, bad := range []string{`{}`, `{"plan_digest":"x"}`, `{"plan_digest":"sha256:` + strings.Repeat("0", 64) + `","v":0}`} {
		var v any
		_ = json.Unmarshal([]byte(bad), &v)
		if val.Validate(records.SchemaPlanOutput, v) == nil {
			t.Errorf("schema admitted %s", bad)
		}
	}
}

// Exporting the seed manifests writes the fixture manifests and does not
// change the plan.
func TestPlanSeedManifestsDoNotChangePlan(t *testing.T) {
	dir := t.TempDir()
	without, with := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	r1 := runWith(t, fixtureInfo(), nil, planArgs(without, "--revision", fixtureRevision)...)
	r2 := runWith(t, fixtureInfo(), nil, planArgs(with, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r1.code != 0 || r2.code != 0 || r1.stdout != r2.stdout {
		t.Fatalf("exits %d %d, digests %q %q", r1.code, r2.code, r1.stdout, r2.stdout)
	}
	a, _ := os.ReadFile(without)
	b, _ := os.ReadFile(with)
	if string(a) != string(b) {
		t.Fatal("exporting manifests changed the plan")
	}
	for _, id := range []string{"parse_record", "parse_stream", "render_record"} {
		got := decodeFile(t, filepath.Join(manifests, id+".json"))
		want := decodeFile(t, filepath.Join(plans, "seed-manifests", id+".json"))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s manifest differs from the fixture", id)
		}
	}
}

func TestPlanExitCodes(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.json")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	badProject := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(badProject, []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noSeeds := t.TempDir()
	raw, _ := os.ReadFile(filepath.Join(example, "fuzzmuster.yaml"))
	if err := os.WriteFile(filepath.Join(noSeeds, "fuzzmuster.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	fresh := func() string { return filepath.Join(t.TempDir(), "plan.json") }
	rev := []string{"--revision", fixtureRevision}
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no profile":        {[]string{"plan", "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitUsage},
		"no revision":       {planArgs(fresh()), foundry.ExitUsage},
		"no out":            {[]string{"plan", "--profile", "linux-mutate", "--revision", fixtureRevision}, foundry.ExitUsage},
		"argument":          {append(planArgs(fresh(), rev...), "extra"), foundry.ExitUsage},
		"bad format":        {planArgs(fresh(), "--revision", fixtureRevision, "--format", "yaml"), foundry.ExitUsage},
		"short revision":    {planArgs(fresh(), "--revision", "0123abc"), foundry.ExitUsage},
		"uppercase rev":     {planArgs(fresh(), "--revision", strings.ToUpper(fixtureRevision)), foundry.ExitUsage},
		"bad budget":        {planArgs(fresh(), "--revision", fixtureRevision, "--budget", "1h"), foundry.ExitUsage},
		"empty adapter ver": {planArgs(fresh(), "--revision", fixtureRevision, "--adapter-version", ""), foundry.ExitUsage},
		"long adapter ver":  {planArgs(fresh(), "--revision", fixtureRevision, "--adapter-version", strings.Repeat("v", 65)), foundry.ExitUsage},
		"empty revision":    {planArgs(fresh(), "--revision", ""), foundry.ExitUsage},
		"empty budget":      {planArgs(fresh(), "--revision", fixtureRevision, "--budget", ""), foundry.ExitUsage},
		"empty manifests":   {planArgs(fresh(), "--revision", fixtureRevision, "--seed-manifests", ""), foundry.ExitUsage},
		"empty project":     {[]string{"plan", "--profile", "linux-mutate", "--project", "", "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitUsage},
		"missing project":   {[]string{"plan", "--profile", "x", "--project", filepath.Join(dir, "absent.yaml"), "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitFileNotFound},
		"invalid project":   {[]string{"plan", "--profile", "x", "--project", badProject, "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitDataInvalid},
		"replay profile":    {[]string{"plan", "--profile", "public", "--project", filepath.Join(example, "fuzzmuster.yaml"), "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitDataInvalid},
		"missing seed dir":  {[]string{"plan", "--profile", "linux-mutate", "--project", filepath.Join(noSeeds, "fuzzmuster.yaml"), "--out", fresh(), "--revision", fixtureRevision}, foundry.ExitDirectoryNotFound},
		"existing out":      {planArgs(existing, rev...), foundry.ExitFileWriteError},
		"out dir missing":   {planArgs(filepath.Join(dir, "absent", "plan.json"), rev...), foundry.ExitFileWriteError},
	} {
		r := runWith(t, fixtureInfo(), nil, tc.args...)
		if r.code != tc.code {
			t.Errorf("%s: exit %d, want %d (err %v)", name, r.code, tc.code, r.err)
		}
		if r.stdout != "" {
			t.Errorf("%s: wrote %q", name, r.stdout)
		}
	}
	if got, _ := os.ReadFile(existing); string(got) != "keep" {
		t.Fatal("an existing output was replaced")
	}
}

// plan is not a reporting command: a broken configuration stops it.
func TestPlanRefusesBrokenConfig(t *testing.T) {
	out := filepath.Join(t.TempDir(), "plan.json")
	r := runWith(t, fixtureInfo(), errors.New("bad config"), planArgs(out, "--revision", fixtureRevision)...)
	if r.code != foundry.ExitConfigInvalid || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a plan was written")
	}
}

// If another writer takes an output's name after the check, nothing is
// replaced, the outputs this run already published are named and kept, and
// no temporary file is left.
func TestPlanLaterLinkFailureNamesWrittenOutputs(t *testing.T) {
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "plan.json")
	publish = func(p *outfile.Pending) error {
		if p.Path == out {
			_ = os.WriteFile(out, []byte("theirs"), 0o644)
		}
		return p.Publish()
	}
	t.Cleanup(func() { publish = (*outfile.Pending).Publish })
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "left in place") || !strings.Contains(r.err.Error(), "parse_stream.json") {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if got, _ := os.ReadFile(out); string(got) != "theirs" {
		t.Fatal("the other writer's file was replaced")
	}
	if entries, _ := os.ReadDir(manifests); len(entries) != 3 {
		t.Fatalf("manifests directory holds %d entries, want the 3 written", len(entries))
	}
	for _, d := range []string{dir, manifests} {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".fuzzmuster-") {
				t.Fatalf("temporary file left: %s", e.Name())
			}
		}
	}
}

// An output whose directory does not exist is refused before anything is
// written.
func TestPlanMissingOutputDirectoryPublishesNothing(t *testing.T) {
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "absent", "plan.json") // its directory does not exist
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r.code != foundry.ExitFileWriteError {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if entries, _ := os.ReadDir(manifests); len(entries) != 0 {
		t.Fatalf("outputs left behind: %d", len(entries))
	}
}

// An output name that cannot be described is refused before any output is
// written.
func TestPlanUnusableOutputNamePublishesNothing(t *testing.T) {
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, strings.Repeat("p", 300)+".json") // longer than any file system allows
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r.code != foundry.ExitFileWriteError {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if entries, _ := os.ReadDir(manifests); len(entries) != 0 {
		t.Fatalf("outputs left behind: %d", len(entries))
	}
}

// A planner refusal quotes the untrusted value, not the whole sentence.
func TestPlanRefusalQuotesTheValue(t *testing.T) {
	r := runWith(t, fixtureInfo(), nil, "plan", "--profile", "no\x1bpe", "--project", filepath.Join(example, "fuzzmuster.yaml"),
		"--out", filepath.Join(t.TempDir(), "plan.json"), "--revision", fixtureRevision)
	if r.code != foundry.ExitDataInvalid {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if msg := r.err.Error(); msg != `profile "no\x1bpe" is not defined in the project file` {
		t.Fatalf("message %q", msg)
	}
}

// Outputs have the mode of any new file the user creates.
func TestPlanOutputMode(t *testing.T) {
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "plan.json")
	if r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests, "--adapter-version", strings.Repeat("v", 64))...); r.code != 0 {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	usual := filepath.Join(dir, "usual")
	if err := os.WriteFile(usual, nil, 0o666); err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(usual)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{out, filepath.Join(manifests, "parse_record.json")} {
		if info, err := os.Stat(p); err != nil || info.Mode() != want.Mode() {
			t.Errorf("%s: mode %v, want %v (%v)", p, info.Mode(), want.Mode(), err)
		}
	}
}

// An output named twice is refused before anything is written: by the same
// path, through a linked directory, or in another case.
func TestPlanDuplicateOutputNames(t *testing.T) {
	for name, clash := range map[string]func(t *testing.T, manifests string) string{
		"same path":  func(_ *testing.T, m string) string { return filepath.Join(m, "parse_record.json") },
		"other case": func(_ *testing.T, m string) string { return filepath.Join(m, "PARSE_RECORD.json") },
		"through a linked directory": func(t *testing.T, m string) string {
			link := filepath.Join(t.TempDir(), "alias")
			if err := os.Symlink(m, link); err != nil {
				t.Skip("cannot make a symlink: ", err)
			}
			return filepath.Join(link, "parse_record.json")
		},
		"through dot-dot": func(_ *testing.T, m string) string {
			return filepath.Join(m, "..", filepath.Base(m), "parse_record.json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			manifests := t.TempDir()
			out := clash(t, manifests)
			r := runWith(t, fixtureInfo(), nil, "plan", "--profile", "linux-mutate", "--project", filepath.Join(example, "fuzzmuster.yaml"),
				"--out", out, "--revision", fixtureRevision, "--seed-manifests", manifests)
			if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "clashes with output") {
				t.Fatalf("exit %d, err %v", r.code, r.err)
			}
			if entries, _ := os.ReadDir(manifests); len(entries) != 0 {
				t.Fatalf("outputs written: %d", len(entries))
			}
		})
	}
}

// Outputs of the same name in different directories are not a clash.
func TestPlanSameNameInOtherDirectoryIsAllowed(t *testing.T) {
	manifests := t.TempDir()
	out := filepath.Join(t.TempDir(), "parse_record.json")
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r.code != 0 {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	for _, p := range []string{out, filepath.Join(manifests, "parse_record.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

// An output written but whose temporary file stays is reported once, with
// the outputs written before it; later outputs are not written and leave
// no temporary file.
func TestPlanLeftoverTemporary(t *testing.T) {
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	if err := os.Mkdir(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "plan.json")
	second := filepath.Join(manifests, "parse_stream.json")
	publish = func(p *outfile.Pending) error {
		err := p.Publish()
		if err == nil && p.Path == second {
			return &outfile.LeftoverError{Temp: "tmpname", Err: errors.New("removal refused")}
		}
		return err
	}
	t.Cleanup(func() { publish = (*outfile.Pending).Publish })
	r := runWith(t, fixtureInfo(), nil, planArgs(out, "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	// Paths are quoted as the command quotes them, which escapes a
	// Windows backslash.
	want := `output ` + strconv.Quote(second) + `: "written, but the temporary file tmpname could not be removed: removal refused"; ` +
		`already written by this run and left in place: ` + strconv.Quote(filepath.Join(manifests, "parse_record.json"))
	if r.code != foundry.ExitFileWriteError || r.err.Error() != want {
		t.Fatalf("exit %d, err\n%v\nwant\n%s", r.code, r.err, want)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("an output after the failure was written")
	}
	for _, d := range []string{dir, manifests} {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".fuzzmuster-") {
				t.Fatalf("temporary file left: %s", e.Name())
			}
		}
	}
}

// A failure while writing the temporary files publishes nothing.
func TestPlanUnwritableDirectoryPublishesNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions that bind the test")
	}
	dir := t.TempDir()
	manifests := filepath.Join(dir, "m")
	locked := filepath.Join(dir, "locked")
	for _, d := range []string{manifests, locked} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	r := runWith(t, fixtureInfo(), nil, planArgs(filepath.Join(locked, "plan.json"), "--revision", fixtureRevision, "--seed-manifests", manifests)...)
	if r.code != foundry.ExitFileWriteError || !strings.Contains(r.err.Error(), "permission denied") {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if entries, _ := os.ReadDir(manifests); len(entries) != 0 {
		t.Fatalf("outputs left behind: %d", len(entries))
	}
}
