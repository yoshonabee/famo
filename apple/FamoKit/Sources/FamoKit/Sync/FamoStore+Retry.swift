import Foundation
import GRDB

/// Persisted retry state, so backoff survives app relaunches.
public struct SyncRetryState: Sendable, Equatable {
    public var failures = 0
    /// Earliest automatic retry (client backoff).
    public var notBefore: Date?
    /// Earliest retry of any kind, from a server `Retry-After` on HTTP 429.
    public var serverNotBefore: Date?
    public var lastError = ""
    public var lastSuccess: Date?
}

extension FamoStore {
    public func retryState() throws -> SyncRetryState {
        try writer.read { db in
            guard let row = try Row.fetchOne(db, sql: """
                SELECT failures,not_before,server_not_before,last_error,last_success FROM sync_retry WHERE id=1
                """) else { return SyncRetryState() }
            func date(_ value: Double?) -> Date? {
                guard let value, value > 0 else { return nil }
                return Date(timeIntervalSince1970: value)
            }
            return SyncRetryState(
                failures: row["failures"], notBefore: date(row["not_before"]),
                serverNotBefore: date(row["server_not_before"]), lastError: row["last_error"],
                lastSuccess: date(row["last_success"]))
        }
    }

    func recordSyncSuccess(at date: Date) throws {
        try writer.write { db in
            try db.execute(sql: """
                INSERT INTO sync_retry(id,failures,not_before,server_not_before,last_error,last_success) VALUES(1,0,0,0,'',?)
                ON CONFLICT(id) DO UPDATE SET failures=0,not_before=0,server_not_before=0,last_error='',
                    last_success=excluded.last_success
                """, arguments: [date.timeIntervalSince1970])
        }
    }

    func recordSyncFailure(failures: Int, notBefore: Date, serverNotBefore: Date?, message: String) throws {
        try writer.write { db in
            try db.execute(sql: """
                INSERT INTO sync_retry(id,failures,not_before,server_not_before,last_error) VALUES(1,?,?,?,?)
                ON CONFLICT(id) DO UPDATE SET failures=excluded.failures,not_before=excluded.not_before,
                    server_not_before=excluded.server_not_before,last_error=excluded.last_error
                """, arguments: [failures, notBefore.timeIntervalSince1970,
                                 serverNotBefore?.timeIntervalSince1970 ?? 0, message])
        }
    }
}
