package sshx

import (
	"context"
	"io"
	"time"

	"github.com/pkg/sftp"
)

// Link is a place where Lomus can run things: a host over SSH, or this computer.
type Link interface {
	Script(ctx context.Context, script string) (string, error)
	Send(ctx context.Context, cmd string, in io.Reader) error
	Lines(cmd string, f func(string)) error
	OpenPTY(cmd string, cols, rows int) (PTY, io.WriteCloser, io.Reader, error)
	SFTP() (*sftp.Client, error)
	Alive(timeout time.Duration) bool
	Wait() error // until the link is gone
	Close() error
}

// PTY is a program running on a terminal.
type PTY interface {
	Wait() error
	Close() error
	WindowChange(rows, cols int) error
}

// SFTP opens file access.
func (c *Conn) SFTP() (*sftp.Client, error) { return sftp.NewClient(c.Client) }
