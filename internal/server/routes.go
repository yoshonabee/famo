package server

import (
	"context"
	"log"
	"net/http"

	"famo/internal/agent"
	"famo/internal/tasks"
	"github.com/go-chi/chi/v5"
)

// taskView adds the agent connection that produced the current version, when
// there is one. The stored and synced task documents are unchanged.
type taskView struct {
	tasks.Task
	AgentWrite *tasks.AgentWrite `json:"agent_write,omitempty"`
}

func viewTasks(ctx context.Context, store *tasks.Store, list []tasks.Task) ([]taskView, error) {
	versions := make([]tasks.TaskVersion, len(list))
	for i, t := range list {
		versions[i] = tasks.TaskVersion{ID: t.ID, Version: t.Version}
	}
	writes, err := store.AgentWrites(ctx, versions)
	if err != nil {
		return nil, err
	}
	out := make([]taskView, len(list))
	for i, t := range list {
		out[i] = taskView{Task: t}
		if write, ok := writes[t.ID]; ok {
			out[i].AgentWrite = &write
		}
	}
	return out, nil
}

func writeTasks(w http.ResponseWriter, r *http.Request, store *tasks.Store, status int, list []tasks.Task) {
	views, err := viewTasks(r.Context(), store, list)
	if err != nil {
		fail(w, err)
		return
	}
	write(w, status, views)
}

func writeTask(w http.ResponseWriter, r *http.Request, store *tasks.Store, status int, t tasks.Task) {
	views, err := viewTasks(r.Context(), store, []tasks.Task{t})
	if err != nil {
		fail(w, err)
		return
	}
	write(w, status, views[0])
}

// recordAgentWrites remembers which connection wrote each task version.
// The record is informational, so a failure doesn't fail the write.
func recordAgentWrites(r *http.Request, store *tasks.Store, op string, written ...tasks.Task) {
	p := principalFrom(r)
	if p.ui {
		return
	}
	for _, t := range written {
		if err := store.RecordAgentWrite(r.Context(), t.ID, t.Version, p.token, op); err != nil {
			log.Printf("record agent write: %v", err)
		}
	}
}

func actionScope(op string) string {
	if op == "complete_task" {
		return tasks.ScopeComplete
	}
	return tasks.ScopeWrite
}

func protectedRoutes(r chi.Router, store *tasks.Store, m mode, auth *authenticator) {
	read := func(h http.HandlerFunc) http.HandlerFunc { return require(tasks.ScopeRead, h) }
	writeScope := func(h http.HandlerFunc) http.HandlerFunc { return require(tasks.ScopeWrite, h) }

	r.Get("/agent/workspace", read(func(w http.ResponseWriter, r *http.Request) {
		workspace, err := store.Workspace(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		write(w, 200, workspace)
	}))
	r.Post("/agent/workspace", require(tasks.ScopeWorkspace, func(w http.ResponseWriter, r *http.Request) {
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
	}))
	if m != modeDesktopAgent {
		r.Post("/tasks/recently-deleted/cleanup", requireUI(func(w http.ResponseWriter, r *http.Request) {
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
		}))
		connectionRoutes(r, store, auth)
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler { return requireUI(next.ServeHTTP) })
			r.Get("/export", exportHandler(store))
			syncConflictRoutes(r, store)
		})
	}
	projectRoutes(r, store)
	boardRoutes(r, store)
	r.Get("/tasks", read(func(w http.ResponseWriter, r *http.Request) {
		list, err := store.List(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		writeTasks(w, r, store, 200, list)
	}))
	r.Get("/tasks/recently-deleted", read(func(w http.ResponseWriter, r *http.Request) {
		list, err := store.ListRecentlyDeleted(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		writeTasks(w, r, store, 200, list)
	}))
	r.Post("/tasks", writeScope(func(w http.ResponseWriter, r *http.Request) {
		var in tasks.CreateInput
		if !decode(w, r, &in) {
			return
		}
		t, err := store.Create(r.Context(), in)
		if err != nil {
			fail(w, err)
			return
		}
		recordAgentWrites(r, store, "create", t)
		writeTask(w, r, store, 201, t)
	}))
	r.Post("/tasks/reorder", writeScope(func(w http.ResponseWriter, r *http.Request) {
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
		writeTasks(w, r, store, 200, list)
	}))
	r.Post("/tasks/assign-project", writeScope(func(w http.ResponseWriter, r *http.Request) {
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
		recordAgentWrites(r, store, "assign_project", list...)
		writeTasks(w, r, store, http.StatusOK, list)
	}))
	r.Get("/tasks/{id}", read(func(w http.ResponseWriter, r *http.Request) {
		t, err := store.Get(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeTask(w, r, store, 200, t)
	}))
	r.Get("/tasks/{id}/context", read(func(w http.ResponseWriter, r *http.Request) {
		current, err := store.GetContext(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			fail(w, err)
			return
		}
		views, err := viewTasks(r.Context(), store, []tasks.Task{current.Task})
		if err != nil {
			fail(w, err)
			return
		}
		write(w, 200, struct {
			taskView
			Workspace agent.Workspace `json:"workspace"`
		}{views[0], current.Workspace})
	}))
	r.Post("/tasks/{id}/restore", writeScope(func(w http.ResponseWriter, r *http.Request) {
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
		recordAgentWrites(r, store, "restore", t)
		writeTask(w, r, store, 200, t)
	}))
	r.Post("/tasks/{id}/actions", func(w http.ResponseWriter, r *http.Request) {
		var a tasks.Action
		if !decode(w, r, &a) {
			return
		}
		if scope := actionScope(a.Op); !principalFrom(r).allows(scope) {
			forbiddenScope(w, scope)
			return
		}
		t, err := store.Act(r.Context(), chi.URLParam(r, "id"), a)
		if err != nil {
			fail(w, err)
			return
		}
		recordAgentWrites(r, store, a.Op, t)
		writeTask(w, r, store, 200, t)
	})
}

func connectionRoutes(r chi.Router, store *tasks.Store, auth *authenticator) {
	r.Get("/agent/connections", requireUI(func(w http.ResponseWriter, r *http.Request) {
		if err := auth.pruneIdleSessions(r.Context()); err != nil {
			fail(w, err)
			return
		}
		list, err := store.ListAPITokens(r.Context(), "")
		if err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, list)
	}))
	r.Post("/agent/connections/{id}/revoke", requireUI(func(w http.ResponseWriter, r *http.Request) {
		if !decode(w, r, &struct{}{}) {
			return
		}
		if err := store.RevokeAPIToken(r.Context(), chi.URLParam(r, "id")); err != nil {
			fail(w, err)
			return
		}
		write(w, http.StatusOK, map[string]bool{"ok": true})
	}))
}
