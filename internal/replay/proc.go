package replay

import (
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// Grace is how long output is still read after a process group is killed.
const Grace = 2 * time.Second

// MaxLogBytes is how much harness and toolchain output the private log keeps.
const MaxLogBytes = 64 << 20

// ErrUnsupported reports that this host cannot demonstrate
// worker_deadline_kill: there is no process-group kill here.
var ErrUnsupported = errors.New("worker_deadline_kill cannot be demonstrated on this host: there is no process-group kill")

// Exit is how a supervised process ended.
type Exit struct {
	Stop     Stop // the supervisor's kill, if it killed the process
	ExitCode int  // the exit status, or -1 when a signal ended the process
	Signaled bool // a signal that was not the supervisor's kill ended it
	// Started is when the leader started; Ended is when it was reaped.
	Started, Ended time.Time
}

// supervise runs cmd as the leader of a new process group. When limit runs
// out, or interrupt is closed, the whole group is killed from outside. When
// the leader exits for any other reason the group is killed too, before the
// leader is reaped, so the group id cannot have been reused and no child
// outlives it holding its output open. Output is read for at most Grace
// after that. The caller sets cmd's Path, Args, Dir, Env, Stdout and Stderr.
func supervise(cmd *exec.Cmd, limit time.Duration, interrupt <-chan struct{}) (Exit, error) {
	if !groupKillSupported {
		return Exit{}, ErrUnsupported
	}
	setGroupAttrs(cmd)
	cmd.WaitDelay = Grace
	if err := cmd.Start(); err != nil {
		return Exit{}, err
	}
	started := time.Now()
	pid := cmd.Process.Pid

	exited := make(chan error, 1)
	go func() { exited <- waitExitedNoReap(pid) }()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	var stop Stop
	var waitErr error
	observed := false
	select {
	case waitErr = <-exited:
		observed = true
		// A leader that outlived the limit is a deadline even when its exit
		// was selected first. Timer.Stop cannot tell: an expired timer whose
		// value was never received still reports that it was stopped. The
		// elapsed time is read on the monotonic clock.
		if !timer.Stop() || time.Since(started) >= limit {
			stop = StopDeadline
		}
	case <-timer.C:
		stop = StopDeadline
	case <-interrupt:
		stop = StopInterrupt
	}
	// Kill the group while the leader is unreaped (a zombie when it exited
	// on its own), then wait for the leader to exit after the kill.
	killGroup(pid)
	// A leader that moved itself into another group of its session is not
	// reached by the group kill. It is still unreaped, so its pid cannot
	// have been reused; kill it as itself too.
	_ = cmd.Process.Kill()
	if !observed {
		waitErr = <-exited
	}
	err := cmd.Wait() // reaps the leader; output is read for at most Grace
	e := Exit{Stop: stop, ExitCode: cmd.ProcessState.ExitCode(), Started: started, Ended: time.Now()}
	if e.ExitCode == -1 && stop == StopNone {
		e.Signaled = true
	}
	if waitErr != nil {
		return e, waitErr
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) {
		return e, err
	}
	return e, nil
}

// capWriter keeps at most max bytes and discards the rest, never failing, so
// a noisy harness is never blocked and never fills the disk. It is safe for
// the concurrent stdout and stderr copies.
type capWriter struct {
	mu  sync.Mutex
	w   io.Writer
	max int64
	n   int64
}

func newCapWriter(w io.Writer, max int64) *capWriter { return &capWriter{w: w, max: max} }

func (c *capWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - c.n; room > 0 {
		b := p
		if int64(len(b)) > room {
			b = b[:room]
		}
		if k, err := c.w.Write(b); err == nil {
			c.n += int64(k)
		} else {
			c.n = c.max // stop writing to a failing log
		}
	}
	return len(p), nil
}
