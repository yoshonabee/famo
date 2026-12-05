//go:build darwin && !ios

package desktop

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"famo/internal/buildinfo"
	"famo/internal/tasks"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// DataExport saves a data export through a native dialog. The frontend only
// chooses the format; it never supplies a destination path, and the Agent HTTP
// API does not expose file operations.
type DataExport struct {
	language *DisplayLanguage
	backend  *Backend
}

// Save asks for a destination and writes the export there. It reports false
// when the user cancels the dialog.
func (e *DataExport) Save(format string, includeDeleted bool) (bool, error) {
	if format != tasks.ExportJSON && format != tasks.ExportCSV {
		return false, fmt.Errorf("%s", e.language.text("不支援的匯出格式", "Unsupported export format"))
	}
	app := application.Get()
	label, pattern := "JSON", "*.json"
	if format == tasks.ExportCSV {
		label, pattern = "CSV", "*.csv"
	}
	dialog := app.Dialog.SaveFile().
		SetFilename(tasks.ExportFilename(format, time.Now())).
		AddFilter(e.language.text("Famo 匯出（"+label+"）", "Famo export ("+label+")"), pattern).
		CanCreateDirectories(true)
	if window, ok := app.Window.GetByName("famo"); ok {
		dialog.AttachToWindow(window)
	}
	path, err := dialog.PromptForSingleSelection()
	if err != nil || path == "" {
		return false, err
	}
	opts := tasks.ExportOptions{IncludeDeleted: includeDeleted, AppVersion: buildinfo.Version()}
	// Hold the restore gate so a database restore cannot close the store
	// mid-export, and read the store after taking it so a finished restore is
	// followed.
	e.backend.swap.RLock()
	defer e.backend.swap.RUnlock()
	if err := e.backend.store.Load().ExportFile(context.Background(), filepath.Clean(path), format, opts); err != nil {
		return false, fmt.Errorf("%s: %w", e.language.text("無法匯出資料", "Could not export data"), err)
	}
	return true, nil
}
