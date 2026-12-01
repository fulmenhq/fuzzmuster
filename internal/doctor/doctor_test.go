package doctor

import "testing"

// The exit code is the first failure's; warnings and skipped checks never
// change it.
func TestExitCodeIsTheFirstFailure(t *testing.T) {
	r := &Report{}
	for _, c := range []Check{
		Passed(Identity, "ok"),
		Warned(Config, "w"),
		Skipped(Project, "s"),
		Failed(Seeds, 52, "missing"),
		Failed(Profiles, 60, "invalid"),
	} {
		r.Add(c)
	}
	if r.ExitCode != 52 {
		t.Fatalf("exit %d, want 52", r.ExitCode)
	}
	r = &Report{}
	r.Add(Warned(ToolCargo, "w"))
	r.Add(Skipped(ToolGo, "s"))
	if r.ExitCode != 0 {
		t.Fatalf("exit %d, want 0", r.ExitCode)
	}
}
