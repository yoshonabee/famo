import FamoKit
import SwiftUI

/// Top-level tabs: Today, Projects, and Settings.
public struct RootView: View {
    @Bindable var model: AppModel

    public init(model: AppModel) { self.model = model }

    public var body: some View {
        TabView {
            NavigationStack { TodayView(model: model) }
                .tabItem { Label(L10n.today, systemImage: "calendar") }
            NavigationStack { ProjectsView(model: model) }
                .tabItem { Label(L10n.mobileProjects, systemImage: "folder") }
            NavigationStack { SyncSettingsView(model: model) }
                .tabItem { Label(L10n.settings, systemImage: "gearshape") }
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
