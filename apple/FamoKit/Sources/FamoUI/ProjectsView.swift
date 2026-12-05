import FamoKit
import SwiftUI

/// Projects list: open a Project, create and edit Projects, drag to reorder.
public struct ProjectsView: View {
    @Bindable var model: AppModel
    @State private var editing: ProjectEditorTarget?
    @State private var reordering: Bool
    @State private var deleting: Project?

    public init(model: AppModel, reordering: Bool = false) {
        self.model = model
        _reordering = State(initialValue: reordering)
    }

    public var body: some View {
        List {
            ConflictBanner(model: model)
            if model.projects.isEmpty {
                Text(L10n.noProjects).foregroundStyle(.secondary)
            }
            ForEach(model.projects) { project in
                NavigationLink(value: ProjectRoute(id: project.id)) {
                    HStack {
                        ProjectDot(color: project.color)
                        Text(project.name)
                        Spacer()
                        Text("\(model.tasks(inProject: project.id).filter { !$0.isCompleted }.count)")
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                    }
                    .accessibilityElement(children: .combine)
                }
                .swipeActions {
                    Button(role: .destructive) { deleting = project } label: {
                        Label(L10n.delete, systemImage: "trash")
                    }
                    Button { editing = .edit(project) } label: { Label(L10n.edit, systemImage: "pencil") }
                        .tint(.blue)
                }
                .contextMenu {
                    Button { editing = .edit(project) } label: { Label(L10n.editProject, systemImage: "pencil") }
                    Button(role: .destructive) { deleting = project } label: { Label(L10n.delete, systemImage: "trash") }
                }
                .accessibilityAction(named: L10n.editProject) { editing = .edit(project) }
            }
            .onMove { model.moveProjects(from: $0, to: $1) }
        }
        .famoListStyle()
        .famoSelecting(reordering)
        .navigationTitle(L10n.mobileProjects)
        .navigationDestination(for: ProjectRoute.self) { route in
            ProjectTasksView(model: model, projectID: route.id)
        }
        .taskDestination(model)
        .toolbar {
            ToolbarItem {
                Button(reordering ? L10n.done : L10n.edit) { reordering.toggle() }
                    .disabled(model.projects.count < 2)
                    .accessibilityHint(L10n.dragToReorder)
            }
            ToolbarItem {
                Button { editing = .create } label: { Label(L10n.addProject, systemImage: "plus") }
            }
        }
        .sheet(item: $editing) { target in
            NavigationStack { ProjectEditor(model: model, project: target.project) }
        }
        .confirmationDialog(L10n.confirmDeleteCollection(deleting?.name ?? ""), isPresented: Binding(
            get: { deleting != nil }, set: { if !$0 { deleting = nil } }
        ), titleVisibility: .visible) {
            Button(L10n.delete, role: .destructive) {
                if let project = deleting { model.deleteProject(project) }
                deleting = nil
            }
        } message: {
            Text(L10n.deleteProjectDescription)
        }
    }
}

struct ProjectRoute: Hashable {
    var id: String
}

enum ProjectEditorTarget: Identifiable {
    case create
    case edit(Project)

    var id: String {
        switch self {
        case .create: "new"
        case .edit(let project): project.id
        }
    }

    var project: Project? {
        if case .edit(let project) = self { return project }
        return nil
    }
}

/// Edits a Project's name and color, with the shared palette.
struct ProjectEditor: View {
    @Bindable var model: AppModel
    let project: Project?
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var color = Project.palette[5]
    @State private var error: String?
    @ScaledMetric private var swatch: CGFloat = 32

    private static let colorNames = [
        L10n.coralRed, L10n.amberOrange, L10n.mustardYellow, L10n.forestGreen, L10n.teal,
        L10n.oceanBlue, L10n.lightPurple, L10n.rosePink, L10n.slateGray,
    ]

    var body: some View {
        Form {
            Section {
                TextField(L10n.projectName, text: $name)
            } footer: {
                Text(L10n.cloudProjectEditorDescription)
            }
            Section(L10n.projectColor) {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: swatch + 12))], spacing: 12) {
                    ForEach(Array(Project.palette.enumerated()), id: \.element) { index, value in
                        Button { color = value } label: {
                            Circle()
                                .fill(Color(hex: value))
                                .frame(width: swatch, height: swatch)
                                .overlay(Circle().stroke(Color.primary, lineWidth: color == value ? 3 : 0).padding(-4))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(Self.colorNames[index])
                        .accessibilityAddTraits(color == value ? .isSelected : [])
                    }
                }
                .padding(.vertical, 6)
            }
            if let error {
                Section { Text(error).foregroundStyle(.red) }
            }
        }
        .navigationTitle(project == nil ? L10n.addProject : L10n.editProject)
        .famoInlineTitle()
        .toolbar {
            ToolbarItem(placement: .cancellationAction) { Button(L10n.cancel) { dismiss() } }
            ToolbarItem(placement: .confirmationAction) {
                Button(L10n.save, action: save)
                    .disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
            }
        }
        .onAppear {
            guard let project else { return }
            name = project.name
            color = project.color
        }
    }

    private func save() {
        if model.saveProject(project, name: name, color: color) != nil {
            dismiss()
        } else if model.lastError == L10n.saveFailed, let current = model.project(id: project?.id ?? "") {
            error = L10n.projectConflict(current.name)
        } else {
            error = model.lastError
        }
    }
}

struct ProjectTasksView: View {
    @Bindable var model: AppModel
    let projectID: String
    @State private var draft = ""
    @State private var selecting = false
    @State private var selection: Set<String> = []

    var body: some View {
        let tasks = model.tasks(inProject: projectID)
        List(selection: $selection) {
            Section(L10n.projectOpenTasks) {
                ForEach(tasks.filter { !$0.isCompleted }) {
                    TaskListRow(model: model, task: $0, showsProject: false, moveToToday: $0.scheduledDate != model.today)
                }
                if !selecting {
                    TextField(L10n.addTaskPlaceholder, text: $draft)
                        .onSubmit {
                            if model.addTask(title: draft, date: "", projectID: projectID) != nil { draft = "" }
                        }
                }
            }
            let completed = tasks.filter(\.isCompleted)
            if !completed.isEmpty {
                Section(L10n.projectCompletedTasks) {
                    ForEach(completed) { TaskListRow(model: model, task: $0, showsProject: false) }
                }
            }
        }
        .famoListStyle()
        .famoSelecting(selecting)
        .safeAreaInset(edge: .bottom) {
            if selecting { SelectionBar(model: model, selection: $selection) { selecting = false } }
        }
        .toolbar { ToolbarItem { SelectButton(selecting: $selecting, selection: $selection) } }
        .navigationTitle(model.project(id: projectID)?.name ?? L10n.mobileProjects)
    }
}
