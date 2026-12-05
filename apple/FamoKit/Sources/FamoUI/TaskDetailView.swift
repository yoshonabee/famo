import FamoKit
import SwiftUI

/// Edits a task's title, notes, date, and Project. Each change saves against
/// the version shown; a conflict reloads the latest task.
public struct TaskDetailView: View {
    @Bindable var model: AppModel
    let taskID: String
    @Environment(\.dismiss) private var dismiss
    @State private var title = ""
    @State private var notes = ""
    @State private var loadedVersion = 0

    public init(model: AppModel, taskID: String) {
        self.model = model
        self.taskID = taskID
    }

    private var task: FamoTask? { model.tasks.first { $0.id == taskID } }

    public var body: some View {
        Group {
            if let task {
                form(task)
            } else {
                ContentUnavailableView(L10n.noMatches, systemImage: "checklist")
            }
        }
        .navigationTitle(L10n.taskDetails(task?.title ?? ""))
        .famoInlineTitle()
        .onAppear(perform: load)
        .onChange(of: task?.version) { load() }
    }

    private func load() {
        guard let task, task.version != loadedVersion else { return }
        title = task.title
        notes = task.description
        loadedVersion = task.version
    }

    private func form(_ task: FamoTask) -> some View {
        Form {
            Section {
                TextField(L10n.taskTitle, text: $title)
                    .onSubmit { saveTitle(task) }
                Button(task.isCompleted ? L10n.reopenTask : L10n.completeTask) { model.toggleCompleted(task) }
            }

            Section(L10n.taskDate) {
                let scheduled = TaskDate.date(from: task.scheduledDate)
                DatePicker(L10n.setDate, selection: Binding(
                    get: { scheduled ?? Date() },
                    set: { model.update(task, date: TaskDate.string(from: $0)) }
                ), displayedComponents: .date)
                if scheduled != nil {
                    Button(L10n.clearDate, role: .destructive) { model.update(task, date: "") }
                } else {
                    Text(L10n.undated).foregroundStyle(.secondary)
                }
            }

            Section(L10n.project) {
                Picker(L10n.project, selection: Binding(
                    get: { task.projectID },
                    set: { model.update(task, projectID: $0) }
                )) {
                    Text(L10n.unassigned).tag("")
                    ForEach(model.projects) { project in
                        Label { Text(project.name) } icon: { ProjectDot(color: project.color) }.tag(project.id)
                    }
                }
            }

            Section(L10n.notes) {
                TextEditor(text: $notes)
                    .frame(minHeight: 120)
                if notes != task.description {
                    Button(L10n.saveChanges) { model.update(task, notes: notes) }
                }
            }

            if !task.links.isEmpty {
                Section(L10n.notesAndLinks) {
                    ForEach(task.links, id: \.url) { link in
                        if let url = URL(string: link.url) { Link(link.url, destination: url) } else { Text(link.url) }
                    }
                }
            }

            if let error = model.lastError {
                Section { Text(error).foregroundStyle(.red) }
            }

            Section {
                Button(L10n.delete, role: .destructive) {
                    model.delete(task)
                    dismiss()
                }
            }
        }
        .onDisappear {
            if let current = self.task {
                if title != current.title { saveTitle(current) }
                if notes != current.description { model.update(current, notes: notes) }
            }
        }
    }

    private func saveTitle(_ task: FamoTask) {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != task.title else {
            title = task.title
            return
        }
        model.update(task, title: trimmed)
    }
}
