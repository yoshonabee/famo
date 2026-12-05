import Foundation
import GRDB

/// Repository for tasks, Projects, and Boards, ported from `internal/tasks.Store`.
///
/// Every write takes the version the caller last read and fails with
/// `FamoError.conflict` when the record has changed since then.
public final class FamoStore: Sendable {
    public let database: AppDatabase
    var writer: any DatabaseWriter { database.writer }
    var environment: FamoEnvironment { database.environment }

    /// Deleted tasks can be restored for seven days, then they are purged.
    public static let deletionRetention: TimeInterval = 7 * 24 * 60 * 60

    public init(database: AppDatabase) {
        self.database = database
    }

    // MARK: Tasks

    /// Active tasks: open tasks first in manual order, then completed tasks.
    public func tasks() throws -> [FamoTask] {
        try writer.read { db in
            try Self.decodeTasks(db, sql: """
                SELECT t.document FROM tasks t JOIN task_order o ON o.task_id=t.id
                WHERE t.deleted_at IS NULL ORDER BY t.completed_at IS NOT NULL,o.position,t.id
                """)
        }
    }

    public func task(id: String) throws -> FamoTask {
        try writer.read { db in try Self.activeTask(db, id: id) }
    }

    @discardableResult
    public func createTask(_ input: CreateTaskInput) throws -> FamoTask {
        let now = environment.timestamp()
        var links = TaskRules.trimmedLinks(input.links)
        if links.isEmpty { links = [] }
        let task = FamoTask(
            id: environment.newID(), title: input.title.trimmingCharacters(in: .whitespacesAndNewlines),
            scheduledDate: input.scheduledDate, projectID: input.projectID, description: input.description,
            createdAt: now, updatedAt: now, version: 1, links: links)
        try TaskRules.validate(task)
        try SyncLimits.check(task)
        let document = try JSON.encode(task)
        try writer.write { db in
            try db.execute(sql: """
                INSERT INTO tasks(id,version,document)
                SELECT ?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM projects WHERE id=?)
                """, arguments: [task.id, task.version, document, task.projectID, task.projectID])
            if db.changesCount != 1 { throw FamoError.invalid("Project not found") }
        }
        return task
    }

    /// Applies an edit if `version` still matches the stored task.
    @discardableResult
    public func act(_ action: TaskAction, on id: String, version: Int) throws -> FamoTask {
        try writer.write { db in try Self.apply(db, action, on: id, version: version, now: environment.timestamp()) }
    }

    /// Applies the same edit to several tasks atomically: if any task changed
    /// since it was read, nothing is saved and the call fails with a conflict.
    @discardableResult
    public func act(_ action: TaskAction, on items: [TaskVersion]) throws -> [FamoTask] {
        guard !items.isEmpty else { throw FamoError.invalid("Select at least one task") }
        guard Set(items.map(\.id)).count == items.count, items.allSatisfy({ !$0.id.isEmpty }) else {
            throw FamoError.invalid("Each task needs a unique ID and a valid version")
        }
        let now = environment.timestamp()
        return try writer.write { db in
            try items.map { try Self.apply(db, action, on: $0.id, version: $0.version, now: now) }
        }
    }

    static func apply(_ db: Database, _ action: TaskAction, on id: String, version: Int, now: Timestamp) throws -> FamoTask {
        var task = try activeTask(db, id: id)
        if task.version != version { throw FamoError.conflict }
        try TaskRules.apply(action, to: &task, now: now)
        var projectToValidate = ""
        if case .update(_, _, .some, _, _) = action {
            projectToValidate = task.projectID
            try validateProject(db, id: projectToValidate)
        }
        try db.execute(sql: """
            UPDATE tasks SET completed_at=?,deleted_at=?,version=?,document=?
            WHERE id=? AND version=? AND deleted_at IS NULL
              AND (?='' OR EXISTS(SELECT 1 FROM projects WHERE id=?))
            """, arguments: [
                task.completedAt?.rawValue, task.deletedAt?.rawValue, task.version, try JSON.encode(task),
                id, version, projectToValidate, projectToValidate,
            ])
        if db.changesCount != 1 { throw FamoError.conflict }
        return task
    }

    /// Replaces the selected open tasks' order slots, keeping others in place.
    public func reorder(_ ids: [String]) throws {
        guard ids.count >= 2 else { throw FamoError.invalid("Sorting needs at least two tasks") }
        guard Set(ids).count == ids.count, !ids.contains("") else {
            throw FamoError.invalid("Task IDs must be unique and not blank")
        }
        let wanted = Set(ids)
        try writer.write { db in
            let rows = try Row.fetchAll(db, sql: """
                SELECT t.id,o.position FROM tasks t JOIN task_order o ON o.task_id=t.id
                WHERE t.completed_at IS NULL AND t.deleted_at IS NULL ORDER BY o.position
                """)
            let positions: [Int64] = rows.filter { wanted.contains($0["id"]) }.map { $0["position"] }
            guard positions.count == ids.count else {
                throw FamoError.invalid("The order includes missing or completed tasks; reload and try again")
            }
            for (index, id) in ids.enumerated() {
                try db.execute(sql: "UPDATE task_order SET position=? WHERE task_id=?",
                               arguments: [positions[index], id])
            }
        }
    }

    public struct TaskVersion: Sendable, Hashable {
        public var id: String
        public var version: Int
        public init(id: String, version: Int) {
            self.id = id
            self.version = version
        }
    }

    /// Assigns (or clears with an empty ID) a Project on several tasks atomically.
    @discardableResult
    public func assignProject(_ projectID: String, to items: [TaskVersion]) throws -> [FamoTask] {
        guard !items.isEmpty else { throw FamoError.invalid("Select at least one task") }
        guard Set(items.map(\.id)).count == items.count, items.allSatisfy({ !$0.id.isEmpty && $0.version >= 1 }) else {
            throw FamoError.invalid("Each task needs a unique ID and a valid version")
        }
        let now = environment.timestamp().rawValue
        return try writer.write { db in
            try items.map { item in
                let document = try String.fetchOne(db, sql: """
                    UPDATE tasks
                    SET version=version+1,
                        document=json_patch(document,json_object('project_id',NULLIF(?,''),'version',version+1,'updated_at',?))
                    WHERE id=? AND version=? AND deleted_at IS NULL
                      AND (?='' OR EXISTS(SELECT 1 FROM projects WHERE id=?))
                    RETURNING document
                    """, arguments: [projectID, now, item.id, item.version, projectID, projectID])
                guard let document else {
                    try Self.validateProject(db, id: projectID)
                    _ = try Self.activeTask(db, id: item.id)
                    throw FamoError.conflict
                }
                return try JSON.decode(FamoTask.self, from: document)
            }
        }
    }

    // MARK: Recently deleted

    public func recentlyDeleted() throws -> [FamoTask] {
        let cutoff = environment.now().addingTimeInterval(-Self.deletionRetention)
        let list = try writer.read { db in
            try Self.decodeTasks(db, sql: "SELECT document FROM tasks WHERE deleted_at IS NOT NULL")
        }
        return list.filter { Self.canRestore($0, cutoff: cutoff) }.sorted {
            if $0.deletedAt != $1.deletedAt { return $0.deletedAt! > $1.deletedAt! }
            return $0.id < $1.id
        }
    }

    @discardableResult
    public func restore(id: String, version: Int) throws -> FamoTask {
        let nowDate = environment.now()
        return try writer.write { db in
            guard let raw = try String.fetchOne(
                db, sql: "SELECT document FROM tasks WHERE id=? AND deleted_at IS NOT NULL", arguments: [id])
            else { throw FamoError.notFound }
            var task = try JSON.decode(FamoTask.self, from: raw)
            guard Self.canRestore(task, cutoff: nowDate.addingTimeInterval(-Self.deletionRetention)) else {
                throw FamoError.notFound
            }
            if task.version != version { throw FamoError.conflict }
            task.deletedAt = nil
            task.updatedAt = Timestamp(nowDate)
            task.version += 1
            try db.execute(sql: """
                UPDATE tasks SET deleted_at=NULL,version=?,document=?
                WHERE id=? AND version=? AND deleted_at IS NOT NULL
                """, arguments: [task.version, try JSON.encode(task), id, version])
            if db.changesCount != 1 { throw FamoError.conflict }
            return task
        }
    }

    /// Removes tasks whose restore window has ended. Returns the number removed.
    @discardableResult
    public func purgeExpiredDeleted() throws -> Int {
        let cutoff = environment.now().addingTimeInterval(-Self.deletionRetention)
        return try writer.write { db in
            let rows = try Row.fetchAll(db, sql: """
                SELECT id, json_extract(document,'$.deleted_at') AS deleted_at FROM tasks WHERE deleted_at IS NOT NULL
                """)
            let expired: [String] = rows.compactMap { row in
                guard let raw: String = row["deleted_at"], let stamp = Timestamp(rawValue: raw) else { return nil }
                return stamp.date > cutoff ? nil : row["id"]
            }
            guard !expired.isEmpty else { return 0 }
            let ids = try JSON.encode(expired)
            try db.execute(sql: "DELETE FROM task_order WHERE task_id IN (SELECT value FROM json_each(?))", arguments: [ids])
            try db.execute(sql: "DELETE FROM tasks WHERE id IN (SELECT value FROM json_each(?))", arguments: [ids])
            return db.changesCount
        }
    }

    /// When a deleted task stops being restorable and may be purged.
    public static func purgeDate(of task: FamoTask) -> Date? {
        task.deletedAt.map { $0.date.addingTimeInterval(deletionRetention) }
    }

    /// Whole days left to restore a deleted task, rounded up; 0 once expired.
    public static func daysLeftToRestore(_ task: FamoTask, now: Date) -> Int {
        guard let purge = purgeDate(of: task) else { return 0 }
        let remaining = purge.timeIntervalSince(now)
        return remaining <= 0 ? 0 : Int((remaining / 86_400).rounded(.up))
    }

    static func canRestore(_ task: FamoTask, cutoff: Date) -> Bool {
        guard let deleted = task.deletedAt else { return false }
        return deleted.date > cutoff
    }

    // MARK: Helpers

    static func activeTask(_ db: Database, id: String) throws -> FamoTask {
        guard let raw = try String.fetchOne(
            db, sql: "SELECT document FROM tasks WHERE id=? AND deleted_at IS NULL", arguments: [id])
        else { throw FamoError.notFound }
        return try JSON.decode(FamoTask.self, from: raw)
    }

    static func decodeTasks(_ db: Database, sql: String, arguments: StatementArguments = []) throws -> [FamoTask] {
        try String.fetchAll(db, sql: sql, arguments: arguments).map { try JSON.decode(FamoTask.self, from: $0) }
    }

    static func validateProject(_ db: Database, id: String) throws {
        guard !id.isEmpty else { return }
        let exists = try Bool.fetchOne(db, sql: "SELECT EXISTS(SELECT 1 FROM projects WHERE id=?)", arguments: [id]) ?? false
        if !exists { throw FamoError.invalid("Project not found") }
    }
}
