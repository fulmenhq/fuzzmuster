//go:build windows

package cmd

import (
	"path/filepath"
	"testing"

	"github.com/fulmenhq/gofulmen/foundry"
)

// Windows cannot kill a process tree the way replay requires, so a plan
// that needs worker_deadline_kill is refused there, before any build.
func TestReplayUnsupportedOnWindows(t *testing.T) {
	project, plan := replayProject(t, "", "\t\t_ = i")
	out := filepath.Join(t.TempDir(), "bundle")
	r := runWith(t, fixtureInfo(), nil, "replay", "--plan", plan, "--project", project, "--out", out)
	if r.code != foundry.ExitEnvironmentInvalid || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q, err %v", r.code, r.stdout, r.err)
	}
}
