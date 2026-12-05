import Foundation
import Testing
@testable import FamoKit

/// Opt-in check against a real local Worker (`wrangler dev --local`, see
/// apple/README.md). Skipped unless both variables are set; only loopback
/// URLs are accepted so it can never touch a deployed Worker.
///
///   FAMO_SYNC_TEST_URL=http://127.0.0.1:8789 FAMO_SYNC_TEST_TOKEN=<token> swift test
enum LiveWorker {
    static var configuration: (url: String, token: String)? {
        let env = ProcessInfo.processInfo.environment
        guard let url = env["FAMO_SYNC_TEST_URL"], let token = env["FAMO_SYNC_TEST_TOKEN"],
              SyncConfiguration(url: url, account: "personal").isLoopback
        else { return nil }
        return (url, token)
    }
}

@Suite("Live local Worker", .enabled(if: LiveWorker.configuration != nil))
struct LiveWorkerTests {
    func device() throws -> (FamoStore, SyncClient) {
        let (url, token) = LiveWorker.configuration!
        let store = FamoStore(database: try AppDatabase.inMemory())
        let client = try SyncClient(store: store, configuration: SyncConfiguration(url: url, account: "personal"),
                                    authorizer: BearerTokenAuthorizer(staticToken: token))
        return (store, client)
    }

    @Test("Two devices exchange tasks, Projects, completion, conflicts, and deletions")
    func twoDevices() async throws {
        let (phone, phoneSync) = try device()
        let (mac, macSync) = try device()
        try await phoneSync.sync()
        try await macSync.sync()

        let suffix = UUID().uuidString.prefix(8)
        let project = try phone.createProject(name: "Live \(suffix)")
        let task = try phone.createTask(CreateTaskInput(title: "Live task \(suffix)", scheduledDate: "2026-11-01",
                                                        projectID: project.id))
        try await phoneSync.sync()
        try await macSync.sync()
        let onMac = try mac.task(id: task.id)
        #expect(onMac.projectID == project.id)
        #expect(try mac.projects().contains { $0.id == project.id })

        // A completion on the phone races a rename on the Mac.
        try phone.act(.complete, on: task.id, version: task.version)
        try await phoneSync.sync()
        let renamed = try mac.act(.rename("Renamed on Mac \(suffix)"), on: task.id, version: onMac.version)
        try await macSync.sync()
        let conflict = try #require(try mac.syncStatus().conflicts.first { $0.taskID == task.id })
        #expect(conflict.remote?.completedAt != nil)
        try mac.resolveSyncConflict(taskID: task.id, localVersion: renamed.version,
                                    remoteVersion: conflict.remote!.version, keepLocal: true)
        try await macSync.sync()
        try await phoneSync.sync()
        #expect(try phone.task(id: task.id).title == "Renamed on Mac \(suffix)")

        // Deletion travels as a tombstone.
        let current = try phone.task(id: task.id)
        try phone.act(.delete, on: task.id, version: current.version)
        try await phoneSync.sync()
        try await macSync.sync()
        #expect(throws: FamoError.notFound) { try mac.task(id: task.id) }
        #expect(try mac.syncStatus().pending == 0)
    }
}
