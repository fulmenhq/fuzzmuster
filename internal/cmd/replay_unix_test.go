//go:build linux || darwin

package cmd

import (
	"bytes"
	"context"
	"github.com/fulmenhq/fuzzmuster/internal/config"
	"github.com/fulmenhq/gofulmen/logging"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fulmenhq/gofulmen/foundry"
)

func TestReplayComplete(t *testing.T) {
	project, plan := replayProject(t, "", "\t\t_ = i")
	out := filepath.Join(t.TempDir(), "bundle")
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", out, "--format", "json")
	if r.code != foundry.ExitSuccess || keptDir(t, r.stderr) != "" {
		t.Fatalf("exit %d, err %v, stderr %q", r.code, r.err, r.stderr)
	}
	if doc := validReplayDoc(t, r.stdout); doc["bundle"] != out || doc["exit_code"] != float64(0) {
		t.Fatalf("doc %v", doc)
	}
	// verify agrees.
	v := runWith(t, fixtureInfo(), nil, "verify", out, "--plan", plan)
	if v.code != foundry.ExitSuccess {
		t.Fatalf("verify exit %d\n%s", v.code, v.stdout)
	}
}

func TestReplayFailedCase(t *testing.T) {
	project, plan := replayProject(t, "", "\t\tif i == 2 {\n\t\t\tt.Fatal(\"LEAK-MARKER\")\n\t\t}")
	out := filepath.Join(t.TempDir(), "bundle")
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", out)
	if r.code != foundry.ExitTestFailure {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	want := "job x: cases_ran, 3 expected, 3 ran, 1 failed\n  fail seed#2\nbundle: \"" + out + "\"\nexit: 91\n"
	if !strings.HasSuffix(r.stdout, want) || strings.Contains(r.stdout+r.stderr, "LEAK-MARKER") {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}
	kept := keptDir(t, r.stderr)
	if kept == "" || strings.Count(r.stderr, "kept: ") != 1 {
		t.Fatalf("stderr %q", r.stderr)
	}
	if log, _ := os.ReadFile(filepath.Join(kept, "replay.log")); !strings.Contains(string(log), "LEAK-MARKER") {
		t.Fatal("the kept log lacks the harness output")
	}
}

func TestReplayRefusals(t *testing.T) {
	project, plan := replayProject(t, "", "\t\t_ = i")
	exists := t.TempDir()
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--project", project, "--out", "x"}, foundry.ExitUsage},
		{[]string{"--plan", plan, "--project", project}, foundry.ExitUsage},
		{[]string{"--plan", plan, "--project", project, "--out", "x", "--format", "yaml"}, foundry.ExitUsage},
		{[]string{"--plan", plan, "--project", project, "--out", "x", "extra"}, foundry.ExitUsage},
		{[]string{"--plan", filepath.Join(exists, "none.json"), "--project", project, "--out", "x"}, foundry.ExitFileNotFound},
		{[]string{"--plan", plan, "--project", filepath.Join(exists, "none.yaml"), "--out", "x"}, foundry.ExitFileNotFound},
		{[]string{"--plan", plan, "--project", project, "--out", exists}, foundry.ExitFileWriteError},
		{[]string{"--plan", project, "--project", project, "--out", "x"}, foundry.ExitDataInvalid},
	} {
		for _, format := range []string{"text", "json"} {
			r := runWith(t, fixtureInfo(), nil, append([]string{"replay", "--format", format}, tc.args...)...)
			if r.code != tc.code || r.stdout != "" {
				t.Errorf("%v %s: exit %d (want %d), stdout %q, err %v", tc.args, format, r.code, tc.code, r.stdout, r.err)
			}
		}
	}
	t.Setenv("GOPROXY", "https://user:secret@proxy.example")
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", filepath.Join(exists, "b"))
	if r.code != foundry.ExitEnvironmentInvalid || r.stdout != "" || strings.Contains(r.err.Error(), "secret") {
		t.Fatalf("exit %d stdout %q err %v", r.code, r.stdout, r.err)
	}
}

// fakeSignals replaces the process signals with ch and records exitNow.
func fakeSignals(t *testing.T) (chan os.Signal, chan int) {
	ch, exits := make(chan os.Signal, 2), make(chan int, 1)
	savedN, savedE := notifySignals, exitNow
	notifySignals = func() (<-chan os.Signal, func()) { return ch, func() {} }
	exitNow = func(code int) { exits <- code }
	t.Cleanup(func() { notifySignals, exitNow = savedN, savedE })
	return ch, exits
}

// signalWhenStarted sends sig once the harness writes the started file.
func signalWhenStarted(started string, ch chan os.Signal, sigs ...os.Signal) {
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				for _, s := range sigs {
					ch <- s
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func sleeper(started string) (string, string) {
	return "\t\"os\"\n\t\"time\"\n",
		"\t\tif i == 1 {\n\t\t\t_ = os.WriteFile(\"" + started + "\", nil, 0o600)\n\t\t\ttime.Sleep(time.Hour)\n\t\t}"
}

// SIGTERM during a case: the bundle is written, the command exits 143 and
// verify reports the bundle as incomplete.
func TestReplayInterrupted(t *testing.T) {
	ch, exits := fakeSignals(t)
	started := filepath.Join(t.TempDir(), "started")
	imports, body := sleeper(started)
	project, plan := replayProject(t, imports, body)
	out := filepath.Join(t.TempDir(), "bundle")
	signalWhenStarted(started, ch, syscall.SIGTERM)
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", out, "--format", "json")
	if r.code != foundry.ExitSignalTerm {
		t.Fatalf("exit %d, err %v", r.code, r.err)
	}
	if doc := validReplayDoc(t, r.stdout); doc["exit_code"] != float64(foundry.ExitSignalTerm) {
		t.Fatalf("doc %v", doc)
	}
	if keptDir(t, r.stderr) == "" {
		t.Fatal("no kept directory")
	}
	if v := runWith(t, fixtureInfo(), nil, "verify", out, "--plan", plan); v.code != foundry.ExitTestInterrupted {
		t.Fatalf("verify exit %d", v.code)
	}
	select {
	case c := <-exits:
		t.Fatalf("one signal exited with %d", c)
	default:
	}
}

// A second signal exits at once with its code.
func TestReplaySecondSignal(t *testing.T) {
	ch, exits := fakeSignals(t)
	started := filepath.Join(t.TempDir(), "started")
	imports, body := sleeper(started)
	project, plan := replayProject(t, imports, body)
	signalWhenStarted(started, ch, syscall.SIGINT, syscall.SIGINT)
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", filepath.Join(t.TempDir(), "b"))
	_ = keptDir(t, r.stderr)
	select {
	case c := <-exits:
		if c != foundry.ExitSignalInt {
			t.Fatalf("second signal exit %d", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second signal did not exit")
	}
}

// SIGINT after a case failed: exit 130, and verify reports the failure (91).
func TestReplayInterruptedAfterFailure(t *testing.T) {
	ch, _ := fakeSignals(t)
	started := filepath.Join(t.TempDir(), "started")
	imports, body := sleeper(started)
	project, plan := replayProject(t, imports, "\t\tif i == 0 {\n\t\t\tt.Fatal(\"LEAK-MARKER\")\n\t\t}\n"+body)
	out := filepath.Join(t.TempDir(), "bundle")
	signalWhenStarted(started, ch, syscall.SIGINT)
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", out)
	_ = keptDir(t, r.stderr)
	if r.code != foundry.ExitSignalInt || !strings.Contains(r.stdout, "job x: interrupted, 3 expected, 1 ran, 1 failed\n  fail seed#0\n  interrupt seed#1\n") {
		t.Fatalf("exit %d, stdout %q", r.code, r.stdout)
	}
	if v := runWith(t, fixtureInfo(), nil, "verify", out, "--plan", plan); v.code != foundry.ExitTestFailure {
		t.Fatalf("verify exit %d", v.code)
	}
}

// signalingWriter delivers a signal during the report write.
type signalingWriter struct {
	ch   chan os.Signal
	sent bool
	buf  strings.Builder
}

func (w *signalingWriter) Write(p []byte) (int, error) {
	if !w.sent {
		w.sent = true
		w.ch <- syscall.SIGTERM
	}
	return w.buf.Write(p)
}

// A signal that arrives while the report is written still sets the exit
// code, though the job finished cleanly.
func TestReplaySignalDuringReport(t *testing.T) {
	ch, exits := fakeSignals(t)
	project, plan := replayProject(t, "", "\t\t_ = i")
	setHome(t)
	logger, err := logging.NewCLI("fuzzmuster")
	if err != nil {
		t.Fatal(err)
	}
	Initialize(context.Background(), testIdentity(), logger, &config.Config{}, nil)
	w := &signalingWriter{ch: ch}
	var errb bytes.Buffer
	rootCmd.SetOut(w)
	rootCmd.SetErr(&errb)
	rootCmd.SetArgs([]string{"replay", "--plan", plan, "--project", project, "--out", filepath.Join(t.TempDir(), "b")})
	code := ExitCode(Execute())
	_ = keptDir(t, errb.String())
	if code != foundry.ExitSignalTerm || !strings.Contains(w.buf.String(), "exit: 0\n") {
		t.Fatalf("exit %d, stdout %q", code, w.buf.String())
	}
	select {
	case c := <-exits:
		t.Fatalf("one signal exited with %d", c)
	default:
	}
}
