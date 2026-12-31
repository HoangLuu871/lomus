package session

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"lomus/internal/winpty"
)

// tty is the terminal of a session, with a shell on it.
type tty struct {
	*winpty.Console
	shell string
}

func startShell(id, dir string) (*tty, error) {
	// A program can inherit being deaf to ctrl+c, and would pass it on to the shell.
	_, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
	c, err := winpty.StartShell(os.Getenv(shellVar), dir, shellEnv(id), startCols, startRows)
	if err != nil {
		return nil, err
	}
	return &tty{c, os.Getenv(shellVar)}, nil
}

func (t *tty) pid() int { return t.PID }

// wait returns when the shell has ended. The console outlives it, so that is closed too.
func (t *tty) wait() {
	_, _ = t.Wait()
	t.Close()
}

func (t *tty) resize(cols, rows int) {
	_ = t.Resize(cols, rows)
	if t.shell == "bash" {
		// Git Bash only notices a new size at the next key, and may lose that
		// key. So give it one that does nothing: letting go of Shift.
		_, _ = t.Write([]byte("\x1b[16;42;0;0;0;1_"))
	}
}

// path is the folder the shell last reported.
func (t *tty) path(reported string) string {
	if p, ok := strings.CutPrefix(reported, winpty.FolderMark); ok {
		return filepath.ToSlash(p)
	}
	u, err := url.Parse(reported)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if len(p) > 2 && p[2] == ':' {
		p = p[1:]
	}
	return p
}

// kill closes the console, which ends what runs on it, then insists.
func (t *tty) kill() {
	p, err := os.FindProcess(t.PID) // before it goes, so that the id is still its own
	select {
	case <-t.Close():
	case <-time.After(killWait):
	}
	if err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

// promptSeen says whether the shell may be ready for a command. PowerShell can
// take seconds to start, and the console prints things before that.
func promptSeen(reported string) bool { return reported != "" }

const promptWait = 15 * time.Second

// runDir holds the sockets, in the user's own folder, which Windows keeps others out of.
func runDir() (string, error) {
	base := os.Getenv("LOMUS_RUN_BASE")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".lomus")
	}
	dir := filepath.Join(base, "run")
	return dir, os.MkdirAll(dir, 0o700)
}

// background sets cmd up to outlive this program and to report on w.
func background(cmd *exec.Cmd, w *os.File) {
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Stdout = w
	// No new process group: that would make everything in the session deaf to ctrl+c.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// reportFile is where the program started by background reports.
func reportFile() *os.File { return os.Stdout }

func refused(err error) bool  { return errors.Is(err, windows.WSAECONNREFUSED) }
func wasReset(err error) bool { return errors.Is(err, windows.WSAECONNRESET) }

// watchSize sends on ch now and then, as Windows does not tell of a new size.
func watchSize(ch chan os.Signal) {
	go func() {
		for range time.Tick(250 * time.Millisecond) {
			select {
			case ch <- os.Interrupt:
			default:
			}
		}
	}()
}

// rawOutput makes the console understand escape sequences.
func rawOutput() (restore func()) {
	h := windows.Handle(os.Stdout.Fd())
	var old uint32
	if windows.GetConsoleMode(h, &old) != nil {
		return func() {}
	}
	_ = windows.SetConsoleMode(h, old|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	return func() { _ = windows.SetConsoleMode(h, old) }
}
