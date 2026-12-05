import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

public enum SyncClientError: Error, Equatable, Sendable, LocalizedError {
    /// The server asked to slow down (429) or is temporarily unavailable (502–504).
    case retryLater(status: Int, until: Date)
    /// An earlier failure is still backing off; nothing was sent.
    case backingOff(until: Date)
    case http(status: Int, request: String)
    case accountMismatch
    case malformed(String)
    /// The pull cursor is older than the server's compaction horizon
    /// (`resync_required`); the client downloads the whole history again.
    case resyncRequired

    public var errorDescription: String? {
        switch self {
        case .retryLater(let status, _): "The sync server returned HTTP \(status); retrying later"
        case .backingOff: "Waiting before retrying sync"
        case .http(let status, let request): "\(request) returned HTTP \(status)"
        case .accountMismatch: "The sync response account does not match the configured account"
        case .malformed(let what): "Malformed sync response: \(what)"
        case .resyncRequired: "The sync cursor is older than the server's compaction horizon"
        }
    }
}

/// Exponential backoff for transient failures, honoring `Retry-After`.
public struct SyncBackoff: Sendable {
    public var base: TimeInterval = 2
    public var maximum: TimeInterval = 300
    public var jitter: Double = 0.2
    public var random: @Sendable () -> Double = { Double.random(in: 0...1) }

    public init() {}

    public func delay(afterFailures failures: Int) -> TimeInterval {
        let exponent = Double(max(0, failures - 1))
        let raw = min(maximum, base * pow(2, exponent))
        let spread = raw * jitter
        return min(maximum, max(0, raw - spread + 2 * spread * random()))
    }

    /// Parses delta-seconds or an HTTP date.
    public static func retryAfter(_ value: String?, now: Date) -> Date? {
        guard let value = value?.trimmingCharacters(in: .whitespaces), !value.isEmpty else { return nil }
        if let seconds = Double(value), seconds >= 0 { return now.addingTimeInterval(seconds) }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.timeZone = TimeZone(identifier: "GMT")
        formatter.dateFormat = "EEE, dd MMM yyyy HH:mm:ss zzz"
        return formatter.date(from: value)
    }
}

public struct SyncCycleResult: Sendable, Equatable {
    /// More queued writes or remote pages remain; call `sync()` again soon.
    public var hasMoreWork: Bool
    /// Local tasks, Projects, or Boards changed because of remote data.
    public var localDataChanged: Bool
}

/// Sync client for protocol v1, ported from `internal/syncclient`.
///
/// One `sync()` call refreshes Projects and Boards, pushes queued task
/// snapshots, and pulls remote changes after the stored cursor. Work per call
/// is bounded so a large queue cannot starve remote changes.
public actor SyncClient {
    public static let accountHeader = "X-Famo-Sync-Account"
    static let maxBatchBytes = 2_000_000
    static let maxResponseBytes = 8 << 20

    public let store: FamoStore
    public let configuration: SyncConfiguration
    let origin: URL
    let authorizer: any SyncAuthorizer
    let transport: any SyncTransport
    let backoff: SyncBackoff
    private var localDataChanged = false

    public init(store: FamoStore, configuration: SyncConfiguration, authorizer: any SyncAuthorizer,
                transport: any SyncTransport = URLSessionSyncTransport(), backoff: SyncBackoff = SyncBackoff()) throws {
        self.origin = try configuration.origin()
        self.store = store
        self.configuration = configuration
        self.authorizer = authorizer
        self.transport = transport
        self.backoff = backoff
        try store.bindSync(url: origin.absoluteString, account: configuration.account)
    }

    /// Runs one sync cycle. `force` (a manual "Sync now") skips the client's
    /// own backoff but still honors a server `Retry-After`.
    @discardableResult
    public func sync(force: Bool = false) async throws -> SyncCycleResult {
        let now = store.environment.now()
        let retry = try store.retryState()
        if let until = retry.serverNotBefore, until > now { throw SyncClientError.backingOff(until: until) }
        if !force, let until = retry.notBefore, until > now { throw SyncClientError.backingOff(until: until) }

        localDataChanged = false
        var errors: [Error] = []
        do { try await syncCollections() } catch { errors.append(error) }
        var moreWrites = false
        if !errors.contains(where: Self.isTransient) {
            do { moreWrites = try await push() } catch { errors.append(error) }
        }
        var morePages = false
        if !errors.contains(where: Self.isTransient) {
            do { morePages = try await pull() } catch { errors.append(error) }
        }
        try recordOutcome(errors)
        if let first = errors.first(where: Self.isTransient) ?? errors.first { throw first }
        return SyncCycleResult(hasMoreWork: moreWrites || morePages, localDataChanged: localDataChanged)
    }

    // MARK: Retry state

    private func recordOutcome(_ errors: [Error]) throws {
        let now = store.environment.now()
        guard let error = errors.first(where: Self.isTransient) ?? errors.first else {
            try store.recordSyncSuccess(at: now)
            return
        }
        var state = try store.retryState()
        state.failures += 1
        let message = (error as? LocalizedError)?.errorDescription ?? String(describing: error)
        var serverUntil: Date?
        if case SyncClientError.retryLater(let status, let until) = error, status == 429 { serverUntil = until }
        var until = now.addingTimeInterval(backoff.delay(afterFailures: state.failures))
        if case SyncClientError.retryLater(_, let server) = error { until = max(until, server) }
        try store.recordSyncFailure(failures: state.failures, notBefore: until, serverNotBefore: serverUntil, message: message)
    }

    static func isTransient(_ error: Error) -> Bool {
        if case SyncClientError.retryLater = error { return true }
        return error is URLError
    }

    // MARK: Collections

    func syncCollections() async throws {
        let response = try await request("GET", "/api/sync/collections")
        // A task-only Worker denies service clients on unknown paths.
        if response.status == 404 || (response.status == 403 && response.header(Self.accountHeader) == nil) { return }
        guard response.status == 200 else {
            throw SyncClientError.http(status: response.status, request: "Project and Board pull")
        }
        let remote = try decode(SyncCollections.self, response)
        let (operation, changed) = try store.prepareCollectionSync(remote: remote)
        localDataChanged = localDataChanged || changed
        if let operation { try await pushCollection(operation) }
    }

    func pushCollection(_ op: CollectionOperation) async throws {
        let response = try await request("POST", "/api/sync/collections", body: try JSON.data(op))
        switch response.status {
        case 200:
            try store.confirmCollectionSync(op, remote: try decode(SyncCollections.self, response))
            localDataChanged = true
        case 409:
            try store.conflictCollectionSync(op, remote: try decode(CollectionConflictResponse.self, response).current)
        case _ where isOwnRejection(response):
            try store.rejectCollectionSync(op, status: response.status, code: errorCode(response))
        default:
            throw SyncClientError.http(status: response.status, request: "Project and Board push")
        }
    }

    // MARK: Push

    func push() async throws -> Bool {
        for _ in 0..<10 {
            var ops = try store.syncOperations(limit: 10)
            if ops.isEmpty { return false }
            while !ops.isEmpty {
                let count = try await pushGroup(ops)
                ops.removeFirst(count)
            }
        }
        return true
    }

    /// Sends a batch when possible. Returns how many leading operations were handled.
    func pushGroup(_ ops: [SyncOperation]) async throws -> Int {
        // The Worker enforces the same field limits. Pausing the task locally
        // avoids a request that is certain to fail.
        if SyncLimits.violation(ops[0].task) != nil {
            try store.recordSyncRejection(ops[0], status: 422, code: "limit_exceeded")
            return 1
        }
        var size = #"{"operations":[]}"#.utf8.count
        var group: [SyncOperation] = []
        for op in ops {
            // A lost batch response may have committed; replay such operations
            // individually so replayed IDs never mix with fresh ones.
            if op.previouslyAttempted || SyncLimits.violation(op.task) != nil { break }
            let length = try JSON.data(op).count
            if size + length + 1 > Self.maxBatchBytes { break }
            size += length + 1
            group.append(op)
        }
        if group.count < 2 {
            try await pushOperation(ops[0])
            return 1
        }
        if try await pushBatch(group) { return group.count }
        // The batch did not identify the failing entry; individual requests
        // record authoritative conflicts and rejections.
        for op in group { try await pushOperation(op) }
        return group.count
    }

    func pushBatch(_ ops: [SyncOperation]) async throws -> Bool {
        let response = try await request("POST", "/api/sync/push-batch", body: try JSON.data(PushBatchRequest(operations: ops)))
        switch response.status {
        case 200:
            let body = try decode(PushBatchResponse.self, response)
            guard body.changes.count == ops.count,
                  zip(body.changes, ops).allSatisfy({ Self.validAcknowledgement($0, $1) })
            else { throw SyncClientError.malformed("push batch acknowledgement") }
            localDataChanged = try store.acknowledgeSync(ops) || localDataChanged
            return true
        case 400, 404, 409, 413, 422:
            return false
        case 403 where response.header(Self.accountHeader) == nil:
            return false // A task-only Worker: fall back to single pushes.
        default:
            throw SyncClientError.http(status: response.status, request: "Sync push batch")
        }
    }

    static func validAcknowledgement(_ change: SyncChange, _ op: SyncOperation) -> Bool {
        change.sequence > 0 && change.task.id == op.taskID && change.task.version == op.task.version
    }

    func pushOperation(_ op: SyncOperation) async throws {
        let response = try await request("POST", "/api/sync/push", body: try JSON.data(op))
        switch response.status {
        case 200:
            let body = try decode(PushResponse.self, response)
            guard Self.validAcknowledgement(body.change, op) else {
                throw SyncClientError.malformed("push acknowledgement")
            }
            localDataChanged = try store.acknowledgeSync([op]) || localDataChanged
        case 409:
            let current = try decode(TaskConflictResponse.self, response).current
            if let current, current.id != op.taskID || current.version < 1 {
                throw SyncClientError.malformed("sync conflict")
            }
            try store.recordSyncConflict(op, remote: current)
        case _ where isOwnRejection(response):
            try store.recordSyncRejection(op, status: response.status, code: errorCode(response))
        default:
            throw SyncClientError.http(status: response.status, request: "Sync push for task \(op.taskID)")
        }
    }

    // MARK: Pull

    func pull() async throws -> Bool {
        var cursor = try store.syncCursor()
        for _ in 0..<10 {
            let next: Int64
            let more: Bool
            do {
                (next, more) = try await pullPage(after: cursor)
            } catch SyncClientError.resyncRequired where cursor > 0 {
                // Changes this device never saw were compacted. Download the
                // whole history again; `finishSyncResync` reconciles at the end.
                try store.beginSyncResync()
                cursor = 0
                continue
            }
            if !more {
                if try store.finishSyncResync() > 0 { localDataChanged = true }
                return false
            }
            cursor = next
        }
        return true
    }

    func pullPage(after cursor: Int64) async throws -> (Int64, Bool) {
        let response = try await request("GET", "/api/sync/pull?after=\(cursor)")
        if response.status == 410, response.header(Self.accountHeader) == configuration.account,
           errorCode(response) == "resync_required" {
            throw SyncClientError.resyncRequired
        }
        guard response.status == 200 else { throw SyncClientError.http(status: response.status, request: "Sync pull") }
        let body = try decode(PullResponse.self, response)
        var last = cursor
        for change in body.changes {
            guard change.sequence > last, change.task.version >= 1, !change.task.id.isEmpty else {
                throw SyncClientError.malformed("sync change")
            }
            last = change.sequence
        }
        guard body.cursor == last, !(body.hasMore && last == cursor) else {
            throw SyncClientError.malformed("sync cursor")
        }
        localDataChanged = try store.applySyncChanges(body.changes, cursor: last) || localDataChanged
        return (last, body.hasMore)
    }

    // MARK: HTTP

    /// A 400, 413, or 422 is a definitive rejection only when it comes from
    /// this account's Worker (not, for example, an intermediary).
    func isOwnRejection(_ response: SyncHTTPResponse) -> Bool {
        [400, 413, 422].contains(response.status) && response.header(Self.accountHeader) == configuration.account
    }

    /// The protocol error `code` of an error response, or "" if it has none.
    func errorCode(_ response: SyncHTTPResponse) -> String {
        struct ErrorBody: Decodable { var code: String? }
        guard response.body.count <= Self.maxResponseBytes else { return "" }
        return (try? JSONDecoder().decode(ErrorBody.self, from: response.body))?.code ?? ""
    }

    func request(_ method: String, _ path: String, body: Data? = nil) async throws -> SyncHTTPResponse {
        guard let url = URL(string: origin.absoluteString + path) else { throw SyncClientError.malformed("URL") }
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.httpBody = body
        request.setValue(configuration.account, forHTTPHeaderField: Self.accountHeader)
        if body != nil { request.setValue("application/json", forHTTPHeaderField: "Content-Type") }
        try await authorizer.authorize(&request)
        let response = try await transport.send(request)
        if [429, 502, 503, 504].contains(response.status) {
            let now = store.environment.now()
            let until = SyncBackoff.retryAfter(response.header("Retry-After"), now: now) ?? now
            throw SyncClientError.retryLater(status: response.status, until: until)
        }
        if (response.status == 200 || response.status == 409) && response.header(Self.accountHeader) != configuration.account {
            throw SyncClientError.accountMismatch
        }
        return response
    }

    func decode<T: Decodable>(_ type: T.Type, _ response: SyncHTTPResponse) throws -> T {
        guard response.body.count <= Self.maxResponseBytes else { throw SyncClientError.malformed("response too large") }
        do {
            return try JSON.decode(type, from: response.body)
        } catch {
            throw SyncClientError.malformed("\(type): \(error)")
        }
    }
}
