package server

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"famo/internal/diagnostics"
	"github.com/go-chi/chi/v5"
)

func diagnosticsRoutes(r chi.Router, diag *diagnostics.Manager) {
	var limiter errorLimiter
	r.Get("/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, diag.Status())
	})
	r.Post("/diagnostics/settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			CrashReporting  *bool `json:"crash_reporting"`
			UsageStatistics *bool `json:"usage_statistics"`
		}
		if !decode(w, r, &in) {
			return
		}
		var err error
		if in.CrashReporting != nil {
			err = diag.SetCrashReporting(*in.CrashReporting)
		}
		if err == nil && in.UsageStatistics != nil {
			err = diag.SetUsageStatistics(*in.UsageStatistics)
		}
		if errors.Is(err, diagnostics.ErrUnavailable) {
			write(w, http.StatusConflict, map[string]string{"error": "此版本沒有設定遠端服務"})
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, diag.Status())
	})
	r.Post("/diagnostics/reset-install-id", func(w http.ResponseWriter, r *http.Request) {
		var in struct{}
		if !decode(w, r, &in) {
			return
		}
		if err := diag.ResetInstallID(); err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, diag.Status())
	})
	r.Post("/diagnostics/notice-seen", func(w http.ResponseWriter, r *http.Request) {
		var in struct{}
		if !decode(w, r, &in) {
			return
		}
		if err := diag.MarkNoticeSeen(); err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, diag.Status())
	})
	r.Post("/diagnostics/frontend-error", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    string `json:"name"`
			Message string `json:"message"`
			Stack   string `json:"stack"`
		}
		if !decode(w, r, &in) {
			return
		}
		if limiter.allow(time.Now()) {
			diag.Frontend(in.Name, in.Message, in.Stack)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// errorLimiter allows at most 30 forwarded UI errors per minute so a render
// loop cannot flood the log or a remote sink.
type errorLimiter struct {
	mu    sync.Mutex
	start time.Time
	n     int
}

func (l *errorLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.start) >= time.Minute {
		l.start, l.n = now, 0
	}
	l.n++
	return l.n <= 30
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// usageEvents counts successful creations on the app API and successful write
// requests on the Agent API. It sees only the method, path, and status code;
// request and response bodies are never read.
func usageEvents(diag *diagnostics.Manager, agentAPI bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if diag == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var event diagnostics.Event
			if agentAPI {
				if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
					event = diagnostics.AgentWrite
				}
			} else if r.Method == http.MethodPost {
				switch strings.TrimPrefix(r.URL.Path, "/api") {
				case "/tasks":
					event = diagnostics.TaskCreated
				case "/projects":
					event = diagnostics.ProjectCreated
				case "/boards":
					event = diagnostics.BoardCreated
				}
			}
			if event == "" {
				next.ServeHTTP(w, r)
				return
			}
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			if rec.status >= 200 && rec.status < 300 && (agentAPI || rec.status == http.StatusCreated) {
				diag.Track(event)
			}
		})
	}
}
