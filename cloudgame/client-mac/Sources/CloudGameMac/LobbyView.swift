import SwiftUI
import AppKit

/// 大厅：余额、游戏库、画质选择、我的会话、退出登录。
struct LobbyView: View {
    @EnvironmentObject private var app: AppState

    private let columns = [GridItem(.adaptive(minimum: 230, maximum: 320), spacing: 16)]

    var body: some View {
        VStack(spacing: 0) {
            header
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 22) {
                    if let error = app.errorMessage {
                        banner(error, icon: "exclamationmark.triangle.fill", color: .red) {
                            app.errorMessage = nil
                        }
                    }
                    if let status = app.statusMessage {
                        banner(status, icon: "info.circle.fill", color: .blue) {
                            app.statusMessage = nil
                        }
                    }

                    sectionTitle("游戏库", detail: "共 \(app.games.count) 款")
                    if app.games.isEmpty {
                        empty("暂无上架游戏，请确认控制面种子数据。")
                    } else {
                        LazyVGrid(columns: columns, alignment: .leading, spacing: 16) {
                            ForEach(app.games) { game in
                                GameCard(game: game)
                            }
                        }
                    }

                    sectionTitle("我的会话", detail: "进行中 \(app.sessions.count) 个")
                    if app.sessions.isEmpty {
                        empty("暂无进行中的会话")
                    } else {
                        VStack(spacing: 8) {
                            ForEach(app.sessions) { session in
                                SessionRow(session: session)
                            }
                        }
                    }
                }
                .padding(24)
            }
        }
        .background(Color(red: 0.045, green: 0.055, blue: 0.075))
        .task { await app.loadLobbyIfNeeded() }
    }

    private var header: some View {
        HStack(spacing: 16) {
            VStack(alignment: .leading, spacing: 2) {
                Text("云游戏").font(.title3.weight(.semibold))
                Text(app.serverLabel).font(.caption).foregroundStyle(.secondary).lineLimit(1)
            }
            Spacer()
            HStack(spacing: 14) {
                Label("余额 \(app.user?.balanceText ?? "¥0.00")", systemImage: "creditcard")
                    .font(.callout)
                if app.user?.isAdmin == true {
                    Text("管理员")
                        .font(.caption2)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule().fill(Color.orange.opacity(0.2)))
                        .foregroundStyle(.orange)
                }
                Menu {
                    ForEach(AppState.qualityOptions, id: \.self) { option in
                        Button {
                            app.quality = option
                        } label: {
                            HStack {
                                Text(option)
                                if app.quality == option {
                                    Image(systemName: "checkmark")
                                }
                            }
                        }
                    }
                } label: {
                    Label("画质 \(app.quality)", systemImage: "slider.horizontal.3")
                }
                .fixedSize()
                .help("创建会话时使用的画质档位")
                Divider().frame(height: 18)
                Text(app.user?.displayName ?? "").font(.callout)
                Button {
                    Task { await app.refresh() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .disabled(app.isBusy)
                Button("退出登录") {
                    Task { await app.logoutAndStop() }
                }
                .disabled(app.isBusy)
            }
        }
        .padding(.horizontal, 24)
        .padding(.vertical, 14)
    }

    private func sectionTitle(_ title: String, detail: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(title).font(.title3.weight(.semibold))
            Text(detail).font(.caption).foregroundStyle(.secondary)
            Spacer()
        }
    }

    private func empty(_ text: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "tray")
            Text(text)
            Spacer()
        }
        .font(.callout)
        .foregroundStyle(.secondary)
        .padding(16)
        .background(RoundedRectangle(cornerRadius: 10).fill(Color.white.opacity(0.03)))
    }

    private func banner(_ text: String, icon: String, color: Color, dismiss: @escaping () -> Void) -> some View {
        HStack(spacing: 8) {
            Image(systemName: icon)
            Text(text).font(.callout).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 8)
            Button(action: dismiss) {
                Image(systemName: "xmark")
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
        }
        .padding(10)
        .background(RoundedRectangle(cornerRadius: 8).fill(color.opacity(0.13)))
        .foregroundStyle(color)
    }
}

// MARK: - 游戏卡片

private struct GameCard: View {
    @EnvironmentObject private var app: AppState
    let game: Game

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            cover
            Text(game.name).font(.headline).lineLimit(1)
            HStack(spacing: 6) {
                if let category = game.category, !category.isEmpty {
                    tag(category)
                }
                if let platform = game.platform, !platform.isEmpty {
                    tag(platform)
                }
                Spacer(minLength: 0)
            }
            Text(game.description ?? "")
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(2)
                .frame(maxWidth: .infinity, minHeight: 30, alignment: .topLeading)
            HStack {
                Text(game.priceText)
                    .font(.callout.weight(.medium))
                    .foregroundStyle(.cyan)
                Spacer()
                Button {
                    Task { await app.startSession(game) }
                } label: {
                    Text("开始游戏")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(app.isBusy || app.player != nil)
            }
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 12).fill(Color.white.opacity(0.04)))
        .overlay(
            RoundedRectangle(cornerRadius: 12)
                .stroke(Color.white.opacity(0.07), lineWidth: 1)
        )
    }

    private var cover: some View {
        ZStack {
            placeholder
            if let url = app.coverURL(for: game) {
                AsyncImage(url: url) { phase in
                    if let image = phase.image {
                        image.resizable().scaledToFill()
                    }
                }
            }
        }
        .frame(maxWidth: .infinity)
        .frame(height: 110)
        .clipShape(RoundedRectangle(cornerRadius: 8))
    }

    private var placeholder: some View {
        LinearGradient(
            colors: [
                Color(red: 0.16, green: 0.28, blue: 0.50),
                Color(red: 0.08, green: 0.13, blue: 0.24)
            ],
            startPoint: .topLeading,
            endPoint: .bottomTrailing
        )
        .overlay(
            Text(String(game.name.prefix(1)))
                .font(.system(size: 38, weight: .bold))
                .foregroundStyle(.white.opacity(0.65))
        )
    }

    private func tag(_ text: String) -> some View {
        Text(text)
            .font(.caption2)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(Capsule().fill(Color.white.opacity(0.08)))
            .foregroundStyle(.secondary)
    }
}

// MARK: - 会话行

private struct SessionRow: View {
    @EnvironmentObject private var app: AppState
    let session: Session

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "gamecontroller.fill")
                .foregroundStyle(.cyan)
            VStack(alignment: .leading, spacing: 2) {
                Text(session.gameName ?? "云游戏").font(.callout.weight(.medium))
                Text("\(session.sessionNo ?? "#\(session.id)") · 开始于 \(TimeText.short(session.startedAt))")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Text(session.statusLabel)
                .font(.caption)
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(Capsule().fill(statusColor.opacity(0.16)))
                .foregroundStyle(statusColor)
            Text(session.usedText).font(.caption).foregroundStyle(.secondary)
            Button("继续") {
                Task { await app.resumeSession(session) }
            }
            // ticket 只对 running/arrears 生效，creating/closing 点了必然报错。
            .disabled(!session.canResume || app.isBusy || app.player != nil)
            Button("结束") {
                Task { await app.stopSession(session) }
            }
            .disabled(!session.isRunning || app.isBusy)
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 10).fill(Color.white.opacity(0.035)))
    }

    private var statusColor: Color {
        switch session.statusText {
        case "running", "creating": return .green
        case "arrears": return .orange
        case "failed": return .red
        default: return .gray
        }
    }
}
