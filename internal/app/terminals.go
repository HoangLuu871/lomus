package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"lomus/internal/agents"
	"lomus/internal/session"
	"lomus/internal/sshx"
)

// maxUnacked bounds output the window has not drawn yet, so a flood such as
// "cat hugefile" slows the remote program instead of filling memory.
const maxUnacked = 1 << 20

// Output reaches the window at most this often, in pieces of about this size.
const (
	pieceEvery = 8 * time.Millisecond
	maxPiece   = 128 << 10
)

type term struct {
	session sshx.PTY
	in      io.WriteCloser

	mu      sync.Mutex
	cond    *sync.Cond
	unacked int
	closed  bool // by the user
}

// TermData is one piece of terminal output. Seq lets the window keep pieces in order.
type TermData struct {
	ID   string `json:"id"`
	Seq  int    `json:"seq"`
	Data string `json:"data"` // base64
}

// TermExit reports the end of a terminal. Lost means the connection dropped.
// Failed means the command went wrong, rather than the session having ended.
type TermExit struct {
	ID     string `json:"id"`
	Seq    int    `json:"seq"`
	Lost   bool   `json:"lost"`
	Failed bool   `json:"failed"`
}

// OpenTerminal attaches to a session, or opens a plain shell if session is
// empty. The window picks id, so that it can listen before output arrives.
func (a *App) OpenTerminal(id, target, sessionID string, cols, rows int) error {
	conn, err := a.live(target)
	if err != nil {
		return err
	}
	cmd, packed := "", false
	if sessionID != "" {
		if !session.ValidID(sessionID) {
			return errors.New("bad session id")
		}
		// Every shell passes this single-quoted text through unchanged.
		how := "--app"
		if packed = target != localTarget; packed {
			how = "--packed"
		}
		cmd = `sh -c 'exec ` + agents.Helper + ` attach ` + how + ` ` + sessionID + `'`
		if native(target) {
			cmd = sessionID
		}
	}
	s, in, out, err := conn.OpenPTY(cmd, max(cols, 2), max(rows, 2))
	if err != nil {
		return err
	}
	if packed {
		out = session.Unpack(out)
	}
	t := &term{session: s, in: in}
	t.cond = sync.NewCond(&t.mu)
	a.termMu.Lock()
	if a.terms[id] != nil {
		a.termMu.Unlock()
		s.Close()
		return fmt.Errorf("terminal %s is already open", id)
	}
	a.terms[id] = t
	a.termMu.Unlock()
	go a.pump(id, t, out)
	a.refresh(target)
	return nil
}

// gather passes on output that comes after a pause at once, and collects what
// follows, since each piece costs the window more than its bytes do.
func gather(out io.Reader, pass func([]byte)) {
	pieces := make(chan []byte, 16)
	go func() {
		defer close(pieces)
		for {
			buf := make([]byte, 32<<10)
			n, err := out.Read(buf)
			if n > 0 {
				pieces <- buf[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	var last time.Time
	for b := range pieces {
		pause := time.After(pieceEvery - time.Since(last))
	more:
		for len(b) < maxPiece {
			select {
			case next, ok := <-pieces:
				if !ok {
					break more
				}
				b = append(b, next...)
			case <-pause:
				break more
			}
		}
		pass(b)
		last = time.Now()
	}
}

func (a *App) pump(id string, t *term, out io.Reader) {
	seq := 0
	gather(out, func(b []byte) {
		t.mu.Lock()
		for t.unacked > maxUnacked && !t.closed {
			t.cond.Wait()
		}
		t.unacked += len(b)
		t.mu.Unlock()
		a.emit("term:data", TermData{ID: id, Seq: seq, Data: base64.StdEncoding.EncodeToString(b)})
		seq++
	})
	// A program that ends sends an exit status; a dropped link does not.
	var missing *ssh.ExitMissingError
	err := t.session.Wait()
	lost := errors.As(err, &missing)
	t.session.Close()
	a.termMu.Lock()
	delete(a.terms, id)
	a.termMu.Unlock()
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if !closed {
		a.emit("term:exit", TermExit{ID: id, Seq: seq, Lost: lost, Failed: err != nil && !lost})
	}
}

func (a *App) term(id string) *term {
	a.termMu.Lock()
	defer a.termMu.Unlock()
	return a.terms[id]
}

// WriteTerminal sends typed text. The window sends one call at a time to keep order.
func (a *App) WriteTerminal(id, data string) error {
	t := a.term(id)
	if t == nil {
		return errors.New("this terminal is closed")
	}
	_, err := io.WriteString(t.in, data)
	return err
}

// AckTerminal says n bytes have been drawn.
func (a *App) AckTerminal(id string, n int) {
	if t := a.term(id); t != nil {
		t.mu.Lock()
		t.unacked -= n
		t.cond.Broadcast()
		t.mu.Unlock()
	}
}

// ResizeTerminal tells the host about a new size.
func (a *App) ResizeTerminal(id string, cols, rows int) {
	if t := a.term(id); t != nil && cols > 1 && rows > 1 {
		_ = t.session.WindowChange(rows, cols)
	}
}

// CloseTerminal detaches. A session keeps running.
func (a *App) CloseTerminal(id string) {
	if t := a.term(id); t != nil {
		t.mu.Lock()
		t.closed = true
		t.cond.Broadcast()
		t.mu.Unlock()
		t.session.Close()
	}
}
