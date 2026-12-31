package app

import (
	"errors"
	"net/url"
	"path"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Download asks where to save a remote file, then saves it. It returns false if cancelled.
func (a *App) Download(target, remote string) (bool, error) {
	local, err := application.Get().Dialog.SaveFile().SetFilename(path.Base(remote)).CanCreateDirectories(true).PromptForSingleSelection()
	if err != nil || local == "" {
		return false, err
	}
	return true, a.downloadTo(target, remote, local)
}

// PickFiles shows the system file picker.
func (a *App) PickFiles(title string) ([]string, error) {
	return application.Get().Dialog.OpenFile().SetTitle(title).CanChooseFiles(true).PromptForMultipleSelection()
}

// PickFolder shows the system folder picker. The path is written with "/".
func (a *App) PickFolder(title string) (string, error) {
	p, err := application.Get().Dialog.OpenFile().SetTitle(title).CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true).PromptForSingleSelection()
	return filepath.ToSlash(p), err
}

// OpenLink opens a web link in the default browser.
func (a *App) OpenLink(link string) error {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("only web links can be opened")
	}
	return application.Get().Browser.OpenURL(u.String())
}

// MainWindow is the name of the first window.
const MainWindow = "main"

// OpenWindow opens the first window.
func OpenWindow(a *App) *application.WebviewWindow {
	a.startLocal()
	a.startUpdates()
	return a.newWindow(MainWindow, "")
}

func (a *App) openWindow(name, workspace string) { a.newWindow(name, workspace) }

func (a *App) newWindow(name, workspace string) *application.WebviewWindow {
	w := application.Get().Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             name,
		Title:            "Lomus",
		Width:            1280,
		Height:           800,
		MinWidth:         760,
		MinHeight:        480,
		EnableFileDrop:   true,
		BackgroundColour: application.NewRGB(20, 23, 26),
		URL:              "/?" + url.Values{"window": {name}, "workspace": {workspace}}.Encode(),
		Mac: application.MacWindow{
			// The page says what drags the window: an invisible title bar would
			// also catch tabs being dragged.
			TitleBar: application.MacTitleBar{AppearsTransparent: true, HideTitle: true, FullSizeContent: true,
				UseToolbar: true, HideToolbarSeparator: true, ToolbarStyle: application.MacToolbarStyleUnifiedCompact},
		},
	})
	w.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		zone := ""
		if d := e.Context().DropTargetDetails(); d != nil {
			zone = d.ElementID
		}
		a.emit("files:dropped", map[string]any{"window": name, "zone": zone, "paths": e.Context().DroppedFiles()})
	})
	w.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { a.windowClosed(name) })
	return w
}

func focusWindow(name string) {
	if w, ok := application.Get().Window.GetByName(name); ok {
		w.UnMinimise()
		w.Focus()
	}
}
