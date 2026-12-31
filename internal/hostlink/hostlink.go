// Package hostlink is a conversation between Lomus and its helper on a host,
// over one SSH channel that stays open. Each request takes a single round
// trip, where SFTP or a new channel would take several.
package hostlink

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Entry is one item in a folder.
type Entry struct {
	Name     string `json:"name"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"` // unix seconds
}

type request struct {
	ID     int    `json:"id"`
	List   string `json:"list,omitempty"`   // a folder to list
	Read   string `json:"read,omitempty"`   // a file to read
	Max    int64  `json:"max,omitempty"`    // the largest file Read returns
	Script string `json:"script,omitempty"` // for sh
	Cancel bool   `json:"cancel,omitempty"` // stop the script with this id
}

type reply struct {
	ID      int     `json:"id"`
	Error   string  `json:"error,omitempty"`
	Kind    string  `json:"kind,omitempty"` // of error: "missing", "denied" or "big"
	Path    string  `json:"path,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
	Data    []byte  `json:"data,omitempty"`
}

// ErrTooBig says a file is over the limit given to Read, or not a regular file.
var ErrTooBig = errors.New("not a small file")

// ErrClosed says the conversation is over; the request may not have been seen.
var ErrClosed = errors.New("the helper went away")

// Serve answers requests until in ends.
func Serve(in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	running := map[int]context.CancelFunc{}
	dec := json.NewDecoder(bufio.NewReader(in))
	for {
		var q request
		if err := dec.Decode(&q); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		mu.Lock()
		if q.Cancel {
			if f := running[q.ID]; f != nil {
				f()
			}
			mu.Unlock()
			continue
		}
		qctx, cancel := context.WithCancel(ctx)
		running[q.ID] = cancel
		mu.Unlock()
		go func() {
			r := answer(qctx, q)
			r.ID = q.ID
			cancel()
			mu.Lock()
			defer mu.Unlock()
			delete(running, q.ID)
			_ = enc.Encode(r)
		}()
	}
}

func answer(ctx context.Context, q request) reply {
	switch {
	case q.List != "":
		return list(q.List)
	case q.Read != "":
		return read(q.Read, q.Max)
	}
	return script(ctx, q.Script)
}

func failed(err error) reply {
	r := reply{Error: err.Error()}
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.Kind = "missing"
	case errors.Is(err, os.ErrPermission):
		r.Kind = "denied"
	}
	return r
}

func expand(p string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") {
		p = filepath.Join(home, p[2:])
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(home, p)
	}
	return p, nil
}

func list(dir string) reply {
	dir, err := expand(dir)
	if err != nil {
		return failed(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil { // as SFTP does
		return failed(err)
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return failed(err)
	}
	r := reply{Path: filepath.ToSlash(dir), Entries: make([]Entry, 0, len(items))}
	for _, it := range items {
		fi, err := os.Stat(filepath.Join(dir, it.Name())) // follows links
		if err != nil {
			if fi, err = it.Info(); err != nil {
				continue // deleted meanwhile
			}
		}
		r.Entries = append(r.Entries, Entry{it.Name(), fi.IsDir(), fi.Size(), fi.ModTime().Unix()})
	}
	return r
}

func read(p string, most int64) reply {
	fi, err := os.Stat(p) // before opening: a pipe would block
	if err != nil {
		return failed(err)
	}
	if !fi.Mode().IsRegular() || fi.Size() > most {
		return reply{Error: ErrTooBig.Error(), Kind: "big"}
	}
	f, err := os.Open(p)
	if err != nil {
		return failed(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil {
		return failed(err)
	}
	if int64(len(b)) > most { // it is growing, or in /proc
		return reply{Error: ErrTooBig.Error(), Kind: "big"}
	}
	return reply{Data: b}
}

func script(ctx context.Context, text string) reply {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-s")
	cmd.Dir, _ = os.UserHomeDir()
	ownGroup(cmd)
	cmd.WaitDelay = time.Second // a program left behind may still hold the output open
	var out, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(text), &out, &stderr
	err := cmd.Run()
	r := reply{Data: out.Bytes()}
	// A script may end without reading all of itself.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) && !errors.Is(err, syscall.EPIPE) {
		r.Error, _, _ = strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if r.Error == "" {
			r.Error = err.Error()
		}
	}
	return r
}

// Client is Lomus' side.
type Client struct {
	mu      sync.Mutex
	out     io.WriteCloser
	next    int
	waiting map[int]chan reply
	closed  bool
}

// NewClient talks to a Serve that reads from out and writes to in.
func NewClient(in io.Reader, out io.WriteCloser) *Client {
	c := &Client{out: out, waiting: map[int]chan reply{}}
	go func() {
		dec := json.NewDecoder(in)
		for {
			var r reply
			if dec.Decode(&r) != nil {
				break
			}
			c.mu.Lock()
			if ch := c.waiting[r.ID]; ch != nil {
				delete(c.waiting, r.ID)
				ch <- r
			}
			c.mu.Unlock()
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.closed = true
		for id, ch := range c.waiting {
			delete(c.waiting, id)
			close(ch)
		}
		c.out.Close()
	}()
	return c
}

// Closed reports whether the conversation is over.
func (c *Client) Closed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *Client) send(q request) error {
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = c.out.Write(append(b, '\n'))
	return err
}

func (c *Client) ask(ctx context.Context, q request) (reply, error) {
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return reply{}, ErrClosed
	}
	c.next++
	q.ID = c.next
	c.waiting[q.ID] = ch
	err := c.send(q)
	if err != nil {
		delete(c.waiting, q.ID)
	}
	c.mu.Unlock()
	if err != nil {
		return reply{}, ErrClosed
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return reply{}, ErrClosed
		}
		switch r.Kind {
		case "missing":
			return r, os.ErrNotExist
		case "denied":
			return r, os.ErrPermission
		case "big":
			return r, ErrTooBig
		}
		if r.Error != "" {
			return r, errors.New(r.Error)
		}
		return r, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiting, q.ID)
		if !c.closed {
			_ = c.send(request{ID: q.ID, Cancel: true})
		}
		c.mu.Unlock()
		return reply{}, ctx.Err()
	}
}

// List returns a folder's real path and what is in it.
func (c *Client) List(ctx context.Context, dir string) (string, []Entry, error) {
	r, err := c.ask(ctx, request{List: dir})
	return r.Path, r.Entries, err
}

// Read returns a file of at most limit bytes.
func (c *Client) Read(ctx context.Context, file string, limit int64) ([]byte, error) {
	r, err := c.ask(ctx, request{Read: file, Max: limit})
	return r.Data, err
}

// Script runs a POSIX sh script and returns what it printed.
func (c *Client) Script(ctx context.Context, text string) (string, error) {
	r, err := c.ask(ctx, request{Script: text})
	return string(r.Data), err
}
