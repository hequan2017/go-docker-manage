import Foundation
import Combine

/// Web 播放器通过 WKWebView 桥接上报的统计，用于窗口 HUD 与控制面心跳。
struct PlayerStats {
    var fps: Double = 0
    var bitrateKbps: Double = 0
    var rttMs: Double = 0
    var jitterMs: Double = 0
    var packetLoss: Double = 0
    var width: Int = 0
    var height: Int = 0

    init() {}

    init(dictionary: [String: Any]) {
        fps = Self.number(dictionary["fps"])
        bitrateKbps = Self.number(dictionary["bitrateKbps"])
        rttMs = Self.number(dictionary["rttMs"])
        jitterMs = Self.number(dictionary["jitterMs"])
        packetLoss = Self.number(dictionary["packetLoss"])
        width = Int(Self.number(dictionary["width"]))
        height = Int(Self.number(dictionary["height"]))
    }

    private static func number(_ value: Any?) -> Double {
        if let number = value as? NSNumber { return number.doubleValue }
        if let double = value as? Double { return double }
        if let int = value as? Int { return Double(int) }
        if let text = value as? String { return Double(text) ?? 0 }
        return 0
    }
}

/// 一次播放窗口的运行时状态：播放地址、统计、剩余可玩时长与桥接事件。
/// 所有修改都发生在主线程（SwiftUI / WKScriptMessageHandler / 心跳任务）。
final class PlayerSessionModel: ObservableObject, Identifiable {
    let session: Session
    let stream: Stream
    let playerURL: URL
    let gameName: String

    @Published var stats = PlayerStats()
    @Published var remainingSeconds: Int?
    @Published var statusText = "正在连接云端实例…"
    @Published var errorText: String?
    @Published var heartbeatFailures = 0
    @Published var isStopping = false

    var id: Int64 { session.id }

    init(session: Session, stream: Stream, playerURL: URL, gameName: String) {
        self.session = session
        self.stream = stream
        self.playerURL = playerURL
        self.gameName = gameName
    }

    func update(stats newStats: PlayerStats) {
        stats = newStats
    }

    func handle(event: String, message: String) {
        switch event {
        case "first-frame":
            statusText = "画面已就绪"
            errorText = nil
        case "peer-joined":
            statusText = "云端实例已加入，正在协商…"
        case "peer-left":
            statusText = "云端实例已断开，等待重连…"
        case "closed":
            statusText = "媒体连接已关闭"
        case "bye":
            statusText = "会话已结束"
        case "error":
            errorText = message.isEmpty ? "播放器发生错误" : message
        default:
            if !message.isEmpty { statusText = message }
        }
    }

    var remainingText: String {
        // nil 表示还不知道（例如刚用 ticket 恢复），0 表示额度已用尽，两者要区分。
        guard let remainingSeconds else { return "--" }
        if remainingSeconds <= 0 { return "0 秒" }
        let minutes = remainingSeconds / 60
        let seconds = remainingSeconds % 60
        if minutes > 0 { return "\(minutes) 分 \(seconds) 秒" }
        return "\(seconds) 秒"
    }
}
