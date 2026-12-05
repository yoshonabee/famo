import Foundation

// Conflict review, ported from `internal/tasks/sync_resolve.go`. The Go
// store, the CLI, the local web API, and this client share the same fields,
// kinds, merge rules, and errors.

/// Task fields that can be chosen independently when merging a conflict,
/// in display order (Go's `ConflictFields`):
///
/// - `title`: `title`
/// - `notes`: `description`
/// - `date`: `scheduled_date`
/// - `project`: `project_id`
/// - `completed`: `completed_at`; equal when both are open or both were
///   completed at the same instant
/// - `links`: the whole `links` list, in order
public enum ConflictField: String, CaseIterable, Sendable, Hashable, Codable {
    case title, notes, date, project, completed, links

    /// Whether `local` and `remote` differ in this field (Go's `sameConflictField`, negated).
    public func differs(_ local: FamoTask, _ remote: FamoTask) -> Bool {
        switch self {
        case .title: local.title != remote.title
        case .notes: local.description != remote.description
        case .date: local.scheduledDate != remote.scheduledDate
        case .project: local.projectID != remote.projectID
        case .completed: local.completedAt?.date != remote.completedAt?.date
        case .links: local.links != remote.links
        }
    }

    /// Copies this field from `source` into `task`.
    func copy(from source: FamoTask, into task: inout FamoTask) {
        switch self {
        case .title: task.title = source.title
        case .notes: task.description = source.description
        case .date: task.scheduledDate = source.scheduledDate
        case .project: task.projectID = source.projectID
        case .completed: task.completedAt = source.completedAt
        case .links: task.links = source.links
        }
    }
}

/// The source of a field in a merge (Go's `ConflictKeepLocal` / `ConflictKeepRemote`).
public enum ConflictSide: String, Sendable, Hashable, Codable {
    /// This device's draft ("keep mine").
    case local
    /// The server's current snapshot ("keep theirs").
    case remote
}

/// A whole version, or a source per field (Go's `TaskConflictResolution`).
/// Fields omitted from a merge keep the local value.
public enum TaskConflictResolution: Sendable, Hashable {
    case keepLocal
    case keepRemote
    case merge([ConflictField: ConflictSide])
}

extension SyncConflict {
    /// Which side changed the task's existence (Go's `Kind`).
    public enum Kind: String, Sendable, Hashable {
        /// Both versions exist (including when both sides deleted the task).
        case edited
        /// This device deleted the task; the server edited it.
        case localDeleted = "local_deleted"
        /// The server deleted the task; this device edited it.
        case remoteDeleted = "remote_deleted"
        /// The server has no version of the task.
        case remoteMissing = "remote_missing"
    }

    public var kind: Kind {
        guard let remote else { return .remoteMissing }
        switch (local.isDeleted, remote.isDeleted) {
        case (true, false): return .localDeleted
        case (false, true): return .remoteDeleted
        default: return .edited
        }
    }

    /// Whether a per-field merge applies (Go's `Mergeable`): only two live
    /// versions can be merged; a deletion is a whole-version choice.
    public var allowsFieldChoices: Bool {
        guard let remote else { return false }
        return !local.isDeleted && !remote.isDeleted
    }

    /// Fields that differ between the local draft and the server snapshot, in display order.
    public var differingFields: [ConflictField] {
        guard let remote else { return [] }
        return ConflictField.allCases.filter { $0.differs(local, remote) }
    }
}

public enum ConflictMerge {
    public enum Outcome: Equatable, Sendable {
        /// The selection matches the local version; resolve as keep local.
        case keepLocal
        /// The selection matches the remote version; resolve as keep remote.
        case keepRemote
        /// The merged draft, with `updatedAt` set to the merge time.
        case merged(FamoTask)
    }

    /// Builds the merged draft (Go's `mergeConflict`). When the result has
    /// the same content as one side, that whole-version choice is returned
    /// instead, so those paths stay identical.
    public static func merge(local: FamoTask, remote: FamoTask?, fields: [ConflictField: ConflictSide],
                             now: Timestamp) throws -> Outcome {
        guard let remote, !local.isDeleted, !remote.isDeleted else {
            throw FamoError.invalid("Deleted tasks cannot be merged by field")
        }
        var merged = local
        for field in ConflictField.allCases where fields[field] == .remote {
            field.copy(from: remote, into: &merged)
        }
        if sameContent(merged, local) { return .keepLocal }
        if sameContent(merged, remote) { return .keepRemote }
        try TaskRules.validate(merged)
        merged.updatedAt = now
        return .merged(merged)
    }

    static func sameContent(_ a: FamoTask, _ b: FamoTask) -> Bool {
        !ConflictField.allCases.contains { $0.differs(a, b) } && a.isDeleted == b.isDeleted
    }
}
