import FamoKit
import SwiftUI

/// Today: open tasks for today, collapsed earlier and undated sections, then
/// completed tasks. Mirrors the date view of the web app.
public struct TodayView: View {
    @Bindable var model: AppModel
    @State private var draft = ""
    @State private var selecting: Bool
    @State private var selection: Set<String> = []
    @FocusState private var addFocused: Bool

    public init(model: AppModel, selecting: Bool = false) {
        self.model = model
        _selecting = State(initialValue: selecting)
    }

    public var body: some View {
        DayTaskListView(model: model, list: model.todayList, emptyText: L10n.noTasksForDate,
                        selecting: $selecting, selection: $selection)
            .navigationTitle(L10n.today)
            .taskDestination(model)
            .safeAreaInset(edge: .bottom) {
                if !selecting { QuickAddBar(draft: $draft, focused: $addFocused, onAdd: add) }
            }
            .toolbar {
                ToolbarItem {
                    Button { model.syncNow() } label: { SyncIndicatorView(indicator: model.indicator) }
                        .disabled(model.syncConfiguration == nil)
                }
                ToolbarItem {
                    SelectButton(selecting: $selecting, selection: $selection)
                }
            }
            .refreshable { await model.runSync(force: true) }
    }

    private func add() {
        if model.addTask(title: draft) != nil { draft = "" }
        addFocused = true
    }
}

/// Quick add keeps focus so several tasks can be entered in a row.
struct QuickAddBar: View {
    @Binding var draft: String
    var focused: FocusState<Bool>.Binding
    var onAdd: () -> Void

    var body: some View {
        HStack {
            TextField(L10n.addTaskPlaceholder, text: $draft)
                .focused(focused)
                .submitLabel(.done)
                .onSubmit(onAdd)
                .accessibilityLabel(L10n.quickCaptureName)
            Button(action: onAdd) { Image(systemName: "plus.circle.fill").imageScale(.large) }
                .disabled(draft.trimmingCharacters(in: .whitespaces).isEmpty)
                .accessibilityLabel(L10n.addTask)
        }
        .padding(.horizontal)
        .padding(.vertical, 10)
        .background(.bar)
    }
}
