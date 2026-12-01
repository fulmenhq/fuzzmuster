package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fulmenhq/gofulmen/foundry"

	"github.com/fulmenhq/fuzzmuster/internal/doctor"
	"github.com/fulmenhq/fuzzmuster/internal/records"
)

// pathWith sets PATH to a new directory holding empty executables of the
// given names; LookPath needs nothing more.
func pathWith(t *testing.T, tools ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range tools {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func doctorJSON(t *testing.T, args ...string) (result, *doctor.Report) {
	t.Helper()
	r := runWith(t, fixtureInfo(), nil, append([]string{"doctor", "--format", "json"}, args...)...)
	var doc any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("stdout is not JSON: %v\\n%s", err, r.stdout)
	}
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	if err := val.Validate(records.SchemaDoctorReport, doc); err != nil {
		t.Fatalf("report does not validate: %v\\n%s", err, r.stdout)
	}
	var rep doctor.Report
	if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.ExitCode != r.code {
		t.Fatalf("report exit_code %d, process exit %d", rep.ExitCode, r.code)
	}
	var ids []string
	for _, c := range rep.Checks {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, " ") != strings.Join(doctor.Order, " ") {
		t.Fatalf("checks %v, want %v", ids, doctor.Order)
	}
	return r, &rep
}

func status(rep *doctor.Report, id string) doctor.Check {
	for _, c := range rep.Checks {
		if c.ID == id {
			return c
		}
	}
	return doctor.Check{}
}

func wantStatus(t *testing.T, rep *doctor.Report, id string, st doctor.Status, code int, mention string) {
	t.Helper()
	c := status(rep, id)
	if c.Status != st || c.Code != code || !strings.Contains(c.Detail, mention) {
		t.Errorf("%s: %+v, want %s (code %d) mentioning %q", id, c, st, code, mention)
	}
}

var toyparse = filepath.Join(example, "fuzzmuster.yaml")

// The check ids, their order and the statuses are fixed.
func TestDoctorCheckOrderIsPinned(t *testing.T) {
	want := "identity config project seeds profiles tool.cargo tool.go host_controls"
	if got := strings.Join(doctor.Order, " "); got != want {
		t.Fatalf("order %q", got)
	}
}

// A list-form seed declaration counts each file and directory it names.
func TestDoctorChecksTheReplayExample(t *testing.T) {
	pathWith(t, "go")
	r, rep := doctorJSON(t, "--project", filepath.Join(example, "..", "toygo", "fuzzmuster.yaml"))
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stdout)
	}
	wantStatus(t, rep, doctor.Project, doctor.OK, 0, "2 targets, 1 profile")
	wantStatus(t, rep, doctor.Seeds, doctor.OK, 0, "3 seed sources, 6 files, for every declared target")
}

func TestDoctorChecksTheSyntheticProject(t *testing.T) {
	pathWith(t, "cargo")
	r, rep := doctorJSON(t, "--project", toyparse)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stdout)
	}
	wantStatus(t, rep, doctor.Project, doctor.OK, 0, "3 targets, 2 profiles")
	wantStatus(t, rep, doctor.Seeds, doctor.OK, 0, "3 seed sources, 7 files, for every declared target; within the per-plan limits for mutate profiles linux-mutate")
	wantStatus(t, rep, doctor.Profiles, doctor.OK, 0, "mutate profiles linux-mutate meet the v0 plan rules")
	wantStatus(t, rep, doctor.ToolCargo, doctor.OK, 0, "cargo fuzz itself are not checked")
	wantStatus(t, rep, doctor.ToolGo, doctor.NotChecked, 0, "no go-native targets")
	wantStatus(t, rep, doctor.HostControls, doctor.NotChecked, 0, "not checked in this build")
}

// A missing toolchain is a warning, unless the --profile needs it.
func TestDoctorMissingToolchain(t *testing.T) {
	pathWith(t)
	r, rep := doctorJSON(t, "--project", toyparse)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	wantStatus(t, rep, doctor.ToolCargo, doctor.Warn, 0, "cargo not found on PATH")
	r, rep = doctorJSON(t, "--project", toyparse, "--profile", "linux-mutate")
	if r.code != foundry.ExitMissingDependency {
		t.Fatalf("exit %d", r.code)
	}
	wantStatus(t, rep, doctor.ToolCargo, doctor.Fail, foundry.ExitMissingDependency, "the selected profile's cargo-fuzz targets need it")
	if r.err == nil || r.err.Error() != "a doctor check failed" {
		t.Errorf("err = %v", r.err)
	}
}

// A tool found only relative to the current directory is not used.
func TestDoctorIgnoresToolInCurrentDirectory(t *testing.T) {
	project, err := filepath.Abs(toyparse)
	if err != nil {
		t.Fatal(err)
	}
	dir := pathWith(t, "cargo")
	t.Setenv("PATH", ".")
	t.Chdir(dir)
	r, rep := doctorJSON(t, "--project", project)
	if r.code != 0 {
		t.Fatalf("exit %d", r.code)
	}
	wantStatus(t, rep, doctor.ToolCargo, doctor.Warn, 0, "found only relative to the current directory")
}

func TestDoctorUnknownProfile(t *testing.T) {
	pathWith(t, "cargo")
	r, rep := doctorJSON(t, "--project", toyparse, "--profile", "nope")
	if r.code != foundry.ExitDataInvalid {
		t.Fatalf("exit %d", r.code)
	}
	wantStatus(t, rep, doctor.Profiles, doctor.Fail, foundry.ExitDataInvalid, `profile "nope" is not defined`)
	wantStatus(t, rep, doctor.ToolCargo, doctor.OK, 0, "found")
}

const demoProject = `version: 0
project: demo
targets:
  - name: one
    adapter: go-native
    path: pkg
    entry: FuzzOne
    seeds: seeds/one
profiles:
  public:
    mode: replay
`

func writeProject(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fuzzmuster.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Every check runs; the exit is the first failure's.
func TestDoctorMissingSeedDirectory(t *testing.T) {
	pathWith(t)
	r, rep := doctorJSON(t, "--project", writeProject(t, demoProject), "--profile", "public")
	if r.code != foundry.ExitDirectoryNotFound {
		t.Fatalf("exit %d", r.code)
	}
	wantStatus(t, rep, doctor.Seeds, doctor.Fail, foundry.ExitDirectoryNotFound, "target one: seed directory seeds/one does not exist")
	wantStatus(t, rep, doctor.Profiles, doctor.OK, 0, "1 profile")
	wantStatus(t, rep, doctor.ToolGo, doctor.Fail, foundry.ExitMissingDependency, "go not found")
	wantStatus(t, rep, doctor.ToolCargo, doctor.NotChecked, 0, "no cargo-fuzz targets")
}

// Checks that need the project are not run when it does not load.
func TestDoctorProjectRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		path string
		code int
	}{
		"missing":  {filepath.Join(t.TempDir(), "absent.yaml"), foundry.ExitFileNotFound},
		"invalid":  {writeProject(t, "version: 1\\n"), foundry.ExitDataInvalid},
		"a folder": {t.TempDir(), foundry.ExitDataInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			r, rep := doctorJSON(t, "--project", tc.path)
			if r.code != tc.code {
				t.Fatalf("exit %d", r.code)
			}
			wantStatus(t, rep, doctor.Project, doctor.Fail, tc.code, "")
			for _, id := range []string{doctor.Seeds, doctor.Profiles, doctor.ToolCargo, doctor.ToolGo} {
				wantStatus(t, rep, id, doctor.NotChecked, 0, "no project file was loaded")
			}
		})
	}
}

func TestDoctorUsage(t *testing.T) {
	for _, args := range [][]string{{"--format", "yaml"}, {"--project", ""}, {"--profile", ""}, {"extra"}} {
		r := runWith(t, fixtureInfo(), nil, append([]string{"doctor"}, args...)...)
		if r.code != foundry.ExitUsage || r.stdout != "" {
			t.Errorf("%v: exit %d, stdout %q", args, r.code, r.stdout)
		}
	}
}

// The default project file is skipped only when it does not exist. One that
// exists and cannot be read or loaded fails, as an explicit one would.
func TestDoctorDefaultProject(t *testing.T) {
	pathWith(t)
	t.Run("absent", func(t *testing.T) {
		t.Chdir(t.TempDir())
		r, rep := doctorJSON(t)
		if r.code != 0 {
			t.Fatalf("exit %d", r.code)
		}
		wantStatus(t, rep, doctor.Project, doctor.NotChecked, 0, `no "fuzzmuster.yaml" here`)
	})
	for name, tc := range map[string]struct {
		make func(path string) error
		code int
	}{
		"invalid":  {func(p string) error { return os.WriteFile(p, []byte("version: 1\n"), 0o644) }, foundry.ExitDataInvalid},
		"a folder": {func(p string) error { return os.Mkdir(p, 0o755) }, foundry.ExitDataInvalid},
		"unreadable": {func(p string) error {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				return errSkip
			}
			return os.WriteFile(p, []byte(demoProject), 0o000)
		}, foundry.ExitDataInvalid},
		"a dangling link": {func(p string) error {
			if runtime.GOOS == "windows" {
				return errSkip
			}
			return os.Symlink("absent.yaml", p)
		}, foundry.ExitFileNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := tc.make("fuzzmuster.yaml"); err == errSkip {
				t.Skip("not testable on this platform or as root")
			} else if err != nil {
				t.Fatal(err)
			}
			r, rep := doctorJSON(t)
			if r.code != tc.code {
				t.Fatalf("exit %d: %s", r.code, r.stdout)
			}
			wantStatus(t, rep, doctor.Project, doctor.Fail, tc.code, "")
		})
	}
}

// A default that cannot be looked up is not absent, so the check fails.
func TestDoctorDefaultProjectCannotBeLookedUp(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory search permission is not enforced here")
	}
	pathWith(t)
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Chmod(dir, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := os.Lstat("fuzzmuster.yaml"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Skipf("lookup gave %v, not a permission error", err)
	}
	r, rep := doctorJSON(t)
	if r.code == 0 {
		t.Fatalf("exit 0: %s", r.stdout)
	}
	wantStatus(t, rep, doctor.Project, doctor.Fail, r.code, "")
}

var errSkip = errors.New("skip")

func TestDoctorCounts(t *testing.T) {
	for _, tc := range []struct {
		n          int
		noun, want string
	}{
		{0, "profile", "0 profiles"}, {1, "profile", "1 profile"}, {2, "target", "2 targets"},
		{1, "seed directory", "1 seed directory"}, {3, "seed directory", "3 seed directories"},
	} {
		if got := count(tc.n, tc.noun); got != tc.want {
			t.Errorf("count(%d, %q) = %q, want %q", tc.n, tc.noun, got, tc.want)
		}
	}
	pathWith(t)
	_, rep := doctorJSON(t, "--project", writeProject(t, demoProject))
	if d := status(rep, doctor.Profiles).Detail; d != "1 profile" {
		t.Errorf("profiles detail %q", d)
	}
}
