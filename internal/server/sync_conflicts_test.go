package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"famo/internal/syncclient"
	"famo/internal/tasks"
)

type conflictFixture struct {
	taskID        string
	localVersion  int
	remoteVersion int
}

// seedConflicts writes a database with one task conflict and one Project and
// Board collection conflict, then closes it so it can be copied.
func seedConflicts(t *testing.T, path string) conflictFixture {
	t.Helper()
	ctx := t.Context()
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.BindSync(ctx, "https://sync.example.com", "personal"); err != nil {
		t.Fatal(err)
	}
	task, err := store.Create(ctx, tasks.CreateInput{Title: "Shared", Description: "Base"})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := store.SyncOperations(ctx, 1)
	if err != nil || len(ops) != 1 {
		t.Fatalf("outbox: %v", err)
	}
	if _, err := store.AcknowledgeSync(ctx, ops[0]); err != nil {
		t.Fatal(err)
	}
	local, err := store.Act(ctx, task.ID, tasks.Action{Op: "update", Title: new("Desktop title"), Version: task.Version})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.SyncOperations(ctx, 1)
	if err != nil || len(pending) != 1 {
		t.Fatalf("outbox: %v", err)
	}
	remote := ops[0].Task
	remote.Version, remote.Title, remote.Description = 2, "Phone title", "Phone notes"
	remote.UpdatedAt = remote.UpdatedAt.Add(time.Minute)
	if err := store.RecordSyncConflict(ctx, pending[0], &remote); err != nil {
		t.Fatal(err)
	}

	base := tasks.SyncCollections{Version: 1, CollectionContent: tasks.CollectionContent{
		Projects: []tasks.SyncProject{{ID: "work", Name: "Work", Color: "#F0AB42"}},
		Boards:   []tasks.SyncBoard{},
	}}
	if _, _, err := store.PrepareCollectionSync(ctx, base); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateProject(ctx, "work", tasks.ProjectInput{Name: "Desktop"}, 1); err != nil {
		t.Fatal(err)
	}
	next := base
	next.Version = 2
	next.Projects = []tasks.SyncProject{{ID: "work", Name: "Phone", Color: "#F0AB42"}}
	if _, _, err := store.PrepareCollectionSync(ctx, next); err != nil {
		t.Fatal(err)
	}
	return conflictFixture{taskID: task.ID, localVersion: local.Version, remoteVersion: remote.Version}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

type syncSnapshot struct {
	Status   tasks.SyncStatus
	Task     *tasks.Task
	Projects []tasks.Project
	Outbox   []tasks.SyncOperation
}

func snapshot(t *testing.T, path, taskID string) syncSnapshot {
	t.Helper()
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var s syncSnapshot
	if s.Status, err = store.SyncStatus(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Status.Collections != nil && s.Status.Collections.Conflict != nil {
		s.Status.Collections.Conflict.LocalToken = ""
	}
	if task, err := store.Get(t.Context(), taskID); err == nil {
		s.Task = &task
	}
	if s.Projects, err = store.ListProjects(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Outbox, err = store.SyncOperations(t.Context(), 100); err != nil {
		t.Fatal(err)
	}
	for i := range s.Outbox {
		s.Outbox[i].OperationID = ""
	}
	return s
}

func snapshotToken(t *testing.T, path string) string {
	t.Helper()
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	status, err := store.SyncStatus(t.Context())
	if err != nil || status.Collections == nil || status.Collections.Conflict == nil {
		t.Fatalf("collection conflict: %+v, %v", status, err)
	}
	return status.Collections.Conflict.LocalToken
}

func conflictCall(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:8787"
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func readConflicts(t *testing.T, h http.Handler) syncConflictsView {
	t.Helper()
	res := conflictCall(t, h, http.MethodGet, "/api/sync/conflicts", "")
	if res.Code != http.StatusOK {
		t.Fatalf("list conflicts: %d %s", res.Code, res.Body)
	}
	var view syncConflictsView
	if err := json.Unmarshal(res.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

// The web endpoints and the CLI must leave identical databases behind.
func TestSyncConflictEndpointsMatchCLIResolution(t *testing.T) {
	dir := t.TempDir()
	seed := filepath.Join(dir, "seed.db")
	fixture := seedConflicts(t, seed)
	for _, choice := range []string{"local", "remote"} {
		t.Run(choice, func(t *testing.T) {
			cliPath := filepath.Join(dir, choice+"-cli.db")
			apiPath := filepath.Join(dir, choice+"-api.db")
			copyFile(t, seed, cliPath)
			copyFile(t, seed, apiPath)

			token := snapshotToken(t, cliPath)
			for _, args := range [][]string{
				{"resolve", "-db", cliPath, "-choice", choice,
					"-local-version", fmt.Sprint(fixture.localVersion), "-remote-version", fmt.Sprint(fixture.remoteVersion), fixture.taskID},
				{"resolve-collections", "-db", cliPath, "-choice", choice, "-local-token", token, "-remote-version", "2"},
			} {
				if err := syncclient.Command(t.Context(), args, io.Discard, ""); err != nil {
					t.Fatalf("CLI %v: %v", args, err)
				}
			}

			store, err := tasks.Open(apiPath)
			if err != nil {
				t.Fatal(err)
			}
			h := signedIn(t, store, New(store, nil, Options{}))
			view := readConflicts(t, h)
			if view.Count != 2 || len(view.Tasks) != 1 || view.Collections == nil {
				t.Fatalf("conflicts: %+v", view)
			}
			item := view.Tasks[0]
			if item.Kind != tasks.ConflictKindEdited || !item.Mergeable || item.LocalVersion != fixture.localVersion ||
				item.RemoteVersion != fixture.remoteVersion || !reflect.DeepEqual(item.Fields, []string{"title", "notes"}) {
				t.Fatalf("task conflict view: %+v", item)
			}
			body := fmt.Sprintf(`{"choice":%q,"local_version":%d,"remote_version":%d}`, choice, item.LocalVersion, item.RemoteVersion)
			if res := conflictCall(t, h, http.MethodPost, "/api/sync/conflicts/tasks/"+item.TaskID+"/resolve", body); res.Code != http.StatusOK {
				t.Fatalf("resolve task: %d %s", res.Code, res.Body)
			}
			body = fmt.Sprintf(`{"choice":%q,"local_token":%q,"remote_version":%d}`, choice, view.Collections.LocalToken, view.Collections.RemoteVersion)
			res := conflictCall(t, h, http.MethodPost, "/api/sync/conflicts/collections/resolve", body)
			if res.Code != http.StatusOK {
				t.Fatalf("resolve collections: %d %s", res.Code, res.Body)
			}
			var after syncConflictsView
			if err := json.Unmarshal(res.Body.Bytes(), &after); err != nil || after.Count != 0 {
				t.Fatalf("remaining conflicts: %+v, %v", after, err)
			}
			store.Close()

			cli, api := snapshot(t, cliPath, fixture.taskID), snapshot(t, apiPath, fixture.taskID)
			if !reflect.DeepEqual(cli, api) {
				t.Fatalf("CLI and API diverged:\nCLI %+v\nAPI %+v", cli, api)
			}
		})
	}
}

func TestSyncConflictEndpointsMergeAndResolveAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conflicts.db")
	fixture := seedConflicts(t, path)
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := signedIn(t, store, New(store, nil, Options{}))

	resolve := "/api/sync/conflicts/tasks/" + fixture.taskID + "/resolve"
	for _, tc := range []struct {
		body string
		want int
	}{
		{fmt.Sprintf(`{"choice":"merge","fields":{"title":"remote"},"local_version":%d,"remote_version":1}`, fixture.localVersion), http.StatusConflict},
		{fmt.Sprintf(`{"choice":"merge","fields":{"colour":"remote"},"local_version":%d,"remote_version":2}`, fixture.localVersion), http.StatusBadRequest},
		{`{"choice":"keep","local_version":1,"remote_version":2}`, http.StatusBadRequest},
		{`{"choice":"local","local_version":1,"remote_version":2,"extra":true}`, http.StatusBadRequest},
	} {
		if res := conflictCall(t, h, http.MethodPost, resolve, tc.body); res.Code != tc.want {
			t.Fatalf("%s: %d %s", tc.body, res.Code, res.Body)
		}
	}
	if res := conflictCall(t, h, http.MethodPost, "/api/sync/conflicts/tasks/missing/resolve",
		`{"choice":"local","local_version":1,"remote_version":1}`); res.Code != http.StatusNotFound {
		t.Fatalf("missing conflict: %d", res.Code)
	}
	body := fmt.Sprintf(`{"choice":"merge","fields":{"title":"remote","notes":"local"},"local_version":%d,"remote_version":%d}`,
		fixture.localVersion, fixture.remoteVersion)
	if res := conflictCall(t, h, http.MethodPost, resolve, body); res.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", res.Code, res.Body)
	}
	merged, err := store.Get(t.Context(), fixture.taskID)
	if err != nil || merged.Title != "Phone title" || merged.Description != "Base" || merged.Version != fixture.localVersion+1 {
		t.Fatalf("merged task: %+v, %v", merged, err)
	}

	view := readConflicts(t, h)
	if view.Count != 1 || view.Collections == nil {
		t.Fatalf("collection conflict should remain: %+v", view)
	}
	stale := `{"choice":"remote","tasks":[{"task_id":"gone","local_version":1,"remote_version":1}],` +
		fmt.Sprintf(`"collections":{"local_token":%q,"remote_version":%d}}`, view.Collections.LocalToken, view.Collections.RemoteVersion)
	res := conflictCall(t, h, http.MethodPost, "/api/sync/conflicts/resolve-all", stale)
	if res.Code != http.StatusOK {
		t.Fatalf("resolve all: %d %s", res.Code, res.Body)
	}
	var result struct {
		Count    int               `json:"count"`
		Failures []conflictFailure `json:"failures"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Count != 0 || len(result.Failures) != 1 || result.Failures[0].Status != http.StatusNotFound {
		t.Fatalf("resolve all result: %+v", result)
	}
	projects, err := store.ListProjects(t.Context())
	if err != nil || len(projects) != 1 || projects[0].Name != "Phone" {
		t.Fatalf("keep remote collections: %+v, %v", projects, err)
	}
}

func TestSyncConflictEndpointsAreNotOnTheAgentAPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conflicts.db")
	seedConflicts(t, path)
	store, err := tasks.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	external := asAgent(t, store, NewDesktopAPI(store, nil, Options{}))
	if res := conflictCall(t, external, http.MethodGet, "/api/sync/conflicts", ""); res.Code != http.StatusNotFound {
		t.Fatalf("Agent API listed conflicts: %d", res.Code)
	}
	if res := conflictCall(t, external, http.MethodPost, "/api/sync/conflicts/resolve-all", `{"choice":"local","tasks":[]}`); res.Code != http.StatusNotFound {
		t.Fatalf("Agent API resolved conflicts: %d", res.Code)
	}
	// A token with every scope still cannot reach them on the command-line server.
	web := asAgent(t, store, New(store, nil, Options{}), tasks.ScopeRead, tasks.ScopeWrite, tasks.ScopeComplete, tasks.ScopeWorkspace)
	if res := conflictCall(t, web, http.MethodGet, "/api/sync/conflicts", ""); res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "app_only") {
		t.Fatalf("agent token listed conflicts: %d %s", res.Code, res.Body)
	}
	embedded := NewEmbedded(store, nil)
	r := httptest.NewRequest(http.MethodGet, "/api/sync/conflicts", bytes.NewReader(nil))
	w := httptest.NewRecorder()
	embedded.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("embedded window cannot list conflicts: %d", w.Code)
	}
}
