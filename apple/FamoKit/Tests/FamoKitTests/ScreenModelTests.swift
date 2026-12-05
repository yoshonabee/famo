import Foundation
import Testing
@testable import FamoKit

@Suite("Screen models")
struct ScreenModelTests {
    let env = TestEnvironment(now: "2026-11-05T12:00:00Z")
    let store: FamoStore
    static let utc: Calendar = {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        return calendar
    }()

    init() throws {
        store = FamoStore(database: try AppDatabase.inMemory(environment: env.environment))
    }

    @Test("Search matches title and notes and groups by status")
    func search() throws {
        let overdue = try store.createTask(CreateTaskInput(title: "Pay rent", scheduledDate: "2026-11-01"))
        let open = try store.createTask(CreateTaskInput(title: "Call mum", description: "about the rent"))
        let done = try store.createTask(CreateTaskInput(title: "Rent receipt", scheduledDate: "2026-11-05"))
        try store.act(.complete, on: done.id, version: done.version)
        try store.createTask(CreateTaskInput(title: "Unrelated"))
        let results = TaskSearchResults(tasks: try store.tasks(), query: "  RENT ", today: "2026-11-05")
        #expect(results.groups.map(\.group) == [.overdue, .open, .completed])
        #expect(results.groups.map { $0.tasks.map(\.id) } == [[overdue.id], [open.id], [done.id]])
        #expect(results.count == 3)
        #expect(TaskSearchResults(tasks: try store.tasks(), query: " ", today: "2026-11-05").isEmpty)
    }

    @Test("A Board shows only tasks in its Projects")
    func boardFilter() throws {
        let home = try store.createProject(name: "Home")
        let work = try store.createProject(name: "Work")
        let board = try store.createBoard(name: "Personal", projectIDs: [home.id])
        let mine = try store.createTask(CreateTaskInput(title: "Fix tap", scheduledDate: "2026-11-05", projectID: home.id))
        try store.createTask(CreateTaskInput(title: "Report", scheduledDate: "2026-11-05", projectID: work.id))
        try store.createTask(CreateTaskInput(title: "Loose", scheduledDate: "2026-11-05"))
        let list = DayTaskList(tasks: board.tasks(from: try store.tasks()), date: "2026-11-05", today: "2026-11-05")
        #expect(list.open.map(\.id) == [mine.id])
        let empty = try store.createBoard(name: "Empty")
        #expect(empty.tasks(from: try store.tasks()).isEmpty)
    }

    @Test("Statistics match the web page and count tasks per Project")
    func statistics() throws {
        let home = try store.createProject(name: "Home")
        try store.createTask(CreateTaskInput(title: "Late", scheduledDate: "2026-11-01", projectID: home.id))
        try store.createTask(CreateTaskInput(title: "Open"))
        for (day, project) in [("2026-11-05T09:00:00Z", home.id), ("2026-11-03T09:00:00Z", ""), ("2026-10-20T09:00:00Z", "")] {
            env.set(day)
            let task = try store.createTask(CreateTaskInput(title: "Done", projectID: project))
            try store.act(.complete, on: task.id, version: task.version)
        }
        let deleted = try store.createTask(CreateTaskInput(title: "Gone"))
        try store.act(.delete, on: deleted.id, version: deleted.version)
        let tasks = try store.tasks()
        let projects = try store.projects()

        let all = TaskStatistics(tasks: tasks, projects: projects, today: "2026-11-05", calendar: Self.utc)
        #expect((all.open, all.completed, all.overdue) == (2, 3, 1))
        #expect(all.days.map(\.date) == ["2026-10-30", "2026-10-31", "2026-11-01", "2026-11-02", "2026-11-03", "2026-11-04", "2026-11-05"])
        #expect(all.days.map(\.completed) == [0, 0, 0, 0, 1, 0, 1])
        #expect(all.byProject == [
            .init(projectID: home.id, open: 1, completed: 1), .init(projectID: "", open: 1, completed: 2),
        ])

        let homeOnly = TaskStatistics(tasks: tasks, projects: projects, today: "2026-11-05", project: home.id, calendar: Self.utc)
        #expect((homeOnly.open, homeOnly.completed, homeOnly.overdue) == (1, 1, 1))
        let unassigned = TaskStatistics(tasks: tasks, projects: projects, today: "2026-11-05", project: "", calendar: Self.utc)
        #expect((unassigned.open, unassigned.completed) == (1, 2))
        let unknown = TaskStatistics(tasks: tasks, projects: projects, today: "2026-11-05", project: "gone", calendar: Self.utc)
        #expect(unknown == all, "an unknown Project falls back to all tasks, like the web filter")
    }

    @Test("Days left to restore count down over the seven-day window")
    func retention() throws {
        let task = try store.createTask(CreateTaskInput(title: "Old"))
        let deleted = try store.act(.delete, on: task.id, version: task.version)
        let start = deleted.deletedAt!.date
        #expect(FamoStore.daysLeftToRestore(deleted, now: start) == 7)
        #expect(FamoStore.daysLeftToRestore(deleted, now: start.addingTimeInterval(86_400 * 6.5)) == 1)
        #expect(FamoStore.daysLeftToRestore(deleted, now: start.addingTimeInterval(86_400 * 7)) == 0)
        #expect(FamoStore.purgeDate(of: deleted) == start.addingTimeInterval(FamoStore.deletionRetention))
    }

    @Test("Batch edits are all-or-nothing")
    func batchAtomic() throws {
        let a = try store.createTask(CreateTaskInput(title: "A"))
        let b = try store.createTask(CreateTaskInput(title: "B"))
        let done = try store.act(
            .complete, on: [.init(id: a.id, version: a.version), .init(id: b.id, version: b.version)])
        #expect(done.allSatisfy { $0.isCompleted })
        let c = try store.createTask(CreateTaskInput(title: "C"))
        try store.act(.rename("C2"), on: c.id, version: c.version)
        #expect(throws: FamoError.conflict) {
            try store.act(.delete, on: [.init(id: a.id, version: a.version + 1), .init(id: c.id, version: c.version)])
        }
        #expect(try store.tasks().count == 3, "the first delete was rolled back")
        #expect(throws: FamoError.self) { try store.act(.delete, on: []) }
    }
}
