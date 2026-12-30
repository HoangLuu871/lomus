package main

import (
	"embed"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"

	"lomus/internal/app"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	updater.HandleHelperMode() // replacing Lomus with a new version: does not return
	if runtime.GOOS == "darwin" {
		// Apps opened from Finder get a bare PATH, which breaks ProxyCommand helpers.
		os.Setenv("PATH", os.Getenv("PATH")+":/opt/homebrew/bin:/usr/local/bin")
	}
	configDir := os.Getenv("LOMUS_CONFIG_DIR")
	if configDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		configDir = filepath.Join(base, "Lomus")
	}

	var wails *application.App
	core := app.New(configDir, os.Getenv("LOMUS_SSH_CONFIG"), func(name string, data any) {
		wails.Event.Emit(name, data)
	})
	wails = application.New(application.Options{
		Name:        "Lomus",
		Description: "SSH sessions and the coding agents running in them",
		Services:    []application.Service{application.NewService(core)},
		Assets:      application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})

	app.OpenWindow(core)

	if err := wails.Run(); err != nil {
		log.Fatal(err)
	}
}
