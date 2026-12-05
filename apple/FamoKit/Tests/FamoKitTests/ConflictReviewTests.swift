import Foundation
import Testing
@testable import FamoKit

@Suite("Sync conflict review")
struct ConflictReviewTests {
    /// Phone and Mac edit the same task offline; the Mac pushes first, so the
    /// phone records a conflict with the Mac's snapshot.
    struct Scenario {
        let worker = FakeWorker()
        let phone: Device
        let mac: Device
        let taskID: String

        init() async throws {
            phone = try Device(worker: worker, env: TestEnvironment())
            mac = try Device(worker: worker, env: TestEnvironment())
            let project = try phone.store.createProject(name: "Home", color: "#4F9D69")
            let task = try phone.store.createTask(CreateTaskInput(
                title: "Call the plumber", scheduledDate: "2026-11-01", description: "Sink",
                links: [TaskLink(url: "https://example.com/a")]))
            taskID = task.id
            try await phone.client.sync()
            try await mac.client.sync()
            _ = project

            let macCopy = try mac.store.task(id: task.id)
            mac.env.advance(5)
            let macEdit = try mac.store.act(
                .update(title: "Call the plumber today", description: "Sink and tap", links: [TaskLink(url: "https://example.com/b")]),
                on: task.id, version: macCopy.version)
            try mac.store.act(.complete, on: task.id, version: macEdit.version)
            try await mac.client.sync()

            phone.env.advance(10)
            try phone.store.act(.update(scheduledDate: "2026-11-03", projectID: project.id),
                                on: task.id, version: task.version)
            try await phone.client.sync()
        }

        var conflict: SyncConflict {
            get throws { try #require(try phone.store.syncStatus().conflicts.first) }
        }
    }

    @Test("Differing fields and kind follow the shared field list")
    func differingFields() async throws {
        let scenario = try await Scenario()
        let conflict = try scenario.conflict
        #expect(conflict.kind == .edited)
        #expect(conflict.allowsFieldChoices)
        #expect(conflict.differingFields == [.title, .notes, .date, .project, .completed, .links])
    }

    @Test("Per-field choices queue the merged draft against the inspected server version")
    func perFieldResolution() async throws {
        let scenario = try await Scenario()
        let conflict = try scenario.conflict
        let remote = try #require(conflict.remote)
        try scenario.phone.store.resolveSyncConflict(
            taskID: conflict.taskID, localVersion: conflict.local.version, remoteVersion: remote.version,
            choices: [.title: .remote, .notes: .remote, .completed: .remote, .date: .local, .project: .local])

        let merged = try scenario.phone.store.task(id: scenario.taskID)
        #expect(merged.title == "Call the plumber today")
        #expect(merged.description == "Sink and tap")
        #expect(merged.completedAt == remote.completedAt)
        #expect(merged.scheduledDate == "2026-11-03")
        #expect(merged.projectID == conflict.local.projectID)
        #expect(merged.links == conflict.local.links, "fields without a choice keep the local value")
        #expect(merged.version > conflict.local.version)
        #expect(try scenario.phone.store.syncStatus().conflicts.isEmpty)

        try await scenario.phone.client.sync()
        let pushed = try #require(scenario.worker.changeLog.last)
        #expect(pushed.task.version == remote.version + 1)
        #expect(pushed.task.title == merged.title)
        #expect(pushed.task.scheduledDate == merged.scheduledDate)
        #expect(try scenario.phone.store.syncStatus().pending == 0)

        try await scenario.mac.client.sync()
        let onMac = try scenario.mac.store.task(id: scenario.taskID)
        #expect(onMac.title == merged.title)
        #expect(onMac.scheduledDate == "2026-11-03")
        #expect(onMac.isCompleted)
    }

    @Test("Choosing every field from one side is the same as keeping that version")
    func uniformChoices() async throws {
        let scenario = try await Scenario()
        let conflict = try scenario.conflict
        let remote = try #require(conflict.remote)
        let all = Dictionary(uniqueKeysWithValues: ConflictField.allCases.map { ($0, ConflictSide.remote) })
        try scenario.phone.store.resolveSyncConflict(
            taskID: conflict.taskID, localVersion: conflict.local.version, remoteVersion: remote.version, choices: all)
        let task = try scenario.phone.store.task(id: scenario.taskID)
        #expect(task.title == remote.title)
        #expect(task.projectID == remote.projectID)
        #expect(try scenario.phone.store.syncStatus().pending == 0, "keeping theirs queues nothing")
    }

    @Test("A stale review is refused")
    func staleReview() async throws {
        let scenario = try await Scenario()
        let conflict = try scenario.conflict
        #expect(throws: FamoError.self) {
            try scenario.phone.store.resolveSyncConflict(
                taskID: conflict.taskID, localVersion: conflict.local.version - 1,
                remoteVersion: conflict.remote!.version, choices: [.title: .remote])
        }
    }

    @Test("Deleted tasks only allow keeping a whole version")
    func deletionNeedsWholeVersion() async throws {
        let scenario = try await Scenario()
        var conflict = try scenario.conflict
        conflict.remote?.deletedAt = Timestamp(rawValue: "2026-11-01T12:00:00Z")
        #expect(conflict.kind == .deletedOnServer)
        #expect(!conflict.allowsFieldChoices)
        conflict.remote = nil
        #expect(conflict.kind == .missingOnServer)
        #expect(conflict.differingFields.isEmpty)
    }

    @Test("Resolve all keeps one side for every conflict")
    func resolveAll() async throws {
        let scenario = try await Scenario()
        let remote = try #require(try scenario.conflict.remote)
        #expect(try scenario.phone.store.resolveAllSyncConflicts(keepLocal: false) == 1)
        #expect(try scenario.phone.store.syncStatus().conflicts.isEmpty)
        #expect(try scenario.phone.store.task(id: scenario.taskID).title == remote.title)
    }

    @Test("Merging copies exactly the chosen fields")
    func mergeFunction() {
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
        for field in ConflictField.allCases {
            let merged = ConflictMerge.merge(local: local, remote: remote, choices: [field: .remote])
            let changed = ConflictField.allCases.filter { $0.differs(local, merged) }
            #expect(changed == [field])
        }
    }
}
