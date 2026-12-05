import Foundation

/// Where to sync, mirroring the Mac `famo-sync.json` (`url`, `account`).
public struct SyncConfiguration: Codable, Hashable, Sendable {
    public var url: String
    public var account: String

    public init(url: String, account: String) {
        self.url = url
        self.account = account
    }

    /// Validates like the Go client and returns the normalized origin.
    public func origin() throws -> URL {
        let invalidOrigin = FamoError.invalid("The sync URL must be an origin such as https://sync.example.com")
        guard var parts = URLComponents(string: url.trimmingCharacters(in: .whitespaces)),
              let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil,
              parts.query == nil, parts.fragment == nil, parts.percentEncodedPath.isEmpty || parts.percentEncodedPath == "/"
        else { throw invalidOrigin }
        parts.host = host.lowercased()
        parts.path = ""
        let scheme = parts.scheme?.lowercased()
        guard scheme == "https" || (scheme == "http" && Self.isLoopback(host)) else {
            throw FamoError.invalid("The sync URL requires HTTPS, or HTTP to a loopback IP for local development")
        }
        parts.scheme = scheme
        let allowed = Set("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.")
        guard !account.isEmpty, account.count <= 128, account.allSatisfy(allowed.contains) else {
            throw FamoError.invalid("The sync account may use only ASCII letters, digits, hyphens, underscores, or dots")
        }
        guard let origin = parts.url else { throw invalidOrigin }
        return origin
    }

    public var isLoopback: Bool {
        URLComponents(string: url)?.host.map(Self.isLoopback) ?? false
    }

    static func isLoopback(_ host: String) -> Bool {
        let bare = host.trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        if bare == "::1" { return true }
        let octets = bare.split(separator: ".", omittingEmptySubsequences: false)
        return octets.count == 4 && octets.first == "127" && octets.allSatisfy { UInt8($0) != nil }
    }
}
