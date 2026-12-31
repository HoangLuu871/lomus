package sshx

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"lomus/internal/session"
	"lomus/internal/winpty"
)

// Local runs terminals on this computer. There is no sh on Windows, so
// everything else that Lomus does here is in Go, in internal/app/native.go.
type Local struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// NewLocal opens a "connection" to this computer.
func NewLocal() *Local {
	ctx, cancel := context.WithCancel(context.Background())
	return &Local{ctx, cancel}
}

func (l *Local) Close() error             { l.cancel(); return nil }
func (l *Local) Wait() error              { <-l.ctx.Done(); return nil }
func (l *Local) Alive(time.Duration) bool { return l.ctx.Err() == nil }

var errNoShell = errors.New("this does not work on Windows itself yet")

func (l *Local) Script(context.Context, string) (string, error) { return "", errNoShell }
func (l *Local) Send(context.Context, string, io.Reader) error  { return errNoShell }
func (l *Local) Lines(string, func(string)) error               { return errNoShell }

// SFTP serves this computer's files to the app itself, so that they need no code of their own.
func (l *Local) SFTP() (*sftp.Client, error) {
	ours, theirs := net.Pipe()
	s, err := sftp.NewServer(theirs, sftp.WithServerWorkingDirectory(HomeDir()))
	if err != nil {
		return nil, err
	}
	go func() { _ = s.Serve(); theirs.Close() }()
	context.AfterFunc(l.ctx, func() { ours.Close() })
	return sftp.NewClientPipe(ours, ours)
}

// OpenPTY attaches to the session with this id, or starts a shell if it is empty.
func (l *Local) OpenPTY(id string, cols, rows int) (PTY, io.WriteCloser, io.Reader, error) {
	if id != "" {
		v, err := session.View(id, cols, rows)
		if err != nil {
			return nil, nil, nil, err
		}
		stop := context.AfterFunc(l.ctx, func() { v.Close() })
		return &localView{v, stop}, v, v, nil
	}
	env := append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	c, err := winpty.StartShell("", HomeDir(), env, cols, rows)
	if err != nil {
		return nil, nil, nil, err
	}
	t := &localPTY{Console: c, link: l.ctx, done: make(chan struct{})}
	go func() { // the output only ends once the console is closed
		defer close(t.done)
		t.code, t.err = c.Wait()
		c.Close()
	}()
	context.AfterFunc(l.ctx, func() { t.Close() })
	return t, t, t, nil
}

type localView struct {
	*session.Viewer
	stop func() bool
}

func (v *localView) WindowChange(rows, cols int) error { return v.Resize(cols, rows) }

// Wait reports a missing exit status if the session has not ended, as SSH does.
func (v *localView) Wait() error {
	v.stop()
	if !v.Ended() {
		return &ssh.ExitMissingError{}
	}
	return nil
}

type localPTY struct {
	*winpty.Console
	link context.Context
	done chan struct{}
	code uint32
	err  error
}

func (t *localPTY) Close() error                      { t.Console.Close(); return nil }
func (t *localPTY) WindowChange(rows, cols int) error { return t.Resize(cols, rows) }

func (t *localPTY) Wait() error {
	<-t.done
	if t.link.Err() != nil {
		return &ssh.ExitMissingError{}
	}
	if t.err == nil && t.code != 0 {
		return errors.New("the shell failed")
	}
	return t.err
}
