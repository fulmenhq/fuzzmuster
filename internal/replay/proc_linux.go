package replay

import (
	"syscall"
	"unsafe"
)

// setDeathSignal kills the process if fuzzmuster dies (design § Controls).
func setDeathSignal(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }

const (
	pPID     = 1   // waitid's idtype for one process
	siginfoN = 256 // larger than siginfo_t
)

// waitExitedNoReap blocks until the process exits, leaving it waitable: the
// caller kills its group while the leader is still a zombie, then reaps it
// with Wait. Without WSTOPPED, Linux's waitid reports only an exit, not a
// stop.
func waitExitedNoReap(pid int) error {
	var info [siginfoN]byte
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&info[0])), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if errno == 0 {
			return nil
		}
		if errno != syscall.EINTR {
			return errno
		}
	}
}
