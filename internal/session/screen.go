//go:build unix

package session

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const historyLines = 2000 // per session; a line can take 20 KB in memory

// Modes a program sets that a newly attached terminal must be told about.
var replayed = []int{1, 9, 66, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 1016, 2004}

// screen is what the session's terminal currently shows. It is not safe for concurrent use.
type screen struct {
	*cvt.Emulator
	modes map[int]bool
	title string
	cwd   string   // as reported by the shell
	style string   // cursor shape, if the program chose one
	main  []string // the normal screen, while a full-screen program covers it
	curX  int
	curY  int
}

func newScreen(cols, rows int, reply func([]byte)) *screen {
	s := &screen{Emulator: cvt.NewEmulator(cols, rows), modes: map[int]bool{}}
	s.SetScrollbackSize(historyLines)
	set := func(m ansi.Mode, on bool) {
		if d, ok := m.(ansi.DECMode); ok && slices.Contains(replayed, int(d)) {
			s.modes[int(d)] = on
		}
	}
	s.SetCallbacks(cvt.Callbacks{
		Title:            func(t string) { s.title = t },
		WorkingDirectory: func(d string) { s.cwd = d },
		EnableMode:       func(m ansi.Mode) { set(m, true) },
		DisableMode:      func(m ansi.Mode) { set(m, false) },
		CursorStyle: func(c cvt.CursorStyle, blink bool) {
			n := int(c)*2 + 2
			if blink {
				n--
			}
			s.style = fmt.Sprintf("\x1b[%d q", n)
		},
	})
	s.RegisterCsiHandler(ansi.Command('?', 0, 'h'), func(p ansi.Params) bool {
		p.ForEach(0, func(_, n int, _ bool) {
			if (n == 47 || n == 1047 || n == 1049) && !s.IsAltScreen() {
				s.main = s.lines()
				s.curX, s.curY = s.CursorPosition().X, s.CursorPosition().Y
			}
		})
		return false // carry on with the normal handling
	})
	// Claim only what Lomus' own terminal can do, or a program started while
	// nobody watches would use features that the window later lacks.
	s.RegisterCsiHandler(ansi.Command('?', 0, 'u'), func(ansi.Params) bool { return true })
	s.RegisterApcHandler(func([]byte) bool { return true })
	s.RegisterCsiHandler('c', func(p ansi.Params) bool { reply([]byte("\x1b[?1;2c")); return true })
	s.RegisterEscHandler('c', func() bool { clear(s.modes); s.style = ""; return false })
	// The emulator answers queries such as "where is the cursor". Its pipe
	// has no buffer, so it must always be read or Write would hang.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.Read(buf)
			if n > 0 {
				reply(slices.Clone(buf[:n]))
			}
			if err != nil && err != io.ErrShortBuffer {
				return
			}
		}
	}()
	return s
}

func (s *screen) lines() []string {
	out := make([]string, s.Height())
	for y := range out {
		line := make(uv.Line, 0, s.Width())
		for x := range s.Width() {
			if c := s.CellAt(x, y); c != nil {
				line = append(line, *c)
			}
		}
		// Trailing blanks would be copied with the text, and wrap when the window narrows.
		for len(line) > 0 && (line[len(line)-1].IsZero() || line[len(line)-1].Equal(&uv.EmptyCell)) {
			line = line[:len(line)-1]
		}
		out[y] = line.Render()
	}
	return out
}

// text is the visible screen without colours.
func (s *screen) text() string { return s.String() }

// replay returns output that makes any terminal of the same size look like this one.
func (s *screen) replay() []byte {
	var b strings.Builder
	b.WriteString("\x1b[?1049l\x1b[0m\x1b[r\x1b[H\x1b[2J\x1b[3J\x1b[?7h")
	for _, l := range s.Scrollback().Lines() {
		b.WriteString(l.Render() + "\x1b[0m\r\n")
	}
	draw := func(lines []string, x, y int) {
		b.WriteString("\x1b[?7l") // a full last line must not scroll
		for i, l := range lines {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(l + "\x1b[0m")
		}
		fmt.Fprintf(&b, "\x1b[?7h\x1b[%d;%dH", y+1, x+1)
	}
	if s.IsAltScreen() {
		draw(s.main, s.curX, s.curY)
		b.WriteString("\x1b[?1049h\x1b[H\x1b[2J")
	}
	p := s.CursorPosition()
	draw(s.lines(), p.X, p.Y)
	for _, m := range replayed {
		if on, known := s.modes[m]; known {
			fmt.Fprintf(&b, "\x1b[?%d%c", m, map[bool]rune{true: 'h', false: 'l'}[on])
		}
	}
	b.WriteString(s.style)
	fmt.Fprintf(&b, "\x1b[?25%c", map[bool]rune{true: 'l', false: 'h'}[s.CursorHidden()])
	return []byte(b.String())
}
