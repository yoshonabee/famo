import FamoKit
import SwiftUI

/// Today: open tasks for today, collapsed earlier and undated sections, then
/// completed tasks. Mirrors the date view of the web app.
public struct TodayView: View {
    @Bindable var model: AppModel
    @State private var showEarlier = false
    @State private var showUndated = false
    @State private var draft = ""
    @FocusState private var addFocused: Bool

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        let list = model.todayList
        List {
            Section {
                if list.open.isEmpty {
                    Text(L10n.noTasksForDate).foregroundStyle(.secondary)
                }
                ForEach(list.open) { row($0) }
            } header: {
                Text(L10n.todayTasks)
            }

            if !list.earlier.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: $showEarlier) {
                        ForEach(list.earlier) { row($0, moveToToday: true) }
                    } label: {
                        Text(L10n.earlierTasksCount(list.earlier.count))
                    }
                }
            }

            if !list.undated.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: $showUndated) {
                        ForEach(list.undated) { row($0, moveToToday: true) }
                    } label: {
                        Text(L10n.undatedTasksCount(list.undated.count))
                    }
                }
            }

            if !list.completed.isEmpty {
                Section(L10n.completed) {
                    ForEach(list.completed) { row($0) }
                }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.today)
        .navigationDestination(for: String.self) { id in
            TaskDetailView(model: model, taskID: id)
        }
        .safeAreaInset(edge: .bottom) { quickAdd }
        .toolbar {
            ToolbarItem {
                Button { model.syncNow() } label: { SyncIndicatorView(indicator: model.indicator) }
                    .disabled(model.syncConfiguration == nil)
            }
        }
        .refreshable { await model.runSync(force: true) }
    }

    private func row(_ task: FamoTask, moveToToday: Bool = false) -> some View {
        NavigationLink(value: task.id) {
            TaskRow(task: task, project: model.project(id: task.projectID), today: model.today) {
                model.toggleCompleted(task)
            }
        }
        .swipeActions(edge: .leading, allowsFullSwipe: true) {
            Button { model.toggleCompleted(task) } label: {
                Label(task.isCompleted ? L10n.reopenTask : L10n.completeTask,
                      systemImage: task.isCompleted ? "arrow.uturn.backward" : "checkmark")
            }
            .tint(task.isCompleted ? .orange : .green)
        }
        .swipeActions(edge: .trailing, allowsFullSwipe: true) {
            Button(role: .destructive) { model.delete(task) } label: { Label(L10n.delete, systemImage: "trash") }
            if moveToToday {
                Button { model.moveToToday(task) } label: { Label(L10n.moveToDate, systemImage: "calendar") }
                    .tint(.blue)
            }
        }
    }

    /// Quick add keeps focus so several tasks can be entered in a row.
    private var quickAdd: some View {
        HStack {
            TextField(L10n.addTaskPlaceholder, text: $draft)
                .focused($addFocused)
                .submitLabel(.done)
                .onSubmit(add)
            Button(action: add) { Image(systemName: "plus.circle.fill").imageScale(.large) }
                .disabled(draft.trimmingCharacters(in: .whitespaces).isEmpty)
                .accessibilityLabel(L10n.addTask)
        }
        .padding(.horizontal)
        .padding(.vertical, 10)
        .background(.bar)
    }

    private func add() {
        if model.addTask(title: draft) != nil { draft = "" }
        addFocused = true
    }
}
