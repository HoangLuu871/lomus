//go:build !windows

package hostlink

import (
	"os/exec"
	"syscall"
)

// ownGroup makes stopping cmd stop what it started, too.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
