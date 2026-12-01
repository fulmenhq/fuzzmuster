// Package doctor holds the doctor report: a fixed list of checks, each ok,
// warn, fail or not_checked, and the exit code they give. See
// schemas/fuzzmuster/v0/doctor-report.schema.json.
package doctor

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
)

// Status is the outcome of one check.
type Status string

// A warn never changes the exit code; not_checked means the check did not
// run, and the detail says why.
const (
	OK         Status = "ok"
	Warn       Status = "warn"
	Fail       Status = "fail"
	NotChecked Status = "not_checked"
)

// Check ids. They are stable and appear in this order.
const (
	Identity     = "identity"
	Config       = "config"
	Project      = "project"
	Seeds        = "seeds"
	Profiles     = "profiles"
	ToolCargo    = "tool.cargo"
	ToolGo       = "tool.go"
	HostControls = "host_controls"
)

// Order is every check id, in report order.
var Order = []string{Identity, Config, Project, Seeds, Profiles, ToolCargo, ToolGo, HostControls}

// Check is one check's outcome. Code is the exit code of a failing check;
// Detail is human text, not a contract.
type Check struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	Code   int    `json:"code,omitempty"`
	Detail string `json:"detail"`
}

// Report is the doctor report.
type Report struct {
	V        int     `json:"v"`
	Checks   []Check `json:"checks"`
	ExitCode int     `json:"exit_code"`
}

// Add appends a check and keeps the exit code of the first that fails.
func (r *Report) Add(c Check) {
	r.Checks = append(r.Checks, c)
	if c.Status == Fail && r.ExitCode == 0 {
		r.ExitCode = c.Code
	}
}

// Passed is an ok check.
func Passed(id, format string, a ...any) Check {
	return Check{ID: id, Status: OK, Detail: fmt.Sprintf(format, a...)}
}

// Failed is a failing check with its exit code.
func Failed(id string, code int, format string, a ...any) Check {
	return Check{ID: id, Status: Fail, Code: code, Detail: fmt.Sprintf(format, a...)}
}

// Warned is a warning, which does not change the exit code.
func Warned(id, format string, a ...any) Check {
	return Check{ID: id, Status: Warn, Detail: fmt.Sprintf(format, a...)}
}

// Skipped is a check that did not run, with the reason.
func Skipped(id, format string, a ...any) Check {
	return Check{ID: id, Status: NotChecked, Detail: fmt.Sprintf(format, a...)}
}

// lookPath is exec.LookPath; tests replace it.
var lookPath = exec.LookPath

// Tool reports whether the named tool is on PATH. Nothing is run, so its
// version is not known. A missing tool fails with code when required (the
// selected profile needs it) and is a warning otherwise. A tool found only
// relative to the current directory counts as missing.
func Tool(id, name, neededBy, unchecked string, required bool, code int) Check {
	path, err := lookPath(name)
	if err == nil {
		return Passed(id, "%s found at %s; %s", name, strconv.Quote(path), unchecked)
	}
	why := "not found on PATH"
	if errors.Is(err, exec.ErrDot) {
		why = "found only relative to the current directory, which is not used"
	}
	if required {
		return Failed(id, code, "%s %s; the selected profile's %s targets need it", name, why, neededBy)
	}
	return Warned(id, "%s %s; %s targets need it", name, why, neededBy)
}
