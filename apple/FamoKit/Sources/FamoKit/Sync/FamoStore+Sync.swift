import Foundation
import GRDB

/// The persistent side of task sync, ported from `internal/tasks/sync.go`.
///
/// Local edits are queued by SQLite triggers in `sync_outbox`. Each queued
/// snapshot is frozen when it is claimed for upload, so a lost response can
/// be retried with the same operation ID. Remote snapshots for a task with
/// pending local edits are deferred until the push is acknowledged or a
/// conflict is recorded.
extension FamoStore {
    /// Fails if this database already syncs with a different destination.
    public func checkSyncDestination(url: String, account: String) throws {
        _ = try writer.read { db in try Self.checkDestination(db, url: url, account: account) }
    }

    /// Records the destination before any upload and queues every existing task.
    public func bindSync(url: String, account: String) throws {
        try writer.write { db in
            if try Self.checkDestination(db, url: url, account: account) { return }
            try db.execute(sql: "INSERT INTO sync_binding(id,url,account) VALUES(1,?,?)", arguments: [url, account])
            try db.execute(sql: """
                INSERT INTO sync_outbox(operation_id,task_id,base_version,document)
                SELECT famo_id(),t.id,0,t.document
                FROM tasks t LEFT JOIN task_order o ON o.task_id=t.id ORDER BY o.position,t.id
                """)
        }
    }

    static func checkDestination(_ db: Database, url: String, account: String) throws -> Bool {
        guard let row = try Row.fetchOne(db, sql: "SELECT url,account FROM sync_binding WHERE id=1") else { return false }
        if row["url"] != url || row["account"] != account {
            throw FamoError.sync("This database syncs with a different URL or account; use a separate database")
        }
        return true
    }

    /// Claims up to `limit` task heads for upload, freezing their snapshots.
    public func syncOperations(limit: Int) throws -> [SyncOperation] {
        try writer.write { db in
            let rows = try Row.fetchAll(db, sql: """
                SELECT o.operation_id,o.task_id,o.base_version,o.document,o.attempted
                FROM sync_outbox o
                WHERE NOT EXISTS (SELECT 1 FROM sync_conflicts c WHERE c.task_id=o.task_id)
                  AND NOT EXISTS (SELECT 1 FROM sync_rejections r WHERE r.task_id=o.task_id)
                  AND o.number=(SELECT MIN(number) FROM sync_outbox WHERE task_id=o.task_id)
                ORDER BY o.number LIMIT ?
                """, arguments: [limit])
            return try rows.map { row in
                var task = try JSON.decode(FamoTask.self, from: row["document"] as String)
                let base: Int = row["base_version"]
                task.version = base + 1
                let op = SyncOperation(operationID: row["operation_id"], taskID: row["task_id"], baseVersion: base,
                                       task: task, previouslyAttempted: row["attempted"])
                if !op.previouslyAttempted {
                    try db.execute(sql: "UPDATE sync_outbox SET attempted=1 WHERE operation_id=?",
                                   arguments: [op.operationID])
                }
                return op
            }
        }
    }

    public func syncCursor() throws -> Int64 {
        try writer.read { db in try Int64.fetchOne(db, sql: "SELECT cursor FROM sync_binding WHERE id=1") ?? 0 }
    }

    /// Removes acknowledged operations. Returns true if deferred remote changes were applied.
    @discardableResult
    public func acknowledgeSync(_ ops: [SyncOperation]) throws -> Bool {
        let nowDate = environment.now()
        return try writer.write { db in
            var changed = false
            for op in ops {
                try db.execute(sql: "DELETE FROM sync_outbox WHERE operation_id=?", arguments: [op.operationID])
                if db.changesCount == 0 { continue }
                try Self.setSyncVersion(db, taskID: op.taskID, version: op.task.version)
                changed = try Self.applyDeferredChange(db, taskID: op.taskID, now: nowDate) || changed
            }
            return changed
        }
    }

    /// Keeps the local draft and the server's current snapshot for review.
    public func recordSyncConflict(_ op: SyncOperation, remote: FamoTask?) throws {
        let raw = try remote.map(JSON.encode)
        try writer.write { db in
            try db.execute(sql: """
                INSERT INTO sync_conflicts(task_id,remote)
                SELECT o.task_id,CASE WHEN d.version>? THEN d.document ELSE ? END
                FROM sync_outbox o LEFT JOIN sync_deferred d ON d.task_id=o.task_id WHERE o.operation_id=?
                ON CONFLICT(task_id) DO NOTHING
                """, arguments: [remote?.version ?? 0, raw, op.operationID])
        }
    }

    /// Pauses a definitively rejected operation. Edits made while it was in
    /// flight are retried at once with its base version; otherwise the next
    /// local edit replaces the rejected snapshot. `code` is the protocol error
    /// code, kept for status output.
    public func recordSyncRejection(_ op: SyncOperation, status: Int, code: String = "") throws {
        try writer.write { db in
            guard let latest = try Row.fetchOne(db, sql: """
                SELECT operation_id,document FROM sync_outbox
                WHERE task_id=(SELECT task_id FROM sync_outbox WHERE operation_id=?)
                ORDER BY number DESC LIMIT 1
                """, arguments: [op.operationID]) else { return }
            if latest["operation_id"] == op.operationID {
                try db.execute(sql: """
                    INSERT INTO sync_rejections(task_id,status,code) VALUES(?,?,?)
                    ON CONFLICT(task_id) DO UPDATE SET status=excluded.status,code=excluded.code
                    """, arguments: [op.taskID, status, code])
            } else {
                let document: String = latest["document"]
                try db.execute(sql: "DELETE FROM sync_outbox WHERE task_id=?", arguments: [op.taskID])
                try db.execute(sql: """
                    INSERT INTO sync_outbox(operation_id,task_id,base_version,document) VALUES(?,?,?,?)
                    """, arguments: [environment.newID(), op.taskID, op.baseVersion, document])
            }
        }
    }

    /// Applies remote snapshots and advances the cursor in one transaction.
    @discardableResult
    public func applySyncChanges(_ changes: [SyncChange], cursor: Int64) throws -> Bool {
        guard !changes.isEmpty else { return false }
        let nowDate = environment.now()
        return try writer.write { db in
            try Self.suppressTriggers(db, true)
            var changed = false
            for change in changes {
                changed = try Self.applyChange(db, task: change.task, now: nowDate) || changed
                try db.execute(sql: """
                    INSERT OR IGNORE INTO sync_resync_seen(task_id)
                    SELECT ? WHERE EXISTS(SELECT 1 FROM sync_resync)
                    """, arguments: [change.task.id])
            }
            try db.execute(sql: "UPDATE sync_binding SET cursor=MAX(cursor,?) WHERE id=1", arguments: [cursor])
            try Self.suppressTriggers(db, false)
            return changed
        }
    }

    public func syncStatus() throws -> SyncStatus {
        try writer.read { db in
            var status = SyncStatus()
            guard let row = try Row.fetchOne(db, sql: """
                SELECT url,account,cursor,(SELECT COUNT(*) FROM sync_outbox) AS pending FROM sync_binding WHERE id=1
                """) else { return status }
            status.url = row["url"]
            status.account = row["account"]
            status.cursor = row["cursor"]
            status.pending = row["pending"]
            status.conflicts = try Row.fetchAll(db, sql: """
                SELECT c.task_id,
                    COALESCE(t.document,(SELECT document FROM sync_outbox WHERE task_id=c.task_id ORDER BY number DESC LIMIT 1)) AS local,
                    c.remote FROM sync_conflicts c LEFT JOIN tasks t ON t.id=c.task_id ORDER BY c.task_id
                """).map { row in
                    SyncConflict(
                        taskID: row["task_id"], local: try JSON.decode(FamoTask.self, from: row["local"] as String),
                        remote: try (row["remote"] as String?).map { try JSON.decode(FamoTask.self, from: $0) })
                }
            status.rejections = try Row.fetchAll(db, sql: "SELECT task_id,status,code FROM sync_rejections ORDER BY task_id")
                .map { SyncRejection(taskID: $0["task_id"], status: $0["status"], code: $0["code"]) }
            status.collections = try Self.collectionStatus(db)
            if let report = try Row.fetchOne(db, sql: "SELECT moved,finished_at FROM sync_resync_report WHERE id=1"),
               let finished = Timestamp(rawValue: report["finished_at"]) {
                status.lastResync = SyncResyncReport(movedToRecentlyDeleted: report["moved"], finishedAt: finished)
            }
            return status
        }
    }

    /// Resolves a task conflict the user reviewed. Keeping local queues the
    /// local draft against the inspected remote version; keeping remote
    /// writes the remote snapshot (or removes a task the server never had).
    public func resolveSyncConflict(taskID: String, localVersion: Int, remoteVersion: Int, keepLocal: Bool) throws {
        try resolveTaskConflict(taskID: taskID, localVersion: localVersion, remoteVersion: remoteVersion,
                                resolution: keepLocal ? .keepLocal : .keepRemote)
    }

    /// The single resolution path, ported from Go's `ResolveTaskConflict`.
    /// The versions must match the conflict the caller inspected.
    ///
    /// - Throws: `FamoError.notFound` when the task has no conflict,
    ///   `FamoError.conflict` when the conflict changed since it was read, and
    ///   `FamoError.invalid` for a merge of a deleted or missing version or an
    ///   invalid merged task.
    public func resolveTaskConflict(taskID: String, localVersion: Int, remoteVersion: Int,
                                    resolution: TaskConflictResolution) throws {
        let nowDate = environment.now()
        try writer.write { db in
            guard let row = try Row.fetchOne(db, sql: """
                SELECT COALESCE(
                    (SELECT document FROM tasks WHERE id=c.task_id),
                    (SELECT document FROM sync_outbox WHERE task_id=c.task_id ORDER BY number DESC LIMIT 1)) AS local,
                    c.remote FROM sync_conflicts c WHERE c.task_id=?
                """, arguments: [taskID]) else { throw FamoError.notFound }
            let local: String = row["local"]
            let remote: String? = row["remote"]
            let localTask = try JSON.decode(FamoTask.self, from: local)
            let remoteTask = try remote.map { try JSON.decode(FamoTask.self, from: $0) }
            let inspectedRemote = remoteTask?.version ?? 0
            guard localTask.version == localVersion, inspectedRemote == remoteVersion else {
                throw FamoError.conflict
            }
            var outcome: ConflictMerge.Outcome
            switch resolution {
            case .keepLocal: outcome = .keepLocal
            case .keepRemote: outcome = .keepRemote
            case .merge(let fields):
                outcome = try ConflictMerge.merge(local: localTask, remote: remoteTask, fields: fields,
                                                  now: Timestamp(nowDate))
            }
            for table in ["sync_outbox", "sync_conflicts", "sync_deferred"] {
                try db.execute(sql: "DELETE FROM \(table) WHERE task_id=?", arguments: [taskID])
            }
            switch outcome {
            case .keepLocal:
                try db.execute(sql: """
                    INSERT INTO sync_outbox(operation_id,task_id,base_version,document) VALUES(?,?,?,?)
                    """, arguments: [environment.newID(), taskID, inspectedRemote, local])
            case .merged(let merged):
                // Store the merge as a local edit, bumping the local optimistic
                // version, then queue it against the inspected remote version.
                try Self.suppressTriggers(db, true)
                try Self.writeRemoteTask(db, merged, now: nowDate)
                try Self.suppressTriggers(db, false)
                try db.execute(sql: """
                    INSERT INTO sync_outbox(operation_id,task_id,base_version,document)
                    SELECT ?,id,?,document FROM tasks WHERE id=?
                    """, arguments: [environment.newID(), inspectedRemote, taskID])
            case .keepRemote:
                if let remoteTask {
                    try Self.suppressTriggers(db, true)
                    try Self.writeRemoteTask(db, remoteTask, now: nowDate)
                    try Self.suppressTriggers(db, false)
                } else {
                    try db.execute(sql: "DELETE FROM task_order WHERE task_id=?", arguments: [taskID])
                    try db.execute(sql: "DELETE FROM tasks WHERE id=?", arguments: [taskID])
                }
            }
            try db.execute(sql: """
                INSERT INTO sync_versions(task_id,version) VALUES(?,?)
                ON CONFLICT(task_id) DO UPDATE SET version=excluded.version
                """, arguments: [taskID, inspectedRemote])
        }
    }

    /// Keeps one side for every task conflict and the Project and Board
    /// conflict, each resolved as if reviewed one at a time. Returns the
    /// number of conflicts resolved.
    @discardableResult
    public func resolveAllSyncConflicts(keepLocal: Bool) throws -> Int {
        let status = try syncStatus()
        for conflict in status.conflicts {
            try resolveSyncConflict(taskID: conflict.taskID, localVersion: conflict.local.version,
                                    remoteVersion: conflict.remote?.version ?? 0, keepLocal: keepLocal)
        }
        guard let collection = status.collections?.conflict else { return status.conflicts.count }
        try resolveCollectionConflict(localToken: collection.localToken, remoteVersion: collection.remote.version,
                                      keepLocal: keepLocal)
        return status.conflicts.count + 1
    }

    // MARK: Resync after compaction

    /// Restarts the download from cursor 0 after the server reports that the
    /// cursor is older than its compaction horizon. Pending local edits are
    /// kept; remote snapshots already applied are skipped by version.
    public func beginSyncResync() throws {
        try writer.write { db in
            let active = try Bool.fetchOne(db, sql: "SELECT EXISTS(SELECT 1 FROM sync_resync)") ?? false
            if !active {
                try db.execute(sql: "DELETE FROM sync_resync_seen")
                try db.execute(sql: "INSERT INTO sync_resync(id) VALUES(1)")
            }
            try db.execute(sql: "UPDATE sync_binding SET cursor=0 WHERE id=1")
        }
    }

    /// Whether a full download is in progress.
    public func syncResyncActive() throws -> Bool {
        try writer.read { db in try Bool.fetchOne(db, sql: "SELECT EXISTS(SELECT 1 FROM sync_resync)") ?? false }
    }

    /// Runs after a full download reaches the end of the history, like Go's
    /// `FinishSyncResync`. A task this database received from the server
    /// before, but that the server no longer has, was deleted on another
    /// device and its tombstone was compacted away. Such tasks move to
    /// Recently Deleted unless they have pending local edits or an unresolved
    /// conflict, which still go through the normal push and conflict flow.
    /// Returns how many tasks moved; the count is kept for `syncStatus()`.
    @discardableResult
    public func finishSyncResync() throws -> Int {
        let now = environment.timestamp()
        return try writer.write { db in
            guard try Bool.fetchOne(db, sql: "SELECT EXISTS(SELECT 1 FROM sync_resync)") ?? false else { return 0 }
            let gone = try Row.fetchAll(db, sql: """
                SELECT v.task_id,t.document FROM sync_versions v
                LEFT JOIN tasks t ON t.id=v.task_id
                WHERE NOT EXISTS(SELECT 1 FROM sync_resync_seen r WHERE r.task_id=v.task_id)
                  AND NOT EXISTS(SELECT 1 FROM sync_outbox o WHERE o.task_id=v.task_id)
                  AND NOT EXISTS(SELECT 1 FROM sync_conflicts c WHERE c.task_id=v.task_id)
                """)
            try Self.suppressTriggers(db, true)
            var moved = 0
            for row in gone {
                let taskID: String = row["task_id"]
                if let document = row["document"] as String? {
                    var task = try JSON.decode(FamoTask.self, from: document)
                    if task.deletedAt == nil {
                        task.deletedAt = now
                        task.updatedAt = now
                        task.version += 1
                        try db.execute(sql: "UPDATE tasks SET deleted_at=?,version=?,document=? WHERE id=?",
                                       arguments: [now.rawValue, task.version, try JSON.encode(task), taskID])
                        moved += 1
                    }
                }
                // The server no longer knows the task. Restoring it uploads a new task.
                try db.execute(sql: "DELETE FROM sync_versions WHERE task_id=?", arguments: [taskID])
                try db.execute(sql: "DELETE FROM sync_deferred WHERE task_id=?", arguments: [taskID])
            }
            try Self.suppressTriggers(db, false)
            try db.execute(sql: "DELETE FROM sync_resync_seen")
            try db.execute(sql: "DELETE FROM sync_resync")
            try db.execute(sql: """
                INSERT INTO sync_resync_report(id,moved,finished_at) VALUES(1,?,?)
                ON CONFLICT(id) DO UPDATE SET moved=excluded.moved,finished_at=excluded.finished_at
                """, arguments: [moved, now.rawValue])
            return moved
        }
    }

    // MARK: Internals

    static func suppressTriggers(_ db: Database, _ suppress: Bool) throws {
        try db.execute(sql: "UPDATE sync_binding SET applying=? WHERE id=1", arguments: [suppress])
    }

    static func setSyncVersion(_ db: Database, taskID: String, version: Int) throws {
        try db.execute(sql: """
            INSERT INTO sync_versions(task_id,version) VALUES(?,?)
            ON CONFLICT(task_id) DO UPDATE SET version=MAX(sync_versions.version,excluded.version)
            """, arguments: [taskID, version])
    }

    static func applyDeferredChange(_ db: Database, taskID: String, now: Date) throws -> Bool {
        guard let raw = try String.fetchOne(db, sql: """
            DELETE FROM sync_deferred WHERE task_id=?
              AND NOT EXISTS(SELECT 1 FROM sync_outbox WHERE task_id=?)
            RETURNING document
            """, arguments: [taskID, taskID]) else { return false }
        let task = try JSON.decode(FamoTask.self, from: raw)
        try suppressTriggers(db, true)
        let changed = try applyChange(db, task: task, now: now)
        try suppressTriggers(db, false)
        return changed
    }

    static func applyChange(_ db: Database, task: FamoTask, now: Date) throws -> Bool {
        let row = try Row.fetchOne(db, sql: """
            SELECT COALESCE((SELECT version FROM sync_versions WHERE task_id=?),0) AS known,
                   EXISTS(SELECT 1 FROM sync_outbox WHERE task_id=?) AS pending
            """, arguments: [task.id, task.id])!
        let known: Int = row["known"]
        if known >= task.version { return false }
        if row["pending"] as Bool {
            let raw = try JSON.encode(task)
            try db.execute(sql: """
                INSERT INTO sync_deferred(task_id,version,document) VALUES(?,?,?)
                ON CONFLICT(task_id) DO UPDATE SET version=excluded.version,document=excluded.document
                WHERE excluded.version>sync_deferred.version
                """, arguments: [task.id, task.version, raw])
            try db.execute(sql: """
                UPDATE sync_conflicts SET remote=? WHERE task_id=?
                AND COALESCE(json_extract(remote,'$.version'),0)<?
                """, arguments: [raw, task.id, task.version])
            return false
        }
        try writeRemoteTask(db, task, now: now)
        try setSyncVersion(db, taskID: task.id, version: task.version)
        return true
    }

    /// Writes a remote snapshot. The local version keeps increasing so that
    /// editors holding an older copy get a conflict instead of overwriting it.
    static func writeRemoteTask(_ db: Database, _ remote: FamoTask, now: Date) throws {
        var task = remote
        if let localNext = try Int.fetchOne(db, sql: "SELECT MAX(version+1,?) FROM tasks WHERE id=?",
                                            arguments: [task.version, task.id]) {
            task.version = localNext
        } else if task.deletedAt != nil && !canRestore(task, cutoff: now.addingTimeInterval(-deletionRetention)) {
            return // An expired tombstone for a task this device never had.
        }
        if !task.projectID.isEmpty {
            let removed = try Bool.fetchOne(db, sql: """
                SELECT EXISTS(SELECT 1 FROM sync_removed_projects WHERE id=?)
                    AND NOT EXISTS(SELECT 1 FROM projects WHERE id=?)
                """, arguments: [task.projectID, task.projectID]) ?? false
            if removed { task.projectID = "" }
        }
        do {
            try TaskRules.validate(task)
        } catch {
            throw FamoError.sync("Invalid synced task \(task.id): \(error.localizedDescription)")
        }
        try db.execute(sql: """
            INSERT INTO tasks(id,completed_at,deleted_at,version,document) VALUES(?,?,?,?,?)
            ON CONFLICT(id) DO UPDATE SET completed_at=excluded.completed_at,deleted_at=excluded.deleted_at,
                version=excluded.version,document=excluded.document
            """, arguments: [task.id, task.completedAt?.rawValue, task.deletedAt?.rawValue, task.version,
                             try JSON.encode(task)])
    }
}
