// Package winpty runs programs on a Windows pseudo console.
package winpty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Console is a program running on its own pseudo console.
type Console struct {
	PID     int
	process windows.Handle
	in, out *os.File

	mu     sync.Mutex
	pc     windows.Handle
	closed bool
	once   sync.Once
	gone   chan struct{} // closed once the pseudo console is
}

// Start runs args in dir with only the environment env.
func Start(args []string, dir string, env []string, cols, rows int) (_ *Console, err error) {
	path, err := exec.LookPath(args[0])
	if err != nil {
		return nil, err
	}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(inR) // the pseudo console keeps its own copies
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		windows.CloseHandle(inW)
		return nil, err
	}
	defer windows.CloseHandle(outW)
	c := &Console{in: os.NewFile(uintptr(inW), "input"), out: os.NewFile(uintptr(outR), "output"), gone: make(chan struct{})}
	defer func() {
		if err != nil {
			c.in.Close()
			c.out.Close()
		}
	}()
	if err := windows.CreatePseudoConsole(size(cols, rows), inR, outW, 0, &c.pc); err != nil {
		return nil, fmt.Errorf("this Windows cannot run terminals for other programs (it needs Windows 10 1809 or later): %w", err)
	}
	defer func() {
		if err != nil {
			windows.ClosePseudoConsole(c.pc)
		}
	}()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// The attribute is the handle itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.pc)), unsafe.Sizeof(c.pc)); err != nil {
		return nil, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES // none, or it would get ours when those are redirected
	exe, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return nil, err
	}
	folder, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	block, err := envBlock(env)
	if err != nil {
		return nil, err
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(exe, line, nil, nil, false, windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		&block[0], folder, &si.StartupInfo, &pi); err != nil {
		return nil, fmt.Errorf("could not start %s: %w", path, err)
	}
	windows.CloseHandle(pi.Thread)
	c.process, c.PID = pi.Process, int(pi.ProcessId)
	return c, nil
}

func size(cols, rows int) windows.Coord { return windows.Coord{X: int16(cols), Y: int16(rows)} }

// envBlock writes env the way Windows wants it. If a name is there twice the
// last one counts, as in os/exec; Windows itself would take the first.
func envBlock(env []string) ([]uint16, error) {
	last := map[string]int{}
	name := func(kv string) string {
		if i := strings.Index(kv[min(1, len(kv)):], "="); i >= 0 { // some names start with "="
			kv = kv[:i+1]
		}
		return strings.ToUpper(kv)
	}
	for i, kv := range env {
		last[name(kv)] = i
	}
	var b []uint16
	for i, kv := range env {
		if last[name(kv)] != i {
			continue
		}
		if strings.ContainsRune(kv, 0) {
			return nil, errors.New("bad environment")
		}
		u, err := windows.UTF16FromString(kv) // ends in a zero
		if err != nil {
			return nil, err
		}
		b = append(b, u...)
	}
	return append(b, 0, 0), nil
}

// Read returns output. It ends some time after Close.
func (c *Console) Read(b []byte) (int, error) { return c.out.Read(b) }

// Write types into the console.
func (c *Console) Write(b []byte) (int, error) { return c.in.Write(b) }

// Resize changes the size of the console.
func (c *Console) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(c.pc, size(cols, rows))
}

// Close closes the console as closing its window would, which ends the
// programs on it. Its output must still be read meanwhile, or it may hang.
// The channel is closed when it is done.
func (c *Console) Close() <-chan struct{} {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		go func() {
			windows.ClosePseudoConsole(c.pc)
			c.in.Close()
			close(c.gone)
		}()
	})
	return c.gone
}

// Wait waits for the program itself to end, and must be called once.
func (c *Console) Wait() (code uint32, err error) {
	defer windows.CloseHandle(c.process)
	if _, err := windows.WaitForSingleObject(c.process, windows.INFINITE); err != nil {
		return 0, err
	}
	err = windows.GetExitCodeProcess(c.process, &code)
	return code, err
}

// StartShell runs one of Shells, or PowerShell if id is empty.
func StartShell(id, dir string, env []string, cols, rows int) (*Console, error) {
	args, more, err := shell(id)
	if err != nil {
		return nil, err
	}
	return Start(args, dir, append(env, more...), cols, rows)
}

// Shells tell the terminal which folder they are in, with escape sequence 7:
// Windows itself does not know it for PowerShell. FolderMark comes before a
// path as it is; PowerShell sends a file: address.
const FolderMark = "lomus:"

func shell(id string) (args, env []string, err error) {
	switch id {
	case "", "powershell":
		exe := "powershell.exe"
		if p, err := exec.LookPath("pwsh.exe"); err == nil { // the newer one
			exe = p
		}
		return []string{exe, "-NoLogo", "-NoExit", "-Command", reportFolder}, nil, nil
	case "cmd":
		prompt := os.Getenv("PROMPT")
		if prompt == "" {
			prompt = "$P$G"
		}
		return []string{"cmd.exe"}, []string{"PROMPT=$E]7;" + FolderMark + "$P$E\\" + prompt}, nil
	case "bash":
		bash := gitBash()
		if bash == "" {
			return nil, nil, errors.New("Git Bash is not installed") //nolint:staticcheck // shown to people as is
		}
		return []string{bash, "--login", "-i"}, []string{"CHERE_INVOKING=1", // stay in the folder
			"PROMPT_COMMAND=printf '\\033]7;" + FolderMark + "%s\\007' \"$(pwd -W)\""}, nil
	}
	return nil, nil, fmt.Errorf("unknown shell %q", id)
}

// reportFolder makes the prompt tell the terminal which folder it is in, since
// PowerShell keeps that to itself. It runs after the user's profile and shows
// the prompt from there. It has no double quotes, which would need escaping.
const reportFolder = `$global:__lomusPrompt = $function:prompt; ` +
	`function global:prompt { $p = & $global:__lomusPrompt; $l = $ExecutionContext.SessionState.Path.CurrentFileSystemLocation.ProviderPath; ` +
	`[string]::Join('', @([char]27, ']7;file:///', [uri]::EscapeDataString($l.Replace('\', '/')).Replace('%2F', '/').Replace('%3A', ':'), [char]7)) + ($p -join ' ') }`
