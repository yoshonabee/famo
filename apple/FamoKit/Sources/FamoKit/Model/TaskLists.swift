import Foundation

/// Sections of the date view, mirroring `web/src/components/calendar-page.tsx`.
public struct DayTaskList: Equatable, Sendable {
    /// Open tasks scheduled on the day, in manual order.
    public var open: [FamoTask]
    /// Completed tasks scheduled on the day, most recently completed first.
    public var completed: [FamoTask]
    /// Unfinished tasks scheduled before the day, oldest date first.
    public var earlier: [FamoTask]
    /// Undated open tasks; only shown for the current day.
    public var undated: [FamoTask]

    /// - Parameters:
    ///   - tasks: active tasks in store order (see `FamoStore.tasks()`).
    ///   - date: the `YYYY-MM-DD` day being shown.
    ///   - today: the current local `YYYY-MM-DD`.
    ///   - search: case-insensitive filter over title and notes.
    public init(tasks: [FamoTask], date: String, today: String, search: String = "") {
        let query = search.lowercased()
        func matches(_ task: FamoTask) -> Bool {
            query.isEmpty || "\(task.title) \(task.description)".lowercased().contains(query)
        }
        let daily = tasks.filter { $0.scheduledDate == date && matches($0) }
        open = daily.filter { !$0.isCompleted }
        completed = daily.filter(\.isCompleted).sorted {
            ($0.completedAt!, $1.id) > ($1.completedAt!, $0.id)
        }
        earlier = tasks.enumerated().filter { _, task in
            !task.scheduledDate.isEmpty && task.scheduledDate < date && !task.isCompleted && matches(task)
        }
        .sorted { ($0.element.scheduledDate, $0.offset) < ($1.element.scheduledDate, $1.offset) }
        .map(\.element)
        undated = date == today ? tasks.filter { $0.scheduledDate.isEmpty && !$0.isCompleted && matches($0) } : []
    }
}
