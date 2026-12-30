//go:build unix

package session

import (
	"bytes"
	"compress/flate"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestUnpack(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("hello \x1b[1mthere\r\n" + packedMark)
	z, _ := flate.NewWriter(&b, flate.DefaultCompression)
	_, _ = z.Write([]byte("first "))
	_ = z.Flush()
	cut := b.Len()
	_, _ = z.Write([]byte(strings.Repeat("again ", 20000)))
	_ = z.Close()
	b.WriteString("\x1b[0mbye")
	want := "hello \x1b[1mthere\r\nfirst " + strings.Repeat("again ", 20000) + "\x1b[0mbye"
	for name, r := range map[string]io.Reader{"whole": bytes.NewReader(b.Bytes()), "bytes": iotest.OneByteReader(bytes.NewReader(b.Bytes()))} {
		if got, err := io.ReadAll(Unpack(r)); err != nil || string(got) != want {
			t.Errorf("%s: got %d bytes, want %d (%v)", name, len(got), len(want), err)
		}
	}
	// What was flushed must be readable before anything more arrives, and after a drop.
	r, w := io.Pipe()
	go func() { _, _ = w.Write(b.Bytes()[:cut]) }()
	u, got := Unpack(r), ""
	for p := make([]byte, 100); !strings.HasSuffix(got, "first "); {
		n, err := u.Read(p)
		if err != nil {
			t.Fatal(err)
		}
		got += string(p[:n])
	}
	w.Close()
	if _, err := io.ReadAll(u); err == nil {
		t.Error("a cut stream ended without an error")
	}
	if got, err := io.ReadAll(Unpack(strings.NewReader("this session has ended\x1b"))); err != nil || string(got) != "this session has ended\x1b" {
		t.Errorf("plain: %q %v", got, err)
	}
}
