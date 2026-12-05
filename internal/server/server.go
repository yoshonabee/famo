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

// New serves the browser UI and local API for the command-line server. The
// browser signs in with opts.SignInCode; other clients present a bearer token.
func New(store *tasks.Store, assets fs.FS, opts Options) http.Handler {
	return newHandler(store, assets, localOnly, modeWeb, opts)
}

// NewDesktopAPI serves the desktop app's Agent API, which accepts bearer tokens only.
func NewDesktopAPI(store *tasks.Store, assets fs.FS, opts Options) http.Handler {
	return newHandler(store, assets, localOnly, modeDesktopAgent, opts)
}

// NewEmbedded serves the same API inside Wails' in-process asset server.
// It must never be exposed on a network listener; network clients use New.
func NewEmbedded(store *tasks.Store, assets fs.FS) http.Handler {
	return newHandler(store, assets, requireJSON, modeEmbedded, Options{})
}

func newHandler(store *tasks.Store, assets fs.FS, access func(http.Handler) http.Handler, m mode, opts Options) http.Handler {
	auth := newAuthenticator(store, m, opts)
	r := chi.NewRouter()
	r.Use(recoverer)
	r.Use(access)
	api := func(r chi.Router) {
		r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
			health := map[string]string{"status": "ok"}
			if m != modeEmbedded {
				serverID, err := store.ServerID(r.Context())
				if err != nil {
					fail(w, err)
					return
				}
				health["server_id"] = serverID
				health["auth"] = "bearer"
			}
			write(w, 200, health)
		})
		if m != modeEmbedded {
			pairingRoutes(r, opts.Pairing)
		}
		if m == modeWeb {
			r.Get("/session", auth.signIn)
		}
		r.Group(func(r chi.Router) {
			r.Use(auth.middleware)
			protectedRoutes(r, store, m, auth)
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
		http.FileServer(http.FS(assets)).ServeHTTP(w, r)
	})
	return r
}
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
func localOnly(next http.Handler) http.Handler {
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
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || (u.Host != r.Host && u.Host != "localhost:5173" && u.Host != "127.0.0.1:5173") {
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
