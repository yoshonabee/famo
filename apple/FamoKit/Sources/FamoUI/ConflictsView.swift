import FamoKit
import SwiftUI

/// Lists task conflicts and the Project and Board conflict, with "resolve all".
/// Labels and choices follow the Mac and web conflict dialog.
public struct ConflictsView: View {
    @Bindable var model: AppModel
    @State private var confirmingAll = false

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        List {
            if model.conflictCount == 0 {
                ContentUnavailableView(L10n.syncConflictsEmpty, systemImage: "checkmark.icloud")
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
                    Text(L10n.syncConflictCollectionsDescription)
                    Button(L10n.syncConflictKeepMine) { model.resolveCollections(collection, keepLocal: true) }
                    Button(L10n.syncConflictKeepTheirs) { model.resolveCollections(collection, keepLocal: false) }
                } header: {
                    Text(L10n.syncConflictCollectionsTitle)
                }
            }
            if let error = model.lastError {
                Section { Text(error == L10n.saveFailed ? L10n.syncConflictStale : error).foregroundStyle(.red) }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.syncConflictsTitle)
        .navigationDestination(for: ConflictRoute.self) { ConflictDetailView(model: model, taskID: $0.taskID) }
        .toolbar {
            ToolbarItem {
                Button(L10n.syncConflictsResolveAll) { confirmingAll = true }
                    .disabled(model.conflictCount == 0)
            }
        }
        .confirmationDialog(L10n.syncConflictsResolveAll, isPresented: $confirmingAll, titleVisibility: .visible) {
            Button(L10n.syncConflictsKeepAllMine) { model.resolveAllConflicts(keepLocal: true) }
            Button(L10n.syncConflictsKeepAllTheirs) { model.resolveAllConflicts(keepLocal: false) }
        } message: {
            Text(L10n.syncConflictsResolveAllDescription)
        }
        .onAppear { model.reload() }
    }
}

/// Local-versus-server comparison for one task, with whole-version choices
/// and, when both versions exist, per-field choices.
struct ConflictDetailView: View {
    @Bindable var model: AppModel
    let taskID: String
    @Environment(\.dismiss) private var dismiss
    @State private var fields: [ConflictField: ConflictSide] = [:]

    var body: some View {
        Group {
            if let conflict = model.conflict(taskID: taskID) {
                content(conflict)
            } else {
                ContentUnavailableView(L10n.syncConflictsEmpty, systemImage: "checkmark.icloud")
            }
        }
        .navigationTitle(model.conflict(taskID: taskID)?.local.title ?? L10n.syncConflictsTitle)
        .famoInlineTitle()
    }

    private func content(_ conflict: SyncConflict) -> some View {
        let mergeable = conflict.allowsFieldChoices
        let differing = conflict.differingFields
        let labels = ConflictText.choiceLabels(conflict.kind)
        return List {
            Section {
                Text(ConflictText.summary(conflict)).foregroundStyle(conflict.kind == .edited ? .primary : Color.orange)
            }
            if conflict.kind != .edited {
                Section(L10n.syncConflictFieldStatus) {
                    LabeledContent(L10n.syncConflictMine, value: ConflictText.existence(conflict.local))
                    LabeledContent(L10n.syncConflictTheirs, value: ConflictText.existence(conflict.remote))
                }
            }
            if let remote = conflict.remote {
                ForEach(differing, id: \.self) { field in
                    Section(ConflictText.fieldName(field)) {
                        choice(field, side: .local, task: conflict.local, enabled: mergeable)
                        choice(field, side: .remote, task: remote, enabled: mergeable)
                    }
                }
            } else {
                Section(L10n.syncConflictMine) {
                    ForEach(ConflictField.allCases, id: \.self) { field in
                        LabeledContent(ConflictText.fieldName(field),
                                       value: ConflictText.value(field, of: conflict.local, model: model))
                    }
                }
            }
            Section {
                Button(labels.local) { finish { model.resolve(conflict, .keepLocal) } }
                Button(labels.remote) { finish { model.resolve(conflict, .keepRemote) } }
                if mergeable && !differing.isEmpty {
                    Button(L10n.syncConflictSaveMerge) { finish { model.resolve(conflict, .merge(fields)) } }
                }
            } footer: {
                if mergeable && !differing.isEmpty { Text(L10n.syncConflictChoosePerField) }
            }
            if let error = model.lastError {
                Section { Text(error == L10n.saveFailed ? L10n.syncConflictStale : error).foregroundStyle(.red) }
            }
        }
        .famoListStyle()
    }

    private func choice(_ field: ConflictField, side: ConflictSide, task: FamoTask, enabled: Bool) -> some View {
        let selected = (fields[field] ?? .local) == side
        let source = side == .local ? L10n.syncConflictMine : L10n.syncConflictTheirs
        let name = ConflictText.fieldName(field)
        let value = ConflictText.value(field, of: task, model: model)
        return Button {
            fields[field] = side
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
        .accessibilityLabel(side == .local ? L10n.syncConflictUseMine(name) : L10n.syncConflictUseTheirs(name))
        .accessibilityValue(value)
        .accessibilityAddTraits(enabled && selected ? .isSelected : [])
    }

    private func finish(_ action: () -> Void) {
        action()
        if model.conflict(taskID: taskID) == nil { dismiss() }
    }
}

/// Field names, values, and summaries shared with the Mac and web dialog.
enum ConflictText {
    static func fieldName(_ field: ConflictField) -> String {
        switch field {
        case .title: L10n.syncConflictFieldTitle
        case .notes: L10n.syncConflictFieldNotes
        case .date: L10n.syncConflictFieldDate
        case .project: L10n.syncConflictFieldProject
        case .completed: L10n.syncConflictFieldCompleted
        case .links: L10n.syncConflictFieldLinks
        }
    }

    @MainActor
    static func value(_ field: ConflictField, of task: FamoTask, model: AppModel) -> String {
        switch field {
        case .title: task.title
        case .notes: task.description.isEmpty ? L10n.syncConflictNoNotes : task.description
        case .date: task.scheduledDate.isEmpty ? L10n.syncConflictNoDate : displayDate(task.scheduledDate)
        case .project:
            task.projectID.isEmpty ? L10n.syncConflictNoProject
                : model.project(id: task.projectID)?.name ?? L10n.syncConflictProjectNotSynced
        case .completed:
            task.completedAt.map { L10n.syncConflictCompletedAt($0.date.formatted(date: .abbreviated, time: .shortened)) }
                ?? L10n.syncConflictOpenTask
        case .links: task.links.isEmpty ? L10n.syncConflictNoLinks : task.links.map(\.url).joined(separator: "\n")
        }
    }

    static func existence(_ task: FamoTask?) -> String {
        guard let task else { return L10n.syncConflictMissing }
        return task.isDeleted ? L10n.syncConflictDeleted : L10n.syncConflictActive
    }

    static func summary(_ conflict: SyncConflict) -> String {
        switch conflict.kind {
        case .localDeleted: L10n.syncConflictLocalDeleted
        case .remoteDeleted: L10n.syncConflictRemoteDeleted
        case .remoteMissing: L10n.syncConflictRemoteMissing
        case .edited: L10n.syncConflictEdited(conflict.differingFields.map(fieldName).joined(separator: ", "))
        }
    }

    /// Whole-version button labels for each kind: (keep local, keep remote).
    static func choiceLabels(_ kind: SyncConflict.Kind) -> (local: String, remote: String) {
        switch kind {
        case .localDeleted: (L10n.syncConflictKeepDeleted, L10n.syncConflictRestoreTheirs)
        case .remoteDeleted: (L10n.syncConflictKeepMyEdit, L10n.syncConflictAcceptDeletion)
        case .remoteMissing: (L10n.syncConflictUploadMine, L10n.syncConflictRemoveHere)
        case .edited: (L10n.syncConflictKeepMine, L10n.syncConflictKeepTheirs)
        }
    }
}
