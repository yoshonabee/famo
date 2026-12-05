import CryptoKit
import Foundation
import GRDB

/// Projects and Boards sync as one versioned collection, ported from
/// `internal/tasks/sync_collections.go`. When both devices changed the same
/// baseline, both collections are kept for explicit review.
extension FamoStore {
    struct CollectionSyncState: Codable {
        var baseline = SyncCollections(version: 0, content: CollectionContent())
        var pending: CollectionOperation?
        var conflict: SyncCollections?
        var rejection = 0
        var rejectionCode = ""
    }

    /// Persists the push (if any) before it can be sent. Returns the operation
    /// to send and whether local Projects or Boards changed.
    public func prepareCollectionSync(remote: SyncCollections) throws -> (operation: CollectionOperation?, changed: Bool) {
        var remote = remote
        try remote.normalize()
        return try writer.write { db in
            var state = try Self.readCollectionState(db)
            if let pending = state.pending, state.rejection == 0 { return (pending, false) }
            if remote.version < state.baseline.version
                || (remote.version == state.baseline.version && remote.content != state.baseline.content) {
                throw FamoError.sync("Collection sync version went backwards or changed without a version")
            }
            let local = try Self.readCollectionContent(db)
            let remoteChanged = remote.content != state.baseline.content
            let localChanged = local != state.baseline.content
            let matchesRemote = local == remote.content

            var applied = false
            if matchesRemote || !localChanged {
                if !matchesRemote {
                    try Self.applyCollectionContent(db, current: local, next: remote.content)
                    applied = true
                }
                if remoteChanged && matchesRemote {
                    try Self.recordCollectionProjects(db, previous: state.baseline.content, next: remote.content)
                }
                if remote.version == state.baseline.version && state.pending == nil && state.conflict == nil {
                    return (nil, applied)
                }
                state = CollectionSyncState(baseline: remote)
            } else if remoteChanged {
                state.pending = nil
                state.rejection = 0
                state.conflict = remote
            } else if state.rejection != 0, let pending = state.pending, local == pending.content {
                return (nil, false)
            } else {
                state = CollectionSyncState(
                    baseline: remote,
                    pending: CollectionOperation(operationID: environment.newID(), baseVersion: remote.version, content: local))
            }
            try Self.saveCollectionState(db, state)
            return (state.pending, applied)
        }
    }

    public func confirmCollectionSync(_ op: CollectionOperation, remote: SyncCollections) throws {
        var remote = remote
        try remote.normalize()
        guard remote.version == op.baseVersion + 1, remote.content == op.content else {
            throw FamoError.sync("Malformed collection sync acknowledgement")
        }
        try updateCollectionOperation(op.operationID) { db, state in
            try Self.recordCollectionProjects(db, previous: state.baseline.content, next: remote.content)
            state = CollectionSyncState(baseline: remote)
        }
    }

    public func conflictCollectionSync(_ op: CollectionOperation, remote: SyncCollections) throws {
        var remote = remote
        try remote.normalize()
        guard remote.version > op.baseVersion else { throw FamoError.sync("Malformed collection sync conflict") }
        try updateCollectionOperation(op.operationID) { _, state in
            state.pending = nil
            state.rejection = 0
            state.conflict = remote
        }
    }

    public func rejectCollectionSync(_ op: CollectionOperation, status: Int, code: String = "") throws {
        try updateCollectionOperation(op.operationID) { _, state in
            state.rejection = status
            state.rejectionCode = code
        }
    }

    /// Resolves a collection conflict the user reviewed via `SyncStatus.collections.conflict`.
    public func resolveCollectionConflict(localToken: String, remoteVersion: Int64, keepLocal: Bool) throws {
        try writer.write { db in
            var state = try Self.readCollectionState(db)
            guard let remote = state.conflict else { throw FamoError.sync("No Project or Board sync conflict") }
            let local = try Self.readCollectionContent(db)
            guard try Self.collectionToken(local) == localToken, remote.version == remoteVersion else {
                throw FamoError.sync("The collection sync conflict changed; read the sync status again")
            }
            let baseline = state.baseline.content
            state = CollectionSyncState(baseline: remote)
            if keepLocal {
                // Only retire Projects removed on both devices; local deletions
                // are finalized when the Worker accepts the new snapshot.
                let retained = CollectionContent(projects: remote.projects + local.projects)
                try Self.recordCollectionProjects(db, previous: baseline, next: retained)
                state.pending = CollectionOperation(operationID: environment.newID(), baseVersion: remote.version, content: local)
            } else {
                if local != remote.content {
                    try Self.applyCollectionContent(db, current: local, next: remote.content)
                }
                try Self.recordCollectionProjects(db, previous: baseline, next: remote.content)
            }
            try Self.saveCollectionState(db, state)
        }
    }

    // MARK: Internals

    func updateCollectionOperation(_ operationID: String, _ update: @escaping (Database, inout CollectionSyncState) throws -> Void) throws {
        try writer.write { db in
            var state = try Self.readCollectionState(db)
            guard state.pending?.operationID == operationID else { return }
            try update(db, &state)
            try Self.saveCollectionState(db, state)
        }
    }

    static func readCollectionState(_ db: Database) throws -> CollectionSyncState {
        var state = CollectionSyncState()
        guard let row = try Row.fetchOne(db, sql: "SELECT baseline,pending,conflict,rejection,rejection_code FROM sync_collections WHERE id=1")
        else { return state }
        state.baseline = try JSON.decode(SyncCollections.self, from: row["baseline"] as String)
        state.pending = try (row["pending"] as String?).map { try JSON.decode(CollectionOperation.self, from: $0) }
        state.conflict = try (row["conflict"] as String?).map { try JSON.decode(SyncCollections.self, from: $0) }
        state.rejection = row["rejection"]
        state.rejectionCode = row["rejection_code"]
        return state
    }

    static func saveCollectionState(_ db: Database, _ state: CollectionSyncState) throws {
        try db.execute(sql: """
            INSERT INTO sync_collections(id,baseline,pending,conflict,rejection,rejection_code) VALUES(1,?,?,?,?,?)
            ON CONFLICT(id) DO UPDATE SET baseline=excluded.baseline,pending=excluded.pending,
                conflict=excluded.conflict,rejection=excluded.rejection,rejection_code=excluded.rejection_code
            """, arguments: [try JSON.encode(state.baseline), try state.pending.map(JSON.encode),
                             try state.conflict.map(JSON.encode), state.rejection,
                             // Every path that clears the rejection also clears its code.
                             state.rejection == 0 ? "" : state.rejectionCode])
    }

    static func collectionStatus(_ db: Database) throws -> CollectionSyncStatus {
        let state = try readCollectionState(db)
        let local = try readCollectionContent(db)
        var status = CollectionSyncStatus(
            version: state.baseline.version, pending: state.pending != nil || local != state.baseline.content,
            conflict: nil, rejection: state.rejection, rejectionCode: state.rejectionCode)
        if let remote = state.conflict {
            status.conflict = CollectionConflict(local: local, remote: remote, localToken: try collectionToken(local))
        }
        return status
    }

    static func collectionToken(_ local: CollectionContent) throws -> String {
        let digest = SHA256.hash(data: try JSON.data(local))
        return digest.map { String(format: "%02x", $0) }.joined()
    }

    static func readCollectionContent(_ db: Database) throws -> CollectionContent {
        let projects = try Row.fetchAll(db, sql: "SELECT id,name,color,position FROM projects ORDER BY id").map { row in
            SyncProject(id: row["id"], name: row["name"], color: (row["color"] as String).uppercased(), position: row["position"])
        }
        let boards = try Row.fetchAll(db, sql: """
            SELECT b.id,b.name,b.icon,(
                SELECT json_group_array(project_id) FROM board_projects WHERE board_id=b.id
            ) AS project_ids FROM boards b ORDER BY b.id
            """).map { row in
                SyncBoard(id: row["id"], name: row["name"], icon: row["icon"],
                          projectIDs: try JSON.decode([String].self, from: row["project_ids"] as String).sorted())
            }
        return CollectionContent(projects: projects, boards: boards)
    }

    /// Replaces local Projects and Boards with `next`, keeping device-local
    /// workspace settings and bumping versions only for changed records.
    static func applyCollectionContent(_ db: Database, current: CollectionContent, next: CollectionContent) throws {
        var projectSettings: [String: (dir: String, prompt: String, version: Int)] = [:]
        for row in try Row.fetchAll(db, sql: """
            SELECT id,workspace_dir,workspace_prompt,version FROM projects
            UNION ALL
            SELECT deleted.id,'','',deleted.version FROM sync_collection_deleted_versions deleted
            WHERE kind='project' AND NOT EXISTS(SELECT 1 FROM projects WHERE id=deleted.id)
            """) {
            projectSettings[row[0]] = (row[1], row[2], row[3])
        }
        var boardVersions: [String: Int] = [:]
        for row in try Row.fetchAll(db, sql: """
            SELECT id,version FROM boards
            UNION ALL
            SELECT deleted.id,deleted.version FROM sync_collection_deleted_versions deleted
            WHERE kind='board' AND NOT EXISTS(SELECT 1 FROM boards WHERE id=deleted.id)
            """) {
            boardVersions[row[0]] = row[1]
        }
        let previousProjects = Dictionary(current.projects.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        let previousBoards = Dictionary(current.boards.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })

        // Replace everything in one transaction so name swaps satisfy the unique constraints.
        try db.execute(sql: "DELETE FROM board_projects; DELETE FROM boards; DELETE FROM projects;")
        for project in next.projects {
            var settings = projectSettings[project.id] ?? ("", "", 0)
            let previous = previousProjects[project.id]
            if previous?.name != project.name || previous?.color != project.color { settings.version += 1 }
            try db.execute(sql: """
                INSERT INTO projects(id,name,color,workspace_dir,workspace_prompt,version,position) VALUES(?,?,?,?,?,?,?)
                """, arguments: [project.id, project.name, project.color, settings.dir, settings.prompt,
                                 settings.version, project.position])
        }
        for board in next.boards {
            var version = boardVersions[board.id] ?? 0
            let previous = previousBoards[board.id]
            if previous?.name != board.name || previous?.icon != board.icon || previous?.projectIDs != board.projectIDs {
                version += 1
            }
            try db.execute(sql: "INSERT INTO boards(id,name,icon,version) VALUES(?,?,?,?)",
                           arguments: [board.id, board.name, board.icon, version])
            try insertBoardProjects(db, board: Board(id: board.id, name: board.name, projectIDs: board.projectIDs, version: version))
        }
        try recordCollectionProjects(db, previous: current, next: next)
    }

    /// Tracks Projects removed by sync and clears their task assignments as a
    /// local projection, without queueing task uploads.
    static func recordCollectionProjects(_ db: Database, previous: CollectionContent, next: CollectionContent) throws {
        let retained = Set(next.projects.map(\.id))
        let removed = previous.projects.map(\.id).filter { !retained.contains($0) }
        try db.execute(sql: "DELETE FROM sync_removed_projects WHERE id IN (SELECT value FROM json_each(?))",
                       arguments: [try JSON.encode(next.projects.map(\.id))])
        guard !removed.isEmpty else { return }
        let removedJSON = try JSON.encode(removed)
        try db.execute(sql: "INSERT OR IGNORE INTO sync_removed_projects(id) SELECT value FROM json_each(?)",
                       arguments: [removedJSON])
        try suppressTriggers(db, true)
        try db.execute(sql: """
            UPDATE tasks SET version=version+1,
               document=json_set(json_remove(document,'$.project_id'),'$.version',version+1)
            WHERE json_extract(document,'$.project_id') IN (SELECT value FROM json_each(?))
            """, arguments: [removedJSON])
        try suppressTriggers(db, false)
    }
}
