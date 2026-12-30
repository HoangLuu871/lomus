package sshx

import (
	"net"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/Microsoft/go-winio"
)

// hideWindow stops a console window flashing up for each child process.
func hideWindow(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

func dialAgent(path string) (net.Conn, error) {
	if !strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, "//") {
		path = `\\.\pipe\openssh-ssh-agent`
	}
	timeout := 3 * time.Second
	return winio.DialPipe(strings.ReplaceAll(path, "/", `\`), &timeout)
}
