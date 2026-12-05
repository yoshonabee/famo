import FamoKit
import Foundation

/// A settable clock so demo data can include completions and deletions on
/// earlier days.
final class DemoClock: @unchecked Sendable {
    private let lock = NSLock()
    private var offset: TimeInterval = 0

    var now: Date {
        lock.lock()
        defer { lock.unlock() }
        return Date().addingTimeInterval(offset)
    }

    /// Runs `body` as if it were `days` days ago.
    func at<T>(daysAgo days: Int, _ body: () throws -> T) rethrows -> T {
        lock.lock()
        offset = -Double(days) * 86_400
        lock.unlock()
        defer {
            lock.lock()
            offset = 0
            lock.unlock()
        }
        return try body()
    }
}

/// Sample tasks for previews and simulator screenshots. Stays in memory.
enum DemoData {
    static func populate(_ store: FamoStore, clock: DemoClock) throws {
        let now = Date()
        func day(_ offset: Int) -> String { TaskDate.string(from: now.addingTimeInterval(Double(offset) * 86_400)) }
        let today = day(0)

        let home = try store.createProject(name: "Home", color: "#4F9D69")
        let work = try store.createProject(name: "Work", color: "#4F87CC")
        let errands = try store.createProject(name: "Errands", color: "#D98738")
        try store.createBoard(name: "Personal", icon: "house", projectIDs: [home.id, errands.id])
        try store.createBoard(name: "Office", icon: "briefcase", projectIDs: [work.id])

        try store.createTask(CreateTaskInput(title: "Pick up the repaired bike", scheduledDate: today, projectID: errands.id))
        try store.createTask(CreateTaskInput(title: "Reply to the landlord", scheduledDate: today, projectID: home.id,
                                             description: "Ask about the window repair"))
        try store.createTask(CreateTaskInput(title: "Prepare the weekly review", scheduledDate: today, projectID: work.id))
        try store.createTask(CreateTaskInput(title: "Renew library books", scheduledDate: day(-1)))
        try store.createTask(CreateTaskInput(title: "Book the dentist", projectID: home.id))
        try store.createTask(CreateTaskInput(title: "Draft the release notes", scheduledDate: day(2), projectID: work.id))

        // A week of completions for the statistics chart.
        let completions = [(0, "Water the plants", home), (1, "Send the invoice", work), (1, "Buy coffee beans", errands),
                           (2, "Review the design notes", work), (3, "Clean the fridge", home),
                           (3, "Plan the team lunch", work), (3, "Return the parcel", errands), (5, "Fix the tap", home)]
        for (daysAgo, title, project) in completions {
            try clock.at(daysAgo: daysAgo) {
                let task = try store.createTask(CreateTaskInput(title: title, scheduledDate: day(-daysAgo), projectID: project.id))
                try store.act(.complete, on: task.id, version: task.version)
            }
        }

        try clock.at(daysAgo: 2) {
            let old = try store.createTask(CreateTaskInput(title: "Old shopping list", projectID: errands.id))
            try store.act(.delete, on: old.id, version: old.version)
        }
        let flyer = try store.createTask(CreateTaskInput(title: "Recycle the flyers"))
        try store.act(.delete, on: flyer.id, version: flyer.version)

        try addConflict(store, day: day)
    }

    /// Records a sync conflict without a server: the local draft renamed the
    /// task, while the "server" moved and completed it.
    static func addConflict(_ store: FamoStore, day: (Int) -> String) throws {
        let task = try store.createTask(CreateTaskInput(
            title: "Call the plumber", scheduledDate: day(0), description: "Kitchen sink"))
        try store.bindSync(url: "https://sync.example.com", account: "demo")
        let operations = try store.syncOperations(limit: 1_000)
        try store.acknowledgeSync(operations)
        let edited = try store.act(.update(title: "Call the plumber about the sink", description: "Kitchen sink, after 5 pm"),
                                   on: task.id, version: task.version)
        guard let pending = try store.syncOperations(limit: 1_000).first(where: { $0.taskID == task.id }) else { return }
        var remote = edited
        remote.title = "Call the plumber"
        remote.description = "Kitchen sink"
        remote.scheduledDate = day(1)
        remote.completedAt = Timestamp(Date())
        remote.version = pending.baseVersion + 1
        try store.recordSyncConflict(pending, remote: remote)
    }
}
