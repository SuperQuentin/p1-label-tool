// Command labelstudio is the desktop app: a Wails window around the static frontend.
package main

import (
	"context"
	"embed"
	"errors"
	"log"
	goruntime "runtime"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"p1labelstudio/internal/link"
	"p1labelstudio/internal/scan"
)

//go:embed all:frontend
var assets embed.FS

// windowUI implements UI with the Wails runtime.
type windowUI struct{ ctx context.Context }

func (w *windowUI) Emit(event string, data any) { runtime.EventsEmit(w.ctx, event, data) }

func (w *windowUI) OpenCSV() (string, error) {
	return runtime.OpenFileDialog(w.ctx, runtime.OpenDialogOptions{
		Title: "Open batch file",
		Filters: []runtime.FileFilter{
			{DisplayName: "CSV / text", Pattern: "*.csv;*.txt"},
			{DisplayName: "All", Pattern: "*.*"},
		},
	})
}

func (w *windowUI) SaveCSV(defaultName string) (string, error) {
	return runtime.SaveFileDialog(w.ctx, runtime.SaveDialogOptions{
		Title:           "Export history",
		DefaultFilename: defaultName,
		Filters:         []runtime.FileFilter{{DisplayName: "CSV", Pattern: "*.csv"}},
	})
}

func (w *windowUI) OpenBluetoothSettings() error {
	switch goruntime.GOOS {
	case "windows":
		runtime.BrowserOpenURL(w.ctx, "ms-settings:bluetooth")
	case "darwin":
		runtime.BrowserOpenURL(w.ctx, "x-apple.systempreferences:com.apple.preferences.Bluetooth")
	default: // no common URL scheme for the Bluetooth page of every Linux desktop
		return errors.New("Open your system Bluetooth settings.")
	}
	return nil
}

func main() {
	ui := &windowUI{}
	app := NewApp(ui, link.New(), scan.New())
	err := wails.Run(&options.App{
		Title:       appName,
		Width:       900,
		Height:      680,
		MinWidth:    780,
		MinHeight:   600,
		AssetServer: &assetserver.Options{Assets: assets},
		OnStartup:   func(ctx context.Context) { ui.ctx = ctx },
		OnShutdown:  func(context.Context) { app.Shutdown() },
		Bind:        []interface{}{app},
		Windows:     &windows.Options{},
	})
	if err != nil {
		log.Fatal(err)
	}
}
