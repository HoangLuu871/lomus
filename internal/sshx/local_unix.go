//go:build !windows

package sshx

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// LocalSupported says whether sessions can run on this computer itself.
const LocalSupported = true

// Local runs things on this computer the way Conn does on a host.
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

// keep lists what a new login would have. The rest of Lomus' own environment
// (an AppImage's library paths, say) must not leak into sessions.
var keep = []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "TMPDIR", "SSH_AUTH_SOCK", "DISPLAY", "WAYLAND_DISPLAY",
	"DBUS_SESSION_BUS_ADDRESS", "__CF_USER_TEXT_ENCODING", "LOMUS_RUN_BASE"}

func localEnv() []string {
	var env []string
	utf8 := false
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if slices.Contains(keep, k) || strings.HasPrefix(k, "LC_") || strings.HasPrefix(k, "XDG_") {
			env = append(env, kv)
			utf8 = utf8 || v != "" && (k == "LANG" || k == "LC_ALL" || k == "LC_CTYPE")
		}
	}
	if !utf8 { // apps opened from Finder have no locale, which breaks accents
		env = append(env, "LC_CTYPE="+map[bool]string{true: "UTF-8", false: "C.UTF-8"}[runtime.GOOS == "darwin"])
	}
	if os.Getenv("SHELL") == "" {
		env = append(env, "SHELL="+loginShell())
	}
	return env
}

func loginShell() string {
	if runtime.GOOS == "darwin" {
		return cmp.Or(os.Getenv("SHELL"), "/bin/zsh")
	}
	return cmp.Or(os.Getenv("SHELL"), "/bin/sh")
}

func (l *Local) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/bin/sh", args...)
	cmd.Env, cmd.Dir = localEnv(), HomeDir()
	cmd.WaitDelay = time.Second // a program left behind may still hold the output open
	return cmd
}

func (l *Local) run(ctx context.Context, in io.Reader, args ...string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(l.ctx, cancel)()
	var out, stderr bytes.Buffer
	cmd := l.command(ctx, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &out, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), ctx.Err()
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return out.String(), errors.New(firstLine(stderr.String(), err))
	}
	return out.String(), nil
}

// Script runs a POSIX sh script.
func (l *Local) Script(ctx context.Context, script string) (string, error) {
	return l.run(ctx, strings.NewReader(script), "-s")
}

// Send runs cmd with in on its stdin.
func (l *Local) Send(ctx context.Context, cmd string, in io.Reader) error {
	_, err := l.run(ctx, in, "-c", cmd)
	return err
}

// Lines runs cmd and calls f for each line it prints, until Close.
func (l *Local) Lines(cmd string, f func(string)) error {
	c := l.command(l.ctx, "-c", cmd)
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	for sc := bufio.NewScanner(out); sc.Scan(); {
		f(sc.Text())
	}
	return c.Wait()
}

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

// OpenPTY starts cmd, or the login shell if cmd is empty, on a new terminal.
func (l *Local) OpenPTY(cmd string, cols, rows int) (PTY, io.WriteCloser, io.Reader, error) {
	c := exec.Command("/bin/sh", "-c", cmd)
	if cmd == "" {
		c = exec.Command(loginShell())
		c.Args[0] = "-" + filepath.Base(c.Path)
	}
	c.Env, c.Dir = append(localEnv(), "TERM=xterm-256color", "COLORTERM=truecolor"), HomeDir()
	f, err := pty.StartWithSize(c, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, nil, nil, err
	}
	t := &localPTY{cmd: c, tty: f, link: l.ctx, done: make(chan struct{})}
	context.AfterFunc(l.ctx, func() { t.Close() })
	return t, f, f, nil
}

type localPTY struct {
	cmd  *exec.Cmd
	tty  *os.File
	link context.Context
	once sync.Once
	done chan struct{}
}

// Close hangs up. Closing the terminal itself could block while it is being read.
func (t *localPTY) Close() error {
	t.once.Do(func() {
		go func() {
			select {
			case <-t.done:
				return
			default:
			}
			_ = t.cmd.Process.Signal(syscall.SIGHUP)
			select {
			case <-t.done:
			case <-time.After(2 * time.Second):
				_ = t.cmd.Process.Kill()
			}
		}()
	})
	return nil
}

// Wait reports a missing exit status if the "connection" was closed first, as SSH does.
func (t *localPTY) Wait() error {
	err := t.cmd.Wait()
	close(t.done)
	t.tty.Close()
	if t.link.Err() != nil {
		return &ssh.ExitMissingError{}
	}
	return err
}

func (t *localPTY) WindowChange(rows, cols int) error {
	return pty.Setsize(t.tty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}
