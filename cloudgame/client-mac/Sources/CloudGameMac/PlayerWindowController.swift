import AppKit
import SwiftUI

extension Notification.Name {
    /// 播放窗口内“全屏”按钮：由 PlayerWindowView 发出，PlayerWindowController 处理。
    static let cgTogglePlayerFullscreen = Notification.Name("cg.player.toggleFullscreen")
}

/// 独立播放窗口：用 NSWindowController 管理，便于“结束会话”后由 AppState 主动关闭。
@MainActor
final class PlayerWindowController: NSWindowController, NSWindowDelegate {
    private let stopAction: () -> Void
    private let closedAction: () -> Void
    private var dismissing = false

    init(model: PlayerSessionModel, onStop: @escaping () -> Void, onClosed: @escaping () -> Void) {
        self.stopAction = onStop
        self.closedAction = onClosed

        let root = PlayerWindowView(model: model, onStop: onStop)
        let hosting = NSHostingController(rootView: root)
        let window = NSWindow(contentViewController: hosting)
        window.title = "云游戏 · " + model.gameName
        window.styleMask = [.titled, .closable, .miniaturizable, .resizable]
        window.setContentSize(NSSize(width: 1280, height: 800))
        window.contentMinSize = NSSize(width: 960, height: 600)
        window.collectionBehavior = [.fullScreenPrimary]
        window.isReleasedWhenClosed = false
        window.center()

        super.init(window: window)

        window.delegate = self
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(toggleFullScreen),
            name: .cgTogglePlayerFullscreen,
            object: nil
        )
    }

    required init?(coder: NSCoder) {
        fatalError("PlayerWindowController 只支持代码创建")
    }

    deinit {
        NotificationCenter.default.removeObserver(self)
    }

    @objc private func toggleFullScreen() {
        window?.toggleFullScreen(nil)
    }

    // MARK: - NSWindowDelegate

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if dismissing { return true }
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "结束本次会话？"
        alert.informativeText = "关闭播放窗口会停止计费并结束会话。若想保留会话，请选择“继续游戏”。"
        alert.addButton(withTitle: "结束会话")
        alert.addButton(withTitle: "继续游戏")
        let response = alert.runModal()
        guard response == .alertFirstButtonReturn else { return false }
        dismissing = true
        stopAction()
        // 停止请求是异步的：窗口先关，AppState 在请求结束后清理会话状态。
        return true
    }

    func windowWillClose(_ notification: Notification) {
        NotificationCenter.default.removeObserver(self)
        closedAction()
    }

    /// 由 AppState 在“结束会话”完成后调用，不再弹确认框。
    func dismiss() {
        dismissing = true
        close()
    }
}
