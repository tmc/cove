// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "CoveUI",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "CoveUI", targets: ["CoveUI"]),
        .executable(name: "CoveApp", targets: ["CoveApp"]),
    ],
    dependencies: [
        .package(path: "../VZControl"),
    ],
    targets: [
        .target(
            name: "CoveUI",
            dependencies: [
                .product(name: "VZControl", package: "VZControl"),
            ]
        ),
        .executableTarget(
            name: "CoveApp",
            dependencies: [
                "CoveUI",
                .product(name: "VZControl", package: "VZControl"),
            ]
        ),
        .testTarget(
            name: "CoveUITests",
            dependencies: ["CoveUI"]
        ),
    ]
)
