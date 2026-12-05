import Foundation
import GRDB

/// Sources of time and identifiers. Tests inject deterministic values so the
/// shared protocol fixtures can be reproduced exactly.
public struct FamoEnvironment: Sendable {
    public var now: @Sendable () -> Date
    public var newID: @Sendable () -> String

    public init(now: @escaping @Sendable () -> Date = { Date() },
                newID: @escaping @Sendable () -> String = FamoEnvironment.randomID) {
        self.now = now
        self.newID = newID
    }

    public static let live = FamoEnvironment()

    /// 32 lowercase hex characters, like Go's `id()` and the SQL `lower(hex(randomblob(16)))`.
    @Sendable public static func randomID() -> String {
        var generator = SystemRandomNumberGenerator()
        return (0..<16).map { _ in String(format: "%02x", UInt8.random(in: .min ... .max, using: &generator)) }
            .joined()
    }

    func timestamp() -> Timestamp { Timestamp(now()) }
}

/// Owns the SQLite connection and schema migrations.
public final class AppDatabase: Sendable {
    public let writer: any DatabaseWriter
    public let environment: FamoEnvironment

    /// Opens (or creates) a WAL database file.
    public static func open(at url: URL, environment: FamoEnvironment = .live) throws -> AppDatabase {
        try FileManager.default.createDirectory(
            at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let pool = try DatabasePool(path: url.path, configuration: configuration(environment))
        return try AppDatabase(writer: pool, environment: environment)
    }

    /// An in-memory database for previews and tests.
    public static func inMemory(environment: FamoEnvironment = .live) throws -> AppDatabase {
        let queue = try DatabaseQueue(configuration: configuration(environment))
        return try AppDatabase(writer: queue, environment: environment)
    }

    init(writer: any DatabaseWriter, environment: FamoEnvironment) throws {
        self.writer = writer
        self.environment = environment
        try Self.migrator.migrate(writer)
    }

    static func configuration(_ environment: FamoEnvironment) -> Configuration {
        var config = Configuration()
        config.busyMode = .timeout(5)
        let newID = environment.newID
        config.prepareDatabase { db in
            // Used by the outbox triggers so operation IDs come from the environment.
            db.add(function: DatabaseFunction("famo_id", argumentCount: 0, pure: false) { _ in newID() })
        }
        return config
    }

    static var migrator: DatabaseMigrator {
        var migrator = DatabaseMigrator()
        migrator.registerMigration("v1") { db in
            try db.execute(sql: Schema.v1)
        }
        migrator.registerMigration("v2") { db in
            try db.execute(sql: Schema.v2)
        }
        return migrator
    }
}
