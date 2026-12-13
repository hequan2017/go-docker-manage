import SwiftUI
import AppKit

@main
struct CloudGameMacApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var appState = AppState()

    var body: some Scene {
        WindowGroup("云游戏") {
            RootView()
                .environmentObject(appState)
                .preferredColorScheme(.dark)
        }
        .defaultSize(width: 1180, height: 780)
        .commands {
            // 单窗口应用，去掉“新建窗口”菜单项，避免开出多个大厅。
            CommandGroup(replacing: .newItem) {}
        }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        // 通过 swift run 直接运行可执行文件时没有 App Bundle，需手动切成常规应用并激活，
        // 否则窗口可能不会出现在前台。
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        true
    }
}
