package app

import (
	"cmp"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	maxRecent      = 8
	maxSuggestions = 40
)

// Settings are the user's display choices.
type Settings struct {
	Zoom     int `json:"zoom"`     // of the whole window, in percent
	TermSize int `json:"termSize"` // terminal text size at 100% zoom, in pixels
	// Named for the unusual case, so that workspaces show in older settings files.
	HideWorkspaces bool `json:"hideWorkspaces"`
}

func (s Settings) valid() Settings {
	s.Zoom = min(max(cmp.Or(s.Zoom, 100), 70), 200)
	s.TermSize = min(max(cmp.Or(s.TermSize, 13), 8), 28)
	return s
}

// settings is what settings.json holds.
type settings struct {
	Settings
	Recent map[string][]string `json:"recent"` // folders sessions were started in, by host

	mu   sync.Mutex
	path string
}

func loadSettings(configDir string) *settings {
	s := &settings{path: filepath.Join(configDir, "settings.json")}
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, s)
	}
	s.Settings = s.valid()
	if s.Recent == nil {
		s.Recent = map[string][]string{}
	}
	return s
}

func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// GetSettings returns the saved settings, or the defaults.
func (a *App) GetSettings() Settings {
	a.settings.mu.Lock()
	defer a.settings.mu.Unlock()
	return a.settings.Settings
}

// SaveSettings keeps v, limited to sensible values, and returns what was kept.
func (a *App) SaveSettings(v Settings) (Settings, error) {
	s := a.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Settings = v.valid()
	a.emit("settings", s.Settings) // for the other windows
	return s.Settings, writeJSON(s.path, s)
}

func (s *settings) recent(target string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.Recent[target]...)
}

// ForgetFolder removes a folder from a host's recent ones. The folder itself is not touched.
func (a *App) ForgetFolder(target, dir string) error {
	s := a.settings
	s.mu.Lock()
	s.Recent[target] = slices.DeleteFunc(s.Recent[target], func(d string) bool { return d == dir })
	if len(s.Recent[target]) == 0 {
		delete(s.Recent, target)
	}
	err := writeJSON(s.path, s)
	s.mu.Unlock()
	a.changed()
	return err
}

// remember puts a folder first in a host's recent ones. home is written as "~",
// so that a folder is not listed twice.
func (s *settings) remember(target, dir, home string) {
	if rest, ok := strings.CutPrefix(dir, home); ok && len(home) > 1 && (rest == "" || rest[0] == '/') {
		dir = "~" + rest
	}
	if len(dir) > 1 {
		dir = strings.TrimRight(dir, "/")
	}
	if dir == "" || dir == "~" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := slices.DeleteFunc(s.Recent[target], func(d string) bool { return d == dir })
	s.Recent[target] = append([]string{dir}, list[:min(len(list), maxRecent-1)]...)
	_ = writeJSON(s.path, s) // losing a suggestion is not worth an error
}

// SuggestFolders completes a folder being typed: recent ones that match, then
// what is really on the host.
func (a *App) SuggestFolders(target, typed string) []string {
	if typed = strings.TrimSpace(typed); native(target) {
		typed = nativePath(typed)
	}
	if typed == "" || typed == "~" {
		typed = "~/"
	}
	out := []string{}
	for _, d := range a.settings.recent(target) {
		if typed == "~/" || strings.Contains(strings.ToLower(d), strings.ToLower(typed)) {
			out = append(out, d)
		}
	}

	dir, prefix := path.Split(typed)
	if dir == "" {
		dir = "~/"
	}
	l, err := a.ListFiles(target, dir)
	if err != nil {
		return out // half a path is not a mistake yet
	}
	for _, e := range l.Entries {
		if !e.Dir || strings.HasPrefix(e.Name, ".") && !strings.HasPrefix(prefix, ".") ||
			!strings.HasPrefix(strings.ToLower(e.Name), strings.ToLower(prefix)) {
			continue
		}
		if p := dir + e.Name; !slices.Contains(out, p) {
			out = append(out, p)
		}
		if len(out) == maxSuggestions {
			break
		}
	}
	return out
}
