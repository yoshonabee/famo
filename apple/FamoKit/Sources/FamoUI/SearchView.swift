import FamoKit
import SwiftUI

/// Searches every active task by title and notes, grouped by status.
public struct SearchView: View {
    @Bindable var model: AppModel
    @State private var query: String

    public init(model: AppModel, query: String = "") {
        self.model = model
        _query = State(initialValue: query)
    }

    public var body: some View {
        let results = model.search(query)
        List {
            if query.trimmingCharacters(in: .whitespaces).isEmpty {
                Text(L10n.globalSearchHelp).foregroundStyle(.secondary)
            } else if results.isEmpty {
                ContentUnavailableView.search(text: query)
            }
            ForEach(results.groups, id: \.group) { entry in
                Section {
                    ForEach(entry.tasks) { TaskListRow(model: model, task: $0) }
                } header: {
                    Text("\(title(entry.group)) (\(entry.tasks.count))")
                }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.search)
        .searchable(text: $query, prompt: L10n.searchAllTasks)
        .taskDestination(model)
    }

    private func title(_ group: TaskSearchResults.Group) -> String {
        switch group {
        case .overdue: L10n.statisticsOverdue
        case .open: L10n.statisticsOpen
        case .completed: L10n.completed
        }
    }
}
