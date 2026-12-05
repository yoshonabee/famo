package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"famo/internal/tasks"
)

func TestExportEndpoint(t *testing.T) {
	store, err := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	keep, err := store.Create(t.Context(), tasks.CreateInput{Title: "=cmd|' /C calc'!A0"})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := store.Create(t.Context(), tasks.CreateInput{Title: "Deleted"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Act(t.Context(), gone.ID, tasks.Action{Op: "delete_item", Version: gone.Version}); err != nil {
		t.Fatal(err)
	}
	assets := fstest.MapFS{}
	get := func(h http.Handler, target string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, target, nil))
		return res
	}

	for name, h := range map[string]http.Handler{"web": signedIn(t, store, New(store, assets, Options{})), "desktop": NewEmbedded(store, assets)} {
		t.Run(name+" json", func(t *testing.T) {
			res := get(h, "http://127.0.0.1/api/export?format=json")
			if res.Code != 200 || res.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
				!strings.HasPrefix(res.Header().Get("Content-Disposition"), `attachment; filename="famo-export-`) ||
				!strings.HasSuffix(res.Header().Get("Content-Disposition"), `.json"`) || res.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("response: %d %v", res.Code, res.Header())
			}
			var data struct {
				Format string       `json:"format"`
				Tasks  []tasks.Task `json:"tasks"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil || data.Format != "famo-export" || len(data.Tasks) != 1 || data.Tasks[0].ID != keep.ID {
				t.Fatalf("body: %v %+v", err, data)
			}
		})
		t.Run(name+" csv with deleted", func(t *testing.T) {
			res := get(h, "http://127.0.0.1/api/export?format=csv&include_deleted=true")
			if res.Code != 200 || res.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
				!bytes.HasPrefix(res.Body.Bytes(), []byte("\xEF\xBB\xBFid,title,")) ||
				!strings.Contains(res.Body.String(), "'=cmd|") || !strings.Contains(res.Body.String(), ",Deleted,") {
				t.Fatalf("response: %d %q", res.Code, res.Body)
			}
		})
	}
	for _, target := range []string{
		"http://127.0.0.1/api/export", "http://127.0.0.1/api/export?format=xml",
		"http://127.0.0.1/api/export?format=json&include_deleted=maybe",
	} {
		if res := get(signedIn(t, store, New(store, assets, Options{})), target); res.Code != http.StatusBadRequest || res.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: %d %v", target, res.Code, res.Header())
		}
	}
	// The Agent API must not expose a data dump, and network hosts are refused.
	if res := get(asAgent(t, store, NewDesktopAPI(store, assets, Options{})), "http://127.0.0.1/api/export?format=json"); res.Code != http.StatusNotFound {
		t.Errorf("agent API status = %d", res.Code)
	}
	agentToken := asAgent(t, store, New(store, assets, Options{}), tasks.ScopeRead, tasks.ScopeWrite, tasks.ScopeComplete, tasks.ScopeWorkspace)
	if res := get(agentToken, "http://127.0.0.1/api/export?format=json"); res.Code != http.StatusForbidden || res.Header().Get("Content-Disposition") != "" {
		t.Errorf("agent token on web server status = %d", res.Code)
	}
	if res := get(New(store, assets, Options{}), "http://127.0.0.1/api/export?format=json"); res.Code != http.StatusUnauthorized {
		t.Errorf("signed-out status = %d", res.Code)
	}
	if res := get(signedIn(t, store, New(store, assets, Options{})), "http://evil.example/api/export?format=json"); res.Code != http.StatusForbidden {
		t.Errorf("foreign host status = %d", res.Code)
	}
}
