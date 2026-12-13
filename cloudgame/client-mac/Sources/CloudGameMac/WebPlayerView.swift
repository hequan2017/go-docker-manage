import SwiftUI
import WebKit

/// WKWebView 容器：加载控制面托管的 web-player，并通过 JS 桥接收统计与事件。
struct PlayerWebView: NSViewRepresentable {
    let url: URL
    let onStats: (PlayerStats) -> Void
    let onEvent: (String, String) -> Void
    let onFailure: (String) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    func makeNSView(context: Context) -> WKWebView {
        let messageController = WKUserContentController()
        messageController.add(context.coordinator, name: "cgStats")
        messageController.add(context.coordinator, name: "cgEvent")

        let configuration = WKWebViewConfiguration()
        configuration.userContentController = messageController
        // 播放页需要自动播放；全屏由网页自己或窗口按钮处理。
        configuration.mediaTypesRequiringUserActionForPlayback = []
        configuration.preferences.isElementFullscreenEnabled = true

        let webView = WKWebView(frame: .zero, configuration: configuration)
        webView.navigationDelegate = context.coordinator
        webView.uiDelegate = context.coordinator
        webView.allowsBackForwardNavigationGestures = false
        webView.allowsMagnification = false
        context.coordinator.webView = webView
        webView.load(URLRequest(url: url))
        return webView
    }

    func updateNSView(_ webView: WKWebView, context: Context) {
        context.coordinator.parent = self
    }

    static func dismantleNSView(_ webView: WKWebView, coordinator: Coordinator) {
        webView.stopLoading()
        webView.configuration.userContentController.removeAllScriptMessageHandlers()
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
    }

    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
        var parent: PlayerWebView
        weak var webView: WKWebView?

        init(_ parent: PlayerWebView) {
            self.parent = parent
        }

        func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
            switch message.name {
            case "cgStats":
                guard let body = message.body as? [String: Any] else { return }
                parent.onStats(PlayerStats(dictionary: body))
            case "cgEvent":
                guard let body = message.body as? [String: Any] else { return }
                let event = body["event"] as? String ?? ""
                let detail = body["message"] as? String ?? ""
                parent.onEvent(event, detail)
            default:
                break
            }
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            parent.onEvent("loaded", "")
        }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
            parent.onFailure("播放页加载失败：\(error.localizedDescription)")
        }

        func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
            parent.onFailure("无法打开播放页：\(error.localizedDescription)")
        }

        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            parent.onFailure("播放页进程异常退出，请结束会话后重新进入。")
        }
    }
}
