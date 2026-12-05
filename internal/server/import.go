package server

import (
	"encoding/json"
	"io"
	"net/http"

	"famo/internal/importer"
	"famo/internal/tasks"
	"github.com/go-chi/chi/v5"
)

// Import routes belong to the app's own UI. They are not part of the Agent API.
func importRoutes(r chi.Router, store *tasks.Store) {
	type file struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	type request struct {
		Source   string          `json:"source"`
		Files    []file          `json:"files"`
		Target   importer.Target `json:"target"`
		Sections string          `json:"sections"`
		Locale   string          `json:"locale"`
	}
	run := func(commit bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in request
			// JSON escaping can expand file contents, so allow more than the per-file cap.
			if !decodeLarge(w, r, &in, importer.MaxFiles*importer.MaxFileBytes*2) {
				return
			}
			if in.Source != "todoist-csv" {
				fail(w, tasks.ErrInvalid)
				return
			}
			sources := make([]importer.Source, len(in.Files))
			for i, f := range in.Files {
				sources[i] = importer.TodoistCSV{FileName: f.Name, Data: []byte(f.Content)}
			}
			report, err := importer.Plan(r.Context(), store, sources, in.Target,
				importer.Options{Sections: in.Sections, Locale: in.Locale}, commit)
			if err != nil {
				fail(w, err)
				return
			}
			write(w, http.StatusOK, report)
		}
	}
	r.Post("/import/preview", run(false))
	r.Post("/import/commit", run(true))
}

// decodeLarge is decode with a caller-chosen body limit, for requests that carry files.
func decodeLarge(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		write(w, 400, map[string]string{"error": "無效的 JSON：" + err.Error()})
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		write(w, 400, map[string]string{"error": "請只提供一個 JSON 物件"})
		return false
	}
	return true
}
