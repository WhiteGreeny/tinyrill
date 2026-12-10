//go:build !windows

package management

import (
	"os/exec"
	"syscall"
)

func backgroundProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
