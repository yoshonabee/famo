import Foundation
import Testing
@testable import FamoKit

/// Runs every case in `sync/protocol-v1.json` against the Swift client.
/// The Go (`internal/tasks/sync_test.go`) and Worker (`sync/test/worker.test.mjs`)
/// suites read the same file.
@Suite("Shared protocol v1 cases")
struct ProtocolV1Tests {
    static let operations = ["create", "complete", "conflict", "delete"]

    @Test("Every operation and change round-trips through the Swift wire types", arguments: operations)
    func operationRoundTrips(name: String) throws {
        let raw = try Fixture.raw()
        let expected = raw[name]!
        let data = try JSONSerialization.data(withJSONObject: expected)
        let decoded = try JSONDecoder().decode(SyncOperation.self, from: data)
        #expect(jsonEqual(try JSON.data(decoded), expected))
    }

    @Test("The change log round-trips, including tombstones")
    func changesRoundTrip() throws {
        let raw = try Fixture.raw()["changes"] as! [Any]
        let decoded = try JSONDecoder().decode([SyncChange].self, from: JSONSerialization.data(withJSONObject: raw))
        #expect(decoded.map(\.sequence) == [1, 2, 3])
        #expect(decoded[2].task.deletedAt?.rawValue == "2026-11-01T12:00:03Z")
        #expect(jsonEqual(try JSON.data(decoded), raw))
    }

    /// Guards the test double: it must answer the fixture exactly like the
    /// real Worker does in `sync/test/worker.test.mjs`.
    @Test("The fake Worker reproduces the Worker's fixture responses")
    func fakeWorkerMatchesFixture() throws {
        let fixture = try Fixture.cases()
        let raw = try Fixture.raw()
        let changes = raw["changes"] as! [Any]
        let worker = FakeWorker()
        func expect(_ response: SyncHTTPResponse, _ status: Int, _ body: Any) {
            #expect(response.status == status)
            #expect(jsonEqual(response.body, body))
        }
        expect(try worker.commit(fixture.create), 200, ["change": changes[0]])
        expect(try worker.commit(fixture.complete), 200, ["change": changes[1]])
        expect(try worker.commit(fixture.conflict), 409, ["current": (raw["complete"] as! [String: Any])["task"]!])
        expect(worker.pull(after: 2), 200, ["changes": [Any](), "cursor": 2, "has_more": false] as [String: Any])
        expect(try worker.commit(fixture.delete), 200, ["change": changes[2]])
        expect(try worker.commit(fixture.create), 200, ["change": changes[0]])
        var changed = fixture.create
        changed.task.title = "A different title"
        expect(try worker.commit(changed), 400, ["error": "Operation ID already used"])
        expect(worker.pull(after: 0), 200, ["changes": changes, "cursor": 3, "has_more": false] as [String: Any])
        expect(worker.pull(after: 2), 200, ["changes": [changes[2]], "cursor": 3, "has_more": false] as [String: Any])
    }

    /// The client must emit the fixture's create, complete, and delete
    /// operations byte for byte (semantically), and end with the fixture log.
    @Test("Local edits produce the fixture operations and the fixture log")
    func clientEmitsFixtureOperations() async throws {
        let raw = try Fixture.raw()
        let fixture = try Fixture.cases()
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        let env = device.env

        env.queue(fixture.create.task.projectID)
        try device.store.createProject(name: "Errands")
        env.queue(fixture.create.taskID, fixture.create.operationID)
        let task = try device.store.createTask(CreateTaskInput(
            title: fixture.create.task.title, scheduledDate: fixture.create.task.scheduledDate,
            projectID: fixture.create.task.projectID, description: fixture.create.task.description,
            links: fixture.create.task.links))
        try await device.client.sync()

        env.set("2026-11-01T12:00:01Z")
        env.queue(fixture.complete.operationID)
        let completed = try device.store.act(.complete, on: task.id, version: task.version)
        try await device.client.sync()

        env.set("2026-11-01T12:00:03Z")
        env.queue(fixture.delete.operationID)
        try device.store.act(.delete, on: task.id, version: completed.version)
        try await device.client.sync()

        let pushes = worker.requests(path: "/api/sync/push")
        #expect(pushes.count == 3)
        for (request, name) in zip(pushes, ["create", "complete", "delete"]) {
            #expect(jsonEqual(request.body, raw[name]!), "\(name) operation differs from the fixture")
        }
        #expect(jsonEqual(try JSON.data(worker.changeLog), raw["changes"]!))

        let status = try device.store.syncStatus()
        #expect(status.cursor == 3)
        #expect(status.pending == 0)
        #expect(throws: FamoError.notFound) { try device.store.task(id: task.id) }
        #expect(try device.store.recentlyDeleted().map(\.id) == [task.id])
    }

    /// Port of Go's `TestSyncConflictAndTombstoneFromSharedFixture`, driven
    /// through HTTP: a stale rename conflicts with the phone's completion and
    /// deletion, and resolving to the remote tombstone hides the task.
    @Test("A stale edit conflicts, observes the tombstone, and resolves to it")
    func conflictAndTombstone() async throws {
        let raw = try Fixture.raw()
        let fixture = try Fixture.cases()
        let worker = FakeWorker()
        try worker.commit(fixture.create)
        let device = try Device(worker: worker)
        try await device.client.sync()
        let id = fixture.conflict.taskID
        #expect(try device.store.task(id: id).title == fixture.create.task.title)

        // The phone completes the task before this device's rename is sent.
        try worker.commit(fixture.complete)
        device.env.set("2026-11-01T12:00:02Z")
        device.env.queue(fixture.conflict.operationID)
        let local = try device.store.act(.rename(fixture.conflict.task.title), on: id, version: fixture.conflict.baseVersion)
        try await device.client.sync()

        let push = try #require(worker.requests(path: "/api/sync/push").last)
        #expect(jsonEqual(push.body, raw["conflict"]!))
        var status = try device.store.syncStatus()
        #expect(status.conflicts.count == 1)
        #expect(status.conflicts.first?.remote == fixture.complete.task)
        #expect(status.cursor == 2)

        // The phone then deletes it; the conflict now shows the tombstone.
        try worker.commit(fixture.delete)
        try await device.client.sync()
        status = try device.store.syncStatus()
        #expect(status.cursor == 3)
        #expect(status.pending == 1)
        let conflict = try #require(status.conflicts.first)
        #expect(conflict.local.title == local.title)
        #expect(conflict.remote?.deletedAt != nil)
        #expect(conflict.remote?.projectID == local.projectID)

        #expect(throws: FamoError.self) {
            try device.store.resolveSyncConflict(taskID: id, localVersion: local.version, remoteVersion: 2, keepLocal: false)
        }
        try device.store.resolveSyncConflict(taskID: id, localVersion: local.version, remoteVersion: 3, keepLocal: false)
        #expect(throws: FamoError.notFound) { try device.store.task(id: id) }
        status = try device.store.syncStatus()
        #expect(status.pending == 0)
        #expect(status.conflicts.isEmpty)
        try await device.client.sync()
        #expect(worker.changeLog.count == 3, "resolving to the remote version must not echo a write")
    }

    @Test("Keeping the local draft re-sends it on top of the inspected remote version")
    func conflictKeepLocal() async throws {
        let fixture = try Fixture.cases()
        let worker = FakeWorker()
        try worker.commit(fixture.create)
        let device = try Device(worker: worker)
        try await device.client.sync()
        try worker.commit(fixture.complete)
        device.env.set("2026-11-01T12:00:02Z")
        let local = try device.store.act(.rename(fixture.conflict.task.title), on: fixture.conflict.taskID, version: 1)
        try await device.client.sync()
        let conflict = try #require(try device.store.syncStatus().conflicts.first)
        try device.store.resolveSyncConflict(
            taskID: conflict.taskID, localVersion: local.version, remoteVersion: conflict.remote!.version, keepLocal: true)
        try await device.client.sync()
        let last = try #require(worker.changeLog.last)
        #expect(last.sequence == 3)
        #expect(last.task.title == fixture.conflict.task.title)
        #expect(last.task.version == 3)
        #expect(try device.store.syncStatus().pending == 0)
    }
}
