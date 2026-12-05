/// SQLite schema, ported from `internal/tasks` (schema version 8).
///
/// Tasks are stored as JSON documents so remote snapshots keep every field.
/// Triggers enqueue sync operations in the same transaction as each write,
/// exactly as the Go store does, so no edit can be lost between a write and
/// its queue entry.
///
/// SQL here runs on the system SQLite, which is older on iOS 17 and on
/// macOS CI than on a current Mac (for example, no aggregate `ORDER BY`).
/// Avoid features newer than SQLite 3.39.
enum Schema {
    static let defaultProjectColor = Project.defaultColor
    static let defaultBoardIcon = Board.defaultIcon

    static let v1 = tasks + collections + sync + syncTriggers + collectionSync

    /// Sync limits: rejection codes and the full download after the server
    /// compacts its history (`resync_required`).
    static let v2 = """
    ALTER TABLE sync_rejections ADD COLUMN code TEXT NOT NULL DEFAULT '';
    ALTER TABLE sync_collections ADD COLUMN rejection_code TEXT NOT NULL DEFAULT '';
    CREATE TABLE sync_resync (
        id INTEGER PRIMARY KEY CHECK(id=1)
    );
    CREATE TABLE sync_resync_seen (
        task_id TEXT PRIMARY KEY NOT NULL
    );
    CREATE TABLE sync_resync_report (
        id INTEGER PRIMARY KEY CHECK(id=1),
        moved INTEGER NOT NULL,
        finished_at TEXT NOT NULL
    );

    """

    static let tasks = """
    CREATE TABLE tasks (
        id TEXT PRIMARY KEY,
        completed_at TEXT,
        deleted_at TEXT,
        version INTEGER NOT NULL,
        document JSON NOT NULL
    );
    CREATE TABLE task_order (
        task_id TEXT PRIMARY KEY REFERENCES tasks(id),
        position INTEGER NOT NULL
    );
    CREATE INDEX task_order_position ON task_order(position);
    CREATE TRIGGER tasks_order_insert AFTER INSERT ON tasks BEGIN
        INSERT INTO task_order(task_id,position)
        VALUES(NEW.id,(SELECT COALESCE(MAX(position),0)+1 FROM task_order));
    END;

    """

    static let collections = """
    CREATE TABLE projects (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL COLLATE NOCASE UNIQUE,
        color TEXT NOT NULL DEFAULT '\(defaultProjectColor)',
        workspace_dir TEXT NOT NULL DEFAULT '',
        workspace_prompt TEXT NOT NULL DEFAULT '',
        version INTEGER NOT NULL,
        position INTEGER
    );
    CREATE TABLE boards (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL COLLATE NOCASE UNIQUE,
        icon TEXT NOT NULL DEFAULT '\(defaultBoardIcon)',
        version INTEGER NOT NULL
    );
    CREATE TABLE board_projects (
        board_id TEXT NOT NULL REFERENCES boards(id),
        project_id TEXT NOT NULL REFERENCES projects(id),
        PRIMARY KEY (board_id,project_id)
    );
    CREATE INDEX board_projects_project ON board_projects(project_id);
    CREATE TRIGGER boards_remove_projects BEFORE DELETE ON boards BEGIN
        DELETE FROM board_projects WHERE board_id=OLD.id;
    END;
    CREATE TRIGGER projects_remove_from_boards BEFORE DELETE ON projects BEGIN
        UPDATE boards SET version=version+1 WHERE id IN (
            SELECT board_id FROM board_projects WHERE project_id=OLD.id
        );
        DELETE FROM board_projects WHERE project_id=OLD.id;
    END;

    """

    static let sync = """
    CREATE TABLE sync_binding (
        id INTEGER PRIMARY KEY CHECK(id=1),
        url TEXT NOT NULL,
        account TEXT NOT NULL,
        cursor INTEGER NOT NULL DEFAULT 0,
        applying INTEGER NOT NULL DEFAULT 0
    );
    CREATE TABLE sync_versions (
        task_id TEXT PRIMARY KEY NOT NULL,
        version INTEGER NOT NULL
    );
    CREATE TABLE sync_outbox (
        number INTEGER PRIMARY KEY,
        operation_id TEXT NOT NULL UNIQUE,
        task_id TEXT NOT NULL,
        base_version INTEGER NOT NULL,
        document TEXT NOT NULL,
        attempted INTEGER NOT NULL DEFAULT 0
    );
    CREATE INDEX sync_outbox_task ON sync_outbox(task_id,number);
    CREATE TABLE sync_conflicts (
        task_id TEXT PRIMARY KEY NOT NULL,
        remote TEXT
    );
    CREATE TABLE sync_deferred (
        task_id TEXT PRIMARY KEY NOT NULL,
        version INTEGER NOT NULL,
        document TEXT NOT NULL
    );
    CREATE TABLE sync_rejections (
        task_id TEXT PRIMARY KEY NOT NULL,
        status INTEGER NOT NULL
    );
    -- Retry state for the HTTP client (429 / 5xx backoff). Device-local.
    CREATE TABLE sync_retry (
        id INTEGER PRIMARY KEY CHECK(id=1),
        failures INTEGER NOT NULL DEFAULT 0,
        not_before REAL NOT NULL DEFAULT 0,
        server_not_before REAL NOT NULL DEFAULT 0,
        last_error TEXT NOT NULL DEFAULT '',
        last_success REAL
    );

    """

    // An unsent (attempted=0) snapshot absorbs later edits. Once a snapshot is
    // claimed for upload, the next edit queues a new operation based on it.
    static let enqueueTask = """
        UPDATE sync_outbox SET document=NEW.document
        WHERE task_id=NEW.id AND attempted=0
          AND NOT EXISTS(SELECT 1 FROM sync_rejections WHERE task_id=NEW.id);
        INSERT INTO sync_outbox(operation_id,task_id,base_version,document)
        SELECT famo_id(),NEW.id,CASE
            WHEN EXISTS(SELECT 1 FROM sync_rejections WHERE task_id=NEW.id) THEN
                (SELECT base_version FROM sync_outbox WHERE task_id=NEW.id ORDER BY number LIMIT 1)
            ELSE COALESCE(
                (SELECT base_version+1 FROM sync_outbox WHERE task_id=NEW.id ORDER BY number DESC LIMIT 1),
                (SELECT version FROM sync_versions WHERE task_id=NEW.id),0)
            END,NEW.document
        WHERE NOT EXISTS(SELECT 1 FROM sync_outbox WHERE task_id=NEW.id AND attempted=0)
           OR EXISTS(SELECT 1 FROM sync_rejections WHERE task_id=NEW.id);
        DELETE FROM sync_outbox WHERE task_id=NEW.id
            AND EXISTS(SELECT 1 FROM sync_rejections WHERE task_id=NEW.id)
            AND number<(SELECT MAX(number) FROM sync_outbox WHERE task_id=NEW.id);
        DELETE FROM sync_rejections WHERE task_id=NEW.id;
    """

    static let syncTriggers = """
    CREATE TRIGGER tasks_sync_insert AFTER INSERT ON tasks
    WHEN (SELECT applying=0 FROM sync_binding WHERE id=1)
    BEGIN
    \(enqueueTask)
    END;
    CREATE TRIGGER tasks_sync_update AFTER UPDATE OF document ON tasks
    WHEN (SELECT applying=0 FROM sync_binding WHERE id=1)
    BEGIN
    \(enqueueTask)
    END;

    """

    static let collectionSync = """
    CREATE TABLE sync_collections (
        id INTEGER PRIMARY KEY CHECK(id=1),
        baseline TEXT NOT NULL,
        pending TEXT,
        conflict TEXT,
        rejection INTEGER NOT NULL DEFAULT 0
    );
    CREATE TABLE sync_removed_projects (
        id TEXT PRIMARY KEY
    );
    CREATE TABLE sync_collection_deleted_versions (
        kind TEXT NOT NULL,
        id TEXT NOT NULL,
        version INTEGER NOT NULL,
        PRIMARY KEY (kind,id)
    );
    CREATE TRIGGER projects_sync_deleted_version AFTER DELETE ON projects
    WHEN EXISTS(SELECT 1 FROM sync_binding WHERE id=1)
    BEGIN
        INSERT INTO sync_collection_deleted_versions(kind,id,version) VALUES('project',OLD.id,OLD.version)
        ON CONFLICT(kind,id) DO UPDATE SET version=MAX(version,excluded.version);
    END;
    CREATE TRIGGER boards_sync_deleted_version AFTER DELETE ON boards
    WHEN EXISTS(SELECT 1 FROM sync_binding WHERE id=1)
    BEGIN
        INSERT INTO sync_collection_deleted_versions(kind,id,version) VALUES('board',OLD.id,OLD.version)
        ON CONFLICT(kind,id) DO UPDATE SET version=MAX(version,excluded.version);
    END;

    """
}
