/// Field limits shared with the sync Worker and the Go client. The canonical
/// values live in the `limits` section of `sync/protocol-v1.json`; a test keeps
/// these in step. String lengths count Unicode code points, as Go and the
/// Worker do.
public enum SyncLimits {
    public static let titleMaxLength = 500
    public static let descriptionMaxLength = 50_000
    public static let linksMaxCount = 100
    public static let linkURLMaxLength = 4096
    public static let projectNameMaxLength = 80
    public static let boardNameMaxLength = 80

    /// A field over a shared limit. `field` matches the protocol's
    /// `limit_exceeded` response (`title`, `description`, `links`, `link_url`).
    public struct Violation: Hashable, Sendable {
        public var field: String
        public var limit: Int
    }

    static func length(_ text: String) -> Int { text.unicodeScalars.count }

    /// The first field of `task` over a limit. Fields that were already over a
    /// limit in `before` and did not change or grow are ignored, so an older
    /// oversized task stays editable locally.
    public static func violation(_ task: FamoTask, before: FamoTask? = nil) -> Violation? {
        if length(task.title) > titleMaxLength && before?.title != task.title {
            return Violation(field: "title", limit: titleMaxLength)
        }
        if length(task.description) > descriptionMaxLength && before?.description != task.description {
            return Violation(field: "description", limit: descriptionMaxLength)
        }
        if task.links.count > linksMaxCount && (before.map { task.links.count > $0.links.count } ?? true) {
            return Violation(field: "links", limit: linksMaxCount)
        }
        let known = Set(before?.links.map(\.url) ?? [])
        if task.links.contains(where: { length($0.url) > linkURLMaxLength && !known.contains($0.url) }) {
            return Violation(field: "link_url", limit: linkURLMaxLength)
        }
        return nil
    }

    static func check(_ task: FamoTask, before: FamoTask? = nil) throws {
        guard let violation = violation(task, before: before) else { return }
        let limit = violation.limit
        let message = switch violation.field {
        case "title": "Task titles can have at most \(limit) characters"
        case "description": "Task notes can have at most \(limit) characters"
        case "links": "A task can have at most \(limit) links"
        default: "Links can have at most \(limit) characters"
        }
        throw FamoError.invalid(message)
    }
}
