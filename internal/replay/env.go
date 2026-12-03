package replay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Kind classifies a refusal so the command can choose its exit code.
type Kind int

const (
	// PlanUnsupported: the plan is invalid, or not a replay plan this
	// runner supports, or it does not match the project file (60).
	PlanUnsupported Kind = iota
	// OutUnwritable: --out exists or cannot be written (54).
	OutUnwritable
	// MissingTool: no go on PATH (21).
	MissingTool
	// HostInvalid: the host cannot demonstrate a required control, or the
	// toolchain or platform differs from the plan's (24).
	HostInvalid
	// BuildFailed: a module check or build failed (92).
	BuildFailed
	// Failed: replay itself failed after a job ran, before a bundle was
	// written (1). The private directory is kept.
	Failed
)

// Error is a refusal before any bundle exists. Its message never quotes
// harness or toolchain output.
type Error struct {
	Kind    Kind
	Msg     string
	KeptDir string // the private directory, kept when the log explains the refusal

	keepLog bool
	err     error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.err }

func refuse(k Kind, format string, a ...any) error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, a...)}
}

// refuseLog is a refusal whose cause is in the private log, which is then
// kept.
func refuseLog(k Kind, format string, a ...any) error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, a...), keepLog: true}
}

// maxGoEnvOutput bounds what is read from `go env -json`.
const maxGoEnvOutput = 1 << 20

// callerVars are read from the caller's own Go configuration and passed
// explicitly to the build (design § Environment).
var callerVars = []string{"GOMODCACHE", "GOPROXY", "GOSUMDB", "GOPRIVATE", "GONOPROXY", "GONOSUMDB"}

// goEnv runs `go env -json vars...` under supervision and decodes it. Its
// stderr goes to log.
func goEnv(goBin, dir string, env []string, vars []string, log io.Writer, limit time.Duration, interrupt <-chan struct{}) (map[string]string, error) {
	var out bytes.Buffer
	cmd := exec.Command(goBin, append([]string{"env", "-json"}, vars...)...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout = newCapWriter(&out, maxGoEnvOutput)
	cmd.Stderr = log
	e, err := supervise(cmd, limit, interrupt)
	if err != nil {
		return nil, err
	}
	if e.Stop == StopInterrupt {
		return nil, errInterrupted
	}
	if e.Stop != StopNone || e.ExitCode != 0 {
		return nil, refuseLog(HostInvalid, "go env failed; the module may need a different Go toolchain")
	}
	m := map[string]string{}
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		return nil, refuse(HostInvalid, "go env gave output that is not a JSON object of strings")
	}
	return m, nil
}

// errInterrupted reports an operator interrupt before the run stage.
var errInterrupted = errors.New("interrupted")

// checkSumDB refuses a GOSUMDB that carries user information. Its fields
// are a database name (with an optional key) and an optional URL; neither a
// name nor a key holds '@', so any '@' is user information in the URL,
// which the go command would send as Basic authentication.
func checkSumDB(v string) error {
	if strings.Contains(v, "@") {
		return refuse(HostInvalid, "GOSUMDB carries credentials in a URL; replay does not pass credentials to the toolchain")
	}
	return nil
}

// checkProxy refuses a GOPROXY that carries user information in any URL of
// its list. The value itself is never quoted.
func checkProxy(v string) error {
	for _, el := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' }) {
		if el == "direct" || el == "off" {
			continue
		}
		if strings.Contains(el, "@") {
			if u, err := url.Parse(el); err != nil || u.User != nil {
				return refuse(HostInvalid, "GOPROXY carries credentials in a URL; replay does not pass credentials to the toolchain")
			}
		}
	}
	return nil
}

// buildEnv is the environment for every go command (design § Environment).
func buildEnv(private string, caller map[string]string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Join(private, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(private, "home", ".config"),
		"GOENV=off",
		"GOWORK=off",
		"GOTOOLCHAIN=local",
		"GOAUTH=off",
		// No version control tool is run for a download: git and ssh read
		// credentials and keys that HOME does not hide.
		"GOVCS=*:off",
		"CGO_ENABLED=0",
		"GOCACHE=" + filepath.Join(private, "gocache"),
		"GOTMPDIR=" + filepath.Join(private, "tmp"),
	}
	env = append(env, tempVars(filepath.Join(private, "tmp"))...)
	for _, k := range callerVars {
		if v := caller[k]; v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, windowsVars()...)
}

// goConfigDir is os.UserConfigDir for the build environment's private home.
func goConfigDir(private string) string {
	home := filepath.Join(private, "home")
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support")
	}
	return filepath.Join(home, ".config")
}

// disableGoTelemetry sets Go telemetry off for the build environment. In
// its default mode the go command collects counters and, about daily,
// starts a sidecar process in a new session, which a process-group kill
// does not reach.
func disableGoTelemetry(private string) error {
	dir := filepath.Join(goConfigDir(private), "go", "telemetry")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "mode"), []byte("off\n"), 0o600)
}

// runEnv is the environment for a test binary (design § Environment).
func runEnv(private string) []string {
	env := []string{
		"HOME=" + filepath.Join(private, "home"),
		"GOENV=off",
		"GOPROXY=off",
		"GOCACHE=" + filepath.Join(private, "runcache"),
	}
	env = append(env, tempVars(filepath.Join(private, "tmp"))...)
	return append(env, windowsVars()...)
}

func tempVars(dir string) []string {
	if runtime.GOOS == "windows" {
		return []string{"TMP=" + dir, "TEMP=" + dir}
	}
	return []string{"TMPDIR=" + dir}
}

func windowsVars() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	return []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "COMSPEC=" + os.Getenv("COMSPEC")}
}

// effectiveVars are checked in the assembled build environment.
var effectiveVars = []string{
	"GOVERSION", "GOOS", "GOARCH", "GOHOSTOS", "GOHOSTARCH", "GOFLAGS", "GOINSECURE",
	"GOCACHEPROG", "GOEXPERIMENT", "GOWORK", "GOTOOLCHAIN", "CGO_ENABLED", "GOMOD", "GOVCS",
}

// platforms is the schema's platform set.
var platforms = map[string]bool{
	"linux/amd64": true, "linux/arm64": true, "darwin/amd64": true,
	"darwin/arm64": true, "windows/amd64": true, "windows/arm64": true,
}

// checkEffective holds the effective build settings to the design: the
// plan's toolchain, a host build, and nothing a go.env file could have
// added. It returns the platform the binaries are built for.
func checkEffective(m map[string]string, pin string, planOS, planArch string) (string, string, error) {
	if m["GOVERSION"] != pin {
		return "", "", refuse(HostInvalid, "the Go toolchain is %s; the plan pins %s", quoteVal(m["GOVERSION"]), quoteVal(pin))
	}
	for _, w := range []struct{ k, v string }{
		{"GOFLAGS", ""}, {"GOINSECURE", ""}, {"GOCACHEPROG", ""}, {"GOEXPERIMENT", ""},
		{"GOWORK", "off"}, {"GOTOOLCHAIN", "local"}, {"CGO_ENABLED", "0"}, {"GOVCS", "*:off"},
	} {
		if m[w.k] != w.v {
			return "", "", refuse(HostInvalid, "the Go installation sets %s; replay needs it %s", w.k, describe(w.v))
		}
	}
	if m["GOOS"] != m["GOHOSTOS"] || m["GOARCH"] != m["GOHOSTARCH"] {
		return "", "", refuse(HostInvalid, "the Go installation builds for another platform than the host")
	}
	goos, goarch := m["GOOS"], m["GOARCH"]
	if !platforms[goos+"/"+goarch] {
		return "", "", refuse(HostInvalid, "platform %s is not one a replay result can name", quoteVal(goos+"/"+goarch))
	}
	if planOS != "" && (goos != planOS || goarch != planArch) {
		return "", "", refuse(HostInvalid, "the host platform is %s/%s; the plan names %s/%s", goos, goarch, planOS, planArch)
	}
	return goos, goarch, nil
}

func describe(v string) string {
	if v == "" {
		return "empty"
	}
	return "set to " + v
}

// quoteVal quotes a short toolchain-reported value, cut to 64 bytes.
func quoteVal(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	return fmt.Sprintf("%q", s)
}
