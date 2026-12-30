package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Workspace is a named set of tabs. Layout is the window's own description of
// them; Go only keeps it.
type Workspace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Layout string `json:"layout"`
}

// WorkspaceView is a workspace as listed. Window is the window it is open in, if any.
type WorkspaceView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Window string `json:"window"`
}

// workspaces is what workspaces.json holds.
type workspaces struct {
	Last string      `json:"last"` // shown when Lomus starts
	List []Workspace `json:"list"`

	mu     sync.Mutex
	path   string
	window map[string]string // where each open workspace is; it stays there until moved
}

// windows is what the app needs from the desktop.
type windows struct {
	open  func(name, workspace string)
	focus func(name string)
}

func loadWorkspaces(configDir string) *workspaces {
	w := &workspaces{path: filepath.Join(configDir, "workspaces.json"), window: map[string]string{}}
	if b, err := os.ReadFile(w.path); err == nil {
		_ = json.Unmarshal(b, w)
	}
	return w
}

func (w *workspaces) find(id string) (*Workspace, error) {
	if i := slices.IndexFunc(w.List, func(s Workspace) bool { return s.ID == id }); i >= 0 {
		return &w.List[i], nil
	}
	return nil, errors.New("this workspace no longer exists")
}

func (w *workspaces) add(name string) *Workspace {
	if name = strings.TrimSpace(name); name == "" {
		for n := len(w.List) + 1; ; n++ {
			name = fmt.Sprintf("Workspace %d", n)
			if !slices.ContainsFunc(w.List, func(s Workspace) bool { return s.Name == name }) {
				break
			}
		}
	}
	w.List = append(w.List, Workspace{ID: randomHex(6), Name: name})
	return &w.List[len(w.List)-1]
}

func (w *workspaces) views() []WorkspaceView {
	out := make([]WorkspaceView, len(w.List))
	for i, s := range w.List {
		out[i] = WorkspaceView{ID: s.ID, Name: s.Name, Window: w.window[s.ID]}
	}
	return out
}

// Workspaces lists every workspace.
func (a *App) Workspaces() []WorkspaceView {
	a.spaces.mu.Lock()
	defer a.spaces.mu.Unlock()
	return a.spaces.views()
}

// changeWorkspaces runs f, then saves and tells every window.
func (a *App) changeWorkspaces(f func(w *workspaces) error) error {
	w := a.spaces
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := f(w); err != nil {
		return err
	}
	a.emit("workspaces", w.views())
	return writeJSON(w.path, w)
}

// EnterWorkspace opens a workspace in a window. If it is open in another
// window, that one comes to the front instead and the result is nil. Without
// an id it picks the last one used, or any that is free.
func (a *App) EnterWorkspace(window, id string) (*Workspace, error) {
	var out *Workspace
	other := ""
	err := a.changeWorkspaces(func(w *workspaces) error {
		free := func(id string) bool { return w.window[id] == "" || w.window[id] == window }
		var s *Workspace
		if id != "" {
			var err error
			if s, err = w.find(id); err != nil {
				return err
			}
			if !free(id) {
				other = w.window[id]
				return nil
			}
		} else if last, err := w.find(w.Last); err == nil && free(last.ID) {
			s = last
		} else if i := slices.IndexFunc(w.List, func(s Workspace) bool { return free(s.ID) }); i >= 0 {
			s = &w.List[i]
		} else {
			s = w.add("")
		}
		w.window[s.ID] = window
		w.Last = s.ID
		kept := *s
		out = &kept
		return nil
	})
	if other != "" {
		a.windows.focus(other)
		a.emit("workspace:show", map[string]string{"window": other, "id": id})
	}
	return out, err
}

// NewWorkspace adds an empty workspace and returns its id.
func (a *App) NewWorkspace(name string) (string, error) {
	id := ""
	err := a.changeWorkspaces(func(w *workspaces) error {
		id = w.add(name).ID
		return nil
	})
	return id, err
}

// RenameWorkspace changes a workspace's name.
func (a *App) RenameWorkspace(id, name string) error {
	return a.changeWorkspaces(func(w *workspaces) error {
		s, err := w.find(id)
		if err != nil {
			return err
		}
		if name = strings.TrimSpace(name); name == "" {
			return errors.New("enter a name")
		}
		s.Name = name
		return nil
	})
}

// SaveWorkspace keeps what a window says about a workspace's tabs.
func (a *App) SaveWorkspace(id, layout string) error {
	w := a.spaces
	w.mu.Lock()
	defer w.mu.Unlock()
	s, err := w.find(id)
	if err != nil {
		return nil // deleted meanwhile
	}
	s.Layout = layout
	return writeJSON(w.path, w)
}

// DeleteWorkspace forgets a workspace. Sessions are not touched.
func (a *App) DeleteWorkspace(window, id string) error {
	return a.changeWorkspaces(func(w *workspaces) error {
		if o := w.window[id]; o != "" && o != window {
			return errors.New("this workspace is open in another window")
		}
		w.List = slices.DeleteFunc(w.List, func(s Workspace) bool { return s.ID == id })
		delete(w.window, id)
		return nil
	})
}

// MoveWorkspace opens a workspace in a new window. The calling window must have let go of it.
func (a *App) MoveWorkspace(window, id string) error {
	name := "w" + randomHex(6)
	other := ""
	err := a.changeWorkspaces(func(w *workspaces) error {
		if _, err := w.find(id); err != nil {
			return err
		}
		if o := w.window[id]; o != "" && o != window {
			other = o
			return nil
		}
		w.window[id] = name
		return nil
	})
	switch {
	case err != nil:
		return err
	case other != "":
		a.windows.focus(other)
	default:
		a.windows.open(name, id)
	}
	return nil
}

// windowClosed frees a window's workspaces and detaches its terminals, whose
// ids start with the window's name.
func (a *App) windowClosed(name string) {
	_ = a.changeWorkspaces(func(w *workspaces) error {
		for id, o := range w.window {
			if o == name {
				delete(w.window, id)
			}
		}
		return nil
	})
	a.termMu.Lock()
	var ids []string
	for id := range a.terms {
		if strings.HasPrefix(id, name+":") {
			ids = append(ids, id)
		}
	}
	a.termMu.Unlock()
	for _, id := range ids {
		a.CloseTerminal(id)
	}
}
