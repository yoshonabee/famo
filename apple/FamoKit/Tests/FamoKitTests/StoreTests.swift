import Foundation
import Testing
@testable import FamoKit

@Suite("Repository")
struct StoreTests {
    let env = TestEnvironment()
    let store: FamoStore

    init() throws {
        store = FamoStore(database: try AppDatabase.inMemory(environment: env.environment))
    }

    @Test("Edits require the current version")
    func optimisticVersions() throws {
        let task = try store.createTask(CreateTaskInput(title: "  Call the bank  ", scheduledDate: "2026-11-01"))
        #expect(task.title == "Call the bank")
        #expect(task.version == 1)
        let renamed = try store.act(.rename("Call the bank today"), on: task.id, version: 1)
        #expect(renamed.version == 2)
        #expect(throws: FamoError.conflict) { try store.act(.complete, on: task.id, version: 1) }
        let done = try store.act(.complete, on: task.id, version: 2)
        #expect(done.completedAt?.rawValue == "2026-11-01T12:00:00Z")
        #expect(throws: FamoError.self) { try store.act(.complete, on: task.id, version: 3) }
        #expect(try store.act(.reopen, on: task.id, version: 3).completedAt == nil)
    }

    @Test("Invalid input is rejected", arguments: [
        CreateTaskInput(title: "   "),
        CreateTaskInput(title: "Bad date", scheduledDate: "2026-02-30"),
        CreateTaskInput(title: "Bad link", links: [TaskLink(url: "ftp://example.com")]),
        CreateTaskInput(title: "Missing project", projectID: "nope"),
    ])
    func validation(input: CreateTaskInput) {
        #expect(throws: FamoError.self) { try store.createTask(input) }
    }

    @Test("Update sets and clears the date, notes, and Project")
    func update() throws {
        let project = try store.createProject(name: "Home")
        let task = try store.createTask(CreateTaskInput(title: "Fix tap"))
        let updated = try store.act(.update(scheduledDate: "2026-11-02", projectID: project.id, description: "Washer"),
                                    on: task.id, version: task.version)
        #expect(updated.scheduledDate == "2026-11-02")
        #expect(updated.projectID == project.id)
        let cleared = try store.act(.update(scheduledDate: "", projectID: ""), on: task.id, version: updated.version)
        #expect(cleared.scheduledDate == "")
        #expect(cleared.projectID == "")
        #expect(cleared.description == "Washer")
        #expect(throws: FamoError.self) {
            try store.act(.update(projectID: "missing"), on: task.id, version: cleared.version)
        }
    }

    @Test("Deleted tasks can be restored for seven days, then purge")
    func recentlyDeleted() throws {
        let task = try store.createTask(CreateTaskInput(title: "Old"))
        let deleted = try store.act(.delete, on: task.id, version: task.version)
        #expect(try store.tasks().isEmpty)
        #expect(try store.recentlyDeleted().map(\.id) == [task.id])
        let restored = try store.restore(id: task.id, version: deleted.version)
        #expect(restored.deletedAt == nil)
        let again = try store.act(.delete, on: task.id, version: restored.version)
        env.advance(FamoStore.deletionRetention + 1)
        #expect(try store.recentlyDeleted().isEmpty)
        #expect(throws: FamoError.notFound) { try store.restore(id: task.id, version: again.version) }
        #expect(try store.purgeExpiredDeleted() == 1)
    }

    @Test("Deleting an unsynced Project clears task assignments and Board filters")
    func deleteProject() throws {
        let project = try store.createProject(name: "Side project")
        let board = try store.createBoard(name: "Focus", projectIDs: [project.id])
        let task = try store.createTask(CreateTaskInput(title: "Ship", projectID: project.id))
        try store.deleteProject(id: project.id, version: project.version)
        #expect(try store.task(id: task.id).projectID == "")
        let updatedBoard = try #require(try store.boards().first)
        #expect(updatedBoard.projectIDs.isEmpty)
        #expect(updatedBoard.version == board.version + 1)
    }

    @Test("Project names are unique regardless of case")
    func uniqueProjectNames() throws {
        try store.createProject(name: "Home")
        #expect(throws: FamoError.self) { try store.createProject(name: "home") }
    }

    @Test("Assigning a Project updates every task atomically")
    func assignProject() throws {
        let project = try store.createProject(name: "Errands")
        let a = try store.createTask(CreateTaskInput(title: "A"))
        let b = try store.createTask(CreateTaskInput(title: "B"))
        let updated = try store.assignProject(project.id, to: [.init(id: a.id, version: 1), .init(id: b.id, version: 1)])
        #expect(updated.map(\.projectID) == [project.id, project.id])
        #expect(throws: FamoError.conflict) { try store.assignProject("", to: [.init(id: a.id, version: 1)]) }
        #expect(try store.task(id: a.id).projectID == project.id)
    }

    @Test("Reorder keeps completed tasks last")
    func reorder() throws {
        let a = try store.createTask(CreateTaskInput(title: "A"))
        let b = try store.createTask(CreateTaskInput(title: "B"))
        let c = try store.createTask(CreateTaskInput(title: "C"))
        try store.act(.complete, on: a.id, version: 1)
        try store.reorder([c.id, b.id])
        #expect(try store.tasks().map(\.title) == ["C", "B", "A"])
    }

    @Test("The day view mirrors the web sections")
    func dayList() throws {
        let stamp = Timestamp(rawValue: "2026-11-01T12:00:00Z")!
        func task(_ id: String, _ date: String, done: String? = nil) -> FamoTask {
            FamoTask(id: id, title: id, scheduledDate: date, completedAt: done.flatMap(Timestamp.init(rawValue:)),
                     createdAt: stamp, updatedAt: stamp, version: 1)
        }
        let tasks = [
            task("today", "2026-11-05"), task("older", "2026-11-01"), task("old", "2026-10-30"),
            task("undated", ""), task("done-early", "2026-11-05", done: "2026-11-05T08:00:00Z"),
            task("done-late", "2026-11-05", done: "2026-11-05T09:00:00Z"), task("done-past", "2026-11-01", done: "2026-11-01T09:00:00Z"),
            task("future", "2026-11-06"),
        ]
        let list = DayTaskList(tasks: tasks, date: "2026-11-05", today: "2026-11-05")
        #expect(list.open.map(\.id) == ["today"])
        #expect(list.completed.map(\.id) == ["done-late", "done-early"])
        #expect(list.earlier.map(\.id) == ["old", "older"])
        #expect(list.undated.map(\.id) == ["undated"])
        #expect(DayTaskList(tasks: tasks, date: "2026-11-06", today: "2026-11-05").undated.isEmpty)
        #expect(DayTaskList(tasks: tasks, date: "2026-11-05", today: "2026-11-05", search: "OLD").earlier.map(\.id) == ["old", "older"])
    }

    @Test("Timestamps match Go's RFC 3339 output", arguments: [
        (0.0, "1970-01-01T00:00:00Z"), (1.5, "1970-01-01T00:00:01.5Z"), (0.000123, "1970-01-01T00:00:00.000123Z"),
    ])
    func timestamps(seconds: Double, expected: String) {
        #expect(Timestamp(Date(timeIntervalSince1970: seconds)).rawValue == expected)
        #expect(Timestamp(rawValue: "2026-11-01T12:00:00.123456789Z")?.rawValue == "2026-11-01T12:00:00.123456789Z")
        #expect(Timestamp(rawValue: "2026-11-01T14:00:00+02:00")?.date == Timestamp(rawValue: "2026-11-01T12:00:00Z")?.date)
        #expect(Timestamp(rawValue: "not a time") == nil)
    }
}
