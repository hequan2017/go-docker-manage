import SwiftUI
import AppKit

/// 播放窗口内容：顶部状态条 + 内嵌 Web 播放器。
struct PlayerWindowView: View {
    @ObservedObject var model: PlayerSessionModel
    let onStop: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            header
            if let error = model.errorText {
                errorBanner(error)
            }
            Divider()
            PlayerWebView(
                url: model.playerURL,
                onStats: { stats in model.update(stats: stats) },
                onEvent: { event, message in
                    model.handle(event: event, message: message)
                    // agent 主动 bye 表示会话已终止：立即结束会话并关窗，避免继续心跳计费。
                    if event == "bye" { onStop() }
                },
                onFailure: { message in model.errorText = message }
            )
        }
        .frame(minWidth: 960, minHeight: 600)
        .background(Color.black)
        .preferredColorScheme(.dark)
    }

    /// 播放页加载失败、信令鉴权失败等错误直接显示在窗口里：
    /// WKWebView 白屏时用户只能看到这里，不能只靠状态点的颜色。
    private func errorBanner(_ text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "exclamationmark.triangle.fill")
            Text(text)
                .font(.callout)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 8)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .foregroundStyle(.red)
        .background(Color.red.opacity(0.14))
    }

    private var header: some View {
        HStack(spacing: 14) {
            VStack(alignment: .leading, spacing: 2) {
                Text(model.gameName).font(.headline)
                HStack(spacing: 6) {
                    Circle().fill(statusColor).frame(width: 6, height: 6)
                    Text(model.statusText).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            Spacer(minLength: 12)
            statsChips
            Button {
                NotificationCenter.default.post(name: .cgTogglePlayerFullscreen, object: nil)
            } label: {
                Label("全屏", systemImage: "arrow.up.left.and.arrow.down.right")
            }
            .help("窗口全屏")
            Button {
                onStop()
            } label: {
                Label("结束会话", systemImage: "stop.circle")
            }
            .buttonStyle(.borderedProminent)
            .tint(.red)
            .disabled(model.isStopping)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .background(Color(nsColor: .windowBackgroundColor))
    }

    private var statsChips: some View {
        HStack(spacing: 8) {
            chip("FPS", model.stats.fps > 0 ? "\(Int(model.stats.fps.rounded()))" : "--")
            chip("码率", bitrateText)
            chip("RTT", model.stats.rttMs > 0 ? "\(Int(model.stats.rttMs.rounded())) ms" : "--")
            chip("丢包", packetLossText)
            chip("可用", model.remainingText)
        }
    }

    private func chip(_ title: String, _ value: String) -> some View {
        VStack(spacing: 1) {
            Text(title).font(.system(size: 9)).foregroundStyle(.secondary)
            Text(value).font(.system(size: 11, weight: .medium, design: .monospaced))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(RoundedRectangle(cornerRadius: 6).fill(Color.white.opacity(0.06)))
    }

    private var statusColor: Color {
        if model.errorText != nil { return .red }
        if model.stats.fps > 0 { return .green }
        return .orange
    }

    private var bitrateText: String {
        let kbps = model.stats.bitrateKbps
        guard kbps > 0 else { return "--" }
        if kbps >= 1000 { return String(format: "%.1f Mbps", kbps / 1000) }
        return "\(Int(kbps.rounded())) kbps"
    }

    private var packetLossText: String {
        String(format: "%.1f%%", model.stats.packetLoss)
    }
}
