import FamoKit
import SwiftUI

public struct ProjectsView: View {
    @Bindable var model: AppModel
    @State private var adding = false
    @State private var newName = ""

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        List {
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
                }
                .swipeActions {
                    Button(role: .destructive) { model.deleteProject(project) } label: {
                        Label(L10n.delete, systemImage: "trash")
                    }
                }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.mobileProjects)
        .navigationDestination(for: ProjectRoute.self) { route in
            ProjectTasksView(model: model, projectID: route.id)
        }
        .navigationDestination(for: String.self) { id in
            TaskDetailView(model: model, taskID: id)
        }
        .toolbar {
            ToolbarItem {
                Button { adding = true } label: { Label(L10n.addProject, systemImage: "plus") }
            }
        }
        .alert(L10n.addProject, isPresented: $adding) {
            TextField(L10n.projectName, text: $newName)
            Button(L10n.cancel, role: .cancel) { newName = "" }
            Button(L10n.add) {
                model.addProject(name: newName)
                newName = ""
            }
        }
    }
}

struct ProjectRoute: Hashable {
    var id: String
}

struct ProjectTasksView: View {
    @Bindable var model: AppModel
    let projectID: String
    @State private var draft = ""

    var body: some View {
        let tasks = model.tasks(inProject: projectID)
        List {
            Section(L10n.projectOpenTasks) {
                ForEach(tasks.filter { !$0.isCompleted }) { row($0) }
                HStack {
                    TextField(L10n.addTaskPlaceholder, text: $draft)
                        .onSubmit {
                            if model.addTask(title: draft, date: "", projectID: projectID) != nil { draft = "" }
                        }
                }
            }
            let completed = tasks.filter(\.isCompleted)
            if !completed.isEmpty {
                Section(L10n.projectCompletedTasks) { ForEach(completed) { row($0) } }
            }
        }
        .famoListStyle()
        .navigationTitle(model.project(id: projectID)?.name ?? L10n.mobileProjects)
    }

    private func row(_ task: FamoTask) -> some View {
        NavigationLink(value: task.id) {
            TaskRow(task: task, project: nil, today: model.today) { model.toggleCompleted(task) }
        }
        .swipeActions(edge: .leading) {
            Button { model.toggleCompleted(task) } label: { Label(L10n.completeTask, systemImage: "checkmark") }
                .tint(.green)
        }
        .swipeActions(edge: .trailing) {
            Button(role: .destructive) { model.delete(task) } label: { Label(L10n.delete, systemImage: "trash") }
        }
    }
}
