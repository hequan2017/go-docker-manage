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
    /// stop 请求超时 5 秒；失败/超时时让用户确认，不静默退出。
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let appState, appState.player != nil, !finishing else {
            return .terminateNow
        }
        finishing = true
        Task { @MainActor in
            let stopped = await appState.stopActiveSession()
            if !stopped && !confirmQuitWithoutStop() {
                // 取消退出：留在应用里可按提示重试结束会话（大厅会显示错误提示条）。
                self.finishing = false
                sender.reply(toApplicationShouldTerminate: false)
                return
            }
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    /// stop 超时/失败后的退出确认；返回 true 表示仍然退出。
    private func confirmQuitWithoutStop() -> Bool {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "未能确认会话已结束"
        alert.informativeText = """
        结束会话请求超时或失败。退出后控制面会在心跳超时（约 90 秒）后自动结算；也可以取消退出，稍后重试结束会话。
        """
        alert.addButton(withTitle: "仍然退出")
        alert.addButton(withTitle: "取消退出")
        return alert.runModal() == .alertFirstButtonReturn
    }
}
