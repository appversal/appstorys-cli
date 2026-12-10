// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "MissingApp",
    platforms: [.iOS(.v15)],
    products: [.library(name: "MissingApp", targets: ["MissingApp"])],
    dependencies: [
        .package(url: "https://github.com/appversal/Appstorys_iOS", from: "5.0.3"),
    ],
    targets: [
        .target(
            name: "MissingApp",
            dependencies: [.product(name: "AppStorys_iOS", package: "Appstorys_iOS")]
        )
    ]
)
