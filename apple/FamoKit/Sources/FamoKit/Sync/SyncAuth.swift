import Foundation

/// Adds credentials to sync requests. Implementations are pluggable so the
/// self-hosted Access mode, local development, and future bearer-token
/// services can share one client.
public protocol SyncAuthorizer: Sendable {
    func authorize(_ request: inout URLRequest) async throws
}

/// Self-hosted mode: a Cloudflare Access service token, as the Mac client
/// sends for non-browser access (see `docs/sync.md`).
public struct AccessServiceTokenAuthorizer: SyncAuthorizer {
    public var clientID: String
    public var clientSecret: String

    public init(clientID: String, clientSecret: String) {
        self.clientID = clientID
        self.clientSecret = clientSecret
    }

    public func authorize(_ request: inout URLRequest) async throws {
        guard !clientID.isEmpty, !clientSecret.isEmpty else {
            throw FamoError.sync("Add the Access service token Client ID and Client Secret")
        }
        request.setValue(clientID, forHTTPHeaderField: "CF-Access-Client-Id")
        request.setValue(clientSecret, forHTTPHeaderField: "CF-Access-Client-Secret")
    }
}

/// `Authorization: Bearer <token>`. Used today for the loopback development
/// Worker (`LOCAL_SYNC_TOKEN`), and usable by services that issue bearer tokens.
/// `token` is read per request so a provider can refresh it.
public struct BearerTokenAuthorizer: SyncAuthorizer {
    public var token: @Sendable () async throws -> String

    public init(token: @escaping @Sendable () async throws -> String) {
        self.token = token
    }

    public init(staticToken: String) {
        self.token = { staticToken }
    }

    public func authorize(_ request: inout URLRequest) async throws {
        let value = try await token()
        guard !value.isEmpty else { throw FamoError.sync("A sync token is required") }
        request.setValue("Bearer \(value)", forHTTPHeaderField: "Authorization")
    }
}
