//go:build unix

package gitcmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// detach starts command in its own session. Without a controlling terminal
// a transport prompt, from ssh or a credential helper, fails at once instead
// of waiting on a terminal that an agent's shell never answers. Cancel then
// stops the whole session, so a transport child that outlives Git does not
// keep its output pipes open.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
