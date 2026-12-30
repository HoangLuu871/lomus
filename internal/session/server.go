//go:build unix

package session

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const (
	maxQueue   = 1 << 20                // output a client has not taken yet
	patience   = 500 * time.Millisecond // how long the program waits for a slow client
	killWait   = 2 * time.Second
	drainWait  = 200 * time.Millisecond
	frameLimit = 16 << 20
)

type request struct {
	Op   string `json:"op"` // info, attach, rename or kill
	Name string `json:"name,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}

// After an attach request both sides send frames: a type, a length, then the data.
const (
	frameInput  = 'i'
	frameResize = 'r'
	frameOutput = 'o'
	frameExit   = 'x'
)

func writeFrame(w io.Writer, kind byte, data []byte) error {
	b := make([]byte, 5, 5+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	_, err := w.Write(append(b, data...))
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > frameLimit {
		return 0, nil, errors.New("frame too large")
	}
	data := make([]byte, n)
	_, err := io.ReadFull(r, data)
	return head[0], data, err
}

type server struct {
	pty     *os.File
	cmd     *exec.Cmd
	inputMu sync.Mutex

	mu         sync.Mutex
	info       Info
	screen     *screen
	clients    map[*client]bool
	cols, rows int
	lastOutput time.Time

	dead  chan struct{} // closed when the shell has ended
	kills sync.WaitGroup
}

type client struct {
	conn       net.Conn
	cols, rows int

	mu     sync.Mutex
	queue  [][]byte
	size   int
	behind bool // output was dropped; send a fresh picture once it catches up
	ended  bool
	wake   chan struct{}
	room   chan struct{}
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Serve is the background half of New, which starts this program again with
// "serve" and these arguments. It reports on file descriptor 3.
func Serve(args []string) error {
	if len(args) != 4 {
		return errors.New("serve is started by new")
	}
	syscall.CloseOnExec(3) // the shell must not hold it open, or New would wait for ever
	report := os.NewFile(3, "report")
	err := serve(args[0], args[1], args[2], args[3], func() { _, _ = report.WriteString("ok"); report.Close() })
	if err != nil {
		_, _ = report.WriteString(err.Error())
	}
	return err
}

// serve runs a login shell on a new terminal until it ends. ready is called
// once clients can connect.
func serve(id, name, dir, agent string, ready func()) error {
	// Caught rather than ignored: programs started here would inherit that, and ctrl+c would do nothing.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	run, err := runDir()
	if err != nil {
		return err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	cmd.Args[0] = "-" + filepath.Base(shell) // makes it a login shell
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "TMUX", "TMUX_PANE", "SSH_TTY", "TERM", "COLORTERM", "LOMUS_SESSION", "PWD", "OLDPWD":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color", "COLORTERM=truecolor", "FORCE_HYPERLINK=1", "LOMUS_SESSION="+id, "PWD="+dir)

	s := &server{cmd: cmd, clients: map[*client]bool{}, cols: 80, rows: 24, dead: make(chan struct{}),
		info: Info{ID: id, Name: name, Path: dir, Created: time.Now().UnixMilli()}}
	sock := filepath.Join(run, id)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	defer l.Close() // also removes the socket
	if s.pty, err = pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24}); err != nil {
		return err
	}
	s.info.PID = cmd.Process.Pid
	replies := make(chan []byte, 64)
	s.screen = newScreen(s.cols, s.rows, func(b []byte) {
		select {
		case replies <- b:
		default:
		}
	})
	go func() {
		for b := range replies {
			s.mu.Lock()
			alone := len(s.clients) == 0
			s.mu.Unlock()
			if alone { // otherwise the client's own terminal answers
				s.input(b)
			}
		}
	}()
	drained := make(chan struct{})
	go func() { s.pump(); close(drained) }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.handle(c)
		}
	}()
	if agent != "" {
		go s.typeWhenReady(agent)
	}
	ready()

	_ = cmd.Wait()
	select { // let the last output through, but do not wait for background jobs
	case <-drained:
	case <-time.After(drainWait):
	}
	l.Close()
	close(s.dead)
	s.mu.Lock()
	for c := range s.clients {
		c.end()
	}
	s.mu.Unlock()
	for end := time.Now().Add(killWait); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		n := len(s.clients)
		s.mu.Unlock()
		if n == 0 {
			break
		}
	}
	s.kills.Wait()
	return nil
}

// typeWhenReady types a command once the shell has printed its prompt.
func (s *server) typeWhenReady(line string) {
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		last := s.lastOutput
		s.mu.Unlock()
		if !last.IsZero() && time.Since(last) > 150*time.Millisecond {
			break
		}
	}
	s.input([]byte(line + "\r"))
}

func (s *server) input(b []byte) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	_, _ = s.pty.Write(b)
}

// pump copies the program's output to the remembered screen and to every client.
func (s *server) pump() {
	buf := make([]byte, 32<<10)
	var held []byte
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			held = append(held, buf[:n]...)
			cut := complete(held)
			if len(held)-cut > maxQueue {
				cut = len(held) // not a real sequence
			}
			if cut > 0 {
				s.output(append([]byte(nil), held[:cut]...))
				held = append(held[:0], held[cut:]...)
			}
		}
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return
		}
	}
}

func (s *server) output(b []byte) {
	s.mu.Lock()
	s.lastOutput = time.Now()
	_, _ = s.screen.Write(b)
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		c.push(b)
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.waitForRoom()
	}
}

func (s *server) resize(cols, rows int) {
	if cols < 2 || rows < 2 || cols > 2000 || rows > 2000 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols == s.cols && rows == s.rows {
		return
	}
	s.cols, s.rows = cols, rows
	s.screen.Resize(cols, rows)
	_ = pty.Setsize(s.pty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (s *server) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	var req request
	if json.Unmarshal(line, &req) != nil {
		return
	}
	switch req.Op {
	case "rename":
		s.mu.Lock()
		s.info.Name = req.Name
		s.mu.Unlock()
	case "kill":
		s.kill()
	case "attach":
		s.attach(conn, r, req)
		return
	}
	_ = json.NewEncoder(conn).Encode(s.snapshot())
}

func (s *server) snapshot() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.info
	i.Attached, i.Title, i.Screen = len(s.clients), s.screen.title, s.screen.text()
	i.Path = s.path()
	return i
}

// path is the folder of whatever runs in the foreground.
func (s *server) path() string {
	if pg, err := unix.IoctlGetInt(int(s.pty.Fd()), unix.TIOCGPGRP); err == nil {
		if d := cwdOf(pg); d != "" {
			return d
		}
	}
	if d := cwdOf(s.info.PID); d != "" {
		return d
	}
	return s.info.Path
}

// kill hangs up like a closed terminal, then insists. The program in the
// foreground may outlive the shell, so both have to go.
func (s *server) kill() {
	s.kills.Add(1) // keeps Serve from returning before this is done
	defer s.kills.Done()
	groups := []int{s.info.PID}
	if pg, err := unix.IoctlGetInt(int(s.pty.Fd()), unix.TIOCGPGRP); err == nil && pg > 1 && pg != s.info.PID {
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
	<-s.dead
}

func (s *server) attach(conn net.Conn, r io.Reader, req request) {
	c := &client{conn: conn, cols: req.Cols, rows: req.Rows, wake: make(chan struct{}, 1), room: make(chan struct{}, 1)}
	s.resize(req.Cols, req.Rows)
	s.mu.Lock()
	select {
	case <-s.dead:
		s.mu.Unlock()
		_ = writeFrame(conn, frameExit, nil)
		return
	default:
	}
	c.push(s.screen.replay())
	s.clients[c] = true
	s.mu.Unlock()

	written := make(chan struct{})
	go func() { s.send(c); conn.Close(); close(written) }()
	for {
		kind, data, err := readFrame(r)
		if err != nil {
			break
		}
		switch kind {
		case frameInput:
			s.resize(c.cols, c.rows) // the terminal follows whoever is typing
			s.input(data)
		case frameResize:
			if len(data) == 4 {
				c.cols, c.rows = int(binary.BigEndian.Uint16(data)), int(binary.BigEndian.Uint16(data[2:]))
				s.resize(c.cols, c.rows)
			}
		}
	}
	c.end()
	conn.Close()
	<-written
	s.mu.Lock()
	delete(s.clients, c)
	s.mu.Unlock()
}

// send writes a client's queue, then an exit notice.
func (s *server) send(c *client) {
	for {
		c.mu.Lock()
		queue, behind, ended := c.queue, c.behind, c.ended
		c.queue, c.size = nil, 0
		c.mu.Unlock()
		poke(c.room)
		if len(queue) == 0 {
			switch {
			case behind:
				s.mu.Lock()
				picture := s.screen.replay()
				c.mu.Lock()
				c.behind = false
				c.mu.Unlock()
				s.mu.Unlock()
				queue = [][]byte{picture}
			case ended:
				_ = writeFrame(c.conn, frameExit, nil)
				return
			default:
				<-c.wake
				continue
			}
		}
		for _, b := range queue {
			if writeFrame(c.conn, frameOutput, b) != nil {
				return
			}
		}
	}
}

func (c *client) push(b []byte) {
	c.mu.Lock()
	if !c.behind && !c.ended {
		c.queue = append(c.queue, b)
		c.size += len(b)
	}
	c.mu.Unlock()
	poke(c.wake)
}

func (c *client) end() {
	c.mu.Lock()
	c.ended = true
	c.mu.Unlock()
	poke(c.wake)
	poke(c.room)
}

// waitForRoom slows the program down for a client that is a little behind.
// One that stays behind misses output, so a dead link cannot freeze an agent.
func (c *client) waitForRoom() {
	timeout := time.NewTimer(patience)
	defer timeout.Stop()
	for {
		c.mu.Lock()
		full := c.size > maxQueue && !c.ended
		c.mu.Unlock()
		if !full {
			return
		}
		select {
		case <-c.room:
		case <-timeout.C:
			c.mu.Lock()
			if c.size > maxQueue {
				c.queue, c.size, c.behind = nil, 0, true
			}
			c.mu.Unlock()
			return
		}
	}
}
