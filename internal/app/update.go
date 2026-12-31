package app

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// Version is this version of Lomus. `wails3 task version:set` changes it everywhere.
const Version = "0.3.0"

const (
	repository  = "HoangLuu871/lomus"
	checkEvery  = 6 * time.Hour
	checkLimit  = 30 * time.Second
	updateLimit = 30 * time.Minute // for a download on a slow connection
)

// What is known about a newer version.
const (
	UpdateUnknown     = "" // not checked yet
	UpdateChecking    = "checking"
	UpdateNone        = "none"
	UpdateAvailable   = "available"
	UpdateDownloading = "downloading"
	UpdateReady       = "ready" // Lomus must restart to use it
)

// UpdateStatus is what the windows show about updates.
type UpdateStatus struct {
	Current string `json:"current"`
	State   string `json:"state"`
	Latest  string `json:"latest"`
	Page    string `json:"page"`    // the release on the web
	Manual  bool   `json:"manual"`  // this copy cannot replace itself: the user downloads the file
	Percent int    `json:"percent"` // of the download
	Error   string `json:"error"`   // why the last step failed, if it did
}

// updates finds, downloads and installs new versions of Lomus.
type updates struct {
	engine      *updater.Updater
	emit        func(string, any)
	replaceable func() bool // whether this copy can replace itself

	mu     sync.Mutex
	status UpdateStatus
}

func newUpdates(baseURL string, emit func(string, any)) *updates {
	u := &updates{emit: emit, replaceable: replaceable, status: UpdateStatus{Current: Version}}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = checkLimit
	source, err := github.New(github.Config{
		Repository:    repository,
		BaseURL:       baseURL,
		ChecksumAsset: "SHA256SUMS",
		AssetMatcher:  updateFile,
		HTTPClient:    &http.Client{Transport: transport}, // the default gives up on downloads after 30 s
	})
	if err == nil {
		u.engine = updater.New(updateHost{u})
		err = u.engine.Init(updater.Config{CurrentVersion: Version, Providers: []updater.Provider{source}})
	}
	if err != nil {
		panic(err) // only a mistake in the lines above
	}
	return u
}

// updateFile picks the file that replaces this copy. The names are given in
// .github/workflows/build.yml.
func updateFile(req updater.CheckRequest, files []github.ReleaseAsset) int {
	arch := map[string]string{"amd64": "x64"}[req.Arch]
	name := map[string]string{
		"darwin":  "Lomus-mac.zip",
		"windows": "Lomus-windows-" + cmp.Or(arch, req.Arch) + ".zip",
		"linux":   "lomus-linux-" + cmp.Or(arch, req.Arch) + ".AppImage",
	}[req.Platform]
	return slices.IndexFunc(files, func(f github.ReleaseAsset) bool { return f.Name == name })
}

// replaceable reports whether this copy is a kind that can be replaced, in a
// folder the user may write to. Packages from apt or dnf are not, and neither is
// a Mac app that still runs from its disk image.
func replaceable() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	switch runtime.GOOS {
	case "darwin":
		i := strings.Index(exe, ".app/Contents/MacOS/")
		if i < 0 {
			return false
		}
		exe = exe[:i+len(".app")]
	case "linux":
		image, mount := os.Getenv("APPIMAGE"), os.Getenv("APPDIR")
		if image == "" || mount == "" || !strings.HasPrefix(exe, filepath.Clean(mount)+"/") {
			return false
		}
		exe = image
	}
	f, err := os.CreateTemp(filepath.Dir(exe), ".lomus-update-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}

// set changes the status and tells every window.
func (u *updates) set(f func(s *UpdateStatus)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	old := u.status
	if f(&u.status); u.status != old {
		u.emit("update", u.status)
	}
}

// begin moves to a state if the present one allows it, and returns the present one.
func (u *updates) begin(state string, from ...string) (before UpdateStatus, ok bool) {
	u.set(func(s *UpdateStatus) {
		before = *s
		if ok = slices.Contains(from, s.State); ok {
			s.State, s.Error, s.Percent = state, "", 0
		}
	})
	return before, ok
}

// check looks for a newer version. A quiet one keeps failures to itself.
func (u *updates) check(quiet bool) {
	from := []string{UpdateUnknown, UpdateNone}
	if !quiet {
		from = append(from, UpdateAvailable) // otherwise the notice would blink
	}
	before, ok := u.begin(UpdateChecking, from...)
	if !ok {
		return // busy, or a new version is already waiting
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkLimit)
	defer cancel()
	rel, err := u.engine.Check(ctx)
	manual := rel != nil && !u.replaceable()
	u.set(func(s *UpdateStatus) {
		switch {
		case err != nil:
			s.State = before.State
			if !quiet {
				s.Error = "could not check for updates: " + reason(err)
			}
		case rel == nil:
			s.State, s.Latest, s.Page = UpdateNone, "", ""
		default:
			s.State, s.Latest, s.Manual = UpdateAvailable, rel.Version, manual
			s.Page = "https://github.com/" + repository + "/releases/tag/v" + rel.Version
		}
	})
}

// reason puts the usual failures in plain words.
func reason(err error) string {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns), strings.Contains(err.Error(), "no such host"):
		return "there is no internet connection"
	case strings.Contains(err.Error(), "github: api 403"), strings.Contains(err.Error(), "github: api 429"):
		return "GitHub is getting too many requests from this network. Try again in an hour"
	}
	return err.Error()
}

func (u *updates) install() error {
	before, ok := u.begin(UpdateDownloading, UpdateAvailable)
	if !ok {
		return errors.New("there is no update to install")
	}
	err := func() error {
		if before.Manual {
			return errors.New("this copy of Lomus cannot replace itself. Download the new version instead")
		}
		ctx, cancel := context.WithTimeout(context.Background(), updateLimit)
		defer cancel()
		// Checks again: the release may have changed since, and the engine would
		// install a file that has no checksum.
		rel, err := u.engine.Check(ctx)
		if err != nil {
			return err
		}
		if rel == nil {
			return errors.New("this version was withdrawn")
		}
		if rel.Verification == nil {
			return errors.New("the release has no checksum for this file")
		}
		u.set(func(s *UpdateStatus) { s.Latest = rel.Version })
		return u.engine.DownloadAndInstall(ctx)
	}()
	u.set(func(s *UpdateStatus) {
		s.State = UpdateReady
		if err != nil {
			s.State, s.Error = UpdateAvailable, "the update failed: "+reason(err)
		}
	})
	return nil // the status has it
}

// updateHost is what the engine needs from the desktop. Lomus shows updates in
// its own windows.
type updateHost struct{ u *updates }

func (h updateHost) Emit(name string, data ...any) bool {
	if name == updater.EventDownloadProgress && len(data) == 1 {
		if p, ok := data[0].(updater.Progress); ok && p.Total > 0 {
			h.u.set(func(s *UpdateStatus) { s.Percent = int(p.Written * 100 / p.Total) })
		}
	}
	return true
}
func (updateHost) OnEvent(string, func(any)) func()                      { return func() {} }
func (updateHost) OpenWindow(updater.WindowOptions) updater.WindowHandle { return nil }
func (updateHost) Quit()                                                 { application.Get().Quit() }

// startUpdates checks for a new version now and then, without a word if that fails.
func (a *App) startUpdates() {
	go func() {
		for {
			a.updates.check(true)
			time.Sleep(checkEvery)
		}
	}()
}

// UpdateStatus tells what is known about a newer version. Changes are sent as "update".
func (a *App) UpdateStatus() UpdateStatus {
	a.updates.mu.Lock()
	defer a.updates.mu.Unlock()
	return a.updates.status
}

// CheckForUpdate looks for a newer version now.
func (a *App) CheckForUpdate() { a.updates.check(false) }

// InstallUpdate downloads the new version and puts it next to this one.
func (a *App) InstallUpdate() error { return a.updates.install() }

// RestartToUpdate quits, replaces Lomus with the new version and opens it.
// Saved sessions are not affected: they do not run inside Lomus.
func (a *App) RestartToUpdate() error {
	if a.UpdateStatus().State != UpdateReady {
		return errors.New("there is no update waiting")
	}
	return a.updates.engine.Restart(context.Background())
}
