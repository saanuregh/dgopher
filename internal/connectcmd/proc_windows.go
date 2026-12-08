package connectcmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownGroup starts the command in a process group of its own, so that a
// Ctrl+C in the app's console does not reach it.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// stopRest has nothing to end: without a job object, what the command
// started is not known.
func stopRest(*os.Process) error { return nil }

// stop kills the command only: without a job object, processes it started
// outlive it.
func stop(proc *os.Process, done <-chan struct{}) error {
	err := proc.Kill()
	<-done
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
