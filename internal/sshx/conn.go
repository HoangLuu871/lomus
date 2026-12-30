package sshx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const reachTimeout = 20 * time.Second

// Dialer opens connections. Ask is called for passwords, passphrases and new host keys.
type Dialer struct {
	Ask        Asker
	Secrets    *Secrets
	ConfigFile string // replaces the default ssh config if set
}

// Conn is an SSH connection plus whatever jump hosts carry it.
type Conn struct {
	*ssh.Client
	parent *Conn
}

func (c *Conn) Close() error {
	err := c.Client.Close()
	if c.parent != nil {
		c.parent.Close()
	}
	return err
}

// Dial connects to target, through jump hosts or a proxy command if configured.
func (d *Dialer) Dial(ctx context.Context, target string) (*Conn, error) {
	return d.dial(ctx, target, nil, 0)
}

func (d *Dialer) dial(ctx context.Context, target string, via *Conn, depth int) (conn *Conn, err error) {
	if depth > 8 {
		return nil, errors.New("too many jump hosts; check ProxyJump for a loop")
	}
	r, err := Resolve(ctx, d.ConfigFile, target)
	if err != nil {
		return nil, err
	}
	if via == nil && r.ProxyJump != "" {
		for _, hop := range strings.Split(r.ProxyJump, ",") {
			next, err := d.dial(ctx, strings.TrimPrefix(strings.TrimSpace(hop), "ssh://"), via, depth+1)
			if err != nil {
				if via != nil {
					via.Close()
				}
				return nil, fmt.Errorf("jump host %s: %w", hop, err)
			}
			via = next
		}
	}
	defer func() {
		if err != nil && via != nil {
			via.Close()
		}
	}()

	addr := net.JoinHostPort(r.HostName, r.Port)
	dialCtx, cancel := context.WithTimeout(ctx, reachTimeout)
	defer cancel()
	var raw net.Conn
	switch {
	case via != nil:
		raw, err = via.Client.DialContext(dialCtx, "tcp", addr)
	case r.ProxyCommand != "":
		raw, err = dialCommand(r.expand(r.ProxyCommand))
	default:
		raw, err = (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("could not reach %s: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	// A server that accepts the connection but never speaks SSH must not hang
	// us. Once the key exchange is done, the user may take time to answer.
	silent := time.AfterFunc(reachTimeout, func() { raw.Close() })
	check, algos, err := d.hostKeyCheck(ctx, r, func() { silent.Stop() })
	if err != nil {
		raw.Close()
		return nil, err
	}
	methods, done := d.authMethods(ctx, r)
	defer func() { done(err == nil) }()
	c, chans, reqs, err := ssh.NewClientConn(raw, addr, &ssh.ClientConfig{
		User: r.User, Auth: methods, HostKeyCallback: check, HostKeyAlgorithms: algos,
	})
	timedOut := !silent.Stop() && ctx.Err() == nil
	if err != nil {
		raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrNeedsUser) {
			return nil, ErrNeedsUser
		}
		if timedOut && isClosed(err) {
			return nil, fmt.Errorf("%s did not answer as an SSH server", addr)
		}
		return nil, errors.New(strings.TrimPrefix(err.Error(), "ssh: handshake failed: "))
	}
	return &Conn{Client: ssh.NewClient(c, chans, reqs), parent: via}, nil
}

func isClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || strings.Contains(err.Error(), "closed")
}

func looksLikePassword(q string) bool { return strings.Contains(strings.ToLower(q), "password") }

// Script runs a POSIX sh script on the host. It is sent on stdin, so the
// user's login shell (fish, csh, ...) never has to parse it.
func (c *Conn) Script(ctx context.Context, script string) (string, error) {
	s, err := c.NewSession()
	if err != nil {
		return "", sessionErr(err)
	}
	defer s.Close()
	var out, stderr bytes.Buffer
	s.Stdin = strings.NewReader(script)
	s.Stdout, s.Stderr = &out, &stderr
	err = run(ctx, s, "sh -s")
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return out.String(), errors.New(firstLine(stderr.String(), err))
	}
	return out.String(), nil
}

// Send runs cmd with in on its stdin.
func (c *Conn) Send(ctx context.Context, cmd string, in io.Reader) error {
	s, err := c.NewSession()
	if err != nil {
		return sessionErr(err)
	}
	defer s.Close()
	var stderr bytes.Buffer
	s.Stdin, s.Stderr = in, &stderr
	err = run(ctx, s, cmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errors.New(firstLine(stderr.String(), err))
	}
	return nil
}

// run gives up when ctx ends, even if the server does not. Closing a session
// is not enough: Run would go on waiting for the remote command to exit.
// After a timeout the session's buffers may still be written to.
func run(ctx context.Context, s *ssh.Session, cmd string) error {
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start runs cmd and returns its stdin and stdout. It ends with the connection, or when stdin closes.
func (c *Conn) Start(ctx context.Context, cmd string) (io.WriteCloser, io.Reader, error) {
	type started struct {
		in  io.WriteCloser
		out io.Reader
		err error
	}
	done := make(chan started, 1)
	go func() {
		s, err := c.NewSession()
		if err != nil {
			done <- started{err: sessionErr(err)}
			return
		}
		in, _ := s.StdinPipe()
		out, _ := s.StdoutPipe()
		if err := s.Start(cmd); err != nil {
			s.Close()
			done <- started{err: err}
			return
		}
		go func() { _ = s.Wait(); s.Close() }()
		done <- started{in, out, nil}
	}()
	select {
	case s := <-done:
		return s.in, s.out, s.err
	case <-ctx.Done():
		go func() {
			if s := <-done; s.err == nil {
				s.in.Close()
			}
		}()
		return nil, nil, ctx.Err()
	}
}

// Lines runs cmd and calls f for each line it prints. Its stdin stays open
// until the connection closes, so cmd can tell when to stop.
func (c *Conn) Lines(cmd string, f func(string)) error {
	s, err := c.NewSession()
	if err != nil {
		return sessionErr(err)
	}
	defer s.Close()
	if _, err := s.StdinPipe(); err != nil {
		return err
	}
	out, err := s.StdoutPipe()
	if err != nil {
		return err
	}
	if err := s.Start(cmd); err != nil {
		return err
	}
	for sc := bufio.NewScanner(out); sc.Scan(); {
		f(sc.Text())
	}
	return s.Wait()
}

func sessionErr(err error) error {
	var open *ssh.OpenChannelError
	if errors.As(err, &open) {
		return errors.New("the server refused another session on this connection (see MaxSessions in its sshd_config); close a terminal tab and try again")
	}
	return err
}

// OpenPTY starts cmd, or the login shell if cmd is empty, on a new terminal.
func (c *Conn) OpenPTY(cmd string, cols, rows int) (PTY, io.WriteCloser, io.Reader, error) {
	s, err := c.NewSession()
	if err != nil {
		return nil, nil, nil, sessionErr(err)
	}
	fail := func(err error) (PTY, io.WriteCloser, io.Reader, error) {
		s.Close()
		return nil, nil, nil, err
	}
	_ = s.Setenv("COLORTERM", "truecolor") // servers may refuse; harmless
	if err := s.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{}); err != nil {
		return fail(err)
	}
	in, err := s.StdinPipe()
	if err != nil {
		return fail(err)
	}
	out, err := s.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if cmd == "" {
		err = s.Shell()
	} else {
		err = s.Start(cmd)
	}
	if err != nil {
		return fail(err)
	}
	return s, in, out, nil
}

// Alive pings the server.
func (c *Conn) Alive(timeout time.Duration) bool {
	done := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(timeout):
		return false
	}
}

// Quote makes s a single sh word.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// cmdConn is a ProxyCommand's stdin and stdout as a connection.
type cmdConn struct {
	io.Reader
	io.WriteCloser
	cmd  *exec.Cmd
	once sync.Once
}

func dialCommand(command string) (net.Conn, error) {
	cmd := exec.Command("sh", "-c", "exec "+command)
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", command)
	}
	hideWindow(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// An os.Pipe rather than StdoutPipe: Wait must not close it under a reader.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = pw
	err = cmd.Start()
	pw.Close()
	if err != nil {
		pr.Close()
		return nil, err
	}
	return &cmdConn{Reader: pr, WriteCloser: in, cmd: cmd}, nil
}

func (c *cmdConn) Close() error {
	c.once.Do(func() {
		c.WriteCloser.Close()
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		c.Reader.(*os.File).Close()
	})
	return nil
}
func (c *cmdConn) LocalAddr() net.Addr              { return &net.TCPAddr{IP: net.IPv4zero} }
func (c *cmdConn) RemoteAddr() net.Addr             { return &net.TCPAddr{IP: net.IPv4zero} }
func (c *cmdConn) SetDeadline(time.Time) error      { return nil }
func (c *cmdConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cmdConn) SetWriteDeadline(time.Time) error { return nil }
