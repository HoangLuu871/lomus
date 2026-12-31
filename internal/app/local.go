package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"lomus/internal/sshx"
)

// localTarget stands for this computer. It is not a valid SSH target, so it cannot clash with one.
const localTarget = "@local"

func localName() string {
	if runtime.GOOS == "darwin" {
		return "This Mac"
	}
	return "This computer"
}

// dial opens a link to a host, or to this computer.
func (a *App) dial(ctx context.Context, d *sshx.Dialer, target string) (sshx.Link, error) {
	if target == localTarget {
		if native(target) {
			return newNativeLink(sshx.NewLocal()), nil
		}
		return sshx.NewLocal(), nil
	}
	c, err := d.Dial(ctx, target)
	if err != nil {
		return nil, err // not c: a nil *Conn would make a non-nil Link
	}
	return &fastLink{Conn: c, tried: time.Now()}, nil
}

// startLocal connects to this computer. It needs no sign-in, so it
// connects by itself once it has been used: the first time installs the helper.
func (a *App) startLocal() {
	file := filepath.Join(sshx.HomeDir(), ".lomus", "bin", "lomus")
	if native(localTarget) {
		file = nativeHelperPath()
	}
	if _, err := os.Stat(file); err == nil {
		go func() { _ = a.Connect(localTarget) }()
	}
}

var shellSpecial = regexp.MustCompile(`[^A-Za-z0-9_@%+=:,./\p{L}\p{N}-]`)

// typedPaths writes paths as a terminal does when files are dropped on it.
func typedPaths(paths []string) []string {
	if native(localTarget) {
		return nativeTypedPaths(paths)
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = shellSpecial.ReplaceAllString(p, `\$0`)
	}
	return out
}
