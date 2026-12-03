//go:build linux || darwin

package replay

import (
	"os/exec"
	"syscall"
)

const groupKillSupported = true

// killGroup sends SIGKILL to the process group led by pid. A group that has
// already gone is not an error.
func killGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }

func setGroupAttrs(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	setDeathSignal(cmd.SysProcAttr)
}
