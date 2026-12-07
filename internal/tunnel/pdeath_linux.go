package tunnel

import (
	"os/exec"
	"syscall"
)

// setParentDeath has the kernel kill cloudflared when BetterStartGG dies.
func setParentDeath(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}
