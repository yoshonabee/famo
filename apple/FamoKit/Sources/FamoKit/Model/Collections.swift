import Foundation

/// A Project, mirroring `internal/tasks.Project`. Workspace fields are
/// device-local settings and never leave this database.
public struct Project: Codable, Hashable, Sendable, Identifiable {
    public var id: String
    public var name: String
    public var color: String
    public var workspaceDir: String
    public var workspacePrompt: String
    public var version: Int

    public init(id: String, name: String, color: String, workspaceDir: String = "",
                workspacePrompt: String = "", version: Int) {
        self.id = id
        self.name = name
        self.color = color
        self.workspaceDir = workspaceDir
        self.workspacePrompt = workspacePrompt
        self.version = version
    }

    enum CodingKeys: String, CodingKey {
        case id, name, color, version
        case workspaceDir = "workspace_dir"
        case workspacePrompt = "workspace_prompt"
    }

    public static let defaultColor = "#64748B"
    /// The shared palette offered by the Mac and web editors.
    public static let palette = [
        "#E06464", "#D98738", "#BD9229", "#4F9D69", "#32958E",
        "#4F87CC", "#8A6BCC", "#C369A0", defaultColor,
    ]
}

public struct Board: Codable, Hashable, Sendable, Identifiable {
    public var id: String
    public var name: String
    public var icon: String
    public var projectIDs: [String]
    public var version: Int

    public init(id: String, name: String, icon: String = Board.defaultIcon, projectIDs: [String] = [], version: Int) {
        self.id = id
        self.name = name
        self.icon = icon
        self.projectIDs = projectIDs
        self.version = version
    }

    enum CodingKeys: String, CodingKey {
        case id, name, icon, version
        case projectIDs = "project_ids"
    }

    public static let defaultIcon = "layout-grid"
    public static let icons = [
        defaultIcon, "briefcase", "house", "code", "shopping-cart", "music",
        "book-open", "heart", "dumbbell", "target", "calendar-days", "star",
    ]
}

enum CollectionRules {
    static func name(_ raw: String, kind: String) throws -> String {
        let name = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let limit = kind == "Board" ? SyncLimits.boardNameMaxLength : SyncLimits.projectNameMaxLength
        // Count code points, like the Worker and the Go client.
        if name.isEmpty || SyncLimits.length(name) > limit
            || name.unicodeScalars.contains(where: { "\u{0}\r\n".unicodeScalars.contains($0) }) {
            throw FamoError.invalid("\(kind) names must be 1 to \(limit) characters on one line")
        }
        return name
    }

    static func color(_ raw: String) throws -> String {
        let color = raw.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        guard color.wholeMatch(of: #/#[0-9A-F]{6}/#) != nil else {
            throw FamoError.invalid("Project colors must be #RRGGBB")
        }
        return color
    }

    static func projectIDs(_ ids: [String]) throws -> [String] {
        let sorted = ids.sorted()
        for (index, id) in sorted.enumerated() where id.isEmpty || (index > 0 && sorted[index - 1] == id) {
            throw FamoError.invalid("Project IDs must be unique and not blank")
        }
        return sorted
    }
}
