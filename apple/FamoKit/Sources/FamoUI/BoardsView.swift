import FamoKit
import SwiftUI

/// Boards list: open a Board's Today, create, rename, edit, and delete.
public struct BoardsView: View {
    @Bindable var model: AppModel
    @State private var editing: BoardEditorTarget?
    @State private var renaming: Board?
    @State private var newName = ""
    @State private var deleting: Board?

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        List {
            ConflictBanner(model: model)
            if model.boards.isEmpty {
                Text(L10n.noBoards).foregroundStyle(.secondary)
            }
            ForEach(model.boards) { board in
                NavigationLink(value: BoardRoute(id: board.id)) {
                    BoardRow(model: model, board: board)
                }
                .swipeActions {
                    Button(role: .destructive) { deleting = board } label: { Label(L10n.delete, systemImage: "trash") }
                    Button { editing = .edit(board) } label: { Label(L10n.edit, systemImage: "slider.horizontal.3") }
                        .tint(.blue)
                }
                .contextMenu {
                    Button { startRename(board) } label: { Label(L10n.editField(L10n.boardName), systemImage: "pencil") }
                    Button { editing = .edit(board) } label: { Label(L10n.editBoard, systemImage: "slider.horizontal.3") }
                    Button(role: .destructive) { deleting = board } label: { Label(L10n.delete, systemImage: "trash") }
                }
                .accessibilityAction(named: L10n.editBoard) { editing = .edit(board) }
                .accessibilityAction(named: L10n.editField(L10n.boardName)) { startRename(board) }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.mobileBoards)
        .navigationDestination(for: BoardRoute.self) { BoardDetailView(model: model, boardID: $0.id) }
        .taskDestination(model)
        .toolbar {
            ToolbarItem {
                Button { editing = .create } label: { Label(L10n.addBoard, systemImage: "plus") }
            }
        }
        .sheet(item: $editing) { target in
            NavigationStack { BoardEditor(model: model, board: target.board) }
        }
        .alert(L10n.editField(L10n.boardName), isPresented: Binding(
            get: { renaming != nil }, set: { if !$0 { renaming = nil } }
        )) {
            TextField(L10n.boardName, text: $newName)
            Button(L10n.cancel, role: .cancel) { renaming = nil }
            Button(L10n.save) {
                if let board = renaming { model.renameBoard(board, to: newName) }
                renaming = nil
            }
        }
        .confirmationDialog(L10n.confirmDeleteCollection(deleting?.name ?? ""), isPresented: Binding(
            get: { deleting != nil }, set: { if !$0 { deleting = nil } }
        ), titleVisibility: .visible) {
            Button(L10n.delete, role: .destructive) {
                if let board = deleting { model.deleteBoard(board) }
                deleting = nil
            }
        } message: {
            Text(L10n.deleteBoardDescription)
        }
    }

    private func startRename(_ board: Board) {
        newName = board.name
        renaming = board
    }
}

struct BoardRow: View {
    @Bindable var model: AppModel
    let board: Board

    var body: some View {
        let open = model.todayList(board: board).open.count
        HStack {
            Label {
                VStack(alignment: .leading, spacing: 2) {
                    Text(board.name)
                    Text(projectNames)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                }
            } icon: {
                Image(systemName: BoardIcons.symbol(board.icon))
            }
            Spacer()
            Text("\(open)").foregroundStyle(.secondary).monospacedDigit()
        }
        .accessibilityElement(children: .combine)
    }

    private var projectNames: String {
        let names = model.projects.filter { board.projectIDs.contains($0.id) }.map(\.name)
        return names.isEmpty ? L10n.emptyBoardFilter : names.formatted(.list(type: .and))
    }
}

enum BoardEditorTarget: Identifiable {
    case create
    case edit(Board)

    var id: String {
        switch self {
        case .create: "new"
        case .edit(let board): board.id
        }
    }

    var board: Board? {
        if case .edit(let board) = self { return board }
        return nil
    }
}

/// Name, icon, and the Projects a Board shows.
struct BoardEditor: View {
    @Bindable var model: AppModel
    let board: Board?
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var icon = Board.defaultIcon
    @State private var projectIDs: Set<String> = []
    @State private var error: String?

    var body: some View {
        Form {
            Section {
                TextField(L10n.boardName, text: $name)
            } footer: {
                Text(L10n.boardEditorDescription)
            }
            Section(L10n.boardIcon) {
                Picker(L10n.boardIcon, selection: $icon) {
                    ForEach(Board.icons, id: \.self) { icon in
                        Label(BoardIcons.label(icon), systemImage: BoardIcons.symbol(icon)).tag(icon)
                    }
                }
                .accessibilityValue(L10n.boardIconValue(BoardIcons.label(icon)))
            }
            Section {
                if model.projects.isEmpty {
                    Text(L10n.addProjectToBoard).foregroundStyle(.secondary)
                }
                ForEach(model.projects) { project in
                    Toggle(isOn: Binding(
                        get: { projectIDs.contains(project.id) },
                        set: { if $0 { projectIDs.insert(project.id) } else { projectIDs.remove(project.id) } }
                    )) {
                        Label { Text(project.name) } icon: { ProjectDot(color: project.color) }
                    }
                }
            } header: {
                Text(L10n.displayedProjects)
            } footer: {
                if projectIDs.isEmpty && !model.projects.isEmpty { Text(L10n.emptyBoardFilter) }
            }
            if let error {
                Section { Text(error).foregroundStyle(.red) }
            }
        }
        .navigationTitle(board == nil ? L10n.addBoard : L10n.editBoard)
        .famoInlineTitle()
        .toolbar {
            ToolbarItem(placement: .cancellationAction) { Button(L10n.cancel) { dismiss() } }
            ToolbarItem(placement: .confirmationAction) {
                Button(L10n.save, action: save)
                    .disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
            }
        }
        .onAppear {
            guard let board else { return }
            name = board.name
            icon = board.icon
            projectIDs = Set(board.projectIDs)
        }
    }

    private func save() {
        if model.saveBoard(board, name: name, icon: icon, projectIDs: Array(projectIDs)) != nil {
            dismiss()
        } else {
            error = model.lastError == L10n.saveFailed ? L10n.boardConflict : model.lastError
        }
    }
}

/// A Board's Today, with quick add into one of the Board's Projects.
struct BoardDetailView: View {
    @Bindable var model: AppModel
    let boardID: String
    @State private var draft = ""
    @State private var captureProject = ""
    @State private var selecting = false
    @State private var selection: Set<String> = []
    @State private var editing = false
    @FocusState private var addFocused: Bool

    var body: some View {
        if let board = model.board(id: boardID) {
            content(board)
        } else {
            ContentUnavailableView(L10n.loadBoardFailed, systemImage: "square.grid.2x2")
        }
    }

    private func content(_ board: Board) -> some View {
        let projects = model.projects.filter { board.projectIDs.contains($0.id) }
        return DayTaskListView(model: model, list: model.todayList(board: board),
                               emptyText: board.projectIDs.isEmpty ? L10n.emptyBoardFilter : L10n.boardEmptyToday,
                               showsProject: projects.count != 1, selecting: $selecting, selection: $selection)
            .navigationTitle(board.name)
            .safeAreaInset(edge: .bottom) {
                if !selecting && !projects.isEmpty {
                    HStack(spacing: 0) {
                        if projects.count > 1 {
                            Picker(L10n.captureTaskProject, selection: $captureProject) {
                                ForEach(projects) { Text($0.name).tag($0.id) }
                            }
                            .labelsHidden()
                            .padding(.leading, 8)
                        }
                        QuickAddBar(draft: $draft, focused: $addFocused) { add(projects) }
                    }
                    .background(.bar)
                }
            }
            .toolbar {
                ToolbarItem {
                    Button { editing = true } label: { Label(L10n.editBoard, systemImage: "slider.horizontal.3") }
                }
                ToolbarItem { SelectButton(selecting: $selecting, selection: $selection) }
            }
            .sheet(isPresented: $editing) {
                NavigationStack { BoardEditor(model: model, board: board) }
            }
            .onAppear {
                if !projects.contains(where: { $0.id == captureProject }) { captureProject = projects.first?.id ?? "" }
            }
    }

    private func add(_ projects: [Project]) {
        let project = projects.contains { $0.id == captureProject } ? captureProject : projects.first?.id ?? ""
        if model.addTask(title: draft, projectID: project) != nil { draft = "" }
        addFocused = true
    }
}
