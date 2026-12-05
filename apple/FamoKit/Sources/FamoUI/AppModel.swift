import FamoKit
import Foundation
import Observation

/// Indicator states, matching the Mac and web sync light.
public enum SyncIndicator: Equatable, Sendable {
    case off, pending, syncing, synced, offline, failed, conflict
}

/// Screen state for the iOS app. Writes go to SQLite first; sync runs after a
/// short debounce, on a timer while in the foreground, and on demand.
@MainActor
@Observable
public final class AppModel {
    public let store: FamoStore
    let credentials: any SyncCredentialStore
    let settingsFile: SyncSettingsFile?

    public private(set) var tasks: [FamoTask] = []
    public private(set) var projects: [Project] = []
    public private(set) var syncStatus = SyncStatus()
    public private(set) var syncConfiguration: SyncConfiguration?
    public private(set) var indicator: SyncIndicator = .off
    public private(set) var lastError: String?
    public var today: String = TaskDate.string(from: Date())

    @ObservationIgnored private var client: SyncClient?
    @ObservationIgnored private var pushTask: Task<Void, Never>?
    @ObservationIgnored private var pollTask: Task<Void, Never>?
    @ObservationIgnored private var syncing = false

    /// Foreground polling interval, like the mobile web app's fallback.
    public static let pollInterval: Duration = .seconds(30)
    /// Batch a burst of local writes into one upload, like the Mac app.
    public static let pushDelay: Duration = .seconds(1)

    public init(store: FamoStore, credentials: any SyncCredentialStore, settingsFile: SyncSettingsFile?) {
        self.store = store
        self.credentials = credentials
        self.settingsFile = settingsFile
        syncConfiguration = try? settingsFile?.load()
        reload()
        connect()
    }

    /// Opens the app database in Application Support.
    public static func live() throws -> AppModel {
        let support = try FileManager.default.url(
            for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true
        ).appendingPathComponent("Famo", isDirectory: true)
        let database = try AppDatabase.open(at: support.appendingPathComponent("famo.sqlite"))
        return AppModel(store: FamoStore(database: database), credentials: KeychainCredentialStore(),
                        settingsFile: SyncSettingsFile(url: support.appendingPathComponent("famo-sync.json")))
    }

    /// An in-memory model with sample data for previews.
    public static func preview() -> AppModel {
        let store = FamoStore(database: try! AppDatabase.inMemory())
        let today = TaskDate.string(from: Date())
        let yesterday = TaskDate.string(from: Date().addingTimeInterval(-86_400))
        let home = try! store.createProject(name: "Home", color: "#4F9D69")
        try! store.createTask(CreateTaskInput(title: "Pick up the repaired bike", scheduledDate: today, projectID: home.id))
        try! store.createTask(CreateTaskInput(title: "Reply to the landlord", scheduledDate: today))
        try! store.createTask(CreateTaskInput(title: "Renew library books", scheduledDate: yesterday))
        let done = try! store.createTask(CreateTaskInput(title: "Water the plants", scheduledDate: today, projectID: home.id))
        try! store.act(.complete, on: done.id, version: done.version)
        return AppModel(store: store, credentials: MemoryCredentialStore(), settingsFile: nil)
    }

    // MARK: Reading

    public func reload() {
        today = TaskDate.string(from: Date())
        do {
            tasks = try store.tasks()
            projects = try store.projects()
            syncStatus = try store.syncStatus()
        } catch {
            lastError = error.localizedDescription
        }
        refreshIndicator()
    }

    public var todayList: DayTaskList { DayTaskList(tasks: tasks, date: today, today: today) }

    public func project(id: String) -> Project? { projects.first { $0.id == id } }

    public func tasks(inProject id: String) -> [FamoTask] { tasks.filter { $0.projectID == id } }

    // MARK: Writing

    /// Runs a write, refreshes the lists, and schedules an upload.
    @discardableResult
    func write<T>(_ body: () throws -> T) -> T? {
        do {
            let result = try body()
            lastError = nil
            reload()
            schedulePush()
            return result
        } catch FamoError.conflict {
            lastError = L10n.saveFailed
            reload()
        } catch {
            lastError = error.localizedDescription
            reload()
        }
        return nil
    }

    @discardableResult
    public func addTask(title: String, date: String? = nil, projectID: String = "") -> FamoTask? {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        return write { try store.createTask(CreateTaskInput(title: trimmed, scheduledDate: date ?? today, projectID: projectID)) }
    }

    public func toggleCompleted(_ task: FamoTask) {
        write { try store.act(task.isCompleted ? .reopen : .complete, on: task.id, version: task.version) }
    }

    public func delete(_ task: FamoTask) {
        write { try store.act(.delete, on: task.id, version: task.version) }
    }

    public func moveToToday(_ task: FamoTask) {
        write { try store.act(.update(scheduledDate: today), on: task.id, version: task.version) }
    }

    /// Saves detail edits. `nil` fields are unchanged; empty date or Project clears it.
    @discardableResult
    public func update(_ task: FamoTask, title: String? = nil, date: String? = nil, projectID: String? = nil,
                       notes: String? = nil) -> FamoTask? {
        write {
            try store.act(.update(title: title, scheduledDate: date, projectID: projectID, description: notes),
                          on: task.id, version: task.version)
        }
    }

    public func addProject(name: String) {
        write { try store.createProject(name: name) }
    }

    public func deleteProject(_ project: Project) {
        write { try store.deleteProject(id: project.id, version: project.version) }
    }

    // MARK: Sync

    public func credential(_ name: String) -> String { (try? credentials.read(name)) ?? "" }

    /// Saves settings and secrets, then reconnects.
    public func saveSync(configuration: SyncConfiguration?, secrets: [String: String]) throws {
        if let configuration { _ = try configuration.origin() }
        for (name, value) in secrets { try credentials.write(name, value: value) }
        try settingsFile?.save(configuration)
        syncConfiguration = configuration
        connect()
        syncNow()
    }

    func connect() {
        pollTask?.cancel()
        client = nil
        guard let configuration = syncConfiguration else {
            refreshIndicator()
            return
        }
        do {
            client = try SyncClient(store: store, configuration: configuration,
                                    authorizer: try configuration.makeAuthorizer(credentials: credentials))
            lastError = nil
        } catch {
            lastError = error.localizedDescription
        }
        reload()
    }

    /// Starts foreground polling. Call when the scene becomes active.
    public func becameActive() {
        reload()
        guard client != nil else { return }
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                await self?.runSync(force: false)
                try? await Task.sleep(for: Self.pollInterval)
            }
        }
    }

    /// Stops polling when the scene leaves the foreground.
    public func resignedActive() {
        pollTask?.cancel()
    }

    public func syncNow() {
        Task { await runSync(force: true) }
    }

    func schedulePush() {
        guard client != nil, pushTask == nil else { return }
        pushTask = Task { [weak self] in
            try? await Task.sleep(for: Self.pushDelay)
            self?.pushTask = nil
            await self?.runSync(force: false)
        }
    }

    func runSync(force: Bool) async {
        guard let client, !syncing else { return }
        syncing = true
        indicator = .syncing
        var offline = false
        var more = true
        var rounds = 0
        while more && rounds < 5 {
            rounds += 1
            do {
                more = try await client.sync(force: force).hasMoreWork
                lastError = nil
            } catch SyncClientError.backingOff {
                more = false
            } catch let error as URLError {
                lastError = error.localizedDescription
                offline = true
                more = false
            } catch {
                lastError = error.localizedDescription
                more = false
            }
        }
        syncing = false
        reload()
        if offline { indicator = .offline }
    }

    func refreshIndicator() {
        guard syncConfiguration != nil else {
            indicator = .off
            return
        }
        if syncing { indicator = .syncing; return }
        if !syncStatus.conflicts.isEmpty || syncStatus.collections?.conflict != nil {
            indicator = .conflict
        } else if lastError != nil {
            indicator = .failed
        } else if syncStatus.pending > 0 || (try? store.retryState().lastSuccess) == nil {
            indicator = .pending
        } else {
            indicator = .synced
        }
    }

    public var lastSuccessfulSync: Date? { try? store.retryState().lastSuccess }
}
