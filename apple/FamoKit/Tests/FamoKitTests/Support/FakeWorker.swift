import Foundation
@testable import FamoKit

/// An in-process stand-in for the sync Worker (`sync/src`), implementing the
/// protocol v1 rules the shared fixture and `sync/test/worker.test.mjs` check:
/// operation-ID receipts, version checks, the change log, and collections.
final class FakeWorker: SyncTransport, @unchecked Sendable {
    static let origin = "http://127.0.0.1:8789"
    static let account = "personal"
    static let token = "test-token"

    struct Request: Sendable {
        var method: String
        var path: String
        var body: Data
        var headers: [String: String]
    }

    enum Action: Sendable {
        /// Return this response instead of handling the request.
        case respond(SyncHTTPResponse)
        /// Handle the request, then lose the response (simulates a dropped connection).
        case dropResponse
    }

    private struct Receipt {
        var request: Any
        var response: SyncHTTPResponse
    }

    private let lock = NSLock()
    private var tasks: [String: FamoTask] = [:]
    private var log: [SyncChange] = []
    private var lastSequence: Int64 = 0
    /// The highest purged tombstone sequence (`compacted_through`).
    private var horizon: Int64 = 0
    private var receipts: [String: Receipt] = [:]
    private var collections = SyncCollections(version: 0, content: CollectionContent())
    private var collectionReceipts: [String: SyncHTTPResponse] = [:]
    private var scripted: [Action] = []
    private(set) var requests: [Request] = []
    var pageSize = 20

    // MARK: Test controls

    func script(_ actions: Action...) { locked { scripted += actions } }
    var changeLog: [SyncChange] { locked { log } }
    var remoteCollections: SyncCollections { locked { collections } }
    func requests(path prefix: String) -> [Request] { locked { requests.filter { $0.path.hasPrefix(prefix) } } }

    /// Compacts history like `sync/src/compaction.ts` with zero retention:
    /// purges tombstones, raising the horizon past them, and drops changes
    /// that are no longer the current version of their task.
    func compact() {
        locked {
            for (id, task) in tasks where task.deletedAt != nil {
                if let change = log.last(where: { $0.task.id == id }) { horizon = max(horizon, change.sequence) }
                tasks[id] = nil
            }
            log = log.filter { tasks[$0.task.id]?.version == $0.task.version }
        }
    }

    private func locked<T>(_ body: () throws -> T) rethrows -> T {
        lock.lock()
        defer { lock.unlock() }
        return try body()
    }

    // MARK: Transport

    func send(_ request: URLRequest) async throws -> SyncHTTPResponse {
        let url = request.url!
        let path = url.path + (url.query.map { "?" + $0 } ?? "")
        var headers: [String: String] = [:]
        for (key, value) in request.allHTTPHeaderFields ?? [:] { headers[key] = value }
        let recorded = Request(method: request.httpMethod ?? "GET", path: path, body: request.httpBody ?? Data(), headers: headers)
        let (action, response): (Action?, SyncHTTPResponse) = locked {
            requests.append(recorded)
            let action = scripted.isEmpty ? nil : scripted.removeFirst()
            if case .respond(let response)? = action { return (action, response) }
            return (action, handle(recorded))
        }
        if case .dropResponse? = action { throw URLError(.networkConnectionLost) }
        return response
    }

    /// Commits an operation directly, as another device would.
    @discardableResult
    func commit(_ op: SyncOperation) throws -> SyncHTTPResponse {
        try locked { handle(Request(method: "POST", path: "/api/sync/push", body: try JSON.data(op), headers: authorized)) }
    }

    func push(_ op: SyncOperation) throws -> SyncHTTPResponse { try commit(op) }

    func pull(after: Int64) -> SyncHTTPResponse {
        locked { handle(Request(method: "GET", path: "/api/sync/pull?after=\(after)", body: Data(), headers: authorized)) }
    }

    private var authorized: [String: String] {
        ["Authorization": "Bearer \(Self.token)", SyncClient.accountHeader: Self.account]
    }

    // MARK: Worker rules

    private func handle(_ request: Request) -> SyncHTTPResponse {
        guard request.headers["Authorization"] == "Bearer \(Self.token)" else {
            return SyncHTTPResponse(status: 403)
        }
        let route = request.path.split(separator: "?").first.map(String.init) ?? request.path
        switch (request.method, route) {
        case ("POST", "/api/sync/push"): return push(request.body)
        case ("POST", "/api/sync/push-batch"): return pushBatch(request.body)
        case ("GET", "/api/sync/pull"): return pull(request.path)
        case ("GET", "/api/sync/collections"): return json(200, collections)
        case ("POST", "/api/sync/collections"): return postCollections(request.body)
        default: return SyncHTTPResponse(status: 404, headers: [SyncClient.accountHeader: Self.account])
        }
    }

    private func json<T: Encodable>(_ status: Int, _ value: T) -> SyncHTTPResponse {
        SyncHTTPResponse(status: status, headers: [SyncClient.accountHeader: Self.account, "Content-Type": "application/json"],
                         body: try! JSON.data(value))
    }

    private func error(_ status: Int, _ message: String) -> SyncHTTPResponse {
        json(status, ["error": message])
    }

    private func push(_ body: Data) -> SyncHTTPResponse {
        guard let op = try? JSONDecoder().decode(SyncOperation.self, from: body),
              let raw = try? JSONSerialization.jsonObject(with: body)
        else { return error(400, "Invalid operation") }
        if let receipt = receipts[op.operationID] {
            return (receipt.request as AnyObject).isEqual(raw) ? receipt.response : error(400, "Operation ID already used")
        }
        guard op.task.id == op.taskID, op.task.version == op.baseVersion + 1 else { return error(400, "Invalid operation") }
        let current = tasks[op.taskID]
        if (current?.version ?? 0) != op.baseVersion {
            return json(409, TaskConflictResponse(current: current))
        }
        let response = json(200, PushResponse(change: accept(op.task)))
        receipts[op.operationID] = Receipt(request: raw, response: response)
        return response
    }

    private func accept(_ task: FamoTask) -> SyncChange {
        lastSequence += 1
        let change = SyncChange(sequence: lastSequence, task: task)
        log.append(change)
        tasks[task.id] = task
        return change
    }

    private func pushBatch(_ body: Data) -> SyncHTTPResponse {
        guard let batch = try? JSONDecoder().decode(PushBatchRequest.self, from: body),
              let raw = (try? JSONSerialization.jsonObject(with: body)) as? [String: Any],
              let rawOps = raw["operations"] as? [Any], rawOps.count == batch.operations.count,
              Set(batch.operations.map(\.taskID)).count == batch.operations.count,
              Set(batch.operations.map(\.operationID)).count == batch.operations.count
        else { return error(400, "Invalid batch") }
        let replayed = batch.operations.enumerated().map { index, op in
            receipts[op.operationID].map { ($0.request as AnyObject).isEqual(rawOps[index]) }
        }
        if replayed.allSatisfy({ $0 == true }) {
            let changes = batch.operations.map { op in
                try! JSONDecoder().decode(PushResponse.self, from: receipts[op.operationID]!.response.body).change
            }
            return json(200, PushBatchResponse(changes: changes))
        }
        if replayed.contains(where: { $0 != nil }) { return json(409, [String: String]()) }
        for op in batch.operations {
            guard op.task.id == op.taskID, op.task.version == op.baseVersion + 1 else { return error(400, "Invalid operation") }
            if (tasks[op.taskID]?.version ?? 0) != op.baseVersion { return json(409, [String: String]()) }
        }
        var changes: [SyncChange] = []
        for (index, op) in batch.operations.enumerated() {
            let change = accept(op.task)
            changes.append(change)
            receipts[op.operationID] = Receipt(request: rawOps[index], response: json(200, PushResponse(change: change)))
        }
        return json(200, PushBatchResponse(changes: changes))
    }

    private func pull(_ path: String) -> SyncHTTPResponse {
        let query = URLComponents(string: path)?.queryItems ?? []
        guard let after = query.first(where: { $0.name == "after" }).flatMap({ Int64($0.value ?? "") }), after >= 0 else {
            return error(400, "Invalid cursor")
        }
        if after > 0 && after < horizon {
            let body: [String: Any] = [
                "error": "Cursor is older than the compaction horizon", "code": "resync_required", "horizon": horizon,
            ]
            return SyncHTTPResponse(status: 410, headers: [SyncClient.accountHeader: Self.account],
                                    body: try! JSONSerialization.data(withJSONObject: body))
        }
        let limit = query.first(where: { $0.name == "limit" }).flatMap { Int($0.value ?? "") } ?? pageSize
        let remaining = log.filter { $0.sequence > after }
        let page = Array(remaining.prefix(limit))
        return json(200, PullResponse(changes: page, cursor: page.last?.sequence ?? after, hasMore: remaining.count > page.count))
    }

    private func postCollections(_ body: Data) -> SyncHTTPResponse {
        guard let op = try? JSONDecoder().decode(CollectionOperation.self, from: body) else {
            return error(400, "Invalid collections")
        }
        if let receipt = collectionReceipts[op.operationID] { return receipt }
        if op.baseVersion != collections.version { return json(409, CollectionConflictResponse(current: collections)) }
        collections = SyncCollections(version: collections.version + 1, content: op.content)
        let response = json(200, collections)
        collectionReceipts[op.operationID] = response
        return response
    }
}
