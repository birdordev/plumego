//go:build linux || darwin

package executil

import (
	"os"
	"os/exec"
	"syscall"
)

func isolateGate(cmd *exec.Cmd) {
	// A nested make can keep the output pipes open after its parent exits.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
}
