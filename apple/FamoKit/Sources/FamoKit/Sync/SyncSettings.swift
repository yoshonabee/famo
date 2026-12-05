import Foundation
import Security

/// Secrets for the sync authorizers. Implementations must keep values out of
/// files and user defaults.
public protocol SyncCredentialStore: Sendable {
    func read(_ name: String) throws -> String?
    func write(_ name: String, value: String?) throws
}

public enum SyncCredentialName {
    public static let accessClientID = "access-client-id"
    public static let accessClientSecret = "access-client-secret"
    public static let bearerToken = "bearer-token"
}

/// Generic-password Keychain items, readable only on this device after first unlock.
public struct KeychainCredentialStore: SyncCredentialStore {
    public let service: String

    /// `service` defaults to `<bundle identifier>.sync`, so the bundle ID stays defined in one place.
    public init(service: String = (Bundle.main.bundleIdentifier ?? "famo") + ".sync") {
        self.service = service
    }

    private func query(_ name: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service, kSecAttrAccount as String: name]
    }

    public func read(_ name: String) throws -> String? {
        var query = query(name)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data else { throw FamoError.sync("Keychain read failed (\(status))") }
        return String(decoding: data, as: UTF8.self)
    }

    public func write(_ name: String, value: String?) throws {
        SecItemDelete(query(name) as CFDictionary)
        guard let value, !value.isEmpty else { return }
        var attributes = query(name)
        attributes[kSecValueData as String] = Data(value.utf8)
        attributes[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        let status = SecItemAdd(attributes as CFDictionary, nil)
        guard status == errSecSuccess else { throw FamoError.sync("Keychain write failed (\(status))") }
    }
}

/// An in-memory store for previews and tests.
public final class MemoryCredentialStore: SyncCredentialStore, @unchecked Sendable {
    private let lock = NSLock()
    private var values: [String: String] = [:]
    public init() {}
    public func read(_ name: String) throws -> String? { lock.withLock { values[name] } }
    public func write(_ name: String, value: String?) throws { lock.withLock { values[name] = value } }
}

/// Persists the non-secret sync configuration as `famo-sync.json` beside the
/// database, like the Mac app.
public struct SyncSettingsFile: Sendable {
    public let url: URL

    public init(url: URL) { self.url = url }

    public func load() throws -> SyncConfiguration? {
        guard FileManager.default.fileExists(atPath: url.path) else { return nil }
        return try JSON.decode(SyncConfiguration.self, from: Data(contentsOf: url))
    }

    public func save(_ configuration: SyncConfiguration?) throws {
        guard let configuration else {
            try? FileManager.default.removeItem(at: url)
            return
        }
        try JSON.data(configuration).write(to: url, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
    }
}

extension SyncConfiguration {
    /// Loopback development Workers use `LOCAL_SYNC_TOKEN` as a bearer token;
    /// deployed Workers use a Cloudflare Access service token.
    public func makeAuthorizer(credentials: any SyncCredentialStore) throws -> any SyncAuthorizer {
        if isLoopback {
            let token = try credentials.read(SyncCredentialName.bearerToken) ?? ""
            return BearerTokenAuthorizer(staticToken: token)
        }
        return AccessServiceTokenAuthorizer(
            clientID: try credentials.read(SyncCredentialName.accessClientID) ?? "",
            clientSecret: try credentials.read(SyncCredentialName.accessClientSecret) ?? "")
    }
}
