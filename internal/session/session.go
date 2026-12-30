// Package session keeps terminals running on a host after everyone has
// disconnected. Each session is its own small process that owns one terminal,
// remembers its screen and history, and serves clients on a Unix socket.
package session

import "regexp"

// Info describes a running session.
type Info struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PID      int    `json:"pid"` // the shell
	Path     string `json:"path"`
	Title    string `json:"title"`
	Screen   string `json:"screen"` // the visible text
	Attached int    `json:"attached"`
	Created  int64  `json:"created"` // Unix milliseconds
}

var idRe = regexp.MustCompile(`^l[0-9a-f]{8}$`)

// ValidID guards ids that go into commands and paths.
func ValidID(id string) bool { return idRe.MatchString(id) }

// complete returns how much of b ends on a boundary between characters and
// escape sequences, so a client never joins in the middle of one.
func complete(b []byte) int {
	const (
		ground = iota
		esc
		inter // ESC with intermediate bytes, such as a character set choice
		csi
		str    // OSC, DCS and the like, up to BEL or ST
		strEsc // an ESC inside one of those
	)
	state, start := ground, 0
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == 0x1b && state != str && state != strEsc {
			state, start = esc, i
			continue
		}
		switch state {
		case esc:
			switch {
			case c == '[':
				state = csi
			case c == ']' || c == 'P' || c == '_' || c == '^' || c == 'X':
				state = str
			case c >= 0x20 && c <= 0x2f:
				state = inter
			default:
				state = ground
			}
		case inter:
			if c >= 0x30 {
				state = ground
			}
		case csi:
			if c >= 0x40 && c <= 0x7e || c == 0x18 || c == 0x1a {
				state = ground
			}
		case str:
			if c == 0x07 || c == 0x18 || c == 0x1a {
				state = ground
			} else if c == 0x1b {
				state = strEsc
			}
		case strEsc:
			if c == '\\' {
				state = ground
			} else if c != 0x1b {
				state = str
			}
		}
	}
	if state != ground {
		return start
	}
	// Up to three bytes at the end may be the start of a UTF-8 character.
	for n := 1; n <= 3 && n <= len(b); n++ {
		c := b[len(b)-n]
		if c < 0x80 {
			break
		}
		if c >= 0xc0 {
			need := 2
			if c >= 0xf0 {
				need = 4
			} else if c >= 0xe0 {
				need = 3
			}
			if n < need {
				return len(b) - n
			}
			break
		}
	}
	return len(b)
}
