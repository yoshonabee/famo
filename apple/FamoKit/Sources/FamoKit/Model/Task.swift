import Foundation

public struct TaskLink: Codable, Hashable, Sendable {
    public var url: String
    public init(url: String) { self.url = url }
}

/// A task document. Field names and JSON shape match `internal/tasks.Task`
/// so snapshots can be exchanged with the Go client and the sync Worker.
public struct FamoTask: Codable, Hashable, Sendable, Identifiable {
    public var id: String
    public var title: String
    /// `YYYY-MM-DD`, or empty for an undated task.
    public var scheduledDate: String
    /// Empty when the task is unassigned; omitted from JSON like Go's `omitempty`.
    public var projectID: String
    public var description: String
    public var completedAt: Timestamp?
    public var deletedAt: Timestamp?
    public var createdAt: Timestamp
    public var updatedAt: Timestamp
    public var version: Int
    public var links: [TaskLink]

    public init(
        id: String, title: String, scheduledDate: String = "", projectID: String = "",
        description: String = "", completedAt: Timestamp? = nil, deletedAt: Timestamp? = nil,
        createdAt: Timestamp, updatedAt: Timestamp, version: Int, links: [TaskLink] = []
    ) {
        self.id = id
        self.title = title
        self.scheduledDate = scheduledDate
        self.projectID = projectID
        self.description = description
        self.completedAt = completedAt
        self.deletedAt = deletedAt
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.version = version
        self.links = links
    }

    public var isCompleted: Bool { completedAt != nil }
    public var isDeleted: Bool { deletedAt != nil }

    enum CodingKeys: String, CodingKey {
        case id, title, description, version, links
        case scheduledDate = "scheduled_date"
        case projectID = "project_id"
        case completedAt = "completed_at"
        case deletedAt = "deleted_at"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        scheduledDate = try c.decodeIfPresent(String.self, forKey: .scheduledDate) ?? ""
        projectID = try c.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        description = try c.decodeIfPresent(String.self, forKey: .description) ?? ""
        completedAt = try c.decodeIfPresent(Timestamp.self, forKey: .completedAt)
        deletedAt = try c.decodeIfPresent(Timestamp.self, forKey: .deletedAt)
        createdAt = try c.decode(Timestamp.self, forKey: .createdAt)
        updatedAt = try c.decode(Timestamp.self, forKey: .updatedAt)
        version = try c.decodeIfPresent(Int.self, forKey: .version) ?? 0
        links = try c.decodeIfPresent([TaskLink].self, forKey: .links) ?? []
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(title, forKey: .title)
        try c.encode(scheduledDate, forKey: .scheduledDate)
        if !projectID.isEmpty { try c.encode(projectID, forKey: .projectID) }
        try c.encode(description, forKey: .description)
        // Go encodes nil pointers as explicit nulls.
        try c.encode(completedAt, forKey: .completedAt)
        try c.encode(deletedAt, forKey: .deletedAt)
        try c.encode(createdAt, forKey: .createdAt)
        try c.encode(updatedAt, forKey: .updatedAt)
        try c.encode(version, forKey: .version)
        try c.encode(links, forKey: .links)
    }
}

public struct CreateTaskInput: Sendable, Hashable {
    public var title: String
    public var scheduledDate: String
    public var projectID: String
    public var description: String
    public var links: [TaskLink]

    public init(title: String, scheduledDate: String = "", projectID: String = "",
                description: String = "", links: [TaskLink] = []) {
        self.title = title
        self.scheduledDate = scheduledDate
        self.projectID = projectID
        self.description = description
        self.links = links
    }
}

/// A versioned edit, mirroring `internal/tasks.Action`.
public enum TaskAction: Sendable, Hashable {
    case rename(String)
    case complete
    case reopen
    case delete
    case addLinks([TaskLink])
    case removeLink(index: Int)
    /// `nil` leaves a field unchanged; an empty string clears the date or Project.
    case update(title: String? = nil, scheduledDate: String? = nil, projectID: String? = nil,
                description: String? = nil, links: [TaskLink] = [])
}

public enum FamoError: Error, Equatable, Sendable, LocalizedError {
    /// The record changed since it was read (optimistic version mismatch).
    case conflict
    case notFound
    case invalid(String)
    case sync(String)

    public var errorDescription: String? {
        switch self {
        case .conflict: "The item changed. Reload it and try again."
        case .notFound: "The item was not found."
        case .invalid(let reason): reason
        case .sync(let reason): reason
        }
    }
}

enum TaskRules {
    static func validate(_ task: FamoTask) throws {
        if task.title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            throw FamoError.invalid("Enter a task title")
        }
        if !task.scheduledDate.isEmpty && !TaskDate.isValid(task.scheduledDate) {
            throw FamoError.invalid("The task date must be a valid YYYY-MM-DD or empty")
        }
        for link in task.links {
            guard let url = URLComponents(string: link.url), let host = url.host, !host.isEmpty,
                  url.scheme == "https" || url.scheme == "http"
            else { throw FamoError.invalid("Links need a valid HTTP or HTTPS URL") }
        }
    }

    static func trimmedLinks(_ links: [TaskLink]) -> [TaskLink] {
        links.map { TaskLink(url: $0.url.trimmingCharacters(in: .whitespacesAndNewlines)) }
    }

    /// Applies `action` and bumps the version, like Go's `apply`.
    static func apply(_ action: TaskAction, to task: inout FamoTask, now: Timestamp) throws {
        let before = task
        var added: [TaskLink] = []
        switch action {
        case .rename(let title):
            let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty { throw FamoError.invalid("Enter a task title") }
            task.title = trimmed
        case .delete:
            task.deletedAt = now
        case .reopen:
            if task.completedAt == nil { throw FamoError.invalid("The task is not completed") }
            task.completedAt = nil
        case .addLinks(let links):
            if links.isEmpty { throw FamoError.invalid("Add a link") }
            added = links
        case .removeLink(let index):
            guard task.links.indices.contains(index) else { throw FamoError.invalid("Link not found") }
            task.links.remove(at: index)
        case .update(let title, let date, let project, let description, let links):
            if let project { task.projectID = project }
            if let date { task.scheduledDate = date }
            if let description { task.description = description }
            if let title { task.title = title.trimmingCharacters(in: .whitespacesAndNewlines) }
            added = links
        case .complete:
            if task.completedAt != nil { throw FamoError.invalid("The task is already completed") }
            task.completedAt = now
        }
        task.links += trimmedLinks(added)
        try validate(task)
        try SyncLimits.check(task, before: before)
        task.version += 1
        task.updatedAt = now
    }
}
