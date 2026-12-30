//go:build !windows

package hostlink

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConversation(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, "d", "sub"), 0o755)
	os.WriteFile(filepath.Join(home, "d", "f"), []byte("12345"), 0o644)
	os.Symlink("sub", filepath.Join(home, "d", "link"))
	os.Symlink("nowhere", filepath.Join(home, "d", "broken"))
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _ = Serve(inR, outW); outW.Close() }()
	c := NewClient(outR, inW)
	ctx := t.Context()

	p, l, err := c.List(ctx, "~/d")
	got := map[string]bool{}
	for _, e := range l {
		got[e.Name] = e.Dir
	}
	if err != nil || p != filepath.Join(home, "d") || len(l) != 4 || !got["sub"] || !got["link"] || got["f"] || got["broken"] {
		t.Errorf("%s %+v %v", p, l, err)
	}
	if _, _, err := c.List(ctx, "~/none"); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	if b, err := c.Read(ctx, filepath.Join(home, "d", "f"), 5); string(b) != "12345" || err != nil {
		t.Errorf("%q %v", b, err)
	}
	for _, f := range []string{"d/f", "d"} {
		if _, err := c.Read(ctx, filepath.Join(home, f), 4); !errors.Is(err, ErrTooBig) {
			t.Errorf("%s: %v", f, err)
		}
	}
	if out, err := c.Script(ctx, "printf 'a\\377b'; pwd"); out != "a\xffb"+home+"\n" || err != nil {
		t.Errorf("%q %v", out, err)
	}
	if out, err := c.Script(ctx, "echo some; echo why >&2; exit 3"); out != "some\n" || err == nil || err.Error() != "why" {
		t.Errorf("%q %v", out, err)
	}

	// A slow request holds up nothing, and stops with everything it started.
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	slow := make(chan error)
	go func() { _, err := c.Script(short, "(sleep 1; touch late) & sleep 30"); slow <- err }()
	began := time.Now()
	if out, _ := c.Script(ctx, "echo quick"); !strings.Contains(out, "quick") || time.Since(began) > 250*time.Millisecond {
		t.Errorf("%q after %s", out, time.Since(began))
	}
	if err := <-slow; !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(home, "late")); err == nil {
		t.Error("it went on running")
	}
	go outW.Close()
	if _, err := c.Script(ctx, "sleep 5"); !errors.Is(err, ErrClosed) || !c.Closed() {
		t.Error(err)
	}
}
