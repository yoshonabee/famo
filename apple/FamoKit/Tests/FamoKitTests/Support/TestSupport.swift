import Foundation
@testable import FamoKit

/// `sync/protocol-v1.json`, read from the repository so Go, TypeScript, and
/// Swift share a single source of truth.
enum Fixture {
    static let url = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent() // Tests/FamoKitTests/Support
        .deletingLastPathComponent() // Tests/FamoKitTests
        .deletingLastPathComponent() // Tests
        .deletingLastPathComponent() // FamoKit
        .deletingLastPathComponent() // apple
        .deletingLastPathComponent() // repository root
        .appendingPathComponent("sync/protocol-v1.json")

    struct Cases: Decodable {
        var create: SyncOperation
        var complete: SyncOperation
        var conflict: SyncOperation
        var delete: SyncOperation
        var changes: [SyncChange]
    }

    static func data() throws -> Data { try Data(contentsOf: url) }
    static func cases() throws -> Cases { try JSONDecoder().decode(Cases.self, from: data()) }
    /// The raw JSON object, for comparisons that must not go through our own Codable types.
    static func raw() throws -> [String: Any] {
        try JSONSerialization.jsonObject(with: data()) as! [String: Any]
    }
}

/// Compares JSON documents semantically (key order and whitespace ignored).
func jsonEqual(_ data: Data, _ expected: Any) -> Bool {
    guard let actual = try? JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed]) else { return false }
    return (actual as AnyObject).isEqual(expected)
}

func jsonObject<T: Encodable>(_ value: T) throws -> Any {
    try JSONSerialization.jsonObject(with: JSON.data(value), options: [.fragmentsAllowed])
}

final class Locked<Value>: @unchecked Sendable {
    private let lock = NSLock()
    private var value: Value
    init(_ value: Value) { self.value = value }
    func withLock<T>(_ body: (inout Value) throws -> T) rethrows -> T {
        lock.lock()
        defer { lock.unlock() }
        return try body(&value)
    }
    var current: Value { withLock { $0 } }
}

/// Deterministic clock and ID source for one device.
final class TestEnvironment: Sendable {
    let clock: Locked<Date>
    /// IDs handed out in order; random IDs once the queue is empty.
    let ids = Locked<[String]>([])

    init(now: String = "2026-11-01T12:00:00Z") {
        clock = Locked(Timestamp(rawValue: now)!.date)
    }

    func set(_ now: String) { clock.withLock { $0 = Timestamp(rawValue: now)!.date } }
    func advance(_ seconds: TimeInterval) { clock.withLock { $0 = $0.addingTimeInterval(seconds) } }
    func queue(_ next: String...) { ids.withLock { $0 += next } }

    var environment: FamoEnvironment {
        FamoEnvironment(
            now: { [clock] in clock.current },
            newID: { [ids] in ids.withLock { $0.isEmpty ? FamoEnvironment.randomID() : $0.removeFirst() } })
    }
}

struct Device {
    let env: TestEnvironment
    let store: FamoStore
    let client: SyncClient

    init(worker: FakeWorker, env: TestEnvironment = TestEnvironment(), account: String = FakeWorker.account,
         backoff: SyncBackoff = SyncBackoff()) throws {
        self.env = env
        store = FamoStore(database: try AppDatabase.inMemory(environment: env.environment))
        client = try SyncClient(
            store: store, configuration: SyncConfiguration(url: FakeWorker.origin, account: account),
            authorizer: BearerTokenAuthorizer(staticToken: FakeWorker.token), transport: worker, backoff: backoff)
    }
}

extension SyncBackoff {
    static var deterministic: SyncBackoff {
        var backoff = SyncBackoff()
        backoff.random = { 0.5 }
        return backoff
    }
}
