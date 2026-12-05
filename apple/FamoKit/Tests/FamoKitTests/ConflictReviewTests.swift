import Foundation
import Testing
@testable import FamoKit

/// Mirrors `internal/tasks/sync_resolve_test.go`, so the Swift port of
/// `ResolveTaskConflict` behaves exactly like the Go store.
@Suite("Sync conflict review")
struct ConflictReviewTests {
    let env = TestEnvironment(now: "2026-12-01T10:00:00Z")
    let store: FamoStore

    init() throws {
        store = FamoStore(database: try AppDatabase.inMemory(environment: env.environment))
    }

    /// Port of Go's `conflictedTask`: syncs a task, edits it locally, and
    /// records a conflict with a remote edit made from the same version.
    func conflictedTask(_ editRemote: (inout FamoTask) -> Void) throws -> (local: FamoTask, remote: FamoTask) {
        try store.bindSync(url: FakeWorker.origin, account: FakeWorker.account)
        let task = try store.createTask(CreateTaskInput(
            title: "Shared", scheduledDate: "2026-12-01", description: "Base notes",
            links: [TaskLink(url: "https://example.com/base")]))
        let first = try #require(try store.syncOperations(limit: 1).first)
        try store.acknowledgeSync([first])
        let local = try store.act(.update(title: "Desktop title", description: "Desktop notes"),
                                  on: task.id, version: task.version)
        let op = try #require(try store.syncOperations(limit: 1).first)
        var remote = first.task
        remote.version = 2
        remote.updatedAt = Timestamp(remote.updatedAt.date.addingTimeInterval(60))
        editRemote(&remote)
        try store.recordSyncConflict(op, remote: remote)
        return (local, remote)
    }

    func nextOperation() throws -> SyncOperation {
        try #require(try store.syncOperations(limit: 10).first)
    }

    @Test("A merge applies the chosen fields and is queued against the inspected server version")
    func mergesChosenFields() throws {
        let completed = Timestamp(rawValue: "2026-12-02T08:00:00Z")!
        let (local, remote) = try conflictedTask { remote in
            remote.title = "Phone title"
            remote.scheduledDate = "2026-12-03"
            remote.completedAt = completed
            remote.links = [TaskLink(url: "https://example.com/phone")]
        }
        let conflict = try #require(try store.syncStatus().conflicts.first)
        #expect(conflict.kind == .edited)
        #expect(conflict.allowsFieldChoices)
        #expect(conflict.differingFields == [.title, .notes, .date, .completed, .links])

        // Go also rejects unknown choices, fields, and sources; the Swift
        // types make those unrepresentable.
        let merge = TaskConflictResolution.merge([.title: .remote, .notes: .local, .date: .remote, .completed: .remote])
        #expect(throws: FamoError.conflict) {
            try store.resolveTaskConflict(taskID: local.id, localVersion: local.version, remoteVersion: 1, resolution: merge)
        }
        #expect(throws: FamoError.notFound) {
            try store.resolveTaskConflict(taskID: "missing", localVersion: 1, remoteVersion: 1, resolution: merge)
        }
        try store.resolveTaskConflict(taskID: local.id, localVersion: local.version, remoteVersion: remote.version,
                                      resolution: merge)

        let merged = try store.task(id: local.id)
        #expect(merged.title == "Phone title")
        #expect(merged.description == "Desktop notes")
        #expect(merged.scheduledDate == "2026-12-03")
        #expect(merged.completedAt == completed)
        #expect(merged.links == [TaskLink(url: "https://example.com/base")], "fields without a choice keep the local value")
        #expect(merged.version == local.version + 1, "a merge bumps the local optimistic version")
        #expect(throws: FamoError.conflict) { try store.act(.rename("stale"), on: local.id, version: local.version) }

        let op = try nextOperation()
        #expect(op.baseVersion == remote.version)
        #expect(op.task.version == remote.version + 1)
        #expect(op.task.title == merged.title)
        #expect(op.task.description == merged.description)
        let status = try store.syncStatus()
        #expect(status.conflicts.isEmpty)
        #expect(status.pending == 1)
    }

    @Test("A merge that matches one side uses the whole-version path", arguments: [ConflictSide.local, .remote])
    func mergeMatchingOneSide(source: ConflictSide) throws {
        let (local, remote) = try conflictedTask { $0.title = "Phone title" }
        let fields = Dictionary(uniqueKeysWithValues: ConflictField.allCases.map { ($0, source) })
        try store.resolveTaskConflict(taskID: local.id, localVersion: local.version, remoteVersion: remote.version,
                                      resolution: .merge(fields))
        let task = try store.task(id: local.id)
        let status = try store.syncStatus()
        if source == .local {
            // Keep local leaves the local row untouched and queues it.
            #expect(task.version == local.version)
            #expect(task.title == local.title)
            #expect(status.pending == 1)
        } else {
            #expect(task.title == remote.title)
            #expect(status.pending == 0)
        }
    }

    @Test("A merge whose content matches one side falls back even when sources are mixed")
    func contentFallback() throws {
        // Only the title differs, so taking the remote title and the local
        // (identical) date is the same as keeping the remote version.
        let (local, remote) = try conflictedTask { $0.title = "Phone title" }
        _ = local
        let current = try #require(try store.syncStatus().conflicts.first)
        try store.resolveTaskConflict(taskID: current.taskID, localVersion: current.local.version,
                                      remoteVersion: remote.version,
                                      resolution: .merge([.title: .remote, .notes: .remote, .date: .local]))
        #expect(try store.task(id: current.taskID).title == "Phone title")
        #expect(try store.syncStatus().pending == 0, "matching the remote version queues nothing")
    }

    @Test("Deleted versions cannot be merged")
    func deletedVersionsCannotBeMerged() throws {
        let deleted = Timestamp(rawValue: "2026-12-02T09:00:00Z")!
        let (local, remote) = try conflictedTask { $0.deletedAt = deleted }
        let conflict = try #require(try store.syncStatus().conflicts.first)
        #expect(conflict.kind == .remoteDeleted)
        #expect(!conflict.allowsFieldChoices)
        do {
            try store.resolveTaskConflict(taskID: local.id, localVersion: local.version, remoteVersion: remote.version,
                                          resolution: .merge([.title: .remote]))
            Issue.record("merged a deletion")
        } catch FamoError.invalid(_) {
        } catch {
            Issue.record("expected an invalid error, got \(error)")
        }
        // Keeping the local edit restores the task on the server.
        try store.resolveSyncConflict(taskID: local.id, localVersion: local.version, remoteVersion: remote.version,
                                      keepLocal: true)
        let op = try nextOperation()
        #expect(op.task.deletedAt == nil)
        #expect(op.baseVersion == remote.version)
    }

    @Test("A local deletion against a remote edit is its own kind; keeping theirs restores the task")
    func localDeletionKind() throws {
        try store.bindSync(url: FakeWorker.origin, account: FakeWorker.account)
        let task = try store.createTask(CreateTaskInput(title: "Created"))
        let first = try #require(try store.syncOperations(limit: 1).first)
        try store.acknowledgeSync([first])
        let local = try store.act(.delete, on: task.id, version: task.version)
        let op = try nextOperation()
        var remote = first.task
        remote.version = 2
        remote.title = "Edited on phone"
        try store.recordSyncConflict(op, remote: remote)
        let conflict = try #require(try store.syncStatus().conflicts.first)
        #expect(conflict.kind == .localDeleted)
        #expect(!conflict.allowsFieldChoices)
        try store.resolveSyncConflict(taskID: task.id, localVersion: local.version, remoteVersion: remote.version,
                                      keepLocal: false)
        let restored = try store.task(id: task.id)
        #expect(restored.title == "Edited on phone")
        #expect(restored.deletedAt == nil)
    }

    @Test("Kinds and field comparison match Go")
    func kindsAndFields() throws {
        let stamp = Timestamp(rawValue: "2026-11-01T12:00:00Z")!
        let base = FamoTask(id: "t", title: "A", createdAt: stamp, updatedAt: stamp, version: 1)
        var conflict = SyncConflict(taskID: "t", local: base, remote: nil)
        #expect(conflict.kind == .remoteMissing)
        #expect(!conflict.allowsFieldChoices)
        #expect(conflict.differingFields.isEmpty)

        var both = base
        both.deletedAt = stamp
        conflict = SyncConflict(taskID: "t", local: both, remote: both)
        #expect(conflict.kind == .edited, "both deleted is not a deletion conflict")
        #expect(!conflict.allowsFieldChoices, "but it still cannot be merged")

        // Completion compares the instant, not only whether the task is done.
        var early = base
        early.completedAt = Timestamp(rawValue: "2026-11-01T08:00:00Z")
        var late = base
        late.completedAt = Timestamp(rawValue: "2026-11-01T09:00:00Z")
        #expect(ConflictField.completed.differs(early, late))
        var sameInstant = base
        sameInstant.completedAt = Timestamp(rawValue: "2026-11-01T10:00:00+02:00")
        #expect(!ConflictField.completed.differs(early, sameInstant))
    }

    @Test("Merging copies exactly the chosen fields")
    func mergeFunction() throws {
        let stamp = Timestamp(rawValue: "2026-11-01T12:00:00Z")!
        let local = FamoTask(id: "t", title: "A", scheduledDate: "2026-11-01", projectID: "p", description: "n",
                             createdAt: stamp, updatedAt: stamp, version: 3, links: [TaskLink(url: "https://a.example")])
        var remote = local
        remote.title = "B"
        remote.description = "m"
        remote.scheduledDate = ""
        remote.projectID = ""
        remote.completedAt = stamp
        remote.links = []
        let now = Timestamp(rawValue: "2026-11-02T00:00:00Z")!
        for field in ConflictField.allCases {
            guard case .merged(let merged) = try ConflictMerge.merge(local: local, remote: remote, fields: [field: .remote],
                                                                     now: now)
            else { Issue.record("\(field) should merge"); continue }
            #expect(ConflictField.allCases.filter { $0.differs(local, merged) } == [field])
            #expect(merged.updatedAt == now)
        }
        #expect(try ConflictMerge.merge(local: local, remote: remote, fields: [:], now: now) == .keepLocal)
    }

    @Test("A per-field merge reaches the other device through the Worker")
    func mergeAcrossDevices() async throws {
        let worker = FakeWorker()
        let phone = try Device(worker: worker, env: TestEnvironment())
        let mac = try Device(worker: worker, env: TestEnvironment())
        let task = try phone.store.createTask(CreateTaskInput(title: "Call the plumber", scheduledDate: "2026-11-01"))
        try await phone.client.sync()
        try await mac.client.sync()
        mac.env.advance(5)
        let macTask = try mac.store.task(id: task.id)
        let macEdit = try mac.store.act(.rename("Call the plumber today"), on: task.id, version: macTask.version)
        try mac.store.act(.complete, on: task.id, version: macEdit.version)
        try await mac.client.sync()
        phone.env.advance(10)
        try phone.store.act(.update(scheduledDate: "2026-11-03"), on: task.id, version: task.version)
        try await phone.client.sync()

        let conflict = try #require(try phone.store.syncStatus().conflicts.first)
        #expect(conflict.differingFields == [.title, .date, .completed])
        try phone.store.resolveTaskConflict(
            taskID: task.id, localVersion: conflict.local.version, remoteVersion: conflict.remote!.version,
            resolution: .merge([.title: .remote, .completed: .remote]))
        try await phone.client.sync()
        #expect(try phone.store.syncStatus().pending == 0)
        try await mac.client.sync()
        let onMac = try mac.store.task(id: task.id)
        #expect(onMac.title == "Call the plumber today")
        #expect(onMac.scheduledDate == "2026-11-03")
        #expect(onMac.isCompleted)
    }

    @Test("Resolve all keeps one side for every conflict")
    func resolveAll() throws {
        let (_, remote) = try conflictedTask { $0.title = "Phone title" }
        #expect(try store.resolveAllSyncConflicts(keepLocal: false) == 1)
        #expect(try store.syncStatus().conflicts.isEmpty)
        #expect(try store.task(id: remote.id).title == remote.title)
    }
}
