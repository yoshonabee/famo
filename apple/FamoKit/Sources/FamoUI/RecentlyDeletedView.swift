import FamoKit
import SwiftUI

/// Deleted tasks that can still be restored, with the days left in the
/// seven-day window.
public struct RecentlyDeletedView: View {
    @Bindable var model: AppModel
    @State private var restored: String?

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        List {
            Section {
                if model.deletedTasks.isEmpty {
                    Text(L10n.noDeletedTasks).foregroundStyle(.secondary)
                }
                ForEach(model.deletedTasks) { task in
                    row(task)
                }
            } footer: {
                Text(L10n.recentlyDeletedDescription)
            }
            if let restored {
                Section { Text(L10n.taskRestored(restored)).foregroundStyle(.secondary) }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.recentlyDeleted)
        .onAppear { model.reload() }
    }

    private func row(_ task: FamoTask) -> some View {
        let days = model.daysLeftToRestore(task)
        let detail = [
            days <= 1 ? L10n.deletedLastDay : L10n.deletedDaysLeft(days),
            task.scheduledDate.isEmpty ? nil : displayDate(task.scheduledDate),
            task.isCompleted ? L10n.completed : nil,
        ].compactMap { $0 }.joined(separator: " · ")
        return HStack {
            VStack(alignment: .leading, spacing: 3) {
                Text(task.title)
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(days <= 1 ? Color.red : Color.secondary)
            }
            .accessibilityElement(children: .combine)
            Spacer()
            Button(L10n.restore) {
                model.restore(task)
                restored = task.title
            }
            .buttonStyle(.bordered)
            .accessibilityLabel(L10n.restoreNamedTask(task.title))
        }
        .swipeActions(edge: .leading) {
            Button { model.restore(task); restored = task.title } label: {
                Label(L10n.restore, systemImage: "arrow.uturn.backward")
            }
            .tint(.blue)
        }
    }
}
