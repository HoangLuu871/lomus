package app

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lomus/internal/agents"
	"lomus/internal/helper"
)

// Everything here stays inside temporary folders, away from the user's own sessions.
func TestThisComputer(t *testing.T) {
	if _, err := helper.For("Windows amd64"); err != nil {
		t.Skip(err)
	}
	home := must[string](t)(filepath.EvalSymlinks(t.TempDir()))
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOMUS_RUN_BASE", must[string](t)(os.MkdirTemp("", "ll")))
	t.Cleanup(func() { os.RemoveAll(os.Getenv("LOMUS_RUN_BASE")) })
	project := filepath.ToSlash(filepath.Join(home, "my project é"))
	ok(t, os.MkdirAll(project, 0o755))

	r := &rig{t: t, dir: home, out: map[string]*bytes.Buffer{}, exits: map[string]TermExit{}}
	r.App = New(filepath.Join(home, "cfg"), filepath.Join(home, "none"), r.onEvent)
	t.Cleanup(r.shutdown)
	if h := r.Hosts(); len(h) != 1 || !h[0].Local || h[0].Name != "This computer" {
		t.Fatalf("%+v", h)
	}
	ok(t, r.Connect(localTarget))
	if e := r.view(localTarget).Error; e != "" {
		t.Fatal(e)
	}
	r.until("its home is known", func() bool { return r.view(localTarget).Snap.Home == filepath.ToSlash(home) })
	id := must[string](t)(r.NewSession(localTarget, "here", filepath.FromSlash(project), ""))
	t.Cleanup(func() { _ = r.KillSession(localTarget, id) })
	if f := r.view(localTarget).Recent; !reflect.DeepEqual(f, []string{"~/my project é"}) {
		t.Errorf("recent: %q", f)
	}
	ok(t, r.OpenTerminal("t", localTarget, id, 90, 25))
	ok(t, r.WriteTerminal("t", "echo \"[$(40+2)] $([Console]::WindowWidth)x$([Console]::WindowHeight)\"; (pwd).Path | Out-File -Encoding utf8 where\r"))
	r.until("it answers", func() bool { return strings.Contains(r.screen("t"), "[42] 90x25") })
	r.until("it is in the folder", func() bool {
		b, _ := os.ReadFile(filepath.Join(project, "where"))
		return strings.Contains(string(b), filepath.FromSlash(project))
	})
	r.until("it is listed", func() bool {
		s := r.view(localTarget).Snap.Sessions
		return len(s) == 1 && s[0].Name == "here" && s[0].Path == project && s[0].Agent == nil && s[0].Attached == 1
	})

	// Files, by any way of writing their folder.
	for _, dir := range []string{"~/my project é", filepath.FromSlash(project), "/" + project} {
		if l := must[*Listing](t)(r.ListFiles(localTarget, dir)); len(l.Entries) != 1 || l.Path != project || l.Entries[0].Path != project+"/where" {
			t.Errorf("%s: %+v", dir, l)
		}
	}
	if l := must[*Listing](t)(r.ListFiles(localTarget, "/")); len(l.Entries) == 0 || !strings.HasSuffix(l.Entries[0].Path, ":/") {
		t.Errorf("drives: %+v", l)
	}
	if s := r.SuggestFolders(localTarget, `~\my`); !reflect.DeepEqual(s, []string{"~/my project é"}) {
		t.Errorf("%q", s)
	}
	if h := must[[]FileEntry](t)(r.FindFiles(localTarget, "~", "WHERE")); len(h) != 1 || h[0].Path != project+"/where" {
		t.Errorf("%+v", h)
	}
	if p := must[[]string](t)(r.UploadLocal(localTarget, "", []string{`C:\a\b.png`, `C:\a b\it's.png`})); !reflect.DeepEqual(p, []string{`C:/a/b.png`, `"C:/a b/it's.png"`}) {
		t.Errorf("%q", p)
	}
	image := must[string](t)(r.AttachData(localTarget, "a b.png", []byte("picture")))
	if !strings.HasPrefix(image, filepath.ToSlash(home)+"/.lomus/uploads/") || string(must[[]byte](t)(r.ReadFile(localTarget, image))) != "picture" {
		t.Errorf("%q", image)
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), smallFile/8)
	ok(t, os.WriteFile(filepath.Join(home, "big.bin"), big, 0o600))
	if up := must[[]string](t)(r.UploadLocal(localTarget, project, []string{filepath.Join(home, "big.bin")})); up[0] != project+"/big.bin" {
		t.Errorf("%q", up)
	}
	if !bytes.Equal(must[[]byte](t)(r.ReadFile(localTarget, project+"/big.bin")), big) {
		t.Error("a large file changed on the way")
	}
	ok(t, r.downloadTo(localTarget, project+"/big.bin", filepath.Join(home, "copy.bin")))
	if !bytes.Equal(must[[]byte](t)(os.ReadFile(filepath.Join(home, "copy.bin"))), big) {
		t.Error("a copy differs")
	}
	if _, err := r.ListFiles(localTarget, project+"/nope"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("%v", err)
	}

	// Disconnecting loses the terminals, not the session.
	ok(t, r.OpenTerminal("plain", localTarget, "", 80, 24))
	r.until("the plain shell starts", func() bool { return strings.Contains(r.screen("plain"), "PS ") })
	r.Disconnect(localTarget)
	r.until("terminals are lost", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.exits["t"].Lost && r.exits["plain"].Lost
	})
	ok(t, r.Connect(localTarget))
	r.until("the session is still there", func() bool { return len(r.view(localTarget).Snap.Sessions) == 1 })
	ok(t, r.OpenTerminal("t2", localTarget, id, 90, 25))
	r.until("its screen is back", func() bool { return strings.Contains(r.screen("t2"), "[42] 90x25") })

	// A new version of the helper can go in while a session runs the old one.
	ok(t, installNativeHelper(nativeHelperPath(), must[*helper.Helper](t)(helper.For("Windows amd64"))))
	ok(t, ensureNativeHelper())

	ok(t, r.WriteTerminal("t2", "exit\r"))
	r.until("it ends", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		e, done := r.exits["t2"]
		return done && !e.Lost && !e.Failed
	})
}

// An agent is found by the program that runs, below the session's shell.
func TestAgentOnThisComputer(t *testing.T) {
	if _, err := helper.For("Windows amd64"); err != nil {
		t.Skip(err)
	}
	home := must[string](t)(filepath.EvalSymlinks(t.TempDir()))
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOMUS_RUN_BASE", must[string](t)(os.MkdirTemp("", "ll")))
	t.Cleanup(func() { os.RemoveAll(os.Getenv("LOMUS_RUN_BASE")) })
	bin := filepath.Join(home, "bin")
	ok(t, os.Mkdir(bin, 0o755))
	src := filepath.Join(home, "main.go")
	ok(t, os.WriteFile(src, []byte("package main\nimport (\"fmt\"; \"time\")\nfunc main() { fmt.Println(\"Do it?\\n> 1. Yes\\n  2. No\"); time.Sleep(time.Minute) }\n"), 0o600))
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "claude.exe"), src)
	build.Env = append(os.Environ(), "GOCACHE="+filepath.Join(home, "cache"), "GO111MODULE=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("PATH", bin+";"+os.Getenv("PATH"))

	r := &rig{t: t, dir: home, out: map[string]*bytes.Buffer{}, exits: map[string]TermExit{}}
	r.App = New(filepath.Join(home, "cfg"), filepath.Join(home, "none"), r.onEvent)
	t.Cleanup(r.shutdown)
	ok(t, r.Connect(localTarget))
	id := must[string](t)(r.NewSession(localTarget, "agent", "~", "claude"))
	t.Cleanup(func() { _ = r.KillSession(localTarget, id) })
	r.until("the agent waits for an answer", func() bool {
		s := r.view(localTarget).Snap.Sessions
		return len(s) == 1 && s[0].Agent != nil && s[0].Agent.Kind == agents.Claude && s[0].Agent.Status == agents.Waiting
	})
}
