//go:build !windows

package sshx

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
)

// HideWindow is only needed on Windows.
func HideWindow(*exec.Cmd) {}

func dialAgent(path string) (net.Conn, error) {
	if path == "" || path == "SSH_AUTH_SOCK" {
		path = os.Getenv("SSH_AUTH_SOCK")
	} else if strings.HasPrefix(path, "$") {
		path = os.ExpandEnv(path)
	}
	if path == "" {
		return nil, errors.New("no ssh agent")
	}
	return net.Dial("unix", path)
}
