package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Conflict choices shared by the CLI and the local web API.
const (
	ConflictKeepLocal  = "local"
	ConflictKeepRemote = "remote"
	ConflictMerge      = "merge"
)

// Task fields that can be chosen independently when merging a conflict.
const (
	ConflictFieldTitle     = "title"
	ConflictFieldNotes     = "notes"
	ConflictFieldDate      = "date"
	ConflictFieldProject   = "project"
	ConflictFieldCompleted = "completed"
	ConflictFieldLinks     = "links"
)

// ConflictFields lists the mergeable fields in display order.
var ConflictFields = []string{
	ConflictFieldTitle, ConflictFieldNotes, ConflictFieldDate,
	ConflictFieldProject, ConflictFieldCompleted, ConflictFieldLinks,
}

// Conflict kinds describe which side changed the task's existence.
const (
	ConflictKindEdited        = "edited"
	ConflictKindLocalDeleted  = "local_deleted"
	ConflictKindRemoteDeleted = "remote_deleted"
	ConflictKindRemoteMissing = "remote_missing"
)

// TaskConflictResolution selects a whole version, or a source for each field
// when Choice is ConflictMerge. Fields that are omitted keep the local value.
type TaskConflictResolution struct {
	Choice string            `json:"choice"`
	Fields map[string]string `json:"fields,omitempty"`
}

// conflictError keeps the CLI's message while letting HTTP callers map the
// failure to a status code with errors.Is.
type conflictError struct {
	message string
	kind    error
}

func (e conflictError) Error() string        { return e.message }
func (e conflictError) Is(target error) bool { return target == e.kind }

// Kind reports whether either side deleted the task.
func (c SyncConflict) Kind() string {
	switch {
	case c.Remote == nil:
		return ConflictKindRemoteMissing
	case c.Local.DeletedAt != nil && c.Remote.DeletedAt == nil:
		return ConflictKindLocalDeleted
	case c.Remote.DeletedAt != nil && c.Local.DeletedAt == nil:
		return ConflictKindRemoteDeleted
	default:
		return ConflictKindEdited
	}
}

// Mergeable reports whether per-field merge applies. A deletion is a whole
// version choice, so only two live versions can be merged.
func (c SyncConflict) Mergeable() bool {
	return c.Remote != nil && c.Local.DeletedAt == nil && c.Remote.DeletedAt == nil
}

// DifferingFields lists the mergeable fields whose values differ.
func (c SyncConflict) DifferingFields() []string {
	fields := []string{}
	if c.Remote == nil {
		return fields
	}
	for _, field := range ConflictFields {
		if !sameConflictField(c.Local, *c.Remote, field) {
			fields = append(fields, field)
		}
	}
	return fields
}

func sameConflictField(a, b Task, field string) bool {
	switch field {
	case ConflictFieldTitle:
		return a.Title == b.Title
	case ConflictFieldNotes:
		return a.Description == b.Description
	case ConflictFieldDate:
		return a.ScheduledDate == b.ScheduledDate
	case ConflictFieldProject:
		return a.ProjectID == b.ProjectID
	case ConflictFieldCompleted:
		return (a.CompletedAt == nil) == (b.CompletedAt == nil) &&
			(a.CompletedAt == nil || a.CompletedAt.Equal(*b.CompletedAt))
	case ConflictFieldLinks:
		return slices.Equal(a.Links, b.Links)
	}
	return false
}

func copyConflictField(dst *Task, src Task, field string) {
	switch field {
	case ConflictFieldTitle:
		dst.Title = src.Title
	case ConflictFieldNotes:
		dst.Description = src.Description
	case ConflictFieldDate:
		dst.ScheduledDate = src.ScheduledDate
	case ConflictFieldProject:
		dst.ProjectID = src.ProjectID
	case ConflictFieldCompleted:
		dst.CompletedAt = src.CompletedAt
	case ConflictFieldLinks:
		dst.Links = slices.Clone(src.Links)
	}
}

func sameConflictContent(a, b Task) bool {
	for _, field := range ConflictFields {
		if !sameConflictField(a, b, field) {
			return false
		}
	}
	return (a.DeletedAt == nil) == (b.DeletedAt == nil)
}

// mergeConflict builds the merged draft. It returns the whole-version choice
// instead when the selection matches one side, so those paths stay identical.
func mergeConflict(local Task, remote *Task, fields map[string]string, now time.Time) (Task, string, error) {
	if remote == nil || local.DeletedAt != nil || remote.DeletedAt != nil {
		return Task{}, "", fmt.Errorf("deleted tasks cannot be merged by field: %w", ErrInvalid)
	}
	merged := local
	merged.Links = slices.Clone(local.Links)
	for field, source := range fields {
		if !slices.Contains(ConflictFields, field) || (source != ConflictKeepLocal && source != ConflictKeepRemote) {
			return Task{}, "", fmt.Errorf("unknown conflict field %q or source %q: %w", field, source, ErrInvalid)
		}
		if source == ConflictKeepRemote {
			copyConflictField(&merged, *remote, field)
		}
	}
	if merged.Links == nil {
		merged.Links = []Link{}
	}
	switch {
	case sameConflictContent(merged, local):
		return Task{}, ConflictKeepLocal, nil
	case sameConflictContent(merged, *remote):
		return Task{}, ConflictKeepRemote, nil
	}
	if err := validate(merged); err != nil {
		return Task{}, "", fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	merged.UpdatedAt = now
	return merged, ConflictMerge, nil
}

// ResolveTaskConflict is the single resolution path used by the CLI and the
// local web API. The versions must match the conflict the caller inspected.
func (s *Store) ResolveTaskConflict(ctx context.Context, taskID string, localVersion, remoteVersion int, resolution TaskConflictResolution) error {
	if resolution.Choice != ConflictKeepLocal && resolution.Choice != ConflictKeepRemote && resolution.Choice != ConflictMerge {
		return fmt.Errorf("conflict choice must be local, remote, or merge: %w", ErrInvalid)
	}
	if resolution.Choice != ConflictMerge && len(resolution.Fields) != 0 {
		return fmt.Errorf("conflict fields require the merge choice: %w", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var local string
	var remote *string
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(
			(SELECT document FROM tasks WHERE id=c.task_id),
			(SELECT document FROM sync_outbox WHERE task_id=c.task_id ORDER BY number DESC LIMIT 1)),c.remote
		FROM sync_conflicts c WHERE c.task_id=?`, taskID).Scan(&local, &remote)
	if errors.Is(err, sql.ErrNoRows) {
		return conflictError{fmt.Sprintf("no sync conflict for task %q", taskID), ErrNotFound}
	}
	if err != nil {
		return err
	}
	var remoteTask Task
	if remote != nil {
		if err := json.Unmarshal([]byte(*remote), &remoteTask); err != nil {
			return err
		}
	}
	var localTask Task
	if err := json.Unmarshal([]byte(local), &localTask); err != nil {
		return err
	}
	if localTask.Version != localVersion || remoteTask.Version != remoteVersion {
		return conflictError{fmt.Sprintf("sync conflict changed for task %q; read sync status again", taskID), ErrConflict}
	}
	choice := resolution.Choice
	var merged Task
	if choice == ConflictMerge {
		var remotePtr *Task
		if remote != nil {
			remotePtr = &remoteTask
		}
		merged, choice, err = mergeConflict(localTask, remotePtr, resolution.Fields, time.Now().UTC())
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE task_id=?`, taskID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_conflicts WHERE task_id=?`, taskID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_deferred WHERE task_id=?`, taskID); err != nil {
		return err
	}
	switch {
	case choice == ConflictKeepLocal:
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sync_outbox(operation_id,task_id,base_version,document) VALUES(?,?,?,?)`,
			id(), taskID, remoteTask.Version, local); err != nil {
			return err
		}
	case choice == ConflictMerge:
		// Store the merge as a local edit, bumping the local optimistic
		// version, then queue it against the inspected remote version.
		if err := suppressSyncTriggers(ctx, tx, true); err != nil {
			return err
		}
		if err := writeRemoteTask(ctx, tx, merged); err != nil {
			return err
		}
		if err := suppressSyncTriggers(ctx, tx, false); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sync_outbox(operation_id,task_id,base_version,document)
			SELECT ?,id,?,document FROM tasks WHERE id=?`,
			id(), remoteTask.Version, taskID); err != nil {
			return err
		}
	case remote != nil:
		if err := suppressSyncTriggers(ctx, tx, true); err != nil {
			return err
		}
		if err := writeRemoteTask(ctx, tx, remoteTask); err != nil {
			return err
		}
		if err := suppressSyncTriggers(ctx, tx, false); err != nil {
			return err
		}
	default:
		if _, err := tx.ExecContext(ctx, `DELETE FROM task_order WHERE task_id=?`, taskID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tasks WHERE id=?`, taskID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sync_versions(task_id,version) VALUES(?,?)
		ON CONFLICT(task_id) DO UPDATE SET version=excluded.version`, taskID, remoteTask.Version); err != nil {
		return err
	}
	return tx.Commit()
}
