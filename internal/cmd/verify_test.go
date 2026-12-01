package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fulmenhq/gofulmen/foundry"
	"github.com/spf13/cobra"

	"github.com/fulmenhq/fuzzmuster/internal/records"
	"github.com/fulmenhq/fuzzmuster/internal/verify"
)

var cases = filepath.Join("..", "..", "testdata", "fixtures", "v0", "cases")
var plans = filepath.Join("..", "..", "testdata", "fixtures", "v0", "plans")

func verifyArgs(name, plan string, extra ...string) []string {
	return append([]string{"verify", filepath.Join(cases, name, "bundle"), "--plan", filepath.Join(plans, plan)}, extra...)
}

// The command's JSON output validates against the report schema, and the
// exit code is the report's, for each outcome.
func TestVerifyJSONAndExitCodes(t *testing.T) {
	val, err := records.NewValidator()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{
		"complete-clean":          foundry.ExitSuccess,
		"incomplete-with-finding": foundry.ExitTestFailure,
		"unsupported-host":        foundry.ExitTestInterrupted,
		"changed-artifact":        foundry.ExitDataCorrupt,
		"replay-complete-clean":   foundry.ExitSuccess,
		"replay-case-failed":      foundry.ExitTestFailure,
		"replay-short-count":      foundry.ExitTestInterrupted,
		"replay-empty-findings":   foundry.ExitDataCorrupt,
	} {
		plan := "toyparse-linux-mutate.plan.json"
		if strings.HasPrefix(name, "replay-") {
			plan = "toygo-public.plan.json"
		}
		r := runWith(t, fixtureInfo(), nil, verifyArgs(name, plan, "--format", "json")...)
		if r.code != want {
			t.Errorf("%s: exit %d, want %d (err %v)", name, r.code, want, r.err)
		}
		var doc any
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", name, err, r.stdout)
		}
		if err := val.Validate(records.SchemaReport, doc); err != nil {
			t.Errorf("%s: output does not validate: %v", name, err)
		}
		if got := doc.(map[string]any)["exit_code"]; got != float64(want) {
			t.Errorf("%s: exit_code %v in the report, exit %d", name, got, want)
		}
	}
}

// A replay report states the replay facts in text, and a failed replay case
// is not called a finding on stderr.
func TestVerifyReplayText(t *testing.T) {
	r := runWith(t, fixtureInfo(), nil, verifyArgs("replay-harness-aborted", "toygo-public.plan.json")...)
	if r.code != foundry.ExitTestFailure {
		t.Fatalf("exit %d: %v", r.code, r.err)
	}
	for _, want := range []string{
		"job render (required): failed, harness_aborted, cases complete false (2 of 3 expected cases ran, 1 failed), 1 attempts",
		"replay failure entries (worker claims): 1, 1 of kind fail",
		"  fail in job render, attempt sha256:",
		"exit: 91",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("missing %q in:\n%s", want, r.stdout)
		}
	}
	if r.err == nil || r.err.Error() != "a replay attempt reported a failed case" {
		t.Errorf("err: %v", r.err)
	}
	r = runWith(t, fixtureInfo(), nil, verifyArgs("replay-deadline", "toygo-public.plan.json")...)
	if r.code != foundry.ExitTestInterrupted || !strings.Contains(r.stdout, "replay failure entries (worker claims): 1, 0 of kind fail") ||
		!strings.Contains(r.stdout, "  deadline seed#7 in job parse") {
		t.Errorf("exit %d:\n%s", r.code, r.stdout)
	}
	r = runWith(t, fixtureInfo(), nil, verifyArgs("incomplete-with-finding", "toyparse-linux-mutate.plan.json")...)
	if r.err == nil || r.err.Error() != "an attempt reported a finding" || strings.Contains(r.stdout, "replay failure entries") {
		t.Errorf("mutate report: err %v\n%s", r.err, r.stdout)
	}
}

// The text report names findings by id and kind and prints nothing from a
// body: the fixture ciphertext stand-ins never appear.
func TestVerifyTextIsMinimal(t *testing.T) {
	r := runWith(t, fixtureInfo(), nil, verifyArgs("incomplete-with-finding", "toyparse-linux-mutate.plan.json")...)
	if r.code != foundry.ExitTestFailure {
		t.Fatalf("exit %d: %v", r.code, r.err)
	}
	for _, want := range []string{"validity: valid", "completeness: incomplete", "finding parse-stream-1 crash in job parse_stream", "exit: 91"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("missing %q in:\n%s", want, r.stdout)
		}
	}
	for _, never := range []string{"ciphertext", "stand-in", "fixture-key", "media_type"} {
		if strings.Contains(r.stdout+r.stderr, never) {
			t.Errorf("output contains %q", never)
		}
	}
	r = runWith(t, fixtureInfo(), nil, verifyArgs("unreferenced-body", "toyparse-linux-mutate.plan.json")...)
	if r.code != foundry.ExitDataCorrupt || !strings.Contains(r.stdout, "body_unreferenced body=sha256:") {
		t.Fatalf("exit %d:\n%s", r.code, r.stdout)
	}
}

func TestVerifyInputErrors(t *testing.T) {
	dir := t.TempDir()
	badPlan := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(badPlan, []byte(`{"v":0,"v":0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(cases, "complete-clean", "bundle")
	plan := filepath.Join(plans, "toyparse-linux-mutate.plan.json")
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no bundle":         {[]string{"verify", "--plan", plan}, foundry.ExitUsage},
		"two bundles":       {[]string{"verify", bundle, bundle, "--plan", plan}, foundry.ExitUsage},
		"no plan":           {[]string{"verify", bundle}, foundry.ExitUsage},
		"bad format":        {[]string{"verify", bundle, "--plan", plan, "--format", "yaml"}, foundry.ExitUsage},
		"missing plan file": {[]string{"verify", bundle, "--plan", filepath.Join(dir, "absent.json")}, foundry.ExitFileNotFound},
		"missing bundle":    {[]string{"verify", filepath.Join(dir, "absent"), "--plan", plan}, foundry.ExitFileNotFound},
		"plan is a dir":     {[]string{"verify", bundle, "--plan", dir}, foundry.ExitDataInvalid},
		"unusable plan":     {[]string{"verify", bundle, "--plan", badPlan}, foundry.ExitDataInvalid},
		"bundle is a file":  {[]string{"verify", plan, "--plan", plan}, foundry.ExitDataInvalid},
	} {
		r := runWith(t, fixtureInfo(), nil, tc.args...)
		if r.code != tc.code {
			t.Errorf("%s: exit %d, want %d (err %v)", name, r.code, tc.code, r.err)
		}
		if r.stdout != "" {
			t.Errorf("%s: wrote a report: %s", name, r.stdout)
		}
	}
}

// verify is not a reporting command: a configuration that failed to load
// stops it with exit 20 before it reads anything.
func TestVerifyRefusesBrokenConfig(t *testing.T) {
	r := runWith(t, fixtureInfo(), errors.New("bad config"), verifyArgs("complete-clean", "toyparse-linux-mutate.plan.json")...)
	if r.code != foundry.ExitConfigInvalid || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
}

// Only direct children of the root report a broken configuration; a nested
// command named like one of them does not.
func TestReportsConfigMatchesParent(t *testing.T) {
	root := &cobra.Command{Use: "fuzzmuster"}
	doctor := &cobra.Command{Use: "doctor"}
	group := &cobra.Command{Use: "group"}
	nested := &cobra.Command{Use: "doctor"}
	root.AddCommand(doctor, group)
	group.AddCommand(nested)
	if !reportsConfig(root) || !reportsConfig(doctor) || reportsConfig(group) || reportsConfig(nested) {
		t.Fatal("reportsConfig must match top-level reporting commands only")
	}
}

// Paths and messages reach stderr quoted: a newline or control character in
// a path cannot forge output lines.
func TestVerifyDiagnosticsAreQuoted(t *testing.T) {
	dir := t.TempDir()
	evil := filepath.Join(dir, "a\nfuzzmuster: forged\x1b[31m")
	plan := filepath.Join(plans, "toyparse-linux-mutate.plan.json")
	bundle := filepath.Join(cases, "complete-clean", "bundle")
	for _, args := range [][]string{
		{"verify", evil, "--plan", plan},
		{"verify", bundle, "--plan", evil},
	} {
		r := runWith(t, fixtureInfo(), nil, args...)
		if r.err == nil {
			t.Fatalf("%v: no error", args)
		}
		msg := r.err.Error()
		if strings.ContainsAny(msg, "\n\x1b") || !strings.Contains(msg, `\n`) {
			t.Errorf("%v: diagnostic not quoted: %q", args, msg)
		}
	}
}

// A FIFO given as --plan is refused promptly, not waited on.
func TestVerifyPlanFIFORefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no FIFOs")
	}
	fifo := filepath.Join(t.TempDir(), "plan.json")
	if err := mkfifo(fifo); err != nil {
		t.Skip("no mkfifo: ", err)
	}
	done := make(chan result, 1)
	go func() {
		done <- runWith(t, fixtureInfo(), nil, "verify", filepath.Join(cases, "complete-clean", "bundle"), "--plan", fifo)
	}()
	select {
	case r := <-done:
		if r.code != foundry.ExitDataInvalid {
			t.Fatalf("exit %d: %v", r.code, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("verify blocked on a FIFO plan")
	}
}

// The plan is read up to MaxPlanBytes, whitespace included, and refused one
// byte over.
func TestVerifyPlanSizeLimitBoundary(t *testing.T) {
	plan, err := os.ReadFile(filepath.Join(plans, "toyparse-linux-mutate.plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	for size, want := range map[int]int{
		verify.MaxPlanBytes:     foundry.ExitSuccess,
		verify.MaxPlanBytes + 1: foundry.ExitDataInvalid,
	} {
		path := filepath.Join(t.TempDir(), "plan.json")
		padded := append(append([]byte{}, plan...), bytes.Repeat([]byte(" "), size-len(plan))...)
		if err := os.WriteFile(path, padded, 0o644); err != nil {
			t.Fatal(err)
		}
		r := runWith(t, fixtureInfo(), nil, "verify", filepath.Join(cases, "complete-clean", "bundle"), "--plan", path)
		if r.code != want {
			t.Errorf("%d bytes: exit %d, want %d (err %v)", size, r.code, want, r.err)
		}
	}
}

// --plan is the operator's own file, and a symbolic link to it is followed.
func TestVerifyPlanSymlinkFollowed(t *testing.T) {
	target, err := filepath.Abs(filepath.Join(plans, "toyparse-linux-mutate.plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "plan.json")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on this Windows host")
		}
		t.Fatal(err)
	}
	r := runWith(t, fixtureInfo(), nil, "verify", filepath.Join(cases, "complete-clean", "bundle"), "--plan", link)
	if r.code != foundry.ExitSuccess {
		t.Fatalf("exit %d: %v", r.code, r.err)
	}
}
