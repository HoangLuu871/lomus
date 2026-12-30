//go:build unix

package session

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// The test binary doubles as the helper, as New and attach start it again.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		_ = Serve(os.Args[2:])
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "attach" {
		_ = Attach(os.Args[2], true, false)
		return
	}
	base, err := os.MkdirTemp("/tmp", "lt")
	if err != nil {
		panic(err)
	}
	os.Setenv("LOMUS_RUN_BASE", base)
	os.Setenv("SHELL", "/bin/sh")
	os.Setenv("PS1", "$ ")
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}

func TestComplete(t *testing.T) {
	for in, want := range map[string]int{
		"plain": 5, "a\x1b": 1, "a\x1b[31": 1, "a\x1b[31m": 6, "\x1b]0;title": 0, "\x1b]0;t\x07x": 7,
		"\x1b]0;t\x1b": 0, "\x1b]0;t\x1b\\": 7, "\x1b(": 0, "\x1b(B": 3, "é": 2, "a\xc3": 1, "a\xe2\x9c": 1, "a✻": 4,
		"a\xf0\x9f\x98": 1, "\x1b[1m\x1b[": 4, "\x1bPq\x1b[m": 0,
	} {
		if got := complete([]byte(in)); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

func shown(s *screen) string {
	var b strings.Builder
	for _, l := range s.Scrollback().Lines() {
		b.WriteString(strings.TrimRight(l.Render(), " ") + "\n")
	}
	p := s.CursorPosition()
	return fmt.Sprintf("%s---\n%s\ncursor %d,%d hidden %v alt %v modes %v", b.String(), strings.Join(s.lines(), "\n"), p.X, p.Y, s.CursorHidden(), s.IsAltScreen(), s.modes)
}

// A new terminal given the replay must end up the same as the old one.
func TestReplay(t *testing.T) {
	long := ""
	for i := range 40 {
		long += fmt.Sprintf("\x1b[3%dmline %d\x1b[0m\r\n", i%8, i)
	}
	for name, in := range map[string]string{
		"history":     long + "$ ls\x1b[2D",
		"modes":       "\x1b[?2004h\x1b[?1h\x1b[?1002h\x1b[?1006h\x1b[?25lhi",
		"wide":        "日本語 ✻ 🙂 \x1b[1;4mbold\x1b[0m",
		"full line":   strings.Repeat("x", 20) + "\r\n" + strings.Repeat("y", 20),
		"last line":   "\x1b[6;1H" + strings.Repeat("z", 20),
		"full screen": long + "\x1b[?1049h\x1b[2J\x1b[3;4H\x1b[44mmenu\x1b[0m",
	} {
		a := newScreen(20, 6, func([]byte) {})
		b := newScreen(20, 6, func([]byte) {})
		a.Write([]byte(in))
		b.Write([]byte("rubbish\x1b[?1049h"))
		b.Write(a.replay())
		// Modes that are off need not be known to the other side.
		for m, on := range b.modes {
			if !on && !a.modes[m] {
				delete(b.modes, m)
			}
		}
		if x, y := shown(a), shown(b); x != y {
			t.Errorf("%s:\n%s\n=== became\n%s", name, x, y)
		}
		if !a.IsAltScreen() {
			continue
		}
		a.Write([]byte("\x1b[?1049l"))
		b.Write([]byte("\x1b[?1049l"))
		if x, y := shown(a), shown(b); x != y {
			t.Errorf("%s, after leaving full screen:\n%s\n=== became\n%s", name, x, y)
		}
	}
}

func TestShrinkKeepsCursorLine(t *testing.T) {
	s := newScreen(20, 10, func([]byte) {})
	for i := range 9 {
		fmt.Fprintf(s, "line %d\r\n", i)
	}
	s.Write([]byte("$ here"))
	s.Resize(20, 4)
	if l := s.lines(); !strings.Contains(l[s.CursorPosition().Y], "$ here") {
		t.Errorf("%q %v", l, s.CursorPosition())
	}
	if s.Scrollback().Len() != 6 {
		t.Errorf("%d lines of history", s.Scrollback().Len())
	}
}

type viewer struct {
	pty *os.File
	cmd *exec.Cmd
	mu  sync.Mutex
	buf bytes.Buffer
}

func (v *viewer) String() string { v.mu.Lock(); defer v.mu.Unlock(); return v.buf.String() }

func view(t *testing.T, id string, cols, rows uint16) *viewer {
	t.Helper()
	v := &viewer{cmd: exec.Command(os.Args[0], "attach", id)}
	var err error
	if v.pty, err = pty.StartWithSize(v.cmd, &pty.Winsize{Cols: cols, Rows: rows}); err != nil {
		t.Fatal(err)
	}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := v.pty.Read(b)
			v.mu.Lock()
			v.buf.Write(b[:n])
			v.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { v.cmd.Process.Kill(); v.cmd.Wait(); v.pty.Close() })
	return v
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

func start(t *testing.T, name, agent string) string {
	t.Helper()
	id, err := New(name, t.TempDir(), agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Kill(id) })
	return id
}

func info(t *testing.T, id string) Info {
	t.Helper()
	i, err := Find(id)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestAttachDetach(t *testing.T) {
	id := start(t, "life", "echo auto-$((1+1))")
	until(t, "the command was typed", func() bool { return strings.Contains(info(t, id).Screen, "auto-2") })

	a := view(t, id, 100, 30)
	until(t, "the old screen arrives", func() bool { return strings.Contains(a.String(), "auto-2") })
	io.WriteString(a.pty, "stty size; cd /; echo é-$((40+2))\r")
	until(t, "output arrives", func() bool { return strings.Contains(a.String(), "30 100") && strings.Contains(a.String(), "é-42") })
	if i := info(t, id); i.Attached != 1 || i.Path != "/" {
		t.Errorf("%+v", i)
	}

	b := view(t, id, 90, 20)
	until(t, "a second window sees it", func() bool { return strings.Contains(b.String(), "é-42") })
	io.WriteString(b.pty, "stty size\r")
	until(t, "the size follows the active window", func() bool { return strings.Contains(a.String(), "20 90") })
	pty.Setsize(b.pty, &pty.Winsize{Cols: 70, Rows: 15})
	until(t, "a resize is passed on", func() bool { io.WriteString(b.pty, "stty size\r"); return strings.Contains(b.String(), "15 70") })

	a.cmd.Process.Kill() // a dropped connection
	b.pty.Write([]byte{detachKey})
	until(t, "both are gone", func() bool { return info(t, id).Attached == 0 })
	if err := b.cmd.Wait(); err != nil {
		t.Errorf("detach: %v", err)
	}

	c := view(t, id, 80, 24)
	until(t, "it is still running", func() bool { return strings.Contains(c.String(), "é-42") })
	io.WriteString(c.pty, "echo last words; exit\r")
	c.cmd.Wait()
	until(t, "the last output is shown", func() bool { return strings.Contains(c.String(), "last words\r\n") })
	until(t, "the session is gone", func() bool { _, err := Find(id); return err != nil })
	dir, _ := runDir()
	if _, err := os.Stat(filepath.Join(dir, id)); err == nil {
		t.Error("socket left behind")
	}
}

// Signals the helper ignored would be ignored by everything it starts.
func TestSignalsReachPrograms(t *testing.T) {
	id := start(t, "signals", "")
	v := view(t, id, 80, 24)
	io.WriteString(v.pty, "sh -c 'kill -HUP $$; echo hup-ignored'; echo began-$((1+1)); sleep 300\r")
	until(t, "sleep starts", func() bool { return strings.Contains(v.String(), "began-2") })
	time.Sleep(200 * time.Millisecond)
	v.pty.Write([]byte{3})
	io.WriteString(v.pty, "echo stopped-$((2+2))\r")
	until(t, "ctrl+c stops it", func() bool { return strings.Contains(v.String(), "stopped-4") })
	if strings.Contains(v.String(), "\nhup-ignored") {
		t.Error("programs ignore hang-ups")
	}
}

// A window that stops reading must not freeze the program, and must get a correct screen later.
func TestStalledViewer(t *testing.T) {
	id := start(t, "stall", "")
	conn, err := dial(id)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	send(conn, request{Op: "attach", Cols: 80, Rows: 24})
	writeFrame(conn, frameInput, []byte("head -c 9000000 /dev/zero | tr '\\0' x; echo; echo END-$((1+1))\r"))
	until(t, "the program finishes anyway", func() bool { return strings.Contains(info(t, id).Screen, "END-2") })

	conn.(*net.UnixConn).SetReadDeadline(time.Now().Add(10 * time.Second))
	s := newScreen(80, 24, func([]byte) {})
	total := 0
	for !strings.Contains(s.text(), "END-2") {
		kind, data, err := readFrame(conn)
		if err != nil {
			t.Fatal(err)
		}
		if kind == frameOutput {
			total += len(data)
			s.Write(data)
		}
	}
	if total > 5<<20 {
		t.Errorf("%d bytes were kept for a stalled window", total)
	}
}

func TestNamesAndKill(t *testing.T) {
	id := start(t, "one", "")
	two := start(t, "two", "")
	if _, err := New("one", "/", ""); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate: %v", err)
	}
	if err := Rename(two, "one"); err == nil {
		t.Error("renamed onto another")
	}
	if err := Rename(two, "three"); err != nil || info(t, two).Name != "three" {
		t.Errorf("rename: %v", err)
	}
	if _, err := New("bad", "/nope", ""); err == nil || !strings.Contains(err.Error(), "No such folder") {
		t.Errorf("bad folder: %v", err)
	}

	// A program that ignores being hung up on is killed all the same.
	v := view(t, id, 80, 24)
	io.WriteString(v.pty, "sh -c 'trap \"\" HUP TERM; echo pid=$$; while :; do sleep 1; done'\r")
	var pid int
	until(t, "the stubborn program runs", func() bool {
		_, rest, ok := strings.Cut(info(t, id).Screen, "\npid=")
		return ok && func() bool { n, _ := fmt.Sscan(rest, &pid); return n == 1 }()
	})
	if err := Kill(id); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(id); err == nil {
		t.Error("still listed")
	}
	until(t, "it is dead", func() bool { return syscall.Kill(pid, 0) != nil })

	// A socket nobody answers is cleaned up.
	dir, _ := runDir()
	stale := filepath.Join(dir, "l00000000")
	l, _ := net.ListenUnix("unix", &net.UnixAddr{Name: stale})
	l.SetUnlinkOnClose(false)
	l.Close()
	List()
	if _, err := os.Lstat(stale); err == nil {
		t.Error("stale socket kept")
	}
}

func TestUnsafeRunDir(t *testing.T) {
	base, _ := os.MkdirTemp("/tmp", "lt")
	defer os.RemoveAll(base)
	t.Setenv("LOMUS_RUN_BASE", base)
	dir := filepath.Join(base, fmt.Sprintf("lomus-%d", os.Getuid()))
	os.Symlink("/tmp", dir)
	if _, err := runDir(); err == nil {
		t.Error("followed a symlink")
	}
	os.Remove(dir)
	os.Mkdir(dir, 0o700)
	os.Chmod(dir, 0o777)
	if _, err := runDir(); err == nil {
		t.Error("accepted a folder others can write to")
	}
}
