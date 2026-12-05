-- Record when each change was accepted so compaction can apply retention windows.
ALTER TABLE sync_changes ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;

UPDATE sync_changes SET created_at = unixepoch();

CREATE INDEX sync_changes_account_created ON sync_changes (account_id, created_at);

ALTER TABLE sync_tasks ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0;

UPDATE sync_tasks SET deleted = (
    SELECT json_extract(c.document, '$.deleted_at') IS NOT NULL
    FROM sync_changes c WHERE c.sequence = sync_tasks.sequence
);

-- Per-account counters for quotas and the compaction horizon. Clients whose
-- cursor is below compacted_through may have missed a purged tombstone.
CREATE TABLE sync_accounts (
    account_id TEXT PRIMARY KEY,
    live_tasks INTEGER NOT NULL DEFAULT 0,
    stored_bytes INTEGER NOT NULL DEFAULT 0,
    compacted_through INTEGER NOT NULL DEFAULT 0,
    compacted_at INTEGER NOT NULL DEFAULT 0
);

INSERT INTO sync_accounts (account_id, live_tasks, stored_bytes)
SELECT c.account_id,
    (SELECT count(*) FROM sync_tasks t WHERE t.account_id = c.account_id AND t.deleted = 0),
    sum(length(CAST(c.document AS BLOB)))
FROM sync_changes c GROUP BY c.account_id;

DROP TRIGGER sync_changes_publish;

CREATE TRIGGER sync_changes_publish AFTER INSERT ON sync_changes
BEGIN
    INSERT INTO sync_accounts (account_id, stored_bytes)
    VALUES (NEW.account_id, length(CAST(NEW.document AS BLOB)))
    ON CONFLICT (account_id) DO UPDATE SET
        stored_bytes = stored_bytes + excluded.stored_bytes;
    INSERT INTO sync_tasks (account_id, task_id, version, sequence, deleted)
    VALUES (
        NEW.account_id, NEW.task_id, NEW.version, NEW.sequence,
        json_extract(NEW.document, '$.deleted_at') IS NOT NULL
    )
    ON CONFLICT (account_id, task_id) DO UPDATE SET
        version = excluded.version,
        sequence = excluded.sequence,
        deleted = excluded.deleted;
END;

CREATE TRIGGER sync_changes_release AFTER DELETE ON sync_changes
BEGIN
    UPDATE sync_accounts
    SET stored_bytes = stored_bytes - length(CAST(OLD.document AS BLOB))
    WHERE account_id = OLD.account_id;
END;

CREATE TRIGGER sync_tasks_count_insert AFTER INSERT ON sync_tasks
BEGIN
    UPDATE sync_accounts SET live_tasks = live_tasks + (NEW.deleted = 0)
    WHERE account_id = NEW.account_id;
END;

CREATE TRIGGER sync_tasks_count_update AFTER UPDATE OF deleted ON sync_tasks
BEGIN
    UPDATE sync_accounts
    SET live_tasks = live_tasks + (NEW.deleted = 0) - (OLD.deleted = 0)
    WHERE account_id = NEW.account_id;
END;

CREATE TRIGGER sync_tasks_count_delete AFTER DELETE ON sync_tasks
BEGIN
    UPDATE sync_accounts SET live_tasks = live_tasks - (OLD.deleted = 0)
    WHERE account_id = OLD.account_id;
END;
