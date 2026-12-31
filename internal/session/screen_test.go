package session

import (
	"fmt"
	"strings"
	"testing"
)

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
