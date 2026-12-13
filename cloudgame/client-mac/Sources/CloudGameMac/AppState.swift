import Foundation
import Combine
import AppKit

/// 全局应用状态：登录、游戏库、会话、播放窗口与计费心跳。
@MainActor
final class AppState: ObservableObject {
    private enum Keys {
        static let server = "cg.serverURL"
        static let token = "cg.token"
        static let quality = "cg.quality"
    }

    static let defaultServer = "http://127.0.0.1:8090"
    // 与控制面 stream.ResolveTier 保持一致（大小写不敏感），4K60 也补上，避免大厅缺档位。
    static let qualityOptions = ["720p60", "1080p60", "2K60", "2K144", "4K60", "4K144"]

    @Published var serverURLText: String
    @Published var quality: String {
        didSet {
            defaults.set(quality, forKey: Keys.quality)
        }
    }
    @Published private(set) var token: String?
    @Published private(set) var user: User?
    @Published private(set) var games: [Game] = []
    @Published private(set) var sessions: [Session] = []
    @Published private(set) var isLoggedIn = false
    @Published var errorMessage: String?
    @Published var statusMessage: String?
    @Published var isBusy = false
    @Published private(set) var player: PlayerSessionModel?

    private let defaults: UserDefaults
    private var api: APIClient
    private var playerWindow: PlayerWindowController?
    private var heartbeatTask: Task<Void, Never>?
    private var hasStarted = false

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        let rawServer = (defaults.string(forKey: Keys.server) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let savedServer = rawServer.isEmpty ? Self.defaultServer : rawServer
        let savedToken = defaults.string(forKey: Keys.token)
        let rawQuality = defaults.string(forKey: Keys.quality) ?? "1080p60"
        // 画质档位必须是控制面支持的枚举，历史值或手改值无效时回落到 1080p60。
        let savedQuality = Self.qualityOptions.contains(rawQuality) ? rawQuality : "1080p60"
        let normalized = Self.normalizedBaseURL(savedServer) ?? URL(string: Self.defaultServer + "/")!
        // 界面展示也统一成规范化地址（补协议、补末尾斜杠），与 APIClient 使用的一致。
        self.serverURLText = Self.normalizedBaseURL(savedServer)?.absoluteString ?? savedServer
        self.quality = savedQuality
        self.token = savedToken
        self.api = APIClient(baseURL: normalized, token: savedToken)
    }

    // MARK: - 生命周期

    /// 界面出现时调用一次：有本地令牌就尝试恢复登录态。
    func start() async {
        guard !hasStarted else { return }
        hasStarted = true
        guard token != nil else { return }
        // 本地保存的服务器地址可能被手改成非法值；这里先规范化，失败就直接提示。
        guard prepareAPI() else { return }
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            let me: MeResponse = try await api.request("GET", "api/me")
            guard let resolved = me.resolved else {
                throw APIError.decoding("无法解析用户信息")
            }
            user = resolved
            isLoggedIn = true
            await refreshGames()
            await loadSessions()
        } catch {
            handle(error)
        }
    }

    func loadLobbyIfNeeded() async {
        guard isLoggedIn else { return }
        if games.isEmpty {
            await refreshGames()
        }
        if sessions.isEmpty {
            await loadSessions()
        }
    }

    // MARK: - 认证

    func login(username: String, password: String) async {
        let name = username.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, !password.isEmpty else {
            errorMessage = "请输入用户名和密码"
            return
        }
        guard prepareAPI() else { return }
        isBusy = true
        errorMessage = nil
        statusMessage = nil
        defer { isBusy = false }
        do {
            let response: LoginResponse = try await api.request(
                "POST",
                "api/auth/login",
                json: ["username": name, "password": password]
            )
            try applyLogin(response)
            await refreshGames()
            await loadSessions()
        } catch {
            handle(error)
        }
    }

    func register(username: String, password: String, nickname: String) async {
        let name = username.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, !password.isEmpty else {
            errorMessage = "请输入用户名和密码"
            return
        }
        guard prepareAPI() else { return }
        isBusy = true
        errorMessage = nil
        statusMessage = nil
        defer { isBusy = false }
        do {
            var payload: [String: Any] = ["username": name, "password": password]
            let nick = nickname.trimmingCharacters(in: .whitespacesAndNewlines)
            if !nick.isEmpty { payload["nickname"] = nick }
            do {
                // 当前控制面注册接口直接返回 {token,user}，省掉一次登录往返。
                let response: LoginResponse = try await api.request(
                    "POST",
                    "api/auth/register",
                    json: payload
                )
                try applyLogin(response)
            } catch APIError.decoding {
                // 兼容只返回 user/空 data 的注册实现：注册已成功，再用同一凭据登录一次。
                let response: LoginResponse = try await api.request(
                    "POST",
                    "api/auth/login",
                    json: ["username": name, "password": password]
                )
                try applyLogin(response)
            }
            await refreshGames()
            await loadSessions()
        } catch {
            handle(error)
        }
    }

    /// 统一处理登录/注册返回的令牌与用户信息，避免两条流程各写一份。
    private func applyLogin(_ response: LoginResponse) throws {
        guard !response.token.isEmpty else {
            throw APIError.decoding("登录响应缺少 token")
        }
        token = response.token
        api.token = response.token
        user = response.user
        isLoggedIn = true
        defaults.set(response.token, forKey: Keys.token)
    }

    /// 退出登录前先结束进行中的会话，避免继续计费。
    func logoutAndStop() async {
        if player != nil {
            await stopActiveSession()
        }
        logout()
    }

    func logout(message: String? = nil) {
        heartbeatTask?.cancel()
        heartbeatTask = nil
        closePlayerWindow()
        player = nil
        token = nil
        user = nil
        games = []
        sessions = []
        isLoggedIn = false
        api.token = nil
        defaults.removeObject(forKey: Keys.token)
        statusMessage = nil
        errorMessage = message
    }

    // MARK: - 列表刷新

    func refresh() async {
        guard ensureReady() else { return }
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        await refreshMe()
        // refreshMe 遇到 401 会直接清理登录态，后续列表请求不必再发。
        guard isLoggedIn else { return }
        await refreshGames()
        await loadSessions()
    }

    private func refreshMe() async {
        do {
            let me: MeResponse = try await api.request("GET", "api/me")
            if let resolved = me.resolved {
                user = resolved
            }
        } catch {
            handle(error)
        }
    }

    private func refreshGames() async {
        do {
            let list: ListEnvelope<Game> = try await api.request("GET", "api/games")
            games = list.items
        } catch {
            handle(error)
        }
    }

    private func loadSessions() async {
        do {
            // 进行中/排队中/欠费都要能看到：arrears 需要用户主动结束，creating 需要提示等待。
            var merged: [Session] = []
            var seen = Set<Int64>()
            for status in ["running", "creating", "arrears"] {
                let list: ListEnvelope<Session> = try await api.request(
                    "GET",
                    "api/sessions?status=\(status)&limit=20"
                )
                for item in list.items where seen.insert(item.id).inserted {
                    merged.append(item)
                }
            }
            sessions = merged.sorted { $0.id > $1.id }
        } catch {
            handle(error)
        }
    }

    // MARK: - 会话

    func startSession(_ game: Game) async {
        guard ensureReady() else { return }
        guard player == nil else {
            errorMessage = "已有进行中的播放窗口，请先结束当前会话"
            return
        }
        isBusy = true
        errorMessage = nil
        statusMessage = nil
        defer { isBusy = false }
        do {
            let response: SessionCreateResponse = try await api.request(
                "POST",
                "api/sessions",
                json: ["gameId": game.id, "quality": quality]
            )
            try openPlayer(
                session: response.session,
                stream: response.stream,
                gameName: game.name,
                remainingSeconds: response.remainingSeconds
            )
            await refreshMe()
            await loadSessions()
        } catch {
            handle(error)
        }
    }

    /// 用 ticket 接口重新签发播放令牌，恢复已有会话（例如关掉播放窗口后再次进入）。
    func resumeSession(_ session: Session) async {
        guard ensureReady() else { return }
        guard player == nil else {
            errorMessage = "已有进行中的播放窗口，请先结束当前会话"
            return
        }
        isBusy = true
        errorMessage = nil
        statusMessage = nil
        defer { isBusy = false }
        do {
            let response: TicketResponse = try await api.request("POST", "api/sessions/\(session.id)/ticket")
            guard let stream = response.resolvedStream else {
                throw APIError.decoding("服务未返回播放令牌")
            }
            try openPlayer(
                session: session,
                stream: stream,
                gameName: session.gameName ?? "云游戏",
                // ticket 接口不返回剩余时长，用会话列表里的 remainingSeconds 兜底，避免 HUD 显示 "--"。
                remainingSeconds: response.remainingSeconds ?? session.remainingSeconds.map { Int($0) }
            )
            await refreshMe()
        } catch {
            handle(error)
        }
    }

    func stopSession(_ session: Session) async {
        guard ensureReady() else { return }
        if player?.session.id == session.id {
            await stopActiveSession()
            return
        }
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await api.requestVoid("POST", "api/sessions/\(session.id)/stop")
            statusMessage = "已结束会话 \(session.sessionNo ?? "#\(session.id)")"
        } catch {
            handle(error)
        }
        await loadSessions()
        await refreshMe()
    }

    /// 结束当前播放窗口对应的会话；无论控制面请求是否成功都关闭窗口，避免窗口关不掉。
    func stopActiveSession() async {
        guard let model = player else {
            closePlayerWindow()
            return
        }
        // 窗口关闭确认与心跳 shouldStop 可能同时触发，避免重复请求与重复关窗。
        guard !model.isStopping else { return }
        heartbeatTask?.cancel()
        heartbeatTask = nil
        model.isStopping = true
        isBusy = true
        defer { isBusy = false }
        do {
            try await api.requestVoid("POST", "api/sessions/\(model.session.id)/stop")
            statusMessage = "已结束会话 \(model.session.sessionNo ?? "#\(model.session.id)")"
        } catch {
            // 服务端在 90 秒无心跳后会自动结算，这里只提示，不阻止关闭窗口。
            let detail = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            statusMessage = "结束会话请求失败，服务端将在心跳超时后自动结算：\(detail)"
        }
        closePlayerWindow()
        player = nil
        await loadSessions()
        await refreshMe()
    }

    // MARK: - 播放窗口

    private func openPlayer(session: Session, stream: Stream, gameName: String, remainingSeconds: Int?) throws {
        let base = try requireBaseURL()
        guard let url = Self.playerURL(base: base, session: session, stream: stream) else {
            throw APIError.invalidURL
        }
        let model = PlayerSessionModel(session: session, stream: stream, playerURL: url, gameName: gameName)
        model.remainingSeconds = remainingSeconds
        presentPlayer(model)
    }

    private func presentPlayer(_ model: PlayerSessionModel) {
        player = model
        let controller = PlayerWindowController(
            model: model,
            onStop: { [weak self] in
                Task { await self?.stopActiveSession() }
            },
            onClosed: { [weak self] in
                guard let self else { return }
                // 窗口正在关闭的回调里直接释放控制器可能不安全，挪到下一轮主线程。
                Task { @MainActor in
                    self.playerWindow = nil
                }
            }
        )
        playerWindow = controller
        controller.showWindow(nil)
        controller.window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        startHeartbeat(model)
    }

    private func closePlayerWindow() {
        playerWindow?.dismiss()
        playerWindow = nil
    }

    // MARK: - 心跳（每 10 秒，失败不打断播放）

    private func startHeartbeat(_ model: PlayerSessionModel) {
        heartbeatTask?.cancel()
        heartbeatTask = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    try await Task.sleep(nanoseconds: 10_000_000_000)
                } catch {
                    return
                }
                guard let self else { return }
                if self.player !== model { return }
                await self.sendHeartbeat(model)
            }
        }
    }

    private func sendHeartbeat(_ model: PlayerSessionModel) async {
        guard player === model else { return }
        let stats = model.stats
        let payload: [String: Any] = [
            "rttMs": stats.rttMs,
            "fps": stats.fps,
            "bitrateKbps": stats.bitrateKbps,
            "packetLoss": stats.packetLoss
        ]
        do {
            let response: HeartbeatResponse = try await api.request(
                "POST",
                "api/sessions/\(model.session.id)/heartbeat",
                json: payload
            )
            model.heartbeatFailures = 0
            if let remaining = response.remainingSeconds {
                model.remainingSeconds = remaining
            }
            if response.shouldStop == true {
                model.statusText = "余额不足或会话超时，正在结束…"
                await stopActiveSession()
            }
        } catch {
            if case APIError.unauthorized = error {
                handle(error)
                return
            }
            // 服务端已判定会话结束（40903 状态不允许心跳 / 40400 会话不存在）：
            // 本地直接收尾，不要继续用无效会话刷心跳，也不要误报“结束请求失败”。
            if isSessionFinished(error) {
                await finishFinishedSession(model, status: "会话已在服务端结束")
                return
            }
            model.heartbeatFailures += 1
            if model.heartbeatFailures == 3 {
                statusMessage = "心跳连续失败，请检查到控制面的网络。"
            }
        }
    }

    // MARK: - 地址与辅助

    /// 判断错误是否表示“服务端会话已结束/不存在”。
    private func isSessionFinished(_ error: Error) -> Bool {
        if case APIError.server(let code, _) = error {
            // 与控制面 api.CodeSessionState / CodeNotFound 对齐。
            return code == 40903 || code == 40400
        }
        return false
    }

    /// 会话已在服务端结束时的本地收尾：不再调用 stop，直接关窗并刷新列表/余额。
    private func finishFinishedSession(_ model: PlayerSessionModel, status: String) async {
        heartbeatTask?.cancel()
        heartbeatTask = nil
        model.isStopping = true
        model.statusText = status
        closePlayerWindow()
        player = nil
        statusMessage = status
        await loadSessions()
        await refreshMe()
    }

    var serverLabel: String { serverURLText }

    func coverURL(for game: Game) -> URL? {
        guard let raw = game.cover?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        if raw.hasPrefix("http://") || raw.hasPrefix("https://") {
            return URL(string: raw)
        }
        guard let base = Self.normalizedBaseURL(serverURLText) else { return nil }
        return URL(string: raw, relativeTo: base)?.absoluteURL
    }

    private func ensureReady() -> Bool {
        guard token != nil else {
            errorMessage = "请先登录"
            return false
        }
        return prepareAPI()
    }

    @discardableResult
    private func prepareAPI() -> Bool {
        guard let url = Self.normalizedBaseURL(serverURLText) else {
            errorMessage = "服务器地址不合法，示例：http://127.0.0.1:8090"
            return false
        }
        serverURLText = url.absoluteString
        defaults.set(url.absoluteString, forKey: Keys.server)
        api.update(baseURL: url, token: token)
        return true
    }

    private func requireBaseURL() throws -> URL {
        guard let url = Self.normalizedBaseURL(serverURLText) else {
            throw APIError.invalidURL
        }
        return url
    }

    /// 规范化服务器地址：补 http://、补路径末尾斜杠（支持反向代理前缀）。
    static func normalizedBaseURL(_ text: String) -> URL? {
        var value = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !value.isEmpty else { return nil }
        if !value.contains("://") {
            value = "http://" + value
        }
        guard var components = URLComponents(string: value),
              let scheme = components.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = components.host,
              !host.isEmpty else {
            return nil
        }
        if !components.path.hasSuffix("/") {
            components.path += "/"
        }
        return components.url
    }

    /// 播放页地址：<server>/player/?ws=...&token=...&session=...
    /// session 必须与播放令牌 payload 的 sid 一致（控制面签发的是 sessionNo，如 CG202612130001），
    /// 否则 signaling 会以 4004/session_mismatch 拒绝连接。
    static func playerURL(base: URL, session: Session, stream: Stream) -> URL? {
        var text = base.absoluteString
        if !text.hasSuffix("/") { text += "/" }
        text += "player/"
        let sessionID: String
        if let sessionNo = session.sessionNo, !sessionNo.isEmpty {
            sessionID = sessionNo
        } else {
            sessionID = String(session.id)
        }
        guard var components = URLComponents(string: text) else { return nil }
        components.queryItems = [
            URLQueryItem(name: "ws", value: stream.wsUrl),
            URLQueryItem(name: "token", value: stream.token),
            URLQueryItem(name: "session", value: sessionID)
        ]
        return components.url
    }

    private func handle(_ error: Error) {
        if case APIError.unauthorized = error {
            logout(message: "登录已过期，请重新登录")
            return
        }
        if let localized = error as? LocalizedError, let description = localized.errorDescription {
            errorMessage = description
        } else {
            errorMessage = error.localizedDescription
        }
    }
}
