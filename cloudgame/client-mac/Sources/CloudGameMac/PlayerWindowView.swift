import SwiftUI
import AppKit

/// 播放窗口内容：顶部状态条 + 内嵌 Web 播放器。
struct PlayerWindowView: View {
    @ObservedObject var model: PlayerSessionModel
    let onStop: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            header
            Divider()
            PlayerWebView(
                url: model.playerURL,
                onStats: { stats in model.update(stats: stats) },
                onEvent: { event, message in model.handle(event: event, message: message) },
                onFailure: { message in model.errorText = message }
            )
        }
        .frame(minWidth: 960, minHeight: 600)
        .background(Color.black)
        .preferredColorScheme(.dark)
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
