// swift-tools-version:6.0
import PackageDescription

let package = Package(
    name: "FamoKit",
    defaultLocalization: "en",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "FamoKit", targets: ["FamoKit"]),
        .library(name: "FamoModel", targets: ["FamoModel"]),
        .library(name: "FamoUI", targets: ["FamoUI"]),
    ],
    dependencies: [
        .package(url: "https://github.com/groue/GRDB.swift.git", from: "7.0.0"),
    ],
    targets: [
        // Models, SQLite storage, repository API, and the sync client.
        .target(
            name: "FamoKit",
            dependencies: [.product(name: "GRDB", package: "GRDB.swift")]
        ),
        // Screen state (AppModel), demo data, and generated strings. No SwiftUI,
        // so tests can link it without UI frameworks.
        .target(name: "FamoModel", dependencies: ["FamoKit"]),
        // SwiftUI screens shared by the iOS app target. Kept in the package so
        // `swift build` type-checks them without an Xcode project.
        .target(name: "FamoUI", dependencies: ["FamoKit", "FamoModel"]),
        .testTarget(name: "FamoKitTests", dependencies: ["FamoKit", "FamoModel"]),
    ]
)
