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
                .onAppear { appDelegate.attach(appState) }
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
    private weak var appState: AppState?
    private var finishing = false

    /// 由 SwiftUI 在根视图出现时注入，用于退出前结束会话。
    func attach(_ state: AppState) {
        appState = state
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // 通过 swift run 直接运行可执行文件时没有 App Bundle，需手动切成常规应用并激活，
        // 否则窗口可能不会出现在前台。
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        true
    }

    /// Cmd+Q 等退出路径：先结束正在计费的会话，避免依赖控制面 90 秒心跳超时。
    /// 最多等待 3 秒，超时后照常退出，由控制面兜底结算，避免 URLSession 超时卡住退出。
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let appState, appState.player != nil, !finishing else {
            return .terminateNow
        }
        finishing = true
        Task { @MainActor in
            await withTaskGroup(of: Void.self) { group in
                group.addTask { await appState.stopActiveSession() }
                group.addTask { try? await Task.sleep(nanoseconds: 3_000_000_000) }
                await group.next()
                group.cancelAll()
            }
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }
}
