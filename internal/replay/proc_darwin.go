package replay

import "syscall"

// setDeathSignal does nothing: macOS has no parent-death signal. The design
// records that the group outlives a killed fuzzmuster there.
func setDeathSignal(*syscall.SysProcAttr) {}

// waitExitedNoReap blocks until the process exits, leaving it waitable: the
// caller kills its group while the leader is still a zombie, then reaps it
// with Wait. macOS's waitid also returns for a stopped process, so the exit
// is awaited with kqueue, whose NOTE_EXIT reports only an exit and does
// not reap. A process that has already exited cannot be registered (ESRCH);
// since it is an unreaped child, that means it has exited.
func waitExitedNoReap(pid int) error {
	kq, err := syscall.Kqueue()
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(kq) }()
	var ev syscall.Kevent_t
	syscall.SetKevent(&ev, pid, syscall.EVFILT_PROC, syscall.EV_ADD|syscall.EV_ONESHOT)
	ev.Fflags = syscall.NOTE_EXIT
	changes := []syscall.Kevent_t{ev}
	got := make([]syscall.Kevent_t, 1)
	for {
		n, err := syscall.Kevent(kq, changes, got, nil)
		switch {
		case err == syscall.EINTR:
			continue
		case err == syscall.ESRCH:
			return nil
		case err != nil:
			return err
		case n == 0:
			continue
		}
		if got[0].Flags&syscall.EV_ERROR != 0 {
			if e := syscall.Errno(got[0].Data); e != syscall.ESRCH {
				return e
			}
			return nil
		}
		if got[0].Fflags&syscall.NOTE_EXIT != 0 {
			return nil
		}
		changes = nil // registered; wait for the exit
	}
}
