//go:build unix

package connectcmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// ownGroup starts the command in a process group of its own, so that Stop
// reaches what it starts, such as the ssh that a wrapper script runs.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func stop(proc *os.Process, done <-chan struct{}) error {
	group := proc.Pid
	if err := signalGroup(group, syscall.SIGTERM); err != nil {
		return err
	}
	grace := time.NewTimer(stopGrace)
	defer grace.Stop()
	select {
	case <-done:
	case <-grace.C:
		err := signalGroup(group, syscall.SIGKILL)
		<-done
		return err
	}
	// The command ended; what it started may still be ending. The group's id
	// stays reserved while any member lives, so signalling it is safe.
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for syscall.Kill(-group, 0) == nil {
		select {
		case <-grace.C:
			return signalGroup(group, syscall.SIGKILL)
		case <-tick.C:
		}
	}
	return nil
}

// stopRest ends what is left of the group of a command that ended by
// itself: SIGTERM, then SIGKILL when anything still runs 2 s later.
func stopRest(proc *os.Process) error {
	group := proc.Pid
	if syscall.Kill(-group, 0) != nil {
		return nil // nothing left
	}
	if err := signalGroup(group, syscall.SIGTERM); err != nil {
		return err
	}
	deadline := time.Now().Add(stopGrace)
	for syscall.Kill(-group, 0) == nil {
		if time.Now().After(deadline) {
			return signalGroup(group, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

func signalGroup(group int, sig syscall.Signal) error {
	err := syscall.Kill(-group, sig)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return &os.SyscallError{Syscall: "kill", Err: err}
	}
	return nil
}
