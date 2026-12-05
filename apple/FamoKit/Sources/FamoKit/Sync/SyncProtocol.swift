import Foundation

/// Wire types for sync protocol v1 (see `docs/sync.md` and `sync/protocol-v1.json`).

/// `POST /api/sync/push` body: a full snapshot committed as `base_version + 1`.
public struct SyncOperation: Codable, Hashable, Sendable {
    public var operationID: String
    public var taskID: String
    public var baseVersion: Int
    public var task: FamoTask
    /// The snapshot was claimed for upload before; the server may already have it.
    public var previouslyAttempted: Bool = false

    public init(operationID: String, taskID: String, baseVersion: Int, task: FamoTask, previouslyAttempted: Bool = false) {
        self.operationID = operationID
        self.taskID = taskID
        self.baseVersion = baseVersion
        self.task = task
        self.previouslyAttempted = previouslyAttempted
    }

    enum CodingKeys: String, CodingKey {
        case task
        case operationID = "operation_id"
        case taskID = "task_id"
        case baseVersion = "base_version"
    }
}

/// One accepted change in the server log.
public struct SyncChange: Codable, Hashable, Sendable {
    public var sequence: Int64
    public var task: FamoTask

    public init(sequence: Int64, task: FamoTask) {
        self.sequence = sequence
        self.task = task
    }
}

public struct PushResponse: Codable, Hashable, Sendable {
    public var change: SyncChange
}

public struct PushBatchRequest: Codable, Hashable, Sendable {
    public var operations: [SyncOperation]
}

public struct PushBatchResponse: Codable, Hashable, Sendable {
    public var changes: [SyncChange]
}

/// HTTP 409 body. `current` is `null` when the task does not exist remotely.
public struct TaskConflictResponse: Codable, Hashable, Sendable {
    public var current: FamoTask?

    public init(current: FamoTask?) { self.current = current }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(current, forKey: .current)
    }
}

/// `GET /api/sync/pull?after=N` body.
public struct PullResponse: Codable, Hashable, Sendable {
    public var changes: [SyncChange]
    public var cursor: Int64
    public var hasMore: Bool

    public init(changes: [SyncChange], cursor: Int64, hasMore: Bool) {
        self.changes = changes
        self.cursor = cursor
        self.hasMore = hasMore
    }

    enum CodingKeys: String, CodingKey {
        case changes, cursor
        case hasMore = "has_more"
    }
}

// MARK: Projects and Boards

public struct SyncProject: Codable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var color: String
    public var position: Int?

    public init(id: String, name: String, color: String, position: Int? = nil) {
        self.id = id
        self.name = name
        self.color = color
        self.position = position
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(name, forKey: .name)
        try c.encode(color, forKey: .color)
        try c.encode(position, forKey: .position)
    }
}

public struct SyncBoard: Codable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var icon: String
    public var projectIDs: [String]

    public init(id: String, name: String, icon: String, projectIDs: [String]) {
        self.id = id
        self.name = name
        self.icon = icon
        self.projectIDs = projectIDs
    }

    enum CodingKeys: String, CodingKey {
        case id, name, icon
        case projectIDs = "project_ids"
    }
}

/// The fields of Projects and Boards shared between devices.
public struct CollectionContent: Codable, Hashable, Sendable {
    public var projects: [SyncProject]
    public var boards: [SyncBoard]

    public init(projects: [SyncProject] = [], boards: [SyncBoard] = []) {
        self.projects = projects
        self.boards = boards
    }
}

/// `GET /api/sync/collections` body.
public struct SyncCollections: Codable, Hashable, Sendable {
    public var version: Int64
    public var projects: [SyncProject]
    public var boards: [SyncBoard]

    public init(version: Int64, content: CollectionContent) {
        self.version = version
        self.projects = content.projects
        self.boards = content.boards
    }

    public var content: CollectionContent { CollectionContent(projects: projects, boards: boards) }

    /// Validates and sorts like Go's `SyncCollections.normalize`.
    mutating func normalize() throws {
        let malformed = FamoError.sync("Malformed Project and Board sync response")
        if version < 0 || (version == 0 && (!projects.isEmpty || !boards.isEmpty)) { throw malformed }
        var projectIDs = Set<String>()
        for index in projects.indices {
            var project = projects[index]
            guard !project.id.isEmpty, !projectIDs.contains(project.id), (project.position ?? 0) >= 0,
                  let name = try? CollectionRules.name(project.name, kind: "Project"),
                  let color = try? CollectionRules.color(project.color)
            else { throw FamoError.sync("Invalid synced Project") }
            project.name = name
            project.color = color
            projects[index] = project
            projectIDs.insert(project.id)
        }
        var boardIDs = Set<String>()
        for index in boards.indices {
            var board = boards[index]
            guard !board.id.isEmpty, !boardIDs.contains(board.id),
                  let name = try? CollectionRules.name(board.name, kind: "Board"),
                  Board.icons.contains(board.icon),
                  let ids = try? CollectionRules.projectIDs(board.projectIDs)
            else { throw FamoError.sync("Invalid synced Board") }
            guard ids.allSatisfy(projectIDs.contains) else {
                throw FamoError.sync("Synced Board references a missing Project")
            }
            board.name = name
            board.projectIDs = ids
            boards[index] = board
            boardIDs.insert(board.id)
        }
        projects.sort { $0.id < $1.id }
        boards.sort { $0.id < $1.id }
    }
}

/// `POST /api/sync/collections` body.
public struct CollectionOperation: Codable, Hashable, Sendable {
    public var operationID: String
    public var baseVersion: Int64
    public var projects: [SyncProject]
    public var boards: [SyncBoard]

    public init(operationID: String, baseVersion: Int64, content: CollectionContent) {
        self.operationID = operationID
        self.baseVersion = baseVersion
        self.projects = content.projects
        self.boards = content.boards
    }

    public var content: CollectionContent { CollectionContent(projects: projects, boards: boards) }

    enum CodingKeys: String, CodingKey {
        case projects, boards
        case operationID = "operation_id"
        case baseVersion = "base_version"
    }
}

public struct CollectionConflictResponse: Codable, Hashable, Sendable {
    public var current: SyncCollections
}

// MARK: Status

public struct SyncConflict: Hashable, Sendable {
    public var taskID: String
    public var local: FamoTask
    public var remote: FamoTask?
}

public struct SyncRejection: Hashable, Sendable {
    public var taskID: String
    public var status: Int
    /// The protocol error code, such as `limit_exceeded` or `quota_exceeded`;
    /// empty for a plain HTTP error.
    public var code: String = ""
}

/// The last completed full download after the server compacted history.
public struct SyncResyncReport: Hashable, Sendable {
    /// Tasks moved to Recently Deleted because the server no longer had them.
    public var movedToRecentlyDeleted: Int
    public var finishedAt: Timestamp
}

public struct CollectionConflict: Hashable, Sendable {
    public var local: CollectionContent
    public var remote: SyncCollections
    /// Identifies the local state the user reviewed, for `resolveCollectionConflict`.
    public var localToken: String
}

public struct CollectionSyncStatus: Hashable, Sendable {
    public var version: Int64
    public var pending: Bool
    public var conflict: CollectionConflict?
    public var rejection: Int
    /// The protocol error code of the rejection, such as `quota_exceeded`.
    public var rejectionCode: String = ""
}

public struct SyncStatus: Hashable, Sendable {
    public var url: String = ""
    public var account: String = ""
    public var cursor: Int64 = 0
    public var pending: Int = 0
    public var conflicts: [SyncConflict] = []
    public var rejections: [SyncRejection] = []
    public var collections: CollectionSyncStatus?
    public var lastResync: SyncResyncReport?

    public init() {}

    /// The distinct protocol error codes of rejected task, Project, and Board
    /// changes, sorted. An empty code means a plain HTTP error.
    public var rejectionCodes: [String] {
        var codes = Set(rejections.map(\.code))
        if let collections, collections.rejection != 0 { codes.insert(collections.rejectionCode) }
        return codes.sorted()
    }

    public var isBound: Bool { !url.isEmpty }
}
