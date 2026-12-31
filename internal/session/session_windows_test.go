package session

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"lomus/internal/winpty"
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
	base, err := os.MkdirTemp("", "lt")
	if err != nil {
		panic(err)
	}
	os.Setenv("LOMUS_RUN_BASE", base)
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}

type viewer struct {
	*winpty.Console
	mu  sync.Mutex
	buf bytes.Buffer
}

func (v *viewer) String() string { v.mu.Lock(); defer v.mu.Unlock(); return v.buf.String() }

func view(t *testing.T, id string, cols, rows int) *viewer {
	t.Helper()
	c, err := winpty.Start([]string{os.Args[0], "attach", id}, os.TempDir(), os.Environ(), cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	v := &viewer{Console: c}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := v.Read(b)
			v.mu.Lock()
			v.buf.Write(b[:n])
			v.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { <-v.Close() })
	return v
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

func start(t *testing.T, name, agent string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := New(name, dir, agent)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Kill(id) })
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

func onScreen(t *testing.T, id, text string) {
	t.Helper()
	defer func() {
		if t.Failed() {
			t.Logf("the screen was:\n%s", info(t, id).Screen)
		}
	}()
	until(t, "the screen shows "+text, func() bool { return strings.Contains(info(t, id).Screen, text) })
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	r, _ := windows.WaitForSingleObject(h, 0)
	return r == uint32(windows.WAIT_TIMEOUT)
}

func TestAttachDetach(t *testing.T) {
	t.Parallel()
	id := start(t, "life", "echo auto-$(1+1)")
	onScreen(t, id, "auto-2")

	// The shell reports the long form of a short path, such as RUNNER~1.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(tmp, "a b é")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	a := view(t, id, 100, 30)
	until(t, "the old screen arrives", func() bool { return strings.Contains(a.String(), "auto-2") })
	io.WriteString(a, "cd '"+folder+"'; echo \"size $([Console]::WindowWidth)x$([Console]::WindowHeight) é-$(40+2)\"\r")
	until(t, "output arrives", func() bool { return strings.Contains(a.String(), "size 100x30 é-42") })
	until(t, "the folder is known", func() bool { return info(t, id).Path == filepath.ToSlash(folder) })
	if n := info(t, id).Attached; n != 1 {
		t.Errorf("%d attached", n)
	}

	<-a.Close() // a closed window
	until(t, "it is detached", func() bool { return info(t, id).Attached == 0 })
	b := view(t, id, 90, 20)
	until(t, "it is still running", func() bool { return strings.Contains(b.String(), "é-42") })
	b.Resize(70, 15)
	time.Sleep(time.Second)
	io.WriteString(b, "echo \"size $([Console]::WindowWidth)x$([Console]::WindowHeight)\"\r")
	until(t, "a resize is passed on", func() bool { return strings.Contains(info(t, id).Screen, "size 70x15") })
	io.WriteString(b, "echo last-$(3+4); exit\r")
	until(t, "the last output is shown", func() bool { return strings.Contains(b.String(), "last-7") })
	until(t, "the session is gone", func() bool { _, err := Find(id); return err != nil })
	dir, _ := runDir()
	until(t, "the socket is gone", func() bool { _, err := os.Lstat(filepath.Join(dir, id)); return err != nil })
}

func TestCtrlC(t *testing.T) {
	t.Parallel()
	id := start(t, "signals", "")
	until(t, "the prompt shows", func() bool { return info(t, id).Path != "" && strings.Contains(info(t, id).Screen, "PS ") })
	v := view(t, id, 80, 24)
	io.WriteString(v, "echo began-$(1+1); ping -n 300 127.0.0.1\r")
	onScreen(t, id, "began-2")
	time.Sleep(time.Second)
	v.Write([]byte{3})
	time.Sleep(300 * time.Millisecond)
	io.WriteString(v, "echo stopped-$(2+2)\r")
	onScreen(t, id, "stopped-4")
}

func TestNamesAndKill(t *testing.T) {
	t.Parallel()
	id := start(t, "one", "ping -n 300 127.0.0.1")
	two := start(t, "two", "")
	if _, err := New("one", "~", ""); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate: %v", err)
	}
	if err := Rename(two, "one"); err == nil {
		t.Error("renamed onto another")
	}
	if err := Rename(two, "three"); err != nil || info(t, two).Name != "three" {
		t.Errorf("rename: %v", err)
	}
	if _, err := New("bad", `C:\nope\nope`, ""); err == nil || !strings.Contains(err.Error(), "No such folder") {
		t.Errorf("bad folder: %v", err)
	}

	// What runs in the session ends with it, even if it ignores ctrl+c.
	stubborn := start(t, "stubborn", `[Console]::TreatControlCAsInput = $true; $p = Start-Process -NoNewWindow -PassThru ping '-n 300 127.0.0.1'; echo "pid=$($p.Id)."; while (1) { sleep 1 }`)
	child := 0
	defer func() {
		if i, err := Find(stubborn); t.Failed() && err == nil {
			t.Logf("the screen was:\n%s", i.Screen)
		}
	}()
	until(t, "the program runs", func() bool {
		// ping writes at the same time, so this can be in the middle of a line.
		if m := regexp.MustCompile(`pid=(\d+)\.`).FindStringSubmatch(info(t, stubborn).Screen); m != nil {
			child, _ = strconv.Atoi(m[1])
		}
		return child > 0
	})
	shell := info(t, stubborn).PID
	if !alive(shell) || !alive(child) {
		t.Fatal("not running")
	}
	for _, id := range []string{stubborn, id} {
		if err := Kill(id); err != nil {
			t.Fatal(err)
		}
		if _, err := Find(id); err == nil {
			t.Error("still listed")
		}
	}
	until(t, "they are dead", func() bool { return !alive(shell) && !alive(child) })
}

// A socket nobody answers, left by a restart, is cleaned up.
func TestStaleSocket(t *testing.T) {
	t.Parallel()
	id := start(t, "crash", "")
	dir, _ := runDir()
	helper := 0
	for _, p := range processes(t) {
		if p.pid == info(t, id).PID {
			helper = p.parent
		}
	}
	p, err := os.FindProcess(helper)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	until(t, "the socket is cleaned up", func() bool {
		_, _ = List()
		_, err := os.Lstat(filepath.Join(dir, id))
		return err != nil
	})
}

type process struct{ pid, parent int }

func processes(t *testing.T) (all []process) {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: 568}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		all = append(all, process{int(e.ProcessID), int(e.ParentProcessID)})
	}
	return all
}
