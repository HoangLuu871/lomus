package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lomus/internal/winpty"
)

func TestShells(t *testing.T) {
	for id, c := range map[string]struct{ typed, shown string }{
		"powershell": {"echo \"is-$(40+2)-$env:LOMUS_SHELL.\"", "is-42-."},
		"cmd":        {"set /a 40+2 & echo -%OS%-%LOMUS_SHELL%", "42-Windows_NT-%LOMUS_SHELL%"},
		"bash":       {"echo is-$((40+2))-$BASH_VERSINFO-$LOMUS_SHELL.", "is-42-5-."},
	} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			found := false
			for _, s := range winpty.Shells() {
				found = found || s.ID == id
			}
			if !found {
				t.Skip("not installed")
			}
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sub := filepath.Join(dir, "a b é 100%41")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			session, err := NewWith(os.Args[0], "shell "+id, dir, "", id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = Kill(session) })
			until(t, "the prompt shows", func() bool {
				return strings.TrimSpace(info(t, session).Screen) != "" && info(t, session).Path == filepath.ToSlash(dir)
			})
			// Git Bash can lose what is typed before it shows its prompt.
			until(t, "it takes input", func() bool {
				screen := strings.TrimSpace(info(t, session).Screen)
				return strings.HasSuffix(screen, ">") || strings.HasSuffix(screen, "$")
			})
			time.Sleep(200 * time.Millisecond)
			v, err := View(session, 100, 30)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			go func() {
				b := make([]byte, 4096)
				for {
					if _, err := v.Read(b); err != nil {
						return
					}
				}
			}()
			_, _ = v.Write([]byte(c.typed + "\r"))
			onScreen(t, session, c.shown)
			_, _ = v.Write([]byte("cd \"a b é 100%41\"\r"))
			until(t, "the folder is followed", func() bool { return info(t, session).Path == filepath.ToSlash(sub) })
			_, _ = v.Write([]byte("exit\r"))
			until(t, "it ends", func() bool { _, err := Find(session); return err != nil && v.Ended() })
		})
	}
}
