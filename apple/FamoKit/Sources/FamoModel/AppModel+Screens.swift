import FamoKit
import Foundation

// Actions behind the Boards, search, Recently Deleted, statistics, batch
// selection, and sync conflict screens. Each write goes through `write`, so
// lists refresh and an upload is scheduled.
extension AppModel {
    // MARK: Lookups

    public func board(id: String) -> Board? { boards.first { $0.id == id } }

    /// A Board's Today: the date view limited to the Board's Projects.
    public func todayList(board: Board) -> DayTaskList {
        DayTaskList(tasks: board.tasks(from: tasks), date: today, today: today)
    }

    public func search(_ query: String) -> TaskSearchResults {
        TaskSearchResults(tasks: tasks, query: query, today: today)
    }

    public func statistics(project: String = TaskStatistics.allProjects) -> TaskStatistics {
        TaskStatistics(tasks: tasks, projects: projects, today: today, project: project)
    }

    public func daysLeftToRestore(_ task: FamoTask, now: Date = Date()) -> Int {
        FamoStore.daysLeftToRestore(task, now: now)
    }

    // MARK: Projects

    @discardableResult
    public func saveProject(_ project: Project?, name: String, color: String) -> Project? {
        write {
            if let project {
                return try store.updateProject(id: project.id, name: name, color: color, version: project.version)
            }
            return try store.createProject(name: name, color: color)
        }
    }

    /// Saves a drag reorder of the full Project list.
    public func moveProjects(from source: IndexSet, to destination: Int) {
        let current = projects.map(\.id)
        // Same result as SwiftUI's `move(fromOffsets:toOffset:)`.
        let moved = source.map { current[$0] }
        var ids = current.enumerated().filter { !source.contains($0.offset) }.map(\.element)
        ids.insert(contentsOf: moved, at: destination - source.filter { $0 < destination }.count)
        guard ids != projects.map(\.id) else { return }
        write { try store.reorderProjects(ids) }
    }

    // MARK: Boards

    @discardableResult
    public func saveBoard(_ board: Board?, name: String, icon: String, projectIDs: [String]) -> Board? {
        write {
            if let board {
                return try store.updateBoard(id: board.id, name: name, icon: icon, projectIDs: projectIDs,
                                             version: board.version)
            }
            return try store.createBoard(name: name, icon: icon, projectIDs: projectIDs)
        }
    }

    public func renameBoard(_ board: Board, to name: String) {
        saveBoard(board, name: name, icon: board.icon, projectIDs: board.projectIDs)
    }

    public func deleteBoard(_ board: Board) {
        write { try store.deleteBoard(id: board.id, version: board.version) }
    }

    // MARK: Batch actions

    private func versions(_ ids: Set<String>, where include: (FamoTask) -> Bool = { _ in true }) -> [FamoStore.TaskVersion] {
        tasks.filter { ids.contains($0.id) && include($0) }.map { FamoStore.TaskVersion(id: $0.id, version: $0.version) }
    }

    /// Assigns the selected tasks to a Project, or clears it with "".
    @discardableResult
    public func assignProject(_ projectID: String, to ids: Set<String>) -> Bool {
        let items = versions(ids)
        guard !items.isEmpty else { return false }
        return write { try store.assignProject(projectID, to: items) } != nil
    }

    @discardableResult
    public func scheduleToday(_ ids: Set<String>) -> Bool {
        let items = versions(ids) { $0.scheduledDate != self.today }
        guard !items.isEmpty else { return !versions(ids).isEmpty }
        return write { try store.act(.update(scheduledDate: today), on: items) } != nil
    }

    /// Completes the selected open tasks; already completed ones are left alone.
    @discardableResult
    public func complete(_ ids: Set<String>) -> Bool {
        let items = versions(ids) { !$0.isCompleted }
        guard !items.isEmpty else { return false }
        let saved = write { try store.act(.complete, on: items) } != nil
        if saved { completionFeedback += 1 }
        return saved
    }

    @discardableResult
    public func delete(_ ids: Set<String>) -> Bool {
        let items = versions(ids)
        guard !items.isEmpty else { return false }
        return write { try store.act(.delete, on: items) } != nil
    }

    // MARK: Recently deleted

    public func restore(_ task: FamoTask) {
        write { try store.restore(id: task.id, version: task.version) }
    }

    // MARK: Sync conflicts

    public var conflictCount: Int {
        syncStatus.conflicts.count + (syncStatus.collections?.conflict == nil ? 0 : 1)
    }

    /// One message per kind of rejected change, like the web sync details.
    public var syncRejectionMessages: [String] {
        var messages: [String] = []
        for code in syncStatus.rejectionCodes {
            let message = switch code {
            case "limit_exceeded": L10n.syncRejectedLimit
            case "quota_exceeded": L10n.syncRejectedQuota
            default: L10n.syncRejectedOther
            }
            if !messages.contains(message) { messages.append(message) }
        }
        return messages
    }

    /// Reports tasks a full resync moved to Recently Deleted, if any.
    public var syncResyncMessage: String? {
        guard let report = syncStatus.lastResync, report.movedToRecentlyDeleted > 0 else { return nil }
        return L10n.syncResyncMoved(
            report.movedToRecentlyDeleted, report.finishedAt.date.formatted(date: .abbreviated, time: .shortened))
    }

    public func conflict(taskID: String) -> SyncConflict? {
        syncStatus.conflicts.first { $0.taskID == taskID }
    }

    /// Resolves a task conflict with a whole version or a per-field merge
    /// (see `FamoStore.resolveTaskConflict`).
    public func resolve(_ conflict: SyncConflict, _ resolution: TaskConflictResolution) {
        write {
            try store.resolveTaskConflict(taskID: conflict.taskID, localVersion: conflict.local.version,
                                          remoteVersion: conflict.remote?.version ?? 0, resolution: resolution)
        }
    }

    public func resolveCollections(_ conflict: CollectionConflict, keepLocal: Bool) {
        write {
            try store.resolveCollectionConflict(localToken: conflict.localToken, remoteVersion: conflict.remote.version,
                                                keepLocal: keepLocal)
        }
    }

    public func resolveAllConflicts(keepLocal: Bool) {
        write { try store.resolveAllSyncConflicts(keepLocal: keepLocal) }
    }
}
