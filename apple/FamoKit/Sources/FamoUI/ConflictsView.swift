import FamoKit
import SwiftUI

/// Lists task conflicts and the Project and Board conflict, with "resolve all".
public struct ConflictsView: View {
    @Bindable var model: AppModel
    @State private var confirmingAll = false

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        List {
            if model.conflictCount == 0 {
                ContentUnavailableView(L10n.noSyncConflicts, systemImage: "checkmark.icloud")
            } else {
                Section {
                    ForEach(model.syncStatus.conflicts, id: \.taskID) { conflict in
                        NavigationLink(value: ConflictRoute(taskID: conflict.taskID)) {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(conflict.local.title)
                                Text(ConflictText.summary(conflict))
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            }
                            .accessibilityElement(children: .combine)
                        }
                    }
                } footer: {
                    Text(L10n.syncConflictsDescription)
                }
            }
            if let collection = model.syncStatus.collections?.conflict {
                Section {
                    Text(L10n.conflictCollectionsDescription)
                    Button(L10n.keepMine) { model.resolveCollections(collection, keepLocal: true) }
                    Button(L10n.keepTheirs) { model.resolveCollections(collection, keepLocal: false) }
                } header: {
                    Text(L10n.conflictCollections)
                }
            }
            if let error = model.lastError {
                Section { Text(error).foregroundStyle(.red) }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.syncConflicts)
        .navigationDestination(for: ConflictRoute.self) { ConflictDetailView(model: model, taskID: $0.taskID) }
        .toolbar {
            ToolbarItem {
                Button(L10n.resolveAllConflicts) { confirmingAll = true }
                    .disabled(model.conflictCount == 0)
            }
        }
        .confirmationDialog(L10n.resolveAllConflicts, isPresented: $confirmingAll, titleVisibility: .visible) {
            Button(L10n.keepAllMine) { model.resolveAllConflicts(keepLocal: true) }
            Button(L10n.keepAllTheirs) { model.resolveAllConflicts(keepLocal: false) }
        } message: {
            Text(L10n.resolveAllConflictsDescription)
        }
        .onAppear { model.reload() }
    }
}

/// Local-versus-server comparison for one task, with keep mine, keep
/// theirs, and per-field choices.
struct ConflictDetailView: View {
    @Bindable var model: AppModel
    let taskID: String
    @Environment(\.dismiss) private var dismiss
    @State private var choices: [ConflictField: ConflictSide] = [:]

    var body: some View {
        Group {
            if let conflict = model.conflict(taskID: taskID) {
                content(conflict)
            } else {
                ContentUnavailableView(L10n.noSyncConflicts, systemImage: "checkmark.icloud")
            }
        }
        .navigationTitle(model.conflict(taskID: taskID)?.local.title ?? L10n.syncConflicts)
        .famoInlineTitle()
    }

    private func content(_ conflict: SyncConflict) -> some View {
        let fields = conflict.differingFields
        return List {
            if let note = ConflictText.kind(conflict.kind) {
                Section { Label(note, systemImage: "exclamationmark.triangle").foregroundStyle(.orange) }
            }
            if let remote = conflict.remote {
                ForEach(fields, id: \.self) { field in
                    Section(ConflictText.fieldName(field)) {
                        choice(field, side: .local, task: conflict.local, enabled: conflict.allowsFieldChoices)
                        choice(field, side: .remote, task: remote, enabled: conflict.allowsFieldChoices)
                    }
                }
            } else {
                Section(L10n.conflictThisDevice) {
                    ForEach(ConflictField.allCases, id: \.self) { field in
                        LabeledContent(ConflictText.fieldName(field), value: ConflictText.value(field, of: conflict.local, model: model))
                    }
                }
            }
            Section {
                Button(L10n.keepMine) { finish { model.resolve(conflict, keepLocal: true) } }
                Button(L10n.keepTheirs) { finish { model.resolve(conflict, keepLocal: false) } }
                if conflict.allowsFieldChoices && fields.count > 1 {
                    Button(L10n.applyFieldChoices) { finish { model.resolve(conflict, choices: choices) } }
                        .disabled(Set(fields.map { choices[$0] ?? .local }).count < 2)
                }
            } footer: {
                if conflict.allowsFieldChoices && fields.count > 1 { Text(L10n.chooseFieldVersions) }
            }
            if let error = model.lastError {
                Section { Text(error).foregroundStyle(.red) }
            }
        }
        .famoListStyle()
    }

    private func choice(_ field: ConflictField, side: ConflictSide, task: FamoTask, enabled: Bool) -> some View {
        let selected = (choices[field] ?? .local) == side
        let source = side == .local ? L10n.conflictThisDevice : L10n.conflictServer
        let value = ConflictText.value(field, of: task, model: model)
        return Button {
            choices[field] = side
        } label: {
            HStack(alignment: .firstTextBaseline) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(source).font(.caption).foregroundStyle(.secondary)
                    Text(value).foregroundStyle(.primary)
                }
                Spacer()
                if enabled {
                    Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                        .foregroundStyle(selected ? Color.accentColor : Color.secondary)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!enabled)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(L10n.conflictChoiceValue(source, value))
        .accessibilityAddTraits(enabled && selected ? .isSelected : [])
    }

    private func finish(_ action: () -> Void) {
        action()
        if model.conflict(taskID: taskID) == nil { dismiss() }
    }
}

enum ConflictText {
    static func fieldName(_ field: ConflictField) -> String {
        switch field {
        case .title: L10n.taskTitle
        case .notes: L10n.notes
        case .date: L10n.taskDate
        case .project: L10n.project
        case .completed: L10n.completed
        case .links: L10n.relatedLinks
        }
    }

    @MainActor
    static func value(_ field: ConflictField, of task: FamoTask, model: AppModel) -> String {
        switch field {
        case .title: task.title
        case .notes: task.description.isEmpty ? "—" : task.description
        case .date: task.scheduledDate.isEmpty ? L10n.undated : displayDate(task.scheduledDate)
        case .project: task.projectID.isEmpty ? L10n.unassigned : model.project(id: task.projectID)?.name ?? L10n.unassigned
        case .completed: task.isCompleted ? L10n.completed : L10n.statisticsOpen
        case .links: task.links.isEmpty ? L10n.noLinks : task.links.map(\.url).joined(separator: "\n")
        }
    }

    static func kind(_ kind: SyncConflict.Kind) -> String? {
        switch kind {
        case .edited: nil
        case .deletedOnServer: L10n.conflictDeletedOnServer
        case .deletedHere: L10n.conflictDeletedHere
        case .missingOnServer: L10n.conflictMissingOnServer
        }
    }

    static func summary(_ conflict: SyncConflict) -> String {
        kind(conflict.kind) ?? conflict.differingFields.map(fieldName).formatted(.list(type: .and))
    }
}
