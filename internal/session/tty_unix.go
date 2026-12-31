//go:build unix

package session

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// tty is the terminal of a session, with a login shell on it.
type tty struct {
	*os.File
	cmd *exec.Cmd
}

func startShell(id, dir string) (*tty, error) {
	// Caught rather than ignored: programs started here would inherit that, and ctrl+c would do nothing.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	shell := cmp.Or(os.Getenv("SHELL"), "/bin/sh")
	cmd := exec.Command(shell)
	cmd.Args[0] = "-" + filepath.Base(shell) // makes it a login shell
	cmd.Dir, cmd.Env = dir, append(shellEnv(id), "PWD="+dir)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: startCols, Rows: startRows})
	if err != nil {
		return nil, err
	}
	return &tty{f, cmd}, nil
}

func (t *tty) pid() int { return t.cmd.Process.Pid }

// wait returns when the shell has ended.
func (t *tty) wait() { _ = t.cmd.Wait() }

func (t *tty) resize(cols, rows int) {
	_ = pty.Setsize(t.File, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// path is the folder of whatever runs in the foreground.
func (t *tty) path(string) string {
	if pg, err := unix.IoctlGetInt(int(t.Fd()), unix.TIOCGPGRP); err == nil {
		if d := cwdOf(pg); d != "" {
			return d
		}
	}
	return cwdOf(t.pid())
}

// kill hangs up like a closed terminal, then insists. The program in the
// foreground may outlive the shell, so both have to go.
func (t *tty) kill() {
	groups := []int{t.pid()}
	if pg, err := unix.IoctlGetInt(int(t.Fd()), unix.TIOCGPGRP); err == nil && pg > 1 && pg != t.pid() {
		groups = append(groups, pg)
	}
	left := func(sig syscall.Signal) (n int) {
		for _, pg := range groups {
			if syscall.Kill(-pg, sig) == nil {
				n++
			}
		}
		return n
	}
	left(syscall.SIGHUP)
	for end := time.Now().Add(killWait); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if left(0) == 0 {
			break
		}
	}
	left(syscall.SIGKILL)
}

// promptSeen says whether the shell may be ready for a command, once it has printed something.
func promptSeen(string) bool { return true }

const promptWait = 3 * time.Second

// runDir holds the sockets. It is per machine, since home folders may be
// shared between machines, and its path is short, since sockets need that.
func runDir() (string, error) {
	base := cmp.Or(os.Getenv("LOMUS_RUN_BASE"), "/tmp")
	dir := filepath.Join(base, fmt.Sprintf("lomus-%d", os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || int(st.Uid) != os.Getuid() || fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must be a folder that only you can use", dir)
	}
	return dir, nil
}

// background sets cmd up to outlive this program and to report on w.
func background(cmd *exec.Cmd, w *os.File) {
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// reportFile is where the program started by background reports.
func reportFile() *os.File {
	syscall.CloseOnExec(3) // the shell must not hold it open, or New would wait for ever
	return os.NewFile(3, "report")
}

func refused(err error) bool  { return errors.Is(err, syscall.ECONNREFUSED) }
func wasReset(err error) bool { return errors.Is(err, syscall.ECONNRESET) }

// watchSize sends on ch whenever the terminal may have a new size.
func watchSize(ch chan os.Signal) { signal.Notify(ch, syscall.SIGWINCH) }

func rawOutput() (restore func()) { return func() {} }
