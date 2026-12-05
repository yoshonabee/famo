import Foundation
import Testing
@testable import FamoKit

@Suite("Sync client")
struct SyncClientTests {
    @Test("The offline queue survives closing and reopening the database file")
    func offlineQueuePersists() async throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: directory) }
        let url = directory.appendingPathComponent("famo.sqlite")
        let worker = FakeWorker()
        do {
            let store = FamoStore(database: try AppDatabase.open(at: url))
            try store.bindSync(url: FakeWorker.origin, account: FakeWorker.account)
            try store.createTask(CreateTaskInput(title: "Written offline", scheduledDate: "2026-11-01"))
        }
        let store = FamoStore(database: try AppDatabase.open(at: url))
        #expect(try store.syncStatus().pending == 1)
        let client = try SyncClient(
            store: store, configuration: SyncConfiguration(url: FakeWorker.origin, account: FakeWorker.account),
            authorizer: BearerTokenAuthorizer(staticToken: FakeWorker.token), transport: worker)
        try await client.sync()
        #expect(worker.changeLog.map(\.task.title) == ["Written offline"])
        #expect(try store.syncStatus().pending == 0)
    }

    @Test("A lost response is retried with the same operation ID and committed once")
    func lostResponseReplays() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker, backoff: .deterministic)
        let task = try device.store.createTask(CreateTaskInput(title: "Buy milk"))
        worker.script(.respond(SyncHTTPResponse(status: 404)), .dropResponse) // collections absent, push lost
        await #expect(throws: URLError.self) { try await device.client.sync() }
        let retry = try device.store.retryState()
        #expect(retry.failures == 1)
        #expect(retry.notBefore != nil)
        await #expect(throws: SyncClientError.self) { try await device.client.sync() }

        try await device.client.sync(force: true)
        let pushes = worker.requests(path: "/api/sync/push")
        #expect(pushes.count == 2)
        #expect(pushes[0].body == pushes[1].body)
        #expect(worker.changeLog.map(\.task.id) == [task.id])
        #expect(try device.store.syncStatus().pending == 0)
        #expect(try device.store.retryState().failures == 0)
    }

    @Test("HTTP 429 honors Retry-After even for a manual sync")
    func rateLimitBacksOff() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker, backoff: .deterministic)
        try device.store.createTask(CreateTaskInput(title: "Later"))
        worker.script(.respond(SyncHTTPResponse(status: 429, headers: ["Retry-After": "30"])))
        await #expect(throws: SyncClientError.self) { try await device.client.sync() }
        let requests = worker.requests.count
        await #expect(throws: SyncClientError.self) { try await device.client.sync(force: true) }
        #expect(worker.requests.count == requests, "no request may be sent before Retry-After")
        device.env.advance(31)
        try await device.client.sync()
        #expect(worker.changeLog.count == 1)
    }

    @Test("Backoff grows exponentially up to the cap and parses Retry-After dates")
    func backoffPolicy() {
        let backoff = SyncBackoff.deterministic
        #expect(backoff.delay(afterFailures: 1) == 2)
        #expect(backoff.delay(afterFailures: 2) == 4)
        #expect(backoff.delay(afterFailures: 5) == 32)
        #expect(backoff.delay(afterFailures: 20) == 300)
        let now = Date(timeIntervalSince1970: 0)
        #expect(SyncBackoff.retryAfter("120", now: now) == Date(timeIntervalSince1970: 120))
        #expect(SyncBackoff.retryAfter("Thu, 01 Jan 1970 00:01:00 GMT", now: now) == Date(timeIntervalSince1970: 60))
        #expect(SyncBackoff.retryAfter("soon", now: now) == nil)
    }

    @Test("Queued tasks are sent in one batch")
    func batchesQueuedTasks() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        for title in ["One", "Two", "Three"] { try device.store.createTask(CreateTaskInput(title: title)) }
        try await device.client.sync()
        #expect(worker.requests(path: "/api/sync/push-batch").count == 1)
        #expect(worker.requests(path: "/api/sync/push?").isEmpty)
        #expect(worker.changeLog.map(\.task.title) == ["One", "Two", "Three"])
    }

    @Test("Pull follows pages and advances the cursor")
    func pullPages() async throws {
        let worker = FakeWorker()
        worker.pageSize = 2
        let phone = try Device(worker: worker)
        for index in 1...5 { try phone.store.createTask(CreateTaskInput(title: "Task \(index)")) }
        try await phone.client.sync()
        let mac = try Device(worker: worker)
        try await mac.client.sync()
        #expect(try mac.store.tasks().count == 5)
        #expect(try mac.store.syncCursor() == 5)
        #expect(worker.requests(path: "/api/sync/pull").count >= 3)
    }

    @Test("Edits from another device arrive, and older local copies conflict on write")
    func twoDevices() async throws {
        let worker = FakeWorker()
        let phone = try Device(worker: worker)
        let mac = try Device(worker: worker)
        let created = try phone.store.createTask(CreateTaskInput(title: "Shared", scheduledDate: "2026-11-01"))
        try await phone.client.sync()
        try await mac.client.sync()
        let onMac = try mac.store.task(id: created.id)
        try phone.store.act(.complete, on: created.id, version: created.version)
        try await phone.client.sync()
        try await mac.client.sync()
        #expect(try mac.store.task(id: created.id).isCompleted)
        #expect(throws: FamoError.conflict) { try mac.store.act(.rename("Stale"), on: created.id, version: onMac.version) }
    }

    @Test("A rejected task pauses without blocking other tasks")
    func rejectionDoesNotBlock() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        let big = try device.store.createTask(CreateTaskInput(title: "Too big"))
        try device.store.createTask(CreateTaskInput(title: "Fine"))
        worker.script(
            .respond(SyncHTTPResponse(status: 404)), // no collections endpoint
            .respond(SyncHTTPResponse(status: 413)), // batch rejected
            .respond(SyncHTTPResponse(status: 413, headers: [SyncClient.accountHeader: FakeWorker.account])))
        try await device.client.sync()
        let status = try device.store.syncStatus()
        #expect(status.rejections == [SyncRejection(taskID: big.id, status: 413)])
        #expect(worker.changeLog.map(\.task.title) == ["Fine"])

        try device.store.act(.rename("Smaller"), on: big.id, version: big.version)
        try await device.client.sync()
        #expect(worker.changeLog.map(\.task.title) == ["Fine", "Smaller"])
        #expect(try device.store.syncStatus().rejections.isEmpty)
    }

    @Test("A response for another account is refused")
    func accountMismatch() async throws {
        let worker = FakeWorker()
        let device = try Device(worker: worker)
        worker.script(.respond(SyncHTTPResponse(status: 200, headers: [SyncClient.accountHeader: "someone-else"], body: Data("{}".utf8))))
        await #expect(throws: SyncClientError.accountMismatch) { try await device.client.sync() }
    }

    @Test("Projects and Boards sync as one collection and removals clear assignments")
    func collections() async throws {
        let worker = FakeWorker()
        let phone = try Device(worker: worker)
        let mac = try Device(worker: worker)
        let project = try phone.store.createProject(name: "Home", color: "#4f9d69")
        try phone.store.createBoard(name: "Personal", icon: "house", projectIDs: [project.id])
        try await phone.client.sync()
        #expect(worker.remoteCollections.version == 1)
        #expect(worker.remoteCollections.projects.map(\.color) == ["#4F9D69"])

        try await mac.client.sync()
        #expect(try mac.store.projects().map(\.name) == ["Home"])
        #expect(try mac.store.boards().first?.projectIDs == [project.id])
        let task = try mac.store.createTask(CreateTaskInput(title: "Water plants", projectID: project.id))
        try await mac.client.sync()

        try phone.store.deleteProject(id: project.id, version: project.version)
        try await phone.client.sync()
        try await mac.client.sync()
        #expect(try mac.store.projects().isEmpty)
        #expect(try mac.store.task(id: task.id).projectID == "")
        #expect(try mac.store.boards().first?.projectIDs == [])
    }

    @Test("Concurrent collection edits keep both versions for review")
    func collectionConflict() async throws {
        let worker = FakeWorker()
        let phone = try Device(worker: worker)
        let mac = try Device(worker: worker)
        try phone.store.createProject(name: "Work")
        try await phone.client.sync()
        try await mac.client.sync()
        try phone.store.createProject(name: "Phone side")
        try mac.store.createProject(name: "Mac side")
        try await phone.client.sync()
        try await mac.client.sync()
        let conflict = try #require(try mac.store.syncStatus().collections?.conflict)
        #expect(conflict.remote.projects.map(\.name).sorted() == ["Phone side", "Work"])
        try mac.store.resolveCollectionConflict(localToken: conflict.localToken, remoteVersion: conflict.remote.version, keepLocal: false)
        #expect(try mac.store.projects().map(\.name).sorted() == ["Phone side", "Work"])
        try await mac.client.sync()
        #expect(try mac.store.syncStatus().collections?.pending == false)
    }

    @Test("Configuration accepts HTTPS origins and loopback HTTP only")
    func configurationValidation() throws {
        #expect(try SyncConfiguration(url: "https://Sync.Example.com/", account: "personal").origin().absoluteString
                == "https://sync.example.com")
        #expect(try SyncConfiguration(url: "http://127.0.0.1:8789", account: "personal").origin().absoluteString
                == "http://127.0.0.1:8789")
        #expect(throws: FamoError.self) { try SyncConfiguration(url: "http://sync.example.com", account: "personal").origin() }
        #expect(throws: FamoError.self) { try SyncConfiguration(url: "https://sync.example.com/api", account: "personal").origin() }
        #expect(throws: FamoError.self) { try SyncConfiguration(url: "https://sync.example.com", account: "with space").origin() }
    }

    @Test("Access service tokens and bearer tokens set the expected headers")
    func authorizers() async throws {
        var request = URLRequest(url: URL(string: "https://sync.example.com/api/sync/pull?after=0")!)
        try await AccessServiceTokenAuthorizer(clientID: "id", clientSecret: "secret").authorize(&request)
        #expect(request.value(forHTTPHeaderField: "CF-Access-Client-Id") == "id")
        #expect(request.value(forHTTPHeaderField: "CF-Access-Client-Secret") == "secret")
        try await BearerTokenAuthorizer(staticToken: "abc").authorize(&request)
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer abc")
    }

    @Test("A database stays bound to its first destination")
    func bindingIsSticky() throws {
        let store = FamoStore(database: try AppDatabase.inMemory())
        try store.bindSync(url: "https://a.example.com", account: "personal")
        #expect(throws: FamoError.self) { try store.bindSync(url: "https://b.example.com", account: "personal") }
    }
}
