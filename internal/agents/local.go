package agents

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lomus/internal/session"
)

// Look finds the sessions and agents of this computer without a shell, for Windows.
func Look() (Snapshot, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{OS: "Windows", Home: filepath.ToSlash(home), Sessions: []Session{}}
	all, err := session.List()
	if err != nil {
		return Snapshot{}, err
	}
	if len(all) == 0 {
		return snap, nil
	}
	procs, children := processes()
	seen := map[int]bool{}
	for _, i := range all {
		snap.Sessions = append(snap.Sessions, describe(i, procs, children, seen))
	}
	return snap, nil
}

// windowsKind is kindOf for a Windows command line.
func windowsKind(args []string) Kind {
	if len(args) == 0 {
		return ""
	}
	plain := make([]string, len(args))
	for i, a := range args {
		a = strings.ToLower(strings.ReplaceAll(a, `\`, "/"))
		for _, ext := range []string{".exe", ".cmd", ".ps1"} {
			a = strings.TrimSuffix(a, ext)
		}
		plain[i] = a
	}
	return kindOf(plain)
}

// Watch calls changed whenever something Lomus shows about this computer's
// sessions has changed, until stop is closed or changed fails.
func Watch(stop <-chan struct{}, changed func() error) error {
	last := ""
	for {
		all, err := session.List()
		if err != nil {
			return err
		}
		now := ""
		for _, i := range all {
			now += fmt.Sprintln(i.ID, i.Name, i.Path, i.Attached, Classify(i.Title, i.Screen))
		}
		if now != last {
			if err := changed(); err != nil {
				return err
			}
			last = now
		}
		select {
		case <-stop:
			return nil
		case <-time.After(400 * time.Millisecond):
		}
	}
}
