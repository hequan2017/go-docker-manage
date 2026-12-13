import SwiftUI
import Combine
import AppKit

/// 登录表单的本地状态。
/// 说明：Swift 6.4 的 Command Line Tools 没有随附 SwiftUI 宏插件（SwiftUIMacros），
/// 因此这里避免使用 @State 宏，改用经典的 @StateObject + @Published（Combine 属性包装器）。
final class LoginFormModel: ObservableObject {
    enum Mode: String, CaseIterable, Identifiable {
        case login = "登录"
        case register = "注册"

        var id: String { rawValue }
    }

    @Published var mode: Mode = .login
    @Published var username = ""
    @Published var password = ""
    @Published var nickname = ""
}

/// 登录 / 注册页：服务器地址可编辑，登录后 JWT 写入 macOS 钥匙串（Keychain）。
struct LoginView: View {
    @EnvironmentObject private var app: AppState
    @StateObject private var form = LoginFormModel()

    var body: some View {
        ZStack {
            LinearGradient(
                colors: [
                    Color(red: 0.03, green: 0.05, blue: 0.09),
                    Color(red: 0.06, green: 0.10, blue: 0.18),
                    Color(red: 0.03, green: 0.04, blue: 0.07)
                ],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
            .ignoresSafeArea()

            HStack(spacing: 56) {
                intro
                card
            }
            .padding(40)
        }
    }

    private var intro: some View {
        VStack(alignment: .leading, spacing: 18) {
            Text("云游戏").font(.system(size: 44, weight: .bold))
            Text("macOS 登录端").font(.title3).foregroundStyle(.secondary)
            Text("登录后在游戏库选择游戏，云端实例通过 WebRTC 推流，播放窗口内可结束会话。")
                .font(.callout)
                .foregroundStyle(.secondary)
                .lineSpacing(4)
                .frame(maxWidth: 320, alignment: .leading)
            HStack(spacing: 8) {
                Image(systemName: "checkmark.seal")
                Text("账号、余额、会话与计费均来自控制面")
            }
            .font(.caption)
            .foregroundStyle(.secondary)
        }
        .frame(maxWidth: 360, alignment: .leading)
    }

    private var card: some View {
        VStack(alignment: .leading, spacing: 14) {
            Picker("", selection: $form.mode) {
                ForEach(LoginFormModel.Mode.allCases) { item in
                    Text(item.rawValue).tag(item)
                }
            }
            .pickerStyle(.segmented)
            .labelsHidden()

            VStack(alignment: .leading, spacing: 6) {
                Text("服务器地址").font(.caption).foregroundStyle(.secondary)
                TextField("http://127.0.0.1:8090", text: $app.serverURLText)
                    .textFieldStyle(.roundedBorder)
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("用户名").font(.caption).foregroundStyle(.secondary)
                TextField("用户名", text: $form.username).textFieldStyle(.roundedBorder)
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("密码").font(.caption).foregroundStyle(.secondary)
                SecureField("密码", text: $form.password)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit { submit() }
            }

            if form.mode == .register {
                VStack(alignment: .leading, spacing: 6) {
                    Text("昵称（可选）").font(.caption).foregroundStyle(.secondary)
                    TextField("昵称", text: $form.nickname).textFieldStyle(.roundedBorder)
                }
            }

            if let error = app.errorMessage {
                Label(error, systemImage: "exclamationmark.triangle.fill")
                    .font(.callout)
                    .foregroundStyle(.red)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if let warning = app.credentialWarning {
                Label(warning, systemImage: "key.slash")
                    .font(.caption)
                    .foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }

            Button(action: submit) {
                HStack(spacing: 8) {
                    if app.isBusy {
                        ProgressView().controlSize(.small)
                    }
                    Text(form.mode == .login ? "登录" : "注册并登录")
                        .frame(maxWidth: .infinity)
                }
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.large)
            .disabled(app.isBusy)

            Text("演示账号：demo / demo123（管理员：admin / admin123）")
                .font(.caption2)
                .foregroundStyle(.secondary)
            Text("登录令牌保存在 macOS 钥匙串（Keychain），不写入 UserDefaults。")
                .font(.caption2)
                .foregroundStyle(.secondary)
        }
        .padding(26)
        .frame(width: 400)
        .background(
            RoundedRectangle(cornerRadius: 18)
                .fill(Color(nsColor: .windowBackgroundColor).opacity(0.9))
        )
        .overlay(
            RoundedRectangle(cornerRadius: 18)
                .stroke(Color.white.opacity(0.08), lineWidth: 1)
        )
        .shadow(color: Color.black.opacity(0.45), radius: 30, x: 0, y: 18)
    }

    private func submit() {
        guard !app.isBusy else { return }
        let username = form.username
        let password = form.password
        let nickname = form.nickname
        let mode = form.mode
        Task {
            if mode == .login {
                await app.login(username: username, password: password)
            } else {
                await app.register(username: username, password: password, nickname: nickname)
            }
        }
    }
}
