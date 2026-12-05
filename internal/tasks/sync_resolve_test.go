package tasks

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// conflictedTask syncs a task, edits it locally, and records a conflict with
// a remote edit made from the same version.
func conflictedTask(t *testing.T, store *Store, editRemote func(*Task)) (Task, Task) {
	t.Helper()
	ctx := t.Context()
	bindSyncTest(t, store)
	task, err := store.Create(ctx, CreateInput{
		Title: "Shared", Description: "Base notes", ScheduledDate: "2026-12-01",
		Links: []Link{{URL: "https://example.com/base"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	first := nextSyncOperation(t, store)
	if _, err := store.AcknowledgeSync(ctx, first); err != nil {
		t.Fatal(err)
	}
	local, err := store.Act(ctx, task.ID, Action{
		Op: "update", Title: ptr("Desktop title"), Description: ptr("Desktop notes"), Version: task.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	op := nextSyncOperation(t, store)
	remote := first.Task
	remote.Version = 2
	remote.UpdatedAt = remote.UpdatedAt.Add(time.Minute)
	editRemote(&remote)
	if err := store.RecordSyncConflict(ctx, op, &remote); err != nil {
		t.Fatal(err)
	}
	return local, remote
}

func TestResolveTaskConflictMergesChosenFields(t *testing.T) {
	ctx := t.Context()
	store := openTest(t)
	completed := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	local, remote := conflictedTask(t, store, func(remote *Task) {
		remote.Title = "Phone title"
		remote.ScheduledDate = "2026-12-03"
		remote.CompletedAt = &completed
		remote.Links = []Link{{URL: "https://example.com/phone"}}
	})
	status, err := store.SyncStatus(ctx)
	if err != nil || len(status.Conflicts) != 1 {
		t.Fatalf("conflict status: %+v, %v", status, err)
	}
	conflict := status.Conflicts[0]
	if conflict.Kind() != ConflictKindEdited || !conflict.Mergeable() {
		t.Fatalf("kind %q mergeable %t", conflict.Kind(), conflict.Mergeable())
	}
	want := []string{ConflictFieldTitle, ConflictFieldNotes, ConflictFieldDate, ConflictFieldCompleted, ConflictFieldLinks}
	if got := conflict.DifferingFields(); !slices.Equal(got, want) {
		t.Fatalf("differing fields: %v", got)
	}

	for _, bad := range []TaskConflictResolution{
		{Choice: "both"},
		{Choice: ConflictKeepLocal, Fields: map[string]string{"title": "remote"}},
		{Choice: ConflictMerge, Fields: map[string]string{"color": "remote"}},
		{Choice: ConflictMerge, Fields: map[string]string{"title": "server"}},
	} {
		if err := store.ResolveTaskConflict(ctx, local.ID, local.Version, remote.Version, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	merge := TaskConflictResolution{Choice: ConflictMerge, Fields: map[string]string{
		ConflictFieldTitle: ConflictKeepRemote, ConflictFieldNotes: ConflictKeepLocal,
		ConflictFieldDate: ConflictKeepRemote, ConflictFieldCompleted: ConflictKeepRemote,
	}}
	if err := store.ResolveTaskConflict(ctx, local.ID, local.Version, 1, merge); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale remote version: %v", err)
	}
	if err := store.ResolveTaskConflict(ctx, "missing", 1, 1, merge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing conflict: %v", err)
	}
	if err := store.ResolveTaskConflict(ctx, local.ID, local.Version, remote.Version, merge); err != nil {
		t.Fatal(err)
	}

	merged, err := store.Get(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Title != "Phone title" || merged.Description != "Desktop notes" || merged.ScheduledDate != "2026-12-03" ||
		merged.CompletedAt == nil || !merged.CompletedAt.Equal(completed) || merged.Links[0].URL != "https://example.com/base" {
		t.Fatalf("merged task: %+v", merged)
	}
	if merged.Version != local.Version+1 {
		t.Fatalf("merge must bump the local optimistic version: %d -> %d", local.Version, merged.Version)
	}
	if _, err := store.Act(ctx, local.ID, Action{Op: "rename", Title: ptr("stale"), Version: local.Version}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale local edit after merge: %v", err)
	}
	op := nextSyncOperation(t, store)
	if op.BaseVersion != remote.Version || op.Task.Version != remote.Version+1 || op.Task.Title != merged.Title ||
		op.Task.Description != merged.Description {
		t.Fatalf("queued merge: %+v", op)
	}
	status, err = store.SyncStatus(ctx)
	if err != nil || len(status.Conflicts) != 0 || status.Pending != 1 {
		t.Fatalf("status after merge: %+v, %v", status, err)
	}
}

func TestResolveTaskConflictMergeMatchingOneSideUsesWholeVersionPath(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name   string
		source string
	}{{"local", ConflictKeepLocal}, {"remote", ConflictKeepRemote}} {
		t.Run(tc.name, func(t *testing.T) {
			store := openTest(t)
			local, remote := conflictedTask(t, store, func(remote *Task) { remote.Title = "Phone title" })
			fields := map[string]string{}
			for _, field := range ConflictFields {
				fields[field] = tc.source
			}
			if err := store.ResolveTaskConflict(ctx, local.ID, local.Version, remote.Version,
				TaskConflictResolution{Choice: ConflictMerge, Fields: fields}); err != nil {
				t.Fatal(err)
			}
			got, err := store.Get(ctx, local.ID)
			if err != nil {
				t.Fatal(err)
			}
			status, err := store.SyncStatus(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tc.source == ConflictKeepLocal {
				// Keep local leaves the local row untouched and queues it.
				if got.Version != local.Version || got.Title != local.Title || status.Pending != 1 {
					t.Fatalf("keep local: %+v pending %d", got, status.Pending)
				}
			} else if got.Title != remote.Title || status.Pending != 0 {
				t.Fatalf("keep remote: %+v pending %d", got, status.Pending)
			}
		})
	}
}

func TestResolveTaskConflictDeletedVersionsCannotBeMerged(t *testing.T) {
	ctx := t.Context()
	store := openTest(t)
	deleted := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	local, remote := conflictedTask(t, store, func(remote *Task) { remote.DeletedAt = &deleted })
	status, err := store.SyncStatus(ctx)
	if err != nil || len(status.Conflicts) != 1 {
		t.Fatal(err)
	}
	if conflict := status.Conflicts[0]; conflict.Kind() != ConflictKindRemoteDeleted || conflict.Mergeable() {
		t.Fatalf("kind %q mergeable %t", conflict.Kind(), conflict.Mergeable())
	}
	merge := TaskConflictResolution{Choice: ConflictMerge, Fields: map[string]string{ConflictFieldTitle: ConflictKeepRemote}}
	if err := store.ResolveTaskConflict(ctx, local.ID, local.Version, remote.Version, merge); !errors.Is(err, ErrInvalid) {
		t.Fatalf("merged a deletion: %v", err)
	}
	// Keeping the local edit restores the task on the server.
	if err := store.ResolveSyncConflict(ctx, local.ID, local.Version, remote.Version, true); err != nil {
		t.Fatal(err)
	}
	op := nextSyncOperation(t, store)
	if op.Task.DeletedAt != nil || op.BaseVersion != remote.Version {
		t.Fatalf("keep edited local version: %+v", op)
	}
}

func TestResolveTaskConflictLocalDeletionKind(t *testing.T) {
	ctx := t.Context()
	store := openTest(t)
	bindSyncTest(t, store)
	task := createTest(t, store)
	first := nextSyncOperation(t, store)
	if _, err := store.AcknowledgeSync(ctx, first); err != nil {
		t.Fatal(err)
	}
	local, err := store.Act(ctx, task.ID, Action{Op: "delete_item", Version: task.Version})
	if err != nil {
		t.Fatal(err)
	}
	op := nextSyncOperation(t, store)
	remote := first.Task
	remote.Version, remote.Title = 2, "Edited on phone"
	if err := store.RecordSyncConflict(ctx, op, &remote); err != nil {
		t.Fatal(err)
	}
	status, err := store.SyncStatus(ctx)
	if err != nil || len(status.Conflicts) != 1 || status.Conflicts[0].Kind() != ConflictKindLocalDeleted {
		t.Fatalf("local deletion conflict: %+v, %v", status, err)
	}
	if err := store.ResolveSyncConflict(ctx, task.ID, local.Version, remote.Version, false); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Get(ctx, task.ID)
	if err != nil || restored.Title != "Edited on phone" || restored.DeletedAt != nil {
		t.Fatalf("keep remote edit restores the task: %+v, %v", restored, err)
	}
}
