package replay

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func wantRefusal(t *testing.T, err error, k Kind, mention string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != k || !strings.Contains(e.Msg, mention) {
		t.Fatalf("err = %v, want kind %d mentioning %q", err, k, mention)
	}
}

func TestCheckProxy(t *testing.T) {
	for _, ok := range []string{"", "off", "direct", "https://proxy.golang.org,direct", "https://a.example|https://b.example,off"} {
		if err := checkProxy(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"https://user:secret@proxy.example",
		"https://proxy.golang.org,https://token@proxy.example,direct",
		"https://a.example|https://u:p@b.example",
	} {
		err := checkProxy(bad)
		wantRefusal(t, err, HostInvalid, "credentials")
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "u:p") {
			t.Fatalf("refusal quotes the credential: %v", err)
		}
	}
}

func effective() map[string]string {
	return map[string]string{
		"GOVERSION": "go1.26.11", "GOOS": "linux", "GOARCH": "amd64", "GOHOSTOS": "linux", "GOHOSTARCH": "amd64",
		"GOFLAGS": "", "GOINSECURE": "", "GOCACHEPROG": "", "GOEXPERIMENT": "",
		"GOWORK": "off", "GOTOOLCHAIN": "local", "CGO_ENABLED": "0", "GOVCS": "*:off",
	}
}

func TestCheckEffective(t *testing.T) {
	if os, arch, err := checkEffective(effective(), "go1.26.11", "", ""); err != nil || os != "linux" || arch != "amd64" {
		t.Fatalf("%s/%s %v", os, arch, err)
	}
	if _, _, err := checkEffective(effective(), "go1.26.11", "linux", "amd64"); err != nil {
		t.Fatal(err)
	}
	_, _, err := checkEffective(effective(), "go1.26.9", "", "")
	wantRefusal(t, err, HostInvalid, "the plan pins")
	_, _, err = checkEffective(effective(), "go1.26.11", "darwin", "arm64")
	wantRefusal(t, err, HostInvalid, "the plan names darwin/arm64")

	// Anything a Go installation's go.env could have added is refused.
	for k, v := range map[string]string{
		"GOFLAGS": "-mod=mod", "GOINSECURE": "*", "GOCACHEPROG": "x", "GOEXPERIMENT": "arenas",
		"GOWORK": "/w/go.work", "GOTOOLCHAIN": "auto", "CGO_ENABLED": "1", "GOVCS": "*:git",
	} {
		m := effective()
		m[k] = v
		_, _, err := checkEffective(m, "go1.26.11", "", "")
		wantRefusal(t, err, HostInvalid, k)
	}
	m := effective()
	m["GOARCH"] = "arm64"
	_, _, err = checkEffective(m, "go1.26.11", "", "")
	wantRefusal(t, err, HostInvalid, "another platform")
	m = effective()
	m["GOOS"], m["GOHOSTOS"] = "freebsd", "freebsd"
	_, _, err = checkEffective(m, "go1.26.11", "", "")
	wantRefusal(t, err, HostInvalid, "not one a replay result can name")
}

func TestBuildEnvHasNoCallerSecrets(t *testing.T) {
	t.Setenv("GH_TOKEN", "should-not-pass")
	t.Setenv("GOFLAGS", "-toolexec=/bin/evil")
	env := strings.Join(buildEnv("/p", map[string]string{"GOMODCACHE": "/m", "GOPROXY": "https://proxy.golang.org"}), "\n")
	for _, bad := range []string{"GH_TOKEN", "should-not-pass", "toolexec", "GOFLAGS"} {
		if strings.Contains(env, bad) {
			t.Fatalf("build env carries %s:\n%s", bad, env)
		}
	}
	for _, want := range []string{"GOWORK=off", "GOENV=off", "GOAUTH=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOMODCACHE=/m"} {
		if !strings.Contains(env, want) {
			t.Fatalf("build env lacks %s", want)
		}
	}
	run := strings.Join(runEnv("/p"), "\n")
	for _, bad := range []string{"PATH=", "GH_TOKEN", "GOMODCACHE"} {
		if strings.Contains(run, bad) {
			t.Fatalf("run env carries %s", bad)
		}
	}
	if !strings.Contains(run, "GOPROXY=off") {
		t.Fatal("run env lacks GOPROXY=off")
	}
}

func TestCheckoutChecks(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	proj := filepath.Join(repo, "examples", "p")
	outside := filepath.Join(base, "tmp")
	for _, d := range []string{filepath.Join(repo, ".git"), proj, outside, filepath.Join(repo, "cache")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := enclosingCheckouts(proj)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) == 0 {
		t.Fatal("no enclosing checkout found")
	}
	if err := checkOutside(roots, map[string]string{"private directory": filepath.Join(outside, "fm-1"), "module cache": outside}); err != nil {
		t.Fatal(err)
	}
	err = checkOutside(roots, map[string]string{"module cache": filepath.Join(repo, "cache")})
	wantRefusal(t, err, HostInvalid, "module cache is inside")

	// A link from outside into the checkout does not hide it.
	link := filepath.Join(outside, "link")
	if err := os.Symlink(filepath.Join(repo, "cache"), link); err != nil {
		t.Fatal(err)
	}
	err = checkOutside(roots, map[string]string{"private directory": filepath.Join(link, "fm-2")})
	wantRefusal(t, err, HostInvalid, "private directory is inside")

	// On a file system that folds case, another spelling is the same place.
	upper := filepath.Join(base, "REPO", "cache")
	if _, err := os.Stat(upper); err == nil {
		err = checkOutside(roots, map[string]string{"module cache": upper})
		wantRefusal(t, err, HostInvalid, "module cache is inside")
	}
}

// The go command sees telemetry off in the build environment, so it starts
// no sidecar outside the process group.
func TestBuildEnvTelemetryOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("replay is unsupported on Windows")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain")
	}
	private := t.TempDir()
	if err := disableGoTelemetry(private); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(goBin, "env", "GOTELEMETRY")
	cmd.Dir, cmd.Env = private, buildEnv(private, map[string]string{})
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "off" {
		t.Fatalf("GOTELEMETRY %q, %v", out, err)
	}
}

func TestCheckSumDB(t *testing.T) {
	for _, ok := range []string{"", "off", "sum.golang.org", "sum.golang.org https://sum.golang.org",
		"sum.example+abcd1234+AbCd/ef= https://sumdb.example"} {
		if err := checkSumDB(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"sum.golang.org https://u:secret@sumdb.example", "sum.golang.org https://token@sumdb.example"} {
		err := checkSumDB(bad)
		wantRefusal(t, err, HostInvalid, "GOSUMDB")
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") {
			t.Fatalf("refusal quotes the credential: %v", err)
		}
	}
}
