package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrBackupInvalid marks a file that is not a usable Famo database.
var ErrBackupInvalid = errors.New("invalid Famo backup")

// BackupTooNewError reports a database written by a newer Famo.
type BackupTooNewError struct{ Version, Supported int }

func (e *BackupTooNewError) Error() string {
	return fmt.Sprintf("backup database version %d is newer than the supported version %d", e.Version, e.Supported)
}

// BackupSyncBinding is the sync state stored inside a database snapshot.
type BackupSyncBinding struct {
	URL     string
	Account string
	Cursor  int64
	Pending int
}

// BackupInspection describes a database file that passed validation.
type BackupInspection struct {
	SchemaVersion int
	Sync          *BackupSyncBinding // nil when the snapshot was never bound to a sync destination
}

// SupportedSchemaVersion is the newest database version this build can open.
const SupportedSchemaVersion = schemaVersion

// InspectBackup checks that path is an intact Famo SQLite database with the
// expected tables and a schema this build can open or upgrade. It only reads.
func InspectBackup(ctx context.Context, path string) (BackupInspection, error) {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrBackupInvalid}, args...)...)
	}
	db, err := openCleanupDB(path, true)
	if err != nil {
		return BackupInspection{}, invalid("%v", err)
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return BackupInspection{}, invalid("%v", err)
	}
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			rows.Close()
			return BackupInspection{}, invalid("%v", err)
		}
		problems = append(problems, line)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return BackupInspection{}, invalid("%v", err)
	}
	if len(problems) != 1 || problems[0] != "ok" {
		return BackupInspection{}, invalid("integrity_check failed")
	}
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return BackupInspection{}, invalid("%v", err)
	}
	if version > schemaVersion {
		return BackupInspection{}, &BackupTooNewError{Version: version, Supported: schemaVersion}
	}
	required := []string{"tasks"}
	if version >= activeTaskSchemaVersion {
		required = append(required, "task_order", "agent_preferences")
	}
	if version >= projectSchemaVersion {
		required = append(required, "projects")
	}
	if version >= schemaVersion {
		required = append(required, "boards", "board_projects", "sync_binding", "sync_outbox")
	}
	for _, name := range required {
		exists, err := tableExists(ctx, db, name)
		if err != nil {
			return BackupInspection{}, invalid("%v", err)
		}
		if !exists {
			return BackupInspection{}, invalid("missing table %s", name)
		}
	}
	if version >= activeTaskSchemaVersion {
		var hasDocument bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('tasks') WHERE name='document')`).Scan(&hasDocument); err != nil || !hasDocument {
			return BackupInspection{}, invalid("tasks table has no document column")
		}
	}
	inspection := BackupInspection{SchemaVersion: version}
	if version >= schemaVersion {
		var binding BackupSyncBinding
		err := db.QueryRowContext(ctx, `SELECT url,account,cursor,(SELECT COUNT(*) FROM sync_outbox) FROM sync_binding WHERE id=1`).
			Scan(&binding.URL, &binding.Account, &binding.Cursor, &binding.Pending)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return BackupInspection{}, invalid("%v", err)
		default:
			inspection.Sync = &binding
		}
	}
	return inspection, nil
}

// UpgradeDatabase opens path with the normal migrations and closes it again,
// leaving a file that the application can open without further changes. The
// closing checkpoint folds any write-ahead log back into the main file.
func UpgradeDatabase(path string) error {
	store, err := Open(path)
	if err != nil {
		return err
	}
	return store.Close()
}
