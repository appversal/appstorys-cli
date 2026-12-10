// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "SampleApp",
    platforms: [.iOS(.v15)],
    products: [.library(name: "SampleApp", targets: ["SampleApp"])],
    dependencies: [
        .package(url: "https://github.com/appversal/Appstorys_iOS", from: "5.0.3"),
    ],
    targets: [
        .target(
            name: "SampleApp",
            dependencies: [.product(name: "AppStorys_iOS", package: "Appstorys_iOS")]
        )
    ]
)
