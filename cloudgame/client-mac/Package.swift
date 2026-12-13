// swift-tools-version: 5.9
import PackageDescription

// macOS 登录端：SwiftUI 可执行包，无第三方依赖（URLSession + WebKit + SwiftUI 均为系统框架）。
let package = Package(
    name: "CloudGameMac",
    platforms: [
        .macOS(.v13)
    ],
    products: [
        .executable(name: "CloudGameMac", targets: ["CloudGameMac"])
    ],
    targets: [
        .executableTarget(
            name: "CloudGameMac",
            path: "Sources/CloudGameMac"
        )
    ]
)
