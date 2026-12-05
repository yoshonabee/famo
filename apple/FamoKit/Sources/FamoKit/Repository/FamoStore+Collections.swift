import Foundation
import GRDB

extension FamoStore {
    // MARK: Projects

    public func projects() throws -> [Project] {
        try writer.read { db in
            try Row.fetchAll(db, sql: """
                SELECT id,name,color,workspace_dir,workspace_prompt,version
                FROM projects ORDER BY position IS NULL,position,name,id
                """).map(Self.project)
        }
    }

    @discardableResult
    public func createProject(name: String, color: String? = nil) throws -> Project {
        let name = try CollectionRules.name(name, kind: "Project")
        let color = try color.map(CollectionRules.color) ?? Project.palette.randomElement()!
        let project = Project(id: environment.newID(), name: name, color: color, version: 1)
        try writer.write { db in
            do {
                // New Projects follow the existing order; before any manual sort,
                // position stays NULL and the list falls back to name order.
                try db.execute(sql: """
                    INSERT INTO projects(id,name,color,workspace_dir,workspace_prompt,version,position)
                    SELECT ?,?,?,'','',?,MAX(position)+1 FROM projects
                    """, arguments: [project.id, project.name, project.color, project.version])
            } catch let error as DatabaseError where error.extendedResultCode == .SQLITE_CONSTRAINT_UNIQUE {
                throw FamoError.invalid("A Project with this name already exists")
            }
        }
        return project
    }

    @discardableResult
    public func updateProject(id: String, name: String, color: String? = nil, version: Int) throws -> Project {
        let name = try CollectionRules.name(name, kind: "Project")
        let color = try color.map(CollectionRules.color)
        return try writer.write { db in
            let row: Row?
            do {
                row = try Row.fetchOne(db, sql: """
                    UPDATE projects SET name=?,color=COALESCE(?,color),version=version+1
                    WHERE id=? AND version=? RETURNING id,name,color,workspace_dir,workspace_prompt,version
                    """, arguments: [name, color, id, version])
            } catch let error as DatabaseError where error.extendedResultCode == .SQLITE_CONSTRAINT_UNIQUE {
                throw FamoError.invalid("A Project with this name already exists")
            }
            guard let row else { throw try Self.versionError(db, table: "projects", id: id) }
            return Self.project(row)
        }
    }

    /// Deletes a Project. Tasks lose the assignment immediately unless the
    /// Project was already synced; then the assignment is cleared once the
    /// deletion is accepted remotely, so a conflict can still keep it.
    public func deleteProject(id: String, version: Int) throws {
        let now = environment.timestamp().rawValue
        try writer.write { db in
            guard try String.fetchOne(
                db, sql: "DELETE FROM projects WHERE id=? AND version=? RETURNING id", arguments: [id, version]) != nil
            else { throw try Self.versionError(db, table: "projects", id: id) }
            let synced = try Bool.fetchOne(db, sql: """
                SELECT EXISTS(
                    SELECT 1 FROM sync_collections, json_each(baseline, '$.projects') AS project
                    WHERE json_extract(project.value, '$.id')=?)
                """, arguments: [id]) ?? false
            if synced { return }
            try db.execute(sql: """
                UPDATE tasks SET version=version+1,
                    document=json_set(json_remove(document,'$.project_id'),'$.version',version+1,'$.updated_at',?)
                WHERE json_extract(document,'$.project_id')=?
                """, arguments: [now, id])
        }
    }

    /// Saves the complete Project order without changing content versions.
    public func reorderProjects(_ ids: [String]) throws {
        guard ids.count >= 2 else { throw FamoError.invalid("Sorting needs at least two Projects") }
        guard Set(ids).count == ids.count, !ids.contains("") else {
            throw FamoError.invalid("Project IDs must be unique and not blank")
        }
        try writer.write { db in
            let count = try Int.fetchOne(db, sql: "SELECT COUNT(*) FROM projects") ?? 0
            guard count == ids.count else { throw FamoError.conflict }
            for (position, id) in ids.enumerated() {
                try db.execute(sql: "UPDATE projects SET position=? WHERE id=?", arguments: [position, id])
                if db.changesCount == 0 { throw FamoError.conflict }
            }
        }
    }

    // MARK: Boards

    public func boards() throws -> [Board] {
        try writer.read { db in
            try Row.fetchAll(db, sql: """
                SELECT b.id,b.name,b.icon,b.version,(
                    SELECT json_group_array(project_id ORDER BY project_id) FROM board_projects WHERE board_id=b.id
                ) AS project_ids
                FROM boards AS b ORDER BY b.name,b.id
                """).map { row in
                    Board(id: row["id"], name: row["name"], icon: row["icon"],
                          projectIDs: try JSON.decode([String].self, from: row["project_ids"] as String),
                          version: row["version"])
                }
        }
    }

    @discardableResult
    public func createBoard(name: String, icon: String? = nil, projectIDs: [String] = []) throws -> Board {
        let board = Board(
            id: environment.newID(), name: try CollectionRules.name(name, kind: "Board"),
            icon: try Self.boardIcon(icon) ?? Board.defaultIcon,
            projectIDs: try CollectionRules.projectIDs(projectIDs), version: 1)
        try writer.write { db in
            do {
                try db.execute(sql: "INSERT INTO boards(id,name,icon,version) VALUES(?,?,?,?)",
                               arguments: [board.id, board.name, board.icon, board.version])
            } catch let error as DatabaseError where error.extendedResultCode == .SQLITE_CONSTRAINT_UNIQUE {
                throw FamoError.invalid("A Board with this name already exists")
            }
            try Self.insertBoardProjects(db, board: board)
        }
        return board
    }

    @discardableResult
    public func updateBoard(id: String, name: String, icon: String? = nil, projectIDs: [String], version: Int) throws -> Board {
        var board = Board(id: id, name: try CollectionRules.name(name, kind: "Board"),
                          projectIDs: try CollectionRules.projectIDs(projectIDs), version: 0)
        let icon = try Self.boardIcon(icon)
        return try writer.write { db in
            let row: Row?
            do {
                row = try Row.fetchOne(db, sql: """
                    UPDATE boards SET name=?,icon=COALESCE(?,icon),version=version+1
                    WHERE id=? AND version=? RETURNING icon,version
                    """, arguments: [board.name, icon, id, version])
            } catch let error as DatabaseError where error.extendedResultCode == .SQLITE_CONSTRAINT_UNIQUE {
                throw FamoError.invalid("A Board with this name already exists")
            }
            guard let row else { throw try Self.versionError(db, table: "boards", id: id) }
            board.icon = row["icon"]
            board.version = row["version"]
            try db.execute(sql: "DELETE FROM board_projects WHERE board_id=?", arguments: [id])
            try Self.insertBoardProjects(db, board: board)
            return board
        }
    }

    public func deleteBoard(id: String, version: Int) throws {
        try writer.write { db in
            guard try String.fetchOne(
                db, sql: "DELETE FROM boards WHERE id=? AND version=? RETURNING id", arguments: [id, version]) != nil
            else { throw try Self.versionError(db, table: "boards", id: id) }
        }
    }

    // MARK: Helpers

    static func project(_ row: Row) -> Project {
        Project(id: row["id"], name: row["name"], color: row["color"], workspaceDir: row["workspace_dir"],
                workspacePrompt: row["workspace_prompt"], version: row["version"])
    }

    static func boardIcon(_ icon: String?) throws -> String? {
        guard let icon else { return nil }
        guard Board.icons.contains(icon) else { throw FamoError.invalid("Choose a supported Board icon") }
        return icon
    }

    static func insertBoardProjects(_ db: Database, board: Board) throws {
        try db.execute(sql: """
            INSERT INTO board_projects(board_id,project_id)
            SELECT ?,p.id FROM json_each(?) AS selected JOIN projects AS p ON p.id=selected.value
            """, arguments: [board.id, try JSON.encode(board.projectIDs)])
        if db.changesCount != board.projectIDs.count { throw FamoError.invalid("Project not found") }
    }

    static func versionError(_ db: Database, table: String, id: String) throws -> FamoError {
        let exists = try Bool.fetchOne(db, sql: "SELECT EXISTS(SELECT 1 FROM \(table) WHERE id=?)", arguments: [id]) ?? false
        return exists ? .conflict : .notFound
    }
}
