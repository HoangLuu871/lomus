package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaces(t *testing.T) {
	dir := t.TempDir()
	open := func() (*App, *[]string) {
		log := &[]string{}
		a := New(dir, filepath.Join(dir, "none"), func(string, any) {})
		a.windows = windows{open: func(n, id string) { *log = append(*log, "open "+id) }, focus: func(n string) { *log = append(*log, "focus "+n) }}
		return a, log
	}
	a, log := open()
	first := must[*Workspace](t)(a.EnterWorkspace("main", ""))
	if first.Name != "Workspace 1" {
		t.Errorf("%+v", first)
	}
	b := must[string](t)(a.NewWorkspace(" api "))
	ok(t, a.SaveWorkspace(b, `{"tabs":[]}`))
	ok(t, a.MoveWorkspace("main", b))
	win := a.Workspaces()[1].Window
	if len(*log) != 1 || (*log)[0] != "open "+b || win == "" || win == "main" {
		t.Fatalf("%v %q", *log, win)
	}
	if w := must[*Workspace](t)(a.EnterWorkspace(win, b)); w.Name != "api" || w.Layout != `{"tabs":[]}` {
		t.Errorf("%+v", w)
	}
	// It belongs to the other window now.
	if w := must[*Workspace](t)(a.EnterWorkspace("main", b)); w != nil {
		t.Errorf("opened twice: %+v", w)
	}
	ok(t, a.MoveWorkspace("main", b))
	if a.DeleteWorkspace("main", b) == nil {
		t.Error("deleted under another window")
	}
	if len(*log) != 3 || (*log)[1] != "focus "+win || (*log)[2] != "focus "+win {
		t.Errorf("%v", *log)
	}
	if w := must[*Workspace](t)(a.EnterWorkspace("third", "")); w.ID == b || w.ID == first.ID {
		t.Errorf("a taken one: %+v", w)
	}
	a.windowClosed(win)
	must[*Workspace](t)(a.EnterWorkspace("main", b))
	if a.RenameWorkspace(b, " ") == nil {
		t.Error("empty name")
	}

	a, _ = open() // after a restart nothing is open, and the last one comes back
	if w := must[*Workspace](t)(a.EnterWorkspace("main", "")); w.ID != b {
		t.Errorf("%+v", w)
	}
	ok(t, a.DeleteWorkspace("main", b))
	if len(a.Workspaces()) != 2 {
		t.Errorf("%+v", a.Workspaces())
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if !json.Valid(raw) {
		t.Errorf("%s", raw)
	}
}
