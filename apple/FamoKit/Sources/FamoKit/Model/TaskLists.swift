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

extension Board {
    /// Tasks a Board shows: those assigned to one of its Projects, like the
    /// web Board view. A Board without Projects shows nothing.
    public func tasks(from tasks: [FamoTask]) -> [FamoTask] {
        let ids = Set(projectIDs)
        return tasks.filter { ids.contains($0.projectID) }
    }
}

/// Search across all active tasks by title and notes, grouped by status.
public struct TaskSearchResults: Equatable, Sendable {
    public enum Group: String, CaseIterable, Sendable {
        /// Open tasks dated before today.
        case overdue
        /// Other open tasks.
        case open
        case completed
    }

    public var groups: [(group: Group, tasks: [FamoTask])]

    public var isEmpty: Bool { groups.isEmpty }
    public var count: Int { groups.reduce(0) { $0 + $1.tasks.count } }

    /// - Parameters:
    ///   - tasks: active tasks in store order.
    ///   - query: matched case-insensitively against "title notes"; blank matches nothing.
    public init(tasks: [FamoTask], query: String, today: String) {
        let term = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !term.isEmpty else {
            groups = []
            return
        }
        let matches = tasks.filter { "\($0.title) \($0.description)".lowercased().contains(term) }
        func group(of task: FamoTask) -> Group {
            if task.isCompleted { return .completed }
            return !task.scheduledDate.isEmpty && task.scheduledDate < today ? .overdue : .open
        }
        groups = Group.allCases.compactMap { kind in
            let items = matches.filter { group(of: $0) == kind }
            return items.isEmpty ? nil : (kind, items)
        }
    }

    public static func == (lhs: TaskSearchResults, rhs: TaskSearchResults) -> Bool {
        lhs.groups.map(\.group) == rhs.groups.map(\.group) && lhs.groups.map(\.tasks) == rhs.groups.map(\.tasks)
    }
}

/// Counts for the statistics screen, ported from `web/src/components/task-statistics.tsx`.
public struct TaskStatistics: Equatable, Sendable {
    /// Filter value meaning every task, regardless of Project.
    public static let allProjects = "*"

    public struct Day: Equatable, Sendable, Identifiable {
        public var date: String
        public var completed: Int
        public var id: String { date }
    }

    public struct ProjectCount: Equatable, Sendable, Identifiable {
        /// Empty for unassigned tasks.
        public var projectID: String
        public var open: Int
        public var completed: Int
        public var id: String { projectID }
    }

    public var open = 0
    public var completed = 0
    public var overdue = 0
    /// The last seven days ending today, oldest first.
    public var days: [Day] = []
    /// Open and completed counts per Project in Project order, then unassigned;
    /// Projects without tasks are left out. Not narrowed by the filter.
    public var byProject: [ProjectCount] = []

    /// - Parameters:
    ///   - project: a Project ID, "" for unassigned, or `allProjects`.
    ///   - calendar: used to find the local day a task was completed.
    public init(tasks: [FamoTask], projects: [Project], today: String, project: String = allProjects,
                calendar: Calendar = .current) {
        let known = Set(projects.map(\.id))
        let filter = project == Self.allProjects || project.isEmpty || known.contains(project) ? project : Self.allProjects
        var dayCounts: [String: Int] = [:]
        let todayDate = TaskDate.date(from: today, calendar: calendar) ?? Date()
        let dayKeys = (0..<7).map { offset in
            TaskDate.string(from: calendar.date(byAdding: .day, value: offset - 6, to: todayDate) ?? todayDate,
                            calendar: calendar)
        }
        for key in dayKeys { dayCounts[key] = 0 }
        var perProject: [String: (open: Int, completed: Int)] = [:]
        for task in tasks where !task.isDeleted {
            let projectID = known.contains(task.projectID) ? task.projectID : ""
            var entry = perProject[projectID] ?? (0, 0)
            if task.isCompleted { entry.completed += 1 } else { entry.open += 1 }
            perProject[projectID] = entry
            if filter != Self.allProjects && projectID != filter { continue }
            if let completedAt = task.completedAt {
                completed += 1
                let day = TaskDate.string(from: completedAt.date, calendar: calendar)
                if let count = dayCounts[day] { dayCounts[day] = count + 1 }
            } else {
                open += 1
                if !task.scheduledDate.isEmpty && task.scheduledDate < today { overdue += 1 }
            }
        }
        days = dayKeys.map { Day(date: $0, completed: dayCounts[$0] ?? 0) }
        byProject = (projects.map(\.id) + [""]).compactMap { id in
            perProject[id].map { ProjectCount(projectID: id, open: $0.open, completed: $0.completed) }
        }
    }
}
