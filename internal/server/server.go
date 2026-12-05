package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"

	"famo/internal/agent"
	"famo/internal/tasks"
	"github.com/go-chi/chi/v5"
)

func New(store *tasks.Store, assets fs.FS) http.Handler {
	return newHandler(store, assets, localOnly(false), true)
}

// NewDev is like New but also accepts requests from the Vite dev server
// origin (http://localhost:5173), for use with `make dev-api`.
func NewDev(store *tasks.Store, assets fs.FS) http.Handler {
	return newHandler(store, assets, localOnly(true), true)
}

func NewDesktopAPI(store *tasks.Store, assets fs.FS) http.Handler {
	return newHandler(store, assets, localOnly(false), false)
}

// NewEmbedded serves the same API inside Wails' in-process asset server.
// It must never be exposed on a network listener; network clients use New.
func NewEmbedded(store *tasks.Store, assets fs.FS) http.Handler {
	return newHandler(store, assets, requireJSON, true)
}

func newHandler(store *tasks.Store, assets fs.FS, access func(http.Handler) http.Handler, settingsEditable bool) http.Handler {
	r := chi.NewRouter()
	r.Use(recoverer)
	r.Use(access)
	api := func(r chi.Router) {
		r.Get("/health", func(w http.ResponseWriter, r *http.Request) { write(w, 200, map[string]string{"status": "ok"}) })
		r.Get("/agent/workspace", func(w http.ResponseWriter, r *http.Request) {
			workspace, err := store.Workspace(r.Context())
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, workspace)
		})
		if settingsEditable {
			r.Get("/export", exportHandler(store))
			r.Post("/tasks/recently-deleted/cleanup", func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Confirm bool `json:"confirm"`
				}
				if !decode(w, r, &in) {
					return
				}
				if !in.Confirm {
					write(w, http.StatusBadRequest, map[string]string{"error": "請先確認永久清理"})
					return
				}
				count, err := store.PurgeExpiredDeleted(r.Context())
				if err != nil {
					fail(w, err)
					return
				}
				write(w, http.StatusOK, map[string]int64{"deleted_count": count})
			})
			r.Post("/agent/workspace", func(w http.ResponseWriter, r *http.Request) {
				var workspace agent.Workspace
				if !decode(w, r, &workspace) {
					return
				}
				saved, err := store.SaveWorkspace(r.Context(), workspace)
				if err != nil {
					fail(w, err)
					return
				}
				write(w, 200, saved)
			})
			syncConflictRoutes(r, store)
		}
		projectRoutes(r, store, settingsEditable)
		boardRoutes(r, store)
		r.Get("/tasks", func(w http.ResponseWriter, r *http.Request) {
			list, err := store.List(r.Context())
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, list)
		})
		r.Get("/tasks/recently-deleted", func(w http.ResponseWriter, r *http.Request) {
			list, err := store.ListRecentlyDeleted(r.Context())
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, list)
		})
		r.Post("/tasks", func(w http.ResponseWriter, r *http.Request) {
			var in tasks.CreateInput
			if !decode(w, r, &in) {
				return
			}
			t, err := store.Create(r.Context(), in)
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 201, t)
		})
		r.Post("/tasks/reorder", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				TaskIDs []string `json:"task_ids"`
			}
			if !decode(w, r, &in) {
				return
			}
			if err := store.Reorder(r.Context(), in.TaskIDs); err != nil {
				fail(w, err)
				return
			}
			list, err := store.List(r.Context())
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, list)
		})
		r.Post("/tasks/assign-project", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				ProjectID *string             `json:"project_id"`
				Tasks     []tasks.TaskVersion `json:"tasks"`
			}
			if !decode(w, r, &in) {
				return
			}
			if in.ProjectID == nil {
				fail(w, tasks.ErrInvalid)
				return
			}
			list, err := store.AssignProject(r.Context(), *in.ProjectID, in.Tasks)
			if err != nil {
				fail(w, err)
				return
			}
			write(w, http.StatusOK, list)
		})
		get := func(w http.ResponseWriter, r *http.Request) {
			t, err := store.Get(r.Context(), chi.URLParam(r, "id"))
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, t)
		}
		r.Get("/tasks/{id}", get)
		r.Get("/tasks/{id}/context", func(w http.ResponseWriter, r *http.Request) {
			current, err := store.GetContext(r.Context(), chi.URLParam(r, "id"))
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, current)
		})
		r.Post("/tasks/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Version int `json:"version"`
			}
			if !decode(w, r, &in) {
				return
			}
			t, err := store.Restore(r.Context(), chi.URLParam(r, "id"), in.Version)
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, t)
		})
		r.Post("/tasks/{id}/actions", func(w http.ResponseWriter, r *http.Request) {
			var a tasks.Action
			if !decode(w, r, &a) {
				return
			}
			t, err := store.Act(r.Context(), chi.URLParam(r, "id"), a)
			if err != nil {
				fail(w, err)
				return
			}
			write(w, 200, t)
		})
	}
	r.Route("/api", api)
	r.Group(api)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/tasks/") ||
			strings.HasPrefix(r.URL.Path, "/projects/") || strings.HasPrefix(r.URL.Path, "/boards/") || strings.HasPrefix(r.URL.Path, "/sync/") {
			write(w, 404, map[string]string{"error": "找不到 API"})
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		if _, err := fs.Stat(assets, "index.html"); err != nil {
			http.Error(w, "前端尚未建置，請先執行 make build，或用 npm run dev 開發前端。", 503)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(assets, path); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		http.FileServer(http.FS(assets)).ServeHTTP(w, r)
	})
	return r
}

// contentSecurityPolicy is sent with the bundled UI. Scripts, connections and
// all other resources are limited to the same origin; inline scripts, eval,
// plugins and framing are disallowed. Inline styles remain allowed because the
// UI sets style attributes for dynamic sizes and colors.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				if err == http.ErrAbortHandler {
					panic(err)
				}
				log.Printf("request panic: %v", err)
				write(w, 500, map[string]string{"error": "伺服器發生錯誤，請重試"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}
func localOnly(devOrigins bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return localOnlyHandler(next, devOrigins) }
}

func localOnlyHandler(next http.Handler, devOrigins bool) http.Handler {
	next = requireJSON(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !agent.IsLoopbackHost(host) {
			http.Error(w, "僅允許本機存取", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || (u.Host != r.Host && !(devOrigins && (u.Host == "localhost:5173" || u.Host == "127.0.0.1:5173"))) {
				http.Error(w, "不允許的來源", 403)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
			write(w, 415, map[string]string{"error": "請使用 application/json"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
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
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("encode response: %v", err)
	}
}
func fail(w http.ResponseWriter, err error) {
	status := 500
	message := err.Error()
	if errors.Is(err, tasks.ErrInvalid) {
		status = 400
	}
	if errors.Is(err, tasks.ErrNotFound) {
		status = 404
	}
	if errors.Is(err, tasks.ErrConflict) {
		status = 409
	}
	if status == 500 {
		log.Printf("task storage error: %v", err)
		message = "資料存取失敗，請重試"
	}
	write(w, status, map[string]string{"error": message})
}
