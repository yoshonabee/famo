import Foundation
import Testing
@testable import FamoKit

/// Runs the `limits`, `limit_cases`, and `errors` sections of
/// `sync/protocol-v1.json` against the Swift client. The Go
/// (`internal/tasks/limits_test.go`, `internal/syncclient/limits_test.go`) and
/// Worker (`sync/test/limits.test.mjs`) suites read the same sections.
@Suite("Shared protocol v1 limits and errors")
struct SyncLimitsTests {
    struct LimitCase: Decodable, CustomTestStringConvertible {
        var field: String
        var target: String
        var length: Int
        var accepted: Bool
        var testDescription: String { "\(field) of \(length) \(accepted ? "accepted" : "rejected")" }
    }

    static func limitCases() throws -> [LimitCase] {
        let raw = try Fixture.raw()["limit_cases"] as! [Any]
        return try JSONDecoder().decode([LimitCase].self, from: JSONSerialization.data(withJSONObject: raw))
    }

    static func errorResponse(_ name: String) throws -> SyncHTTPResponse {
        let errors = try Fixture.raw()["errors"] as! [String: Any]
        let fixture = errors[name] as! [String: Any]
        var headers = fixture["headers"] as? [String: String] ?? [:]
        headers[SyncClient.accountHeader] = FakeWorker.account
        headers["Content-Type"] = "application/json"
        return SyncHTTPResponse(status: fixture["status"] as! Int, headers: headers,
                                body: try JSONSerialization.data(withJSONObject: fixture["body"]!))
    }

    @Test("The Swift limits match the protocol")
    func limitsMatchProtocol() throws {
        let limits = try Fixture.raw()["limits"] as! [String: Int]
        #expect(limits["title_max_length"] == SyncLimits.titleMaxLength)
        #expect(limits["description_max_length"] == SyncLimits.descriptionMaxLength)
        #expect(limits["links_max_count"] == SyncLimits.linksMaxCount)
        #expect(limits["link_url_max_length"] == SyncLimits.linkURLMaxLength)
        #expect(limits["project_name_max_length"] == SyncLimits.projectNameMaxLength)
        #expect(limits["board_name_max_length"] == SyncLimits.boardNameMaxLength)
        #expect(limits.count == 6)
    }

    /// Multi-byte text checks that lengths count code points, not bytes.
    @Test("Every shared limit case applies to local writes", arguments: try limitCases())
    func limitCaseAppliesLocally(_ limit: LimitCase) throws {
        let store = FamoStore(database: try AppDatabase.inMemory())
        var input = CreateTaskInput(title: "Task")
        let write: () throws -> Void
        switch limit.field {
        case "title":
            input.title = String(repeating: "界", count: limit.length)
            write = { try store.createTask(input) }
        case "description":
            input.description = String(repeating: "界", count: limit.length)
            write = { try store.createTask(input) }
        case "links":
            input.links = (0..<limit.length).map { TaskLink(url: "https://example.com/\($0)") }
            write = { try store.createTask(input) }
        case "link_url":
            let prefix = "https://example.com/"
            input.links = [TaskLink(url: prefix + String(repeating: "a", count: limit.length - prefix.count))]
            write = { try store.createTask(input) }
        case "project_name":
            write = { try store.createProject(name: String(repeating: "界", count: limit.length)) }
        case "board_name":
            write = { try store.createBoard(name: String(repeating: "界", count: limit.length)) }
        default:
            Issue.record("Unknown limit field \(limit.field)")
            return
        }
        #expect(["task", "collections"].contains(limit.target))
        if limit.accepted {
            try write()
        } else {
            #expect(throws: FamoError.self) { try write() }
        }
    }

    @Test("A task already over a limit stays editable, but may not grow")
    func oversizedTaskStaysEditable() throws {
        let store = FamoStore(database: try AppDatabase.inMemory())
        try store.bindSync(url: FakeWorker.origin, account: FakeWorker.account)
        let now = Timestamp(Date())
        let long = String(repeating: "a", count: SyncLimits.titleMaxLength + 1)
        let remote = FamoTask(id: "oversized", title: long, createdAt: now, updatedAt: now, version: 1)
        try store.applySyncChanges([SyncChange(sequence: 1, task: remote)], cursor: 1)
        let completed = try store.act(.complete, on: remote.id, version: 1)
        #expect(completed.isCompleted)
        #expect(throws: FamoError.self) {
            try store.act(.rename(long + "a"), on: remote.id, version: completed.version)
        }
    }

    @Test("An over-limit task is paused locally without a request")
    func overLimitPushIsPausedLocally() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        let now = Timestamp(Date())
        let long = String(repeating: "a", count: SyncLimits.titleMaxLength + 1)
        let remote = FamoTask(id: "oversized", title: long, createdAt: now, updatedAt: now, version: 1)
        try device.store.applySyncChanges([SyncChange(sequence: 1, task: remote)], cursor: 1)
        try device.store.act(.complete, on: remote.id, version: 1)
        try device.store.createTask(CreateTaskInput(title: "Fine"))
        try await device.client.sync()
        let status = try device.store.syncStatus()
        #expect(status.rejections == [SyncRejection(taskID: remote.id, status: 422, code: "limit_exceeded")])
        #expect(status.rejectionCodes == ["limit_exceeded"])
        #expect(worker.changeLog.map(\.task.title) == ["Fine"])
        #expect(!worker.requests(path: "/api/sync/push").contains { request in
            String(decoding: request.body, as: UTF8.self).contains(remote.id)
        })
    }

    @Test("Rejections keep the protocol error code", arguments: ["limit_exceeded", "quota_exceeded"])
    func rejectionKeepsCode(code: String) async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        let task = try device.store.createTask(CreateTaskInput(title: "Rejected"))
        worker.script(.respond(SyncHTTPResponse(status: 404)), .respond(try Self.errorResponse(code)))
        try await device.client.sync()
        let status = try device.store.syncStatus()
        #expect(status.rejections == [SyncRejection(taskID: task.id, status: 422, code: code)])
        #expect(status.rejectionCodes == [code])

        // The next edit clears the rejection and its code.
        try device.store.act(.rename("Accepted"), on: task.id, version: task.version)
        try await device.client.sync()
        #expect(try device.store.syncStatus().rejections.isEmpty)
        #expect(worker.changeLog.map(\.task.title) == ["Accepted"])
    }

    @Test("A Project and Board rejection keeps its code until the next accepted push")
    func collectionRejectionKeepsCode() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        try device.store.createProject(name: "Errands")
        worker.script(
            .respond(SyncHTTPResponse(status: 200, headers: [SyncClient.accountHeader: FakeWorker.account],
                                      body: try JSON.data(worker.remoteCollections))),
            .respond(try Self.errorResponse("quota_exceeded")))
        try await device.client.sync()
        var status = try device.store.syncStatus()
        #expect(status.collections?.rejection == 422)
        #expect(status.collections?.rejectionCode == "quota_exceeded")
        #expect(status.rejectionCodes == ["quota_exceeded"])

        try device.store.createProject(name: "Home")
        try await device.client.sync()
        status = try device.store.syncStatus()
        #expect(status.collections?.rejection == 0)
        #expect(status.collections?.rejectionCode == "")
        #expect(worker.remoteCollections.projects.map(\.name).sorted() == ["Errands", "Home"])
    }

    @Test("The rate_limited response pauses sync until Retry-After")
    func rateLimitedFixture() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker, backoff: .deterministic)
        worker.script(.respond(try Self.errorResponse("rate_limited")))
        let start = device.env.clock.current
        await #expect(throws: SyncClientError.retryLater(status: 429, until: start.addingTimeInterval(60))) {
            try await device.client.sync()
        }
        #expect(try device.store.retryState().serverNotBefore == start.addingTimeInterval(60))
    }

    @Test("The resync_required response restarts the download from cursor 0")
    func resyncRequiredFixture() async throws {
        let fixture = try Fixture.cases()
        let worker = FakeWorker()
        for op in [fixture.create, fixture.complete, fixture.delete] { try worker.commit(op) }
        let device = try Device(worker: worker)
        try await device.client.sync()
        #expect(try device.store.syncCursor() == 3)

        worker.script(.respond(SyncHTTPResponse(status: 404)), .respond(try Self.errorResponse("resync_required")))
        try await device.client.sync()
        let pulls = worker.requests(path: "/api/sync/pull").map(\.path)
        #expect(pulls.suffix(2) == ["/api/sync/pull?after=3", "/api/sync/pull?after=0"])
        let status = try device.store.syncStatus()
        #expect(status.cursor == 3)
        #expect(status.lastResync?.movedToRecentlyDeleted == 0)
        #expect(try !device.store.syncResyncActive())
    }

    @Test("After compaction, a resync moves tasks the server no longer has to Recently Deleted")
    func resyncAfterCompaction() async throws {
        let worker = FakeWorker()
        let phone = try Device(worker: worker)
        let mac = try Device(worker: worker)
        let gone = try phone.store.createTask(CreateTaskInput(title: "Deleted on the phone"))
        let kept = try phone.store.createTask(CreateTaskInput(title: "Kept"))
        let edited = try phone.store.createTask(CreateTaskInput(title: "Deleted but edited on the Mac"))
        try await phone.client.sync()
        try await mac.client.sync()
        #expect(try mac.store.task(id: gone.id).title == gone.title)

        try phone.store.act(.delete, on: gone.id, version: gone.version)
        try phone.store.act(.delete, on: edited.id, version: edited.version)
        try await phone.client.sync()
        worker.compact()
        try phone.store.createTask(CreateTaskInput(title: "Created after compaction"))
        try await phone.client.sync()

        // The Mac edits a task whose tombstone was purged; that edit must
        // still go through the normal push flow instead of being dropped.
        let onMac = try mac.store.task(id: edited.id)
        try mac.store.act(.rename("Edited on the Mac"), on: edited.id, version: onMac.version)
        try await mac.client.sync()

        #expect(throws: FamoError.notFound) { try mac.store.task(id: gone.id) }
        #expect(try mac.store.recentlyDeleted().map(\.id).contains(gone.id))
        #expect(try mac.store.task(id: kept.id).title == "Kept")
        let status = try mac.store.syncStatus()
        #expect(status.lastResync?.movedToRecentlyDeleted == 1)
        #expect(status.conflicts.map(\.taskID) == [edited.id])
        #expect(status.conflicts.first?.remote == nil)
        #expect(try mac.store.task(id: edited.id).title == "Edited on the Mac")
        #expect(try !mac.store.syncResyncActive())
        #expect(!worker.changeLog.contains { $0.task.id == gone.id }, "moving a task locally must not upload it")
        #expect(worker.requests(path: "/api/sync/pull?after=0").count >= 2)
    }
}
