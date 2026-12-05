package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"famo/internal/tasks"
)

func TestImportAPIPreviewAndCommit(t *testing.T) {
	store, err := tasks.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assets := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	post := func(h http.Handler, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = "127.0.0.1:8787"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	h := New(store, assets)
	csv := "TYPE,CONTENT,DESCRIPTION,PRIORITY,INDENT,DATE\ntask,寫報告,,1,1,2026-12-24\nnote,記得附圖表,,,,\n"
	body, _ := json.Marshal(map[string]any{
		"source": "todoist-csv", "locale": "en",
		"files":  []map[string]string{{"name": "Work.csv", "content": csv}},
		"target": map[string]string{"mode": "file"},
	})

	res := post(h, "/api/import/preview", string(body))
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"committed":false`) || !strings.Contains(res.Body.String(), `"title":"寫報告"`) {
		t.Fatalf("preview %d %s", res.Code, res.Body)
	}
	if list, _ := store.List(t.Context()); len(list) != 0 {
		t.Fatal("preview wrote")
	}
	res = post(h, "/api/import/commit", string(body))
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"new":1`) {
		t.Fatalf("commit %d %s", res.Code, res.Body)
	}
	res = post(h, "/api/import/commit", string(body))
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"duplicates":1`) {
		t.Fatalf("again %d %s", res.Code, res.Body)
	}
	list, _ := store.List(t.Context())
	if len(list) != 1 || list[0].ScheduledDate != "2026-12-24" || !strings.Contains(list[0].Description, "記得附圖表") {
		t.Fatalf("%+v", list)
	}

	for name, bad := range map[string]string{
		"source":  `{"source":"other","files":[],"target":{"mode":"file"}}`,
		"unknown": `{"source":"todoist-csv","files":[],"target":{"mode":"file"},"extra":1}`,
		"empty":   `{"source":"todoist-csv","files":[],"target":{"mode":"file"}}`,
	} {
		if res := post(h, "/api/import/commit", bad); res.Code != 400 {
			t.Errorf("%s: %d %s", name, res.Code, res.Body)
		}
	}
	big := `{"source":"todoist-csv","files":[{"name":"a.csv","content":"` + strings.Repeat("x", tasksImportBody) + `"}],"target":{"mode":"file"}}`
	if res := post(h, "/api/import/preview", big); res.Code != 400 {
		t.Errorf("oversized body: %d", res.Code)
	}
	huge, _ := json.Marshal(map[string]any{
		"source": "todoist-csv",
		"files":  []map[string]string{{"name": "a.csv", "content": "TYPE,CONTENT\n" + strings.Repeat("task,x\n", 200000)}},
		"target": map[string]string{"mode": "file"},
	})
	oversizedFile := string(huge)
	res = post(h, "/api/import/preview", oversizedFile)
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"file_too_large"`) {
		t.Errorf("oversized file: %d %.200s", res.Code, res.Body)
	}

	// The Agent API and read-only listeners do not expose imports.
	if res := post(NewDesktopAPI(store, assets), "/api/import/commit", string(body)); res.Code != 404 {
		t.Errorf("agent API: %d", res.Code)
	}
}

const tasksImportBody = 25 << 20
