package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"famo/internal/diagnostics"
	"famo/internal/tasks"
)

type recordingStats struct {
	mu       sync.Mutex
	payloads []diagnostics.StatsPayload
}

func (r *recordingStats) SendStats(_ context.Context, p diagnostics.StatsPayload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.payloads = append(r.payloads, p)
	return nil
}

func diagnosticsServer(t *testing.T, stats diagnostics.StatsSink) (http.Handler, *diagnostics.Manager) {
	t.Helper()
	store, err := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	diag, err := diagnostics.New(diagnostics.Options{Dir: t.TempDir(), StatsSink: stats, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return New(store, fstest.MapFS{}, WithDiagnostics(diag)), diag
}

func callJSON(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:8787"
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDiagnosticsSettingsAreOffByDefaultAndToggle(t *testing.T) {
	h, _ := diagnosticsServer(t, &recordingStats{})
	res := callJSON(h, "GET", "/api/diagnostics", "")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"crash_reporting":false`) || !strings.Contains(res.Body.String(), `"usage_statistics":false`) {
		t.Fatalf("defaults: %d %s", res.Code, res.Body)
	}
	res = callJSON(h, "POST", "/api/diagnostics/settings", `{"usage_statistics":true}`)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"usage_statistics":true`) || !strings.Contains(res.Body.String(), `"crash_reporting":false`) || !strings.Contains(res.Body.String(), `"install_id"`) {
		t.Fatalf("toggle: %d %s", res.Code, res.Body)
	}
	if res = callJSON(h, "POST", "/api/diagnostics/settings", `{"unknown":true}`); res.Code != 400 {
		t.Fatalf("unknown field accepted: %d", res.Code)
	}
}

func TestDiagnosticsRoutesAbsentWithoutManager(t *testing.T) {
	store, _ := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	defer store.Close()
	h := New(store, fstest.MapFS{})
	if res := callJSON(h, "GET", "/api/diagnostics", ""); res.Code != 404 {
		t.Fatalf("got %d", res.Code)
	}
}

func TestDiagnosticsUnavailableOnAgentAPI(t *testing.T) {
	store, _ := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	defer store.Close()
	diag, _ := diagnostics.New(diagnostics.Options{Dir: t.TempDir()})
	h := NewDesktopAPI(store, fstest.MapFS{}, WithDiagnostics(diag))
	if res := callJSON(h, "POST", "/api/diagnostics/settings", `{"crash_reporting":true}`); res.Code != 404 {
		t.Fatalf("agent API can change consent: %d", res.Code)
	}
	if diag.Status().CrashReporting {
		t.Fatal("consent changed through the agent API")
	}
}

func TestFrontendErrorIsLoggedLocally(t *testing.T) {
	h, diag := diagnosticsServer(t, nil)
	res := callJSON(h, "POST", "/api/diagnostics/frontend-error", `{"name":"TypeError","message":"x is undefined at /Users/me/app","stack":"at f (/assets/index-1.js:1:1)"}`)
	if res.Code != 204 {
		t.Fatalf("got %d", res.Code)
	}
	data, err := os.ReadFile(filepath.Join(diag.LogDir(), "crash.log"))
	if err != nil || !strings.Contains(string(data), "frontend_error") || strings.Contains(string(data), "/Users/me") {
		t.Fatalf("log %q %v", data, err)
	}
}

func TestFrontendErrorsAreRateLimited(t *testing.T) {
	h, diag := diagnosticsServer(t, nil)
	for i := 0; i < 100; i++ {
		callJSON(h, "POST", "/api/diagnostics/frontend-error", `{"name":"E","message":"m","stack":""}`)
	}
	data, _ := os.ReadFile(filepath.Join(diag.LogDir(), "crash.log"))
	if n := strings.Count(string(data), "frontend_error"); n != 30 {
		t.Fatalf("logged %d", n)
	}
}

func TestUsageEventsRequireConsentAndCarryNoContent(t *testing.T) {
	stats := &recordingStats{}
	h, diag := diagnosticsServer(t, stats)
	callJSON(h, "POST", "/api/tasks", `{"title":"secret before opt-in"}`)
	diag.Flush(context.Background())
	if len(stats.payloads) != 0 {
		t.Fatal("event recorded before opt-in")
	}
	if err := diag.SetUsageStatistics(true); err != nil {
		t.Fatal(err)
	}
	callJSON(h, "POST", "/api/tasks", `{"title":"Secret Title"}`)
	callJSON(h, "POST", "/api/tasks", `{"title":"","bogus":1}`) // rejected: not counted
	callJSON(h, "POST", "/api/projects", `{"name":"Secret Project","color":"#336699"}`)
	diag.Flush(context.Background())
	if len(stats.payloads) != 1 {
		t.Fatalf("payloads %d", len(stats.payloads))
	}
	p := stats.payloads[0]
	if p.Events["task_created"] != "1" || p.Events["project_created"] != "1" || len(p.Events) != 2 {
		t.Fatalf("events %v", p.Events)
	}
	if strings.Contains(strings.Join([]string{p.InstallID, p.AppVersion, p.OS, p.OSVersion, p.Arch}, " "), "Secret") {
		t.Fatalf("payload leaks content: %+v", p)
	}
}

func TestEnablingUnavailableCategoryIsRejected(t *testing.T) {
	h, diag := diagnosticsServer(t, &recordingStats{}) // no crash sink
	res := callJSON(h, "POST", "/api/diagnostics/settings", `{"crash_reporting":true}`)
	if res.Code != http.StatusConflict || diag.Status().CrashReporting {
		t.Fatalf("got %d, crash reporting %v", res.Code, diag.Status().CrashReporting)
	}
}

func TestAgentWritesAreCountedOnAgentAPIOnly(t *testing.T) {
	stats := &recordingStats{}
	store, _ := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	defer store.Close()
	diag, _ := diagnostics.New(diagnostics.Options{Dir: t.TempDir(), StatsSink: stats})
	if err := diag.SetUsageStatistics(true); err != nil {
		t.Fatal(err)
	}
	agent := NewDesktopAPI(store, fstest.MapFS{}, WithDiagnostics(diag))
	callJSON(agent, "GET", "/tasks", "")
	callJSON(agent, "POST", "/tasks", `{"title":"Secret agent task"}`)
	callJSON(agent, "POST", "/tasks", `{"title":"x","bogus":1}`) // rejected: not counted
	diag.Flush(context.Background())
	if len(stats.payloads) != 1 {
		t.Fatalf("payloads %d", len(stats.payloads))
	}
	if ev := stats.payloads[0].Events; ev["agent_write"] != "1" || len(ev) != 1 {
		t.Fatalf("events %v", ev)
	}
}
