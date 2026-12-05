import FamoKit
import SwiftUI

/// Screens the app can open at launch, used for simulator screenshots
/// (`-FamoScreen <name>` together with `-FamoDemoData`).
public enum LaunchScreen: String, CaseIterable, Sendable {
    case today, select, boards, board, projects, reorder, search, settings, deleted, statistics, conflicts, conflict

    enum Tab: Hashable { case today, boards, projects, search, settings }

    var tab: Tab {
        switch self {
        case .today, .select: .today
        case .boards, .board: .boards
        case .projects, .reorder: .projects
        case .search: .search
        case .settings, .deleted, .statistics, .conflicts, .conflict: .settings
        }
    }
}

/// Top-level tabs: Today, Boards, Projects, Search, and Settings.
public struct RootView: View {
    @Bindable var model: AppModel
    let screen: LaunchScreen
    @State private var tab: LaunchScreen.Tab
    @State private var boardsPath = NavigationPath()
    @State private var settingsPath = NavigationPath()

    public init(model: AppModel, screen: LaunchScreen = .today) {
        self.model = model
        self.screen = screen
        _tab = State(initialValue: screen.tab)
    }

    public var body: some View {
        TabView(selection: $tab) {
            NavigationStack { TodayView(model: model, selecting: screen == .select) }
                .tabItem { Label(L10n.today, systemImage: "calendar") }
                .tag(LaunchScreen.Tab.today)
            NavigationStack(path: $boardsPath) { BoardsView(model: model) }
                .tabItem { Label(L10n.mobileBoards, systemImage: "square.grid.2x2") }
                .tag(LaunchScreen.Tab.boards)
            NavigationStack { ProjectsView(model: model, reordering: screen == .reorder) }
                .tabItem { Label(L10n.mobileProjects, systemImage: "folder") }
                .tag(LaunchScreen.Tab.projects)
            NavigationStack { SearchView(model: model, query: screen == .search ? "the" : "") }
                .tabItem { Label(L10n.search, systemImage: "magnifyingglass") }
                .tag(LaunchScreen.Tab.search)
            NavigationStack(path: $settingsPath) { SettingsHubView(model: model) }
                .tabItem { Label(L10n.settings, systemImage: "gearshape") }
                .badge(model.conflictCount)
                .tag(LaunchScreen.Tab.settings)
        }
        .sensoryFeedback(.success, trigger: model.completionFeedback)
        .onAppear(perform: openLaunchScreen)
    }

    private func openLaunchScreen() {
        switch screen {
        case .board:
            if let board = model.boards.first { boardsPath.append(BoardRoute(id: board.id)) }
        case .deleted: settingsPath.append(SettingsRoute.deleted)
        case .statistics: settingsPath.append(SettingsRoute.statistics)
        case .conflicts: settingsPath.append(SettingsRoute.conflicts)
        case .conflict:
            settingsPath.append(SettingsRoute.conflicts)
            if let conflict = model.syncStatus.conflicts.first {
                settingsPath.append(ConflictRoute(taskID: conflict.taskID))
            }
        default: break
        }
    }
}

enum SettingsRoute: Hashable { case sync, conflicts, statistics, deleted }

/// Sync, conflict review, statistics, and Recently Deleted.
struct SettingsHubView: View {
    @Bindable var model: AppModel

    var body: some View {
        List {
            Section {
                NavigationLink(value: SettingsRoute.sync) {
                    HStack {
                        Label(L10n.syncSettings, systemImage: "arrow.triangle.2.circlepath")
                        Spacer()
                        SyncIndicatorView(indicator: model.indicator)
                    }
                }
                NavigationLink(value: SettingsRoute.conflicts) {
                    Label(L10n.syncConflictsTitle, systemImage: "exclamationmark.triangle")
                        .badge(model.conflictCount)
                }
            }
            Section {
                NavigationLink(value: SettingsRoute.statistics) {
                    Label(L10n.statistics, systemImage: "chart.bar")
                }
                NavigationLink(value: SettingsRoute.deleted) {
                    Label(L10n.recentlyDeleted, systemImage: "trash")
                        .badge(model.deletedTasks.count)
                }
            }
        }
        .famoListStyle()
        .navigationTitle(L10n.settings)
        .navigationDestination(for: SettingsRoute.self) { route in
            switch route {
            case .sync: SyncSettingsView(model: model)
            case .conflicts: ConflictsView(model: model)
            case .statistics: StatisticsView(model: model)
            case .deleted: RecentlyDeletedView(model: model)
            }
        }
    }
}

// A PreviewProvider rather than #Preview, so the package also builds with
// the Command Line Tools, which do not ship the preview macro plugin.
struct RootView_Previews: PreviewProvider {
    static var previews: some View {
        RootView(model: .preview())
    }
}
