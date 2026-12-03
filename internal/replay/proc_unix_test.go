//go:build linux || darwin

package replay

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as the supervised process: TestMain runs helper
// instead of the tests when helperEnv is set.
const helperEnv = "FUZZMUSTER_REPLAY_TEST_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		helper(mode)
		return
	}
	dir, err := os.MkdirTemp("", "fuzzmuster-gocache-*")
	if err != nil {
		panic(err)
	}
	sharedCache = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// helper modes:
//
//	sleep         sleep for an hour
//	child:<file>  start a sleeping child, write its pid to file, then sleep
//	exit3:<file>  start a sleeping child that holds stdout open, write its
//	              pid to file, print a line, then exit 3
//	selfkill      SIGKILL itself
//	selfstop      SIGSTOP itself
//	leave:<file>  write its pid to file, join its parent's process group,
//	              then sleep
//	exit0         exit 0 at once
func helper(mode string) {
	kind, file, _ := strings.Cut(mode, ":")
	switch kind {
	case "sleep":
		time.Sleep(time.Hour)
	case "child", "exit3":
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), helperEnv+"=sleep")
		c.Stdout = os.Stdout // the child holds the leader's stdout open
		if err := c.Start(); err != nil {
			os.Exit(90)
		}
		if err := os.WriteFile(file, []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
			os.Exit(91)
		}
		if kind == "exit3" {
			fmt.Println("leader done")
			os.Exit(3)
		}
		time.Sleep(time.Hour)
	case "selfkill":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Hour)
	case "selfstop":
		_ = syscall.Kill(os.Getpid(), syscall.SIGSTOP)
		time.Sleep(time.Hour)
	case "exit0":
		os.Exit(0)
	case "leave":
		if err := os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			os.Exit(91)
		}
		pg, err := syscall.Getpgid(os.Getppid())
		if err != nil || syscall.Setpgid(0, pg) != nil {
			os.Exit(92)
		}
		time.Sleep(time.Hour)
	}
	os.Exit(99)
}

func helperCmd(mode string, stdout *bytes.Buffer) *exec.Cmd {
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), helperEnv+"="+mode)
	c.Stdout = stdout
	return c
}

// zombie reports whether pid has exited but not been reaped. A killed
// grandchild is reparented to the namespace's init, which in a container
// (a CI job's, say) may never reap it; it is dead all the same. Only Linux
// has /proc; on macOS launchd reaps orphans.
func zombie(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	i := bytes.LastIndexByte(b, ')')
	return i >= 0 && strings.HasPrefix(string(b[i+1:]), " Z")
}

// gone waits until pid no longer exists or is a zombie.
func gone(t *testing.T, pidFile string) {
	t.Helper()
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child pid not written: %v", err)
	}
	pid, _ := strconv.Atoi(string(b))
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) || zombie(pid) {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("child %d outlived its group", pid)
}

func TestSuperviseDeadlineKillsGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	var out bytes.Buffer
	cmd := helperCmd("child:"+pidFile, &out)
	start := time.Now()
	// Long enough for the helper to start its child and write the pid.
	e, err := supervise(cmd, 2*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Stop != StopDeadline || e.Signaled {
		t.Fatalf("exit %+v", e)
	}
	if d := time.Since(start); d > 2*time.Second+Grace+3*time.Second {
		t.Fatalf("deadline kill took %v", d)
	}
	gone(t, pidFile)
}

// A leader that exits on its own still has its group killed, so a child
// holding stdout open neither survives nor blocks the read.
func TestSuperviseExitKillsGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	var out bytes.Buffer
	start := time.Now()
	e, err := supervise(helperCmd("exit3:"+pidFile, &out), time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Stop != StopNone || e.ExitCode != 3 || e.Signaled {
		t.Fatalf("exit %+v", e)
	}
	if !bytes.Contains(out.Bytes(), []byte("leader done")) {
		t.Fatalf("output %q", out.String())
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("took %v", d)
	}
	gone(t, pidFile)
}

func TestSuperviseInterrupt(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	interrupt := make(chan struct{})
	go func() {
		time.Sleep(1500 * time.Millisecond)
		close(interrupt)
	}()
	var out bytes.Buffer
	e, err := supervise(helperCmd("child:"+pidFile, &out), time.Minute, interrupt)
	if err != nil {
		t.Fatal(err)
	}
	if e.Stop != StopInterrupt {
		t.Fatalf("exit %+v", e)
	}
	gone(t, pidFile)
}

// A signal the supervisor did not send is reported as such.
func TestSuperviseForeignSignal(t *testing.T) {
	var out bytes.Buffer
	e, err := supervise(helperCmd("selfkill", &out), time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Stop != StopNone || !e.Signaled || e.ExitCode != -1 {
		t.Fatalf("exit %+v", e)
	}
}

// A leader that stops (SIGSTOP, a debugger) has not exited: it runs to the
// deadline and is killed there, on Linux and macOS alike.
func TestSuperviseStoppedLeader(t *testing.T) {
	var out bytes.Buffer
	limit := 2 * time.Second
	start := time.Now()
	e, err := supervise(helperCmd("selfstop", &out), limit, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.Stop != StopDeadline || e.Signaled {
		t.Fatalf("exit %+v", e)
	}
	if d := time.Since(start); d < limit {
		t.Fatalf("returned after %v, before the %v deadline", d, limit)
	}
}

// Waiting on a child that has already exited, and is not yet reaped,
// returns at once and leaves it to be reaped.
func TestWaitExitedNoReapAfterExit(t *testing.T) {
	cmd := helperCmd("exit0", &bytes.Buffer{})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // the child exits and stays a zombie
	done := make(chan error, 1)
	go func() { done <- waitExitedNoReap(cmd.Process.Pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("blocked on an exited child")
	}
	if err := cmd.Wait(); err != nil || cmd.ProcessState.ExitCode() != 0 {
		t.Fatalf("reap: %v %v", err, cmd.ProcessState)
	}
}

// A leader that moves itself into another process group of its session is
// out of reach of the group kill; it is killed as itself, so the deadline
// still ends the attempt.
func TestSuperviseLeaderLeavesGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	var out bytes.Buffer
	done := make(chan Exit, 1)
	go func() {
		e, err := supervise(helperCmd("leave:"+pidFile, &out), time.Second, nil)
		if err != nil {
			t.Error(err)
		}
		done <- e
	}()
	select {
	case e := <-done:
		if e.Stop != StopDeadline || e.Signaled {
			t.Fatalf("exit %+v", e)
		}
	case <-time.After(15 * time.Second):
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(string(b)); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		t.Fatal("the deadline did not end a leader that left its group")
	}
}
