package session

import (
	"bufio"
	"bytes"
	"compress/flate"
	"io"
)

// packedMark comes before compressed output. It is a sequence terminals ignore.
const packedMark = "\x1b_lomus:packed\x1b\\"

// unpacker reads what "lomus attach --packed" prints: perhaps some text from
// the login, the mark, compressed output, and plain text again after its end.
type unpacker struct {
	in    *bufio.Reader
	flate io.Reader // while in compressed output
	done  bool
}

// Unpack undoes the compression of a packed attach.
func Unpack(r io.Reader) io.Reader { return &unpacker{in: bufio.NewReaderSize(r, 64<<10)} }

func (u *unpacker) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if u.flate != nil {
		n, err := u.flate.Read(p)
		if err == io.EOF {
			u.flate, u.done, err = nil, true, nil
		}
		if n > 0 || err != nil {
			return n, err
		}
	}
	if u.done {
		return u.in.Read(p)
	}
	if _, err := u.in.Peek(1); err != nil {
		return 0, err
	}
	b, _ := u.in.Peek(min(u.in.Buffered(), len(p)))
	switch i := bytes.IndexByte(b, packedMark[0]); {
	case i > 0:
		b = b[:i]
	case i == 0:
		if m, _ := u.in.Peek(len(packedMark)); string(m) == packedMark {
			_, _ = u.in.Discard(len(m))
			u.flate = flate.NewReader(u.in) // takes no more than its own bytes from a bufio.Reader
			return u.Read(p)
		}
		b = b[:1]
	}
	return u.in.Read(p[:len(b)])
}
