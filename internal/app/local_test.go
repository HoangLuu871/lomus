//go:build !windows

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Everything here stays inside temporary folders, away from the user's own sessions.
func TestThisComputer(t *testing.T) {
	home := must[string](t)(filepath.EvalSymlinks(t.TempDir()))
	run := must[string](t)(os.MkdirTemp("/tmp", "ll"))
	t.Cleanup(func() { os.RemoveAll(run) })
	t.Setenv("HOME", home)
	t.Setenv("LOMUS_RUN_BASE", run)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("LEAK_TEST", "leaked")
	project := filepath.Join(home, "my project")
	ok(t, os.MkdirAll(project, 0o755))

	r := &rig{t: t, dir: home, out: map[string]*bytes.Buffer{}, exits: map[string]TermExit{}}
	r.App = New(filepath.Join(home, "cfg"), filepath.Join(home, "none"), r.onEvent)
	t.Cleanup(r.shutdown)
	if h := r.Hosts(); len(h) != 1 || !h[0].Local {
		t.Fatalf("%+v", h)
	}
	ok(t, r.Connect(localTarget))
	if e := r.view(localTarget).Error; e != "" {
		t.Fatal(e)
	}
	id := must[string](t)(r.NewSession(localTarget, "here", project, ""))
	t.Cleanup(func() { _ = r.KillSession(localTarget, id) })
	ok(t, r.OpenTerminal("t", localTarget, id, 80, 24))
	ok(t, r.WriteTerminal("t", "echo \"[$LEAK_TEST]\" $((40+2)) $(stty size); pwd > where\r"))
	r.until("it answers", func() bool { return strings.Contains(r.screen("t"), "[] 42 24 80") })
	r.until("it is in the folder", func() bool { b, _ := os.ReadFile(filepath.Join(project, "where")); return string(b) == project+"\n" })
	r.until("it is listed", func() bool {
		s := r.view(localTarget).Snap.Sessions
		return len(s) == 1 && s[0].Name == "here" && s[0].Path == project
	})
	if l := must[*Listing](t)(r.ListFiles(localTarget, "~/my project")); len(l.Entries) != 1 || l.Path != project {
		t.Errorf("%+v", l)
	}
	if s := r.SuggestFolders(localTarget, "~/my"); !reflect.DeepEqual(s, []string{"~/my project"}) {
		t.Errorf("%q", s)
	}
	if p := must[[]string](t)(r.UploadLocal(localTarget, "", []string{"/a b/é(1).png"})); p[0] != `/a\ b/é\(1\).png` {
		t.Errorf("%q", p)
	}

	// Disconnecting loses the terminal, not the session.
	ok(t, r.OpenTerminal("plain", localTarget, "", 80, 24))
	r.Disconnect(localTarget)
	r.until("terminals are lost", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.exits["t"].Lost && r.exits["plain"].Lost
	})
	ok(t, r.Connect(localTarget))
	r.until("the session is still there", func() bool { return len(r.view(localTarget).Snap.Sessions) == 1 })
	ok(t, r.OpenTerminal("t2", localTarget, id, 80, 24))
	r.until("its screen is back", func() bool { return strings.Contains(r.screen("t2"), "[] 42 24 80") })
	ok(t, r.WriteTerminal("t2", "exit\r"))
	r.until("it ends", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		e, done := r.exits["t2"]
		return done && !e.Lost && !e.Failed
	})
	time.Sleep(100 * time.Millisecond)
}
