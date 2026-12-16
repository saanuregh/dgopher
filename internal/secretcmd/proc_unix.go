//go:build unix

package secretcmd

import (
	"errors"
	"os/exec"
	"syscall"
)

// isolateProcess puts cmd in its own process group so cancelling ctx kills
// the whole group (including grandchildren) rather than only the direct child.
func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
}
