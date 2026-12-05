import FamoUI
import SwiftUI

@main
struct FamoApp: App {
    @State private var model = FamoApp.makeModel()
    @Environment(\.scenePhase) private var scenePhase

    var body: some Scene {
        WindowGroup {
            RootView(model: model)
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active { model.becameActive() } else { model.resignedActive() }
        }
    }

    /// `-FamoDemoData` starts with in-memory sample tasks (used for screenshots).
    static func makeModel() -> AppModel {
        if ProcessInfo.processInfo.arguments.contains("-FamoDemoData") { return .preview() }
        do {
            return try .live()
        } catch {
            fatalError("Could not open the Famo database: \(error)")
        }
    }
}
