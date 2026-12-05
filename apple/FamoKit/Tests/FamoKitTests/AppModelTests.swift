import Foundation
import Testing
@testable import FamoKit
@testable import FamoModel

@MainActor
@Suite("App model")
struct AppModelTests {
    let model: AppModel

    init() throws {
        let store = FamoStore(database: try AppDatabase.inMemory())
        model = AppModel(store: store, credentials: MemoryCredentialStore(), settingsFile: nil)
    }

    @Test("Batch actions apply to the selection and trigger haptics on completion")
    func batch() throws {
        let home = try #require(model.saveProject(nil, name: "Home", color: "#4F9D69"))
        let a = try #require(model.addTask(title: "A", date: ""))
        let b = try #require(model.addTask(title: "B", date: "2020-01-01"))
        let ids: Set = [a.id, b.id]

        #expect(model.assignProject(home.id, to: ids))
        #expect(model.tasks(inProject: home.id).count == 2)
        #expect(model.scheduleToday(ids))
        #expect(model.todayList.open.count == 2)
        #expect(model.completionFeedback == 0)
        #expect(model.complete(ids))
        #expect(model.completionFeedback == 1)
        #expect(!model.complete(ids), "nothing left to complete")
        #expect(model.delete(ids))
        #expect(model.tasks.isEmpty)
        #expect(Set(model.deletedTasks.map(\.id)) == ids)
    }

    @Test("Completing a single task triggers haptics; reopening does not")
    func haptics() throws {
        let task = try #require(model.addTask(title: "A"))
        model.toggleCompleted(task)
        #expect(model.completionFeedback == 1)
        model.toggleCompleted(try #require(model.tasks.first))
        #expect(model.completionFeedback == 1)
    }

    @Test("Boards can be created, renamed, edited, and deleted")
    func boards() throws {
        let home = try #require(model.saveProject(nil, name: "Home", color: "#4F9D69"))
        let work = try #require(model.saveProject(nil, name: "Work", color: "#4F87CC"))
        let board = try #require(model.saveBoard(nil, name: "Personal", icon: "house", projectIDs: [home.id]))
        model.addTask(title: "Home task", projectID: home.id)
        model.addTask(title: "Work task", projectID: work.id)
        #expect(model.todayList(board: board).open.map(\.title) == ["Home task"])

        model.renameBoard(board, to: "Life")
        let renamed = try #require(model.board(id: board.id))
        #expect(renamed.name == "Life")
        let edited = try #require(model.saveBoard(renamed, name: "Life", icon: "star", projectIDs: [home.id, work.id]))
        #expect(model.todayList(board: edited).open.count == 2)
        #expect(model.saveBoard(renamed, name: "Stale", icon: "star", projectIDs: []) == nil, "stale version")
        model.deleteBoard(try #require(model.board(id: board.id)))
        #expect(model.boards.isEmpty)
    }

    @Test("Projects reorder by drag and edit name and color")
    func projects() throws {
        for name in ["A", "B", "C"] { model.saveProject(nil, name: name, color: "#4F9D69") }
        model.moveProjects(from: IndexSet(integer: 2), to: 0)
        #expect(model.projects.map(\.name) == ["C", "A", "B"])
        let c = try #require(model.projects.first)
        let edited = try #require(model.saveProject(c, name: "Chores", color: "#e06464"))
        #expect(edited.color == "#E06464")
        #expect(model.projects.map(\.name) == ["Chores", "A", "B"])
    }

    @Test("Recently deleted tasks can be restored")
    func restore() throws {
        let task = try #require(model.addTask(title: "Oops"))
        model.delete(task)
        let deleted = try #require(model.deletedTasks.first)
        #expect(model.daysLeftToRestore(deleted, now: deleted.deletedAt!.date) == 7)
        model.restore(deleted)
        #expect(model.deletedTasks.isEmpty)
        #expect(model.tasks.map(\.id) == [task.id])
    }

    @Test("Demo data includes a conflict that can be resolved field by field")
    func demoConflict() throws {
        let demo = AppModel.preview()
        #expect(demo.conflictCount == 1)
        #expect(demo.boards.count == 2)
        #expect(demo.deletedTasks.count == 2)
        let conflict = try #require(demo.syncStatus.conflicts.first)
        #expect(conflict.differingFields == [.title, .notes, .date, .completed])
        demo.resolve(conflict, choices: [.title: .local, .date: .remote])
        #expect(demo.conflictCount == 0)
        let task = try #require(demo.tasks.first { $0.id == conflict.taskID })
        #expect(task.title == conflict.local.title)
        #expect(task.scheduledDate == conflict.remote?.scheduledDate)
        #expect(!task.isCompleted)
    }
}
