package server

import (
	"log"
	"net/http"
	"time"

	"famo/internal/buildinfo"
	"famo/internal/tasks"
)

// exportHandler streams all local data as a file download. It is registered
// only where settings are editable: the Agent API never exposes it.
func exportHandler(store *tasks.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		format := r.URL.Query().Get("format")
		var contentType string
		switch format {
		case tasks.ExportJSON:
			contentType = "application/json; charset=utf-8"
		case tasks.ExportCSV:
			contentType = "text/csv; charset=utf-8"
		default:
			write(w, http.StatusBadRequest, map[string]string{"error": "匯出格式須為 json 或 csv"})
			return
		}
		var includeDeleted bool
		switch r.URL.Query().Get("include_deleted") {
		case "", "0", "false":
		case "1", "true":
			includeDeleted = true
		default:
			write(w, http.StatusBadRequest, map[string]string{"error": "include_deleted 須為 true 或 false"})
			return
		}
		// A large export can take longer than the server's write timeout.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		now := time.Now()
		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Disposition", `attachment; filename="`+tasks.ExportFilename(format, now)+`"`)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		tracked := &trackingWriter{ResponseWriter: w}
		err := store.Export(r.Context(), tracked, format, tasks.ExportOptions{
			IncludeDeleted: includeDeleted, AppVersion: buildinfo.Version(), Now: now,
		})
		if err != nil && !tracked.wrote {
			h.Del("Content-Disposition")
			fail(w, err)
			return
		}
		if err != nil {
			log.Printf("export: %v", err)
			// Headers are gone once streaming starts. Abort the connection so
			// the client sees a failed download instead of a truncated file.
			panic(http.ErrAbortHandler)
		}
	}
}

type trackingWriter struct {
	http.ResponseWriter
	wrote bool
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	t.wrote = true
	return t.ResponseWriter.Write(p)
}

func (t *trackingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }
