import Foundation

/// The task fields a person compares and chooses between when resolving a
/// sync conflict. Every client offers the same fields with the same meaning:
///
/// - `title`: `title`
/// - `notes`: `description`
/// - `date`: `scheduled_date` (empty means undated)
/// - `project`: `project_id` (empty means unassigned)
/// - `completed`: `completed_at`; compared by whether the task is completed,
///   and the chosen side's timestamp is kept as is
/// - `links`: the whole `links` list, in order
///
/// Deletion is not a field: when either side deleted the task, only keeping
/// one whole version is offered.
public enum ConflictField: String, CaseIterable, Sendable, Hashable, Codable {
    case title, notes, date, project, completed, links

    /// Whether `local` and `remote` differ in this field.
    public func differs(_ local: FamoTask, _ remote: FamoTask) -> Bool {
        switch self {
        case .title: local.title != remote.title
        case .notes: local.description != remote.description
        case .date: local.scheduledDate != remote.scheduledDate
        case .project: local.projectID != remote.projectID
        case .completed: local.isCompleted != remote.isCompleted
        case .links: local.links.map(\.url) != remote.links.map(\.url)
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

public enum ConflictSide: String, Sendable, Hashable, Codable {
    /// This device's draft ("keep mine").
    case local
    /// The server's current snapshot ("keep theirs").
    case remote
}

extension SyncConflict {
    public enum Kind: Sendable, Hashable {
        /// Both sides edited the task; fields can be chosen one by one.
        case edited
        /// The server deleted the task; this device edited it.
        case deletedOnServer
        /// This device deleted the task; the server edited it.
        case deletedHere
        /// The server never had the task.
        case missingOnServer
    }

    public var kind: Kind {
        guard let remote else { return .missingOnServer }
        if remote.isDeleted { return .deletedOnServer }
        if local.isDeleted { return .deletedHere }
        return .edited
    }

    /// Fields that differ between the local draft and the server snapshot, in display order.
    public var differingFields: [ConflictField] {
        guard let remote else { return [] }
        return ConflictField.allCases.filter { $0.differs(local, remote) }
    }

    /// Whether per-field choices are possible for this conflict.
    public var allowsFieldChoices: Bool { kind == .edited }
}

public enum ConflictMerge {
    /// Builds the draft for a per-field resolution. Fields without a choice
    /// keep the local value. The result keeps the local identity, creation
    /// time, and deletion state; the store assigns version and update time.
    public static func merge(local: FamoTask, remote: FamoTask, choices: [ConflictField: ConflictSide]) -> FamoTask {
        var merged = local
        for field in ConflictField.allCases where choices[field] == .remote {
            field.copy(from: remote, into: &merged)
        }
        return merged
    }
}
