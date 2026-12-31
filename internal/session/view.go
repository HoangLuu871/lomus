package session

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
)

// Viewer is a window on a session of this computer, for a program that draws
// the terminal itself.
type Viewer struct {
	conn  net.Conn
	in    *bufio.Reader
	rest  []byte
	ended atomic.Bool
	mu    sync.Mutex // for writing
}

// View opens a session at the given size.
func View(id string, cols, rows int) (*Viewer, error) {
	conn, err := dial(id)
	if err != nil {
		return nil, errors.New("this session has ended")
	}
	if err := send(conn, request{Op: "attach", Cols: cols, Rows: rows}); err != nil {
		conn.Close()
		return nil, err
	}
	return &Viewer{conn: conn, in: bufio.NewReaderSize(conn, 64<<10)}, nil
}

// Read returns output, until the session ends or Close.
func (v *Viewer) Read(b []byte) (int, error) {
	for len(v.rest) == 0 {
		kind, data, err := readFrame(v.in)
		if err != nil {
			return 0, err
		}
		switch kind {
		case frameExit:
			v.ended.Store(true)
			return 0, io.EOF
		case frameOutput:
			v.rest = data
		}
	}
	n := copy(b, v.rest)
	v.rest = v.rest[n:]
	return n, nil
}

// Ended says whether the output stopped because the session did.
func (v *Viewer) Ended() bool { return v.ended.Load() }

// Write types into the session.
func (v *Viewer) Write(b []byte) (int, error) { return len(b), v.frame(frameInput, b) }

// Resize changes the size of the terminal.
func (v *Viewer) Resize(cols, rows int) error {
	b := binary.BigEndian.AppendUint16(nil, uint16(cols))
	return v.frame(frameResize, binary.BigEndian.AppendUint16(b, uint16(rows)))
}

func (v *Viewer) frame(kind byte, b []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return writeFrame(v.conn, kind, b)
}

// Close leaves the session running.
func (v *Viewer) Close() error { return v.conn.Close() }
