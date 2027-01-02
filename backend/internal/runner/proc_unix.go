//go:build unix

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureProcessTree puts the command in its own process group so timeout and
// cancellation kill the command together with every child process it spawned.
func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// attachProcessTree is a no-op on Unix because Setpgid creates the group at fork/exec time.
func attachProcessTree(_ *exec.Cmd) func() {
	return func() {}
}
