import FamoKit
import SwiftUI

extension Color {
    /// Parses `#RRGGBB` Project colors.
    init(hex: String) {
        let value = UInt64(hex.dropFirst(), radix: 16) ?? 0x64748B
        self.init(red: Double((value >> 16) & 0xFF) / 255, green: Double((value >> 8) & 0xFF) / 255,
                  blue: Double(value & 0xFF) / 255)
    }
}

struct ProjectDot: View {
    var color: String
    /// Grows with Dynamic Type.
    @ScaledMetric(relativeTo: .caption) private var size: CGFloat = 8
    var body: some View {
        Circle().fill(Color(hex: color)).frame(width: size, height: size).accessibilityHidden(true)
    }
}

/// Formats `YYYY-MM-DD` for display in the current locale.
func displayDate(_ text: String) -> String {
    guard let date = TaskDate.date(from: text) else { return text }
    return date.formatted(.dateTime.month(.abbreviated).day().weekday(.abbreviated))
}

struct TaskRow: View {
    let task: FamoTask
    let project: Project?
    let today: String
    var onToggle: () -> Void
    #if os(iOS)
    @Environment(\.editMode) private var editMode
    /// While selecting, the list shows its own selection circles.
    private var showsToggle: Bool { editMode?.wrappedValue.isEditing != true }
    #else
    private let showsToggle = true
    #endif

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            if showsToggle { toggle }
            info
            Spacer(minLength: 0)
        }
        .contentShape(Rectangle())
    }

    private var toggle: some View {
        Button(action: onToggle) {
            Image(systemName: task.isCompleted ? "checkmark.circle.fill" : "circle")
                .imageScale(.large)
                .foregroundStyle(task.isCompleted ? Color.accentColor : Color.secondary)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(task.isCompleted ? L10n.reopenNamedTask(task.title) : L10n.completeNamedTask(task.title))
    }

    private var info: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(task.title)
                .accessibilityLabel(accessibilityDescription)
                .strikethrough(task.isCompleted)
                .foregroundStyle(task.isCompleted ? .secondary : .primary)
            if project != nil || (!task.scheduledDate.isEmpty && task.scheduledDate != today) {
                HStack(spacing: 6) {
                    if let project {
                        ProjectDot(color: project.color)
                        Text(project.name)
                    }
                    if !task.scheduledDate.isEmpty && task.scheduledDate != today {
                        Text(displayDate(task.scheduledDate))
                            .foregroundStyle(!task.isCompleted && task.scheduledDate < today ? Color.red : Color.secondary)
                    }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            }
        }
    }

    /// One VoiceOver phrase: title, completion, Project, and date.
    private var accessibilityDescription: String {
        var parts = [task.title]
        if task.isCompleted { parts.append(L10n.completed) }
        if let project { parts.append(project.name) }
        if !task.scheduledDate.isEmpty && task.scheduledDate != today {
            parts.append(L10n.taskDateValue(displayDate(task.scheduledDate)))
        }
        return parts.joined(separator: ", ")
    }
}

struct SyncIndicatorView: View {
    let indicator: SyncIndicator

    var color: Color {
        switch indicator {
        case .off: .clear
        case .pending, .syncing: .yellow
        case .synced: .green
        case .offline: .gray
        case .failed, .conflict: .red
        }
    }

    var label: String {
        switch indicator {
        case .off: L10n.syncSettings
        case .pending: L10n.syncNotYetSuccessful
        case .syncing: L10n.syncStatusSyncing
        case .synced: L10n.syncStatusSynced
        case .offline: L10n.syncStatusOffline
        case .failed: L10n.syncStatusError
        case .conflict: L10n.syncStatusConflict
        }
    }

    var body: some View {
        Circle().fill(color).frame(width: 10, height: 10)
            .overlay(Circle().stroke(Color.secondary.opacity(indicator == .off ? 0.6 : 0), lineWidth: 1))
            .accessibilityLabel(label)
    }
}

extension View {
    /// iOS-only list and navigation styling; a no-op when type-checking on macOS.
    func famoListStyle() -> some View {
        #if os(iOS)
        listStyle(.insetGrouped)
        #else
        self
        #endif
    }

    func famoInlineTitle() -> some View {
        #if os(iOS)
        navigationBarTitleDisplayMode(.inline)
        #else
        self
        #endif
    }

    func famoPlainTextInput() -> some View {
        #if os(iOS)
        textInputAutocapitalization(.never).autocorrectionDisabled()
        #else
        autocorrectionDisabled()
        #endif
    }

    func famoURLKeyboard() -> some View {
        #if os(iOS)
        keyboardType(.URL)
        #else
        self
        #endif
    }
}
