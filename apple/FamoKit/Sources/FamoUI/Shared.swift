import FamoKit
import SwiftUI

/// SF Symbols and labels for the shared Board icon names (Lucide names on the web).
enum BoardIcons {
    static func symbol(_ icon: String) -> String {
        switch icon {
        case "briefcase": "briefcase"
        case "house": "house"
        case "code": "chevron.left.forwardslash.chevron.right"
        case "shopping-cart": "cart"
        case "music": "music.note"
        case "book-open": "book"
        case "heart": "heart"
        case "dumbbell": "dumbbell"
        case "target": "target"
        case "calendar-days": "calendar"
        case "star": "star"
        default: "square.grid.2x2"
        }
    }

    static func label(_ icon: String) -> String {
        switch icon {
        case "briefcase": L10n.boardIconBriefcase
        case "house": L10n.boardIconHouse
        case "code": L10n.boardIconCode
        case "shopping-cart": L10n.boardIconShoppingCart
        case "music": L10n.boardIconMusic
        case "book-open": L10n.boardIconBook
        case "heart": L10n.boardIconHeart
        case "dumbbell": L10n.boardIconDumbbell
        case "target": L10n.boardIconTarget
        case "calendar-days": L10n.boardIconCalendar
        case "star": L10n.boardIconStar
        default: L10n.boardIconGrid
        }
    }
}

/// Navigation values shared by the tabs.
struct TaskRoute: Hashable { var id: String }
struct BoardRoute: Hashable { var id: String }
struct ConflictRoute: Hashable { var taskID: String }

extension View {
    /// Shows a task detail for `TaskRoute` values pushed in this stack.
    func taskDestination(_ model: AppModel) -> some View {
        navigationDestination(for: TaskRoute.self) { TaskDetailView(model: model, taskID: $0.id) }
    }

    /// Turns on list multi-selection; on iOS this is edit mode.
    @ViewBuilder
    func famoSelecting(_ selecting: Bool) -> some View {
        #if os(iOS)
        environment(\.editMode, .constant(selecting ? .active : .inactive))
        #else
        self
        #endif
    }
}

/// The toolbar button that enters and leaves multi-selection.
struct SelectButton: View {
    @Binding var selecting: Bool
    @Binding var selection: Set<String>

    var body: some View {
        Button(selecting ? L10n.done : L10n.selectTasks) {
            selecting.toggle()
            if !selecting { selection.removeAll() }
        }
    }
}

/// Batch actions for the selected tasks: assign to a Project, move to
/// today, complete, and delete. Shown at the bottom while selecting.
struct SelectionBar: View {
    @Bindable var model: AppModel
    @Binding var selection: Set<String>
    var onFinish: () -> Void

    var body: some View {
        VStack(spacing: 6) {
            Text(L10n.selectedTaskCount(selection.count))
                .font(.footnote)
                .foregroundStyle(.secondary)
            HStack {
                Menu {
                    Button(L10n.unassigned) { run { model.assignProject("", to: selection) } }
                    ForEach(model.projects) { project in
                        Button(project.name) { run { model.assignProject(project.id, to: selection) } }
                    }
                } label: {
                    Label(L10n.assignProject, systemImage: "folder")
                }
                Spacer()
                Button { run { model.scheduleToday(selection) } } label: {
                    Label(L10n.scheduleToday, systemImage: "calendar")
                }
                Spacer()
                Button { run { model.complete(selection) } } label: {
                    Label(L10n.completeTask, systemImage: "checkmark.circle")
                }
                Spacer()
                Button(role: .destructive) { run { model.delete(selection) } } label: {
                    Label(L10n.delete, systemImage: "trash")
                }
            }
            .labelStyle(.iconOnly)
            .imageScale(.large)
            .disabled(selection.isEmpty)
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity)
        .background(.bar)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(L10n.batchTaskActions)
    }

    private func run(_ action: () -> Bool) {
        if action() {
            selection.removeAll()
            onFinish()
        }
    }
}

/// Banner that links to sync conflict review when there is anything to resolve.
struct ConflictBanner: View {
    @Bindable var model: AppModel

    var body: some View {
        if model.conflictCount > 0 {
            NavigationLink {
                ConflictsView(model: model)
            } label: {
                Label(L10n.syncConflictsCount(model.conflictCount), systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.red)
            }
            .accessibilityHint(L10n.syncConflictsOpen(model.conflictCount))
        }
    }
}

/// The date view sections (today, earlier, undated, completed) shared by
/// Today and Board views, with swipe actions and multi-selection.
struct DayTaskListView: View {
    @Bindable var model: AppModel
    let list: DayTaskList
    let emptyText: String
    var showsProject = true
    @Binding var selecting: Bool
    @Binding var selection: Set<String>
    @State private var showEarlier = false
    @State private var showUndated = false

    var body: some View {
        List(selection: $selection) {
            ConflictBanner(model: model)
            Section {
                if list.open.isEmpty {
                    Text(emptyText).foregroundStyle(.secondary)
                }
                ForEach(list.open) { row($0) }
            } header: {
                Text(L10n.todayTasks)
            }

            if !list.earlier.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: Binding(get: { showEarlier || selecting }, set: { showEarlier = $0 })) {
                        ForEach(list.earlier) { row($0, moveToToday: true) }
                    } label: {
                        Text(L10n.earlierTasksCount(list.earlier.count))
                    }
                }
            }

            if !list.undated.isEmpty {
                Section {
                    DisclosureGroup(isExpanded: Binding(get: { showUndated || selecting }, set: { showUndated = $0 })) {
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
        .famoSelecting(selecting)
        .safeAreaInset(edge: .bottom) {
            if selecting {
                SelectionBar(model: model, selection: $selection) { selecting = false }
            }
        }
    }

    private func row(_ task: FamoTask, moveToToday: Bool = false) -> some View {
        TaskListRow(model: model, task: task, showsProject: showsProject, moveToToday: moveToToday)
    }
}

/// A task row with navigation, swipe actions, and a selection tag.
struct TaskListRow: View {
    @Bindable var model: AppModel
    let task: FamoTask
    var showsProject = true
    var moveToToday = false

    var body: some View {
        NavigationLink(value: TaskRoute(id: task.id)) {
            TaskRow(task: task, project: showsProject ? model.project(id: task.projectID) : nil, today: model.today) {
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
                Button { model.moveToToday(task) } label: { Label(L10n.scheduleToday, systemImage: "calendar") }
                    .tint(.blue)
            }
        }
        .accessibilityAction(named: task.isCompleted ? L10n.reopenTask : L10n.completeTask) {
            model.toggleCompleted(task)
        }
    }
}
