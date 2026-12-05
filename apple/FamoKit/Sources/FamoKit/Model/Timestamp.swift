import Foundation

/// A UTC instant serialized like Go's `time.RFC3339Nano`.
///
/// The original text is kept so remote snapshots round-trip byte for byte,
/// including nanosecond fractions that `Date` cannot represent exactly.
public struct Timestamp: Hashable, Comparable, Sendable, Codable, CustomStringConvertible {
    public let rawValue: String
    public let date: Date

    public init?(rawValue: String) {
        guard let date = Timestamp.parse(rawValue) else { return nil }
        self.rawValue = rawValue
        self.date = date
    }

    /// Formats `date` in UTC, trimming trailing zeros from the fraction as Go does.
    public init(_ date: Date) {
        let seconds = date.timeIntervalSince1970.rounded(.down)
        var micros = Int(((date.timeIntervalSince1970 - seconds) * 1_000_000).rounded())
        var whole = seconds
        if micros >= 1_000_000 {
            micros -= 1_000_000
            whole += 1
        }
        let parts = Timestamp.utc.dateComponents(
            [.year, .month, .day, .hour, .minute, .second], from: Date(timeIntervalSince1970: whole))
        var text = String(
            format: "%04d-%02d-%02dT%02d:%02d:%02d", parts.year ?? 1, parts.month ?? 1, parts.day ?? 1,
            parts.hour ?? 0, parts.minute ?? 0, parts.second ?? 0)
        if micros > 0 {
            var fraction = String(format: "%06d", micros)
            while fraction.hasSuffix("0") { fraction.removeLast() }
            text += "." + fraction
        }
        text += "Z"
        self.rawValue = text
        self.date = Timestamp.parse(text) ?? date
    }

    public var description: String { rawValue }

    public static func < (lhs: Timestamp, rhs: Timestamp) -> Bool {
        if lhs.date != rhs.date { return lhs.date < rhs.date }
        return lhs.rawValue < rhs.rawValue
    }

    public static func == (lhs: Timestamp, rhs: Timestamp) -> Bool {
        lhs.rawValue == rhs.rawValue
    }

    public func hash(into hasher: inout Hasher) { hasher.combine(rawValue) }

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(String.self)
        guard let value = Timestamp(rawValue: raw) else {
            throw DecodingError.dataCorruptedError(
                in: container, debugDescription: "Invalid RFC 3339 timestamp: \(raw)")
        }
        self = value
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }

    static let utc: Calendar = {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        return calendar
    }()

    /// Parses RFC 3339 with an optional fraction of up to nine digits and any offset.
    static func parse(_ text: String) -> Date? {
        let pattern = #/^(\d{4})-(\d{2})-(\d{2})[Tt](\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(?:([Zz])|([+-])(\d{2}):(\d{2}))$/#
        guard let match = text.wholeMatch(of: pattern) else { return nil }
        var components = DateComponents()
        components.calendar = utc
        components.timeZone = utc.timeZone
        components.year = Int(match.1)
        components.month = Int(match.2)
        components.day = Int(match.3)
        components.hour = Int(match.4)
        components.minute = Int(match.5)
        components.second = Int(match.6)
        guard components.isValidDate, let base = components.date else { return nil }
        var interval = base.timeIntervalSince1970
        if let fraction = match.7 {
            interval += Double("0." + fraction) ?? 0
        }
        if match.8 == nil, let sign = match.9, let hours = Int(match.10 ?? ""), let minutes = Int(match.11 ?? "") {
            let offset = Double(hours * 3600 + minutes * 60)
            interval += sign == "+" ? -offset : offset
        }
        return Date(timeIntervalSince1970: interval)
    }
}

/// A calendar day in `YYYY-MM-DD` form, matching the task `scheduled_date` field.
public enum TaskDate {
    public static func string(from date: Date, calendar: Calendar = .current) -> String {
        let parts = calendar.dateComponents([.year, .month, .day], from: date)
        return String(format: "%04d-%02d-%02d", parts.year ?? 1, parts.month ?? 1, parts.day ?? 1)
    }

    public static func date(from text: String, calendar: Calendar = .current) -> Date? {
        guard isValid(text) else { return nil }
        let parts = text.split(separator: "-").compactMap { Int($0) }
        return calendar.date(from: DateComponents(year: parts[0], month: parts[1], day: parts[2]))
    }

    /// Mirrors Go's `time.Parse(time.DateOnly)` round-trip check.
    public static func isValid(_ text: String) -> Bool {
        guard text.wholeMatch(of: #/\d{4}-\d{2}-\d{2}/#) != nil else { return false }
        let parts = text.split(separator: "-").compactMap { Int($0) }
        guard parts.count == 3, parts[0] >= 1 else { return false }
        let components = DateComponents(calendar: Timestamp.utc, year: parts[0], month: parts[1], day: parts[2])
        return components.isValidDate
    }
}
