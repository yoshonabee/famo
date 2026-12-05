package server

import (
	"errors"
	"net/http"

	"famo/internal/tasks"
	"github.com/go-chi/chi/v5"
)

type taskConflictView struct {
	TaskID        string      `json:"task_id"`
	Kind          string      `json:"kind"`
	Local         tasks.Task  `json:"local"`
	Remote        *tasks.Task `json:"remote"`
	LocalVersion  int         `json:"local_version"`
	RemoteVersion int         `json:"remote_version"`
	Fields        []string    `json:"fields"`
	Mergeable     bool        `json:"mergeable"`
}

type collectionConflictView struct {
	Local         tasks.CollectionContent `json:"local"`
	Remote        tasks.CollectionContent `json:"remote"`
	LocalToken    string                  `json:"local_token"`
	RemoteVersion int64                   `json:"remote_version"`
}

type syncConflictsView struct {
	Count       int                     `json:"count"`
	Tasks       []taskConflictView      `json:"tasks"`
	Collections *collectionConflictView `json:"collections"`
}

type taskConflictTarget struct {
	TaskID        string `json:"task_id"`
	LocalVersion  int    `json:"local_version"`
	RemoteVersion int    `json:"remote_version"`
}

type collectionConflictTarget struct {
	LocalToken    string `json:"local_token"`
	RemoteVersion int64  `json:"remote_version"`
}

type conflictFailure struct {
	TaskID string `json:"task_id,omitempty"`
	Target string `json:"target"`
	Status int    `json:"status"`
	Error  string `json:"error"`
}

func readSyncConflicts(r *http.Request, store *tasks.Store) (syncConflictsView, error) {
	status, err := store.SyncStatus(r.Context())
	if err != nil {
		return syncConflictsView{}, err
	}
	view := syncConflictsView{Tasks: make([]taskConflictView, 0, len(status.Conflicts))}
	for _, conflict := range status.Conflicts {
		item := taskConflictView{
			TaskID: conflict.TaskID, Kind: conflict.Kind(), Local: conflict.Local, Remote: conflict.Remote,
			LocalVersion: conflict.Local.Version, Fields: conflict.DifferingFields(), Mergeable: conflict.Mergeable(),
		}
		if conflict.Remote != nil {
			item.RemoteVersion = conflict.Remote.Version
		}
		view.Tasks = append(view.Tasks, item)
	}
	if status.Collections != nil && status.Collections.Conflict != nil {
		conflict := status.Collections.Conflict
		view.Collections = &collectionConflictView{
			Local: conflict.Local, Remote: conflict.Remote.CollectionContent,
			LocalToken: conflict.LocalToken, RemoteVersion: conflict.Remote.Version,
		}
	}
	view.Count = len(view.Tasks)
	if view.Collections != nil {
		view.Count++
	}
	return view, nil
}

func failureStatus(err error) int {
	switch {
	case errors.Is(err, tasks.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, tasks.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, tasks.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// syncConflictRoutes serves the local web and desktop window. They resolve
// through the same store methods as `famo sync resolve` and
// `famo sync resolve-collections`, including their version checks.
func syncConflictRoutes(r chi.Router, store *tasks.Store) {
	r.Get("/sync/conflicts", func(w http.ResponseWriter, r *http.Request) {
		view, err := readSyncConflicts(r, store)
		if err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, view)
	})
	r.Post("/sync/conflicts/tasks/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			tasks.TaskConflictResolution
			LocalVersion  int `json:"local_version"`
			RemoteVersion int `json:"remote_version"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := store.ResolveTaskConflict(r.Context(), chi.URLParam(r, "id"), in.LocalVersion, in.RemoteVersion, in.TaskConflictResolution); err != nil {
			fail(w, err)
			return
		}
		respondConflicts(w, r, store, nil)
	})
	r.Post("/sync/conflicts/collections/resolve", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Choice string `json:"choice"`
			collectionConflictTarget
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Choice != tasks.ConflictKeepLocal && in.Choice != tasks.ConflictKeepRemote {
			fail(w, tasks.ErrInvalid)
			return
		}
		if err := store.ResolveCollectionConflict(r.Context(), in.LocalToken, in.RemoteVersion, in.Choice == tasks.ConflictKeepLocal); err != nil {
			fail(w, err)
			return
		}
		respondConflicts(w, r, store, nil)
	})
	// Resolving all applies one whole-version choice to each conflict the
	// caller inspected. Each item keeps its own version check, so one stale
	// item is reported without undoing the others.
	r.Post("/sync/conflicts/resolve-all", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Choice      string                    `json:"choice"`
			Tasks       []taskConflictTarget      `json:"tasks"`
			Collections *collectionConflictTarget `json:"collections"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Choice != tasks.ConflictKeepLocal && in.Choice != tasks.ConflictKeepRemote {
			fail(w, tasks.ErrInvalid)
			return
		}
		failures := []conflictFailure{}
		record := func(target, taskID string, err error) {
			failures = append(failures, conflictFailure{TaskID: taskID, Target: target, Status: failureStatus(err), Error: err.Error()})
		}
		for _, item := range in.Tasks {
			err := store.ResolveTaskConflict(r.Context(), item.TaskID, item.LocalVersion, item.RemoteVersion,
				tasks.TaskConflictResolution{Choice: in.Choice})
			if err != nil {
				if failureStatus(err) == http.StatusInternalServerError {
					fail(w, err)
					return
				}
				record("task", item.TaskID, err)
			}
		}
		if in.Collections != nil {
			err := store.ResolveCollectionConflict(r.Context(), in.Collections.LocalToken, in.Collections.RemoteVersion,
				in.Choice == tasks.ConflictKeepLocal)
			if err != nil {
				if failureStatus(err) == http.StatusInternalServerError {
					fail(w, err)
					return
				}
				record("collections", "", err)
			}
		}
		respondConflicts(w, r, store, failures)
	})
}

func respondConflicts(w http.ResponseWriter, r *http.Request, store *tasks.Store, failures []conflictFailure) {
	view, err := readSyncConflicts(r, store)
	if err != nil {
		fail(w, err)
		return
	}
	if failures == nil {
		failures = []conflictFailure{}
	}
	write(w, http.StatusOK, struct {
		syncConflictsView
		Failures []conflictFailure `json:"failures"`
	}{view, failures})
}
