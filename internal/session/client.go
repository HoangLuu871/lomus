//go:build unix

package session

import (
	"bufio"
	"cmp"
	"compress/flate"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"
)

const askTimeout = 5 * time.Second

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

// List returns the running sessions, oldest first.
func List() ([]Info, error) {
	dir, err := runDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []Info{}
	for _, e := range entries {
		if !ValidID(e.Name()) {
			continue
		}
		wg.Go(func() {
			i, err := ask(e.Name(), request{Op: "info"}, askTimeout)
			if errors.Is(err, syscall.ECONNREFUSED) { // left behind by a crash or reboot
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
			if err == nil {
				mu.Lock()
				out = append(out, i)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b Info) int { return cmp.Or(cmp.Compare(a.Created, b.Created), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

func dial(id string) (net.Conn, error) {
	dir, err := runDir()
	if err != nil {
		return nil, err
	}
	if !ValidID(id) {
		return nil, errors.New("bad session id")
	}
	return net.Dial("unix", filepath.Join(dir, id))
}

func send(conn net.Conn, req request) error { return json.NewEncoder(conn).Encode(req) }

func ask(id string, req request, timeout time.Duration) (i Info, err error) {
	conn, err := dial(id)
	if err != nil {
		return i, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := send(conn, req); err != nil {
		return i, err
	}
	return i, json.NewDecoder(conn).Decode(&i)
}

// Find looks a session up by id or name.
func Find(key string) (Info, error) {
	all, err := List()
	if err != nil {
		return Info{}, err
	}
	for _, i := range all {
		if i.ID == key || i.Name == key {
			return i, nil
		}
	}
	return Info{}, fmt.Errorf("no session called %q", key)
}

func free(name, except string) error {
	all, err := List()
	if err != nil {
		return err
	}
	for _, i := range all {
		if i.Name == name && i.ID != except {
			return fmt.Errorf("duplicate session: %s", name)
		}
	}
	return nil
}

// New starts a session in the background and returns its id.
func New(name, dir, agent string) (string, error) {
	if name == "" {
		return "", errors.New("a session needs a name")
	}
	if err := free(name, ""); err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	if dir == "" || dir == "~" {
		dir = home
	} else if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		dir = filepath.Join(home, rest)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("No such folder: %s", dir) //nolint:staticcheck // shown to people as is
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	id := "l" + hex.EncodeToString(b)
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer r.Close()
	cmd := exec.Command(self, "serve", id, name, dir, agent)
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return "", err
	}
	msg, _ := io.ReadAll(r)
	if string(msg) != "ok" {
		return "", errors.New(cmp.Or(string(msg), "the session could not start"))
	}
	return id, nil
}

// Rename changes a session's name.
func Rename(id, name string) error {
	if err := free(name, id); err != nil {
		return err
	}
	_, err := ask(id, request{Op: "rename", Name: name}, askTimeout)
	return err
}

// Kill ends a session and what runs in it.
func Kill(id string) error {
	_, err := ask(id, request{Op: "kill"}, killWait+askTimeout)
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		err = nil // it was gone before it could answer
	}
	return err
}

const detachKey = 0x1d // ctrl+]

// Attach connects this terminal to a session until it ends or the terminal
// closes. withKey lets ctrl+] detach, for people using it by hand. packed
// compresses the output, for Unpack: full-screen programs send the whole screen
// for every step of the mouse wheel, more than a slow link can carry.
func Attach(id string, withKey, packed bool) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("attach needs a terminal")
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	conn, err := dial(id)
	if err != nil {
		return errors.New("this session has ended")
	}
	defer conn.Close()
	cols, rows, err := term.GetSize(fd)
	if err != nil {
		return err
	}
	if err := send(conn, request{Op: "attach", Cols: cols, Rows: rows}); err != nil {
		return err
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() {
		// Undo what the program may have switched on, then give the terminal back.
		fmt.Print("\x1b[?1049l\x1b[?1l\x1b[?66l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1006l\x1b[?2004l\x1b[?25h\x1b[0 q\x1b[0m\r\n")
		_ = term.Restore(fd, old)
	}()

	out, flush := io.Writer(os.Stdout), func() error { return nil }
	if packed {
		if _, err := os.Stdout.WriteString(packedMark); err != nil {
			return err
		}
		z, err := flate.NewWriter(os.Stdout, flate.DefaultCompression)
		if err != nil {
			return err
		}
		defer z.Close() // before the plain text above
		out, flush = z, z.Flush
	}

	var mu sync.Mutex
	frame := func(kind byte, b []byte) error {
		mu.Lock()
		defer mu.Unlock()
		return writeFrame(conn, kind, b)
	}
	go func() {
		for range resized {
			if c, r, err := term.GetSize(fd); err == nil {
				b := binary.BigEndian.AppendUint16(nil, uint16(c))
				_ = frame(frameResize, binary.BigEndian.AppendUint16(b, uint16(r)))
			}
		}
	}()
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := os.Stdin.Read(buf)
			b := buf[:n]
			at := -1
			if withKey {
				at = slices.Index(b, detachKey)
			}
			if at >= 0 {
				b = b[:at]
			}
			if len(b) > 0 && frame(frameInput, b) != nil || err != nil || at >= 0 {
				conn.Close()
				return
			}
		}
	}()
	in := bufio.NewReaderSize(conn, 64<<10)
	for {
		kind, data, err := readFrame(in)
		if err != nil || kind == frameExit {
			return nil
		}
		if kind == frameOutput {
			if _, err := out.Write(data); err != nil {
				return nil
			}
			if in.Buffered() == 0 && flush() != nil {
				return nil
			}
		}
	}
}
