package syncclient

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"famo/internal/tasks"
)

func TestRetryAfterParsesSecondsAndDates(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for header, want := range map[string]time.Duration{
		"30":                            30 * time.Second,
		"0":                             0,
		"86400":                         maxRetryAfter,
		"Sun, 01 Nov 2026 12:00:45 GMT": 45 * time.Second,
		"Sun, 01 Nov 2026 11:00:00 GMT": 0,
	} {
		got, ok := retryAfter(header, now)
		if !ok || got != want {
			t.Errorf("Retry-After %q: %v, %v", header, got, ok)
		}
	}
	for _, header := range []string{"", "-1", "soon"} {
		if _, ok := retryAfter(header, now); ok {
			t.Errorf("accepted Retry-After %q", header)
		}
	}
}

func TestRateLimitPausesRequestsUntilRetryAfter(t *testing.T) {
	runner, store := testRunner(t)
	createPushTask(t, store, "Wait for the server")
	var requests int
	limited := true
	runner.http.Transport = syncTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		if limited {
			resp := response(http.StatusTooManyRequests, "personal", `{"error":"Too many sync requests","code":"rate_limited"}`)
			resp.Header.Set("Retry-After", "2")
			return resp, nil
		}
		switch req.URL.Path {
		case collectionsPath:
			return response(http.StatusNotFound, "", `{}`), nil
		case "/api/sync/pull":
			return response(http.StatusOK, "personal", `{"changes":[],"cursor":0,"has_more":false}`), nil
		default:
			var op tasks.SyncOperation
			if err := json.NewDecoder(req.Body).Decode(&op); err != nil {
				t.Fatal(err)
			}
			return taskPushResponse(t, http.StatusOK, map[string]any{"change": tasks.SyncChange{Sequence: 1, Task: op.Task}}), nil
		}
	})
	err := runner.Sync(t.Context())
	var rateLimit *RateLimitError
	if !errors.As(err, &rateLimit) || rateLimit.RetryAfter < time.Second || rateLimit.RetryAfter > 2*time.Second {
		t.Fatalf("first sync: %v", err)
	}
	// The first 429 ends the cycle; push and pull are not attempted.
	if requests != 1 {
		t.Fatalf("requests after 429: %d", requests)
	}
	if status := cycleStatus(false, err); status != StatusPending {
		t.Fatalf("rate-limited status: %s", status)
	}
	// Further cycles inside the window, including manual sync, stay local.
	limited = false
	if err := runner.Sync(t.Context()); !errors.As(err, &rateLimit) || requests != 1 {
		t.Fatalf("sync during the window: %v, %d requests", err, requests)
	}
	runner.backoffMu.Lock()
	runner.blockedUntil = time.Now()
	runner.backoffMu.Unlock()
	if err := runner.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, err := store.SyncStatus(t.Context())
	if err != nil || status.Pending != 0 {
		t.Fatalf("pending after the window: %+v, %v", status, err)
	}
}

func TestRateLimitBacksOffExponentiallyWithoutRetryAfter(t *testing.T) {
	runner, _ := testRunner(t)
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}
	for _, expected := range want {
		if got := runner.rateLimited(""); got != expected {
			t.Fatalf("backoff: got %v, want %v", got, expected)
		}
	}
	for range 10 {
		runner.rateLimited("")
	}
	if got := runner.rateLimited(""); got != maxRateLimitBackoff {
		t.Fatalf("backoff cap: %v", got)
	}
	runner.clearRateLimit()
	if got := runner.rateLimited(""); got != minRateLimitBackoff {
		t.Fatalf("backoff after success: %v", got)
	}
}

func TestPullBehindCompactionHorizonResyncsFromStart(t *testing.T) {
	runner, store := testRunner(t)
	now := time.Now().UTC().Truncate(time.Second)
	remote := func(id string, version int) tasks.Task {
		return tasks.Task{ID: id, Title: id, CreatedAt: now, UpdatedAt: now, Version: version, Links: []tasks.Link{}}
	}
	if _, err := store.ApplySyncChanges(t.Context(), []tasks.SyncChange{
		{Sequence: 1, Task: remote("kept", 1)},
		{Sequence: 2, Task: remote("purged", 1)},
	}, 2); err != nil {
		t.Fatal(err)
	}
	var pulls []string
	runner.http.Transport = syncTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case collectionsPath:
			return response(http.StatusNotFound, "", `{}`), nil
		case "/api/sync/pull":
			after := req.URL.Query().Get("after")
			pulls = append(pulls, after)
			switch after {
			case "2":
				return response(http.StatusGone, "personal", `{"error":"Cursor is older than the compaction horizon","code":"resync_required","horizon":5}`), nil
			case "0":
				page := map[string]any{"changes": []tasks.SyncChange{{Sequence: 4, Task: remote("kept", 2)}}, "cursor": 4, "has_more": true}
				return taskPushResponse(t, http.StatusOK, page), nil
			case "4":
				page := map[string]any{"changes": []tasks.SyncChange{{Sequence: 6, Task: remote("new", 1)}}, "cursor": 6, "has_more": false}
				return taskPushResponse(t, http.StatusOK, page), nil
			}
		}
		t.Fatalf("unexpected request %s", req.URL)
		return nil, errors.New("unexpected request")
	})
	var logs strings.Builder
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if err := runner.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "resync moved 1 tasks") {
		t.Fatalf("resync log: %q", logs.String())
	}
	status, err := store.SyncStatus(t.Context())
	if err != nil || status.LastResync == nil || status.LastResync.MovedToRecentlyDeleted != 1 || status.LastResync.FinishedAt.IsZero() {
		t.Fatalf("resync report: %+v, %v", status.LastResync, err)
	}
	if strings.Join(pulls, ",") != "2,0,4" {
		t.Fatalf("pull cursors: %v", pulls)
	}
	for id, present := range map[string]bool{"kept": true, "new": true, "purged": false} {
		_, err := store.Get(t.Context(), id)
		if present != (err == nil) {
			t.Errorf("task %s present=%v: %v", id, present, err)
		}
	}
	if cursor, err := store.SyncCursor(t.Context()); err != nil || cursor != 6 {
		t.Fatalf("cursor after resync: %d, %v", cursor, err)
	}
	if active, err := store.SyncResyncActive(t.Context()); err != nil || active {
		t.Fatalf("resync still active: %v, %v", active, err)
	}
}

func TestTasksOverSharedLimitsArePausedWithoutUpload(t *testing.T) {
	runner, store := testRunner(t)
	oversized := createPushTask(t, store, "Oversized")
	createPushTask(t, store, "Fits")
	// Simulate a task written before the limits existed.
	ops, err := store.SyncOperations(t.Context(), 10)
	if err != nil || len(ops) != 2 {
		t.Fatalf("outbox: %+v, %v", ops, err)
	}
	var pushed []string
	captureTaskPushes(t, runner, func(push taskPush) (*http.Response, error) {
		for _, raw := range push.operations {
			pushed = append(pushed, decodeTaskPush(t, raw).TaskID)
		}
		return acknowledgeTaskPush(t, push), nil
	})
	ops[0].Task.Title = strings.Repeat("a", tasks.MaxTitleLength+1)
	ops[0].PreviouslyAttempted = false
	if count, err := runner.pushGroup(t.Context(), mustCredentials(t, runner), ops); err != nil || count != 1 {
		t.Fatalf("push group: %d, %v", count, err)
	}
	if count, err := runner.pushGroup(t.Context(), mustCredentials(t, runner), ops[1:]); err != nil || count != 1 {
		t.Fatalf("push group: %d, %v", count, err)
	}
	if len(pushed) != 1 || pushed[0] == oversized.ID {
		t.Fatalf("uploaded: %v", pushed)
	}
	status, err := store.SyncStatus(t.Context())
	if err != nil || len(status.Rejections) != 1 || status.Rejections[0].TaskID != oversized.ID ||
		status.Rejections[0].Code != "limit_exceeded" || status.Rejections[0].Status != http.StatusUnprocessableEntity {
		t.Fatalf("rejections: %+v, %v", status, err)
	}
}

func TestServerQuotaRejectionKeepsProtocolCode(t *testing.T) {
	runner, store := testRunner(t)
	task := createPushTask(t, store, "Over quota")
	captureTaskPushes(t, runner, func(push taskPush) (*http.Response, error) {
		return taskPushResponse(t, http.StatusUnprocessableEntity, map[string]any{
			"error": "Sync quota exceeded", "code": "quota_exceeded", "quota": "tasks", "limit": 1,
		}), nil
	})
	if err := runner.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, err := store.SyncStatus(t.Context())
	if err != nil || len(status.Rejections) != 1 || status.Rejections[0].TaskID != task.ID || status.Rejections[0].Code != "quota_exceeded" {
		t.Fatalf("rejections: %+v, %v", status, err)
	}
}

func mustCredentials(t *testing.T, runner *Runner) credentials {
	t.Helper()
	auth, err := runner.credentials(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func TestCollectionRejectionKeepsProtocolCodeUntilResolved(t *testing.T) {
	runner, store := testRunner(t)
	project, err := store.CreateProject(t.Context(), tasks.ProjectInput{Name: "Home"})
	if err != nil {
		t.Fatal(err)
	}
	reject := true
	runner.http.Transport = syncTransport(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == collectionsPath && req.Method == http.MethodGet:
			return response(http.StatusOK, "personal", `{"version":0,"projects":[],"boards":[]}`), nil
		case req.URL.Path == collectionsPath && reject:
			return taskPushResponse(t, http.StatusUnprocessableEntity, map[string]any{
				"error": "Sync quota exceeded", "code": "quota_exceeded", "quota": "projects", "limit": 0,
			}), nil
		case req.URL.Path == collectionsPath:
			var op tasks.CollectionOperation
			if err := json.NewDecoder(req.Body).Decode(&op); err != nil {
				t.Fatal(err)
			}
			return taskPushResponse(t, http.StatusOK, map[string]any{
				"version": 1, "projects": op.Projects, "boards": op.Boards,
			}), nil
		case req.URL.Path == "/api/sync/pull":
			return response(http.StatusOK, "personal", `{"changes":[],"cursor":0,"has_more":false}`), nil
		}
		t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		return nil, errors.New("unexpected request")
	})
	if err := runner.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, err := store.SyncStatus(t.Context())
	if err != nil || status.Collections == nil || status.Collections.Rejection != http.StatusUnprocessableEntity ||
		status.Collections.RejectionCode != "quota_exceeded" {
		t.Fatalf("collection rejection: %+v, %v", status.Collections, err)
	}
	// Editing the collections queues a new snapshot and clears the rejection.
	reject = false
	if _, err := store.UpdateProject(t.Context(), project.ID, tasks.ProjectInput{Name: "House"}, project.Version); err != nil {
		t.Fatal(err)
	}
	if err := runner.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, err = store.SyncStatus(t.Context())
	if err != nil || status.Collections.Rejection != 0 || status.Collections.RejectionCode != "" {
		t.Fatalf("collection status after edit: %+v, %v", status.Collections, err)
	}
}
