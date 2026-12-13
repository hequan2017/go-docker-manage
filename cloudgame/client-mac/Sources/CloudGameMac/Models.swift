import Foundation

// MARK: - 通用工具

/// 金额展示：控制面金额单位一律是分（Int64），这里只做展示，不参与计算。
enum Money {
    static func text(_ cents: Int64) -> String {
        let negative = cents < 0
        let value = negative ? -cents : cents
        let yuan = value / 100
        let fen = value % 100
        let fenText = fen < 10 ? "0\(fen)" : "\(fen)"
        return (negative ? "-" : "") + "¥\(yuan)." + fenText
    }
}

/// 后端可能把枚举/状态序列化成字符串或数字，用这个包装避免整包解析失败。
struct FlexibleString: Decodable {
    let raw: String

    init(raw: String) {
        self.raw = raw
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if let value = try? container.decode(String.self) {
            raw = value
        } else if let value = try? container.decode(Int.self) {
            raw = String(value)
        } else if let value = try? container.decode(Bool.self) {
            raw = value ? "true" : "false"
        } else {
            raw = ""
        }
    }
}

/// 控制面时间字符串（ISO8601，可能带毫秒）→ 简短本地时间。
enum TimeText {
    private static let withFraction: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter
    }()

    private static let plain: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime]
        return formatter
    }()

    static func date(from raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        if let date = withFraction.date(from: raw) { return date }
        return plain.date(from: raw)
    }

    static func short(_ raw: String?) -> String {
        guard let date = date(from: raw) else { return "--" }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "MM-dd HH:mm"
        return formatter.string(from: date)
    }
}

// MARK: - 用户

struct User: Decodable, Identifiable {
    let id: Int64
    let username: String
    let nickname: String?
    let role: FlexibleString?
    let status: FlexibleString?
    let balanceCents: Int64?
    let frozenCents: Int64?
    let createdAt: String?

    init(
        id: Int64,
        username: String,
        nickname: String?,
        role: FlexibleString?,
        status: FlexibleString?,
        balanceCents: Int64?,
        frozenCents: Int64?,
        createdAt: String?
    ) {
        self.id = id
        self.username = username
        self.nickname = nickname
        self.role = role
        self.status = status
        self.balanceCents = balanceCents
        self.frozenCents = frozenCents
        self.createdAt = createdAt
    }

    var displayName: String {
        if let nickname, !nickname.isEmpty { return nickname }
        return username
    }

    var balanceText: String { Money.text(balanceCents ?? 0) }

    var roleText: String { role?.raw ?? "user" }

    var isAdmin: Bool { roleText == "admin" }
}

/// GET /api/me 兼容两种形状：data 直接是 user，或 {"user": {...}}。
struct MeResponse: Decodable {
    let user: User?
    let id: Int64?
    let username: String?
    let nickname: String?
    let role: FlexibleString?
    let status: FlexibleString?
    let balanceCents: Int64?
    let frozenCents: Int64?
    let createdAt: String?

    var resolved: User? {
        if let user { return user }
        guard let id, let username else { return nil }
        return User(
            id: id,
            username: username,
            nickname: nickname,
            role: role,
            status: status,
            balanceCents: balanceCents,
            frozenCents: frozenCents,
            createdAt: createdAt
        )
    }
}

struct LoginResponse: Decodable {
    let token: String
    let user: User
}

// MARK: - 游戏

struct Game: Decodable, Identifiable {
    let id: Int64
    let name: String
    let category: String?
    let cover: String?
    let description: String?
    let publisher: String?
    let platform: String?
    let pricePerMinuteCents: Int64
    let status: FlexibleString?
    let sort: Int?
    let tags: [String]

    private enum CodingKeys: String, CodingKey {
        case id, name, category, cover, description, publisher, platform
        case pricePerMinuteCents, status, sort, tags
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(Int64.self, forKey: .id)
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? "未命名游戏"
        category = try container.decodeIfPresent(String.self, forKey: .category)
        cover = try container.decodeIfPresent(String.self, forKey: .cover)
        description = try container.decodeIfPresent(String.self, forKey: .description)
        publisher = try container.decodeIfPresent(String.self, forKey: .publisher)
        platform = try container.decodeIfPresent(String.self, forKey: .platform)
        pricePerMinuteCents = try container.decodeIfPresent(Int64.self, forKey: .pricePerMinuteCents) ?? 0
        status = try container.decodeIfPresent(FlexibleString.self, forKey: .status)
        sort = try container.decodeIfPresent(Int.self, forKey: .sort)
        // tags 正常是字符串数组；个别实现会塞逗号分隔字符串，这里都接受。
        if let list = try? container.decode([String].self, forKey: .tags) {
            tags = list
        } else if let text = try? container.decode(String.self, forKey: .tags) {
            tags = text.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        } else {
            tags = []
        }
    }

    var priceText: String { Money.text(pricePerMinuteCents) + "/分钟" }
}

// MARK: - 会话与流

struct Session: Decodable, Identifiable {
    let id: Int64
    let sessionNo: String?
    let userId: Int64?
    let gameId: Int64?
    let gameName: String?
    let nodeId: Int64?
    let nodeName: String?
    let status: FlexibleString?
    let quality: String?
    let pricePerMinuteCents: Int64?
    let prepaidCents: Int64?
    let billedCents: Int64?
    let usedSeconds: Int64?
    /// 预授权窗口剩余秒数；列表/详情接口都会返回，ticket 接口不返回时用它兜底。
    let remainingSeconds: Int64?
    let startedAt: String?
    let endedAt: String?
    let lastHeartbeatAt: String?
    let lastError: String?

    var statusText: String { status?.raw ?? "unknown" }

    var isRunning: Bool {
        ["creating", "running", "closing", "arrears"].contains(statusText)
    }

    /// 只有 running/arrears 允许重新签发播放令牌（control 的 Session.Active）。
    var canResume: Bool {
        ["running", "arrears"].contains(statusText)
    }

    var statusLabel: String {
        switch statusText {
        case "creating": return "创建中"
        case "running": return "进行中"
        case "closing": return "结束中"
        case "closed": return "已结束"
        case "failed": return "失败"
        case "arrears": return "欠费"
        default: return statusText.isEmpty ? "未知" : statusText
        }
    }

    var usedText: String {
        let seconds = usedSeconds ?? 0
        let minutes = seconds / 60
        if minutes > 0 { return "已用 \(minutes) 分钟" }
        return "已用 \(seconds) 秒"
    }
}

struct Stream: Decodable {
    let wsUrl: String
    let token: String
}

struct SessionCreateResponse: Decodable {
    let session: Session
    let stream: Stream
    let remainingSeconds: Int?
}

/// POST /api/sessions/{id}/ticket：可能返回 {"stream": {...}} 或直接平铺 wsUrl/token。
struct TicketResponse: Decodable {
    let stream: Stream?
    let remainingSeconds: Int?
    let wsUrl: String?
    let token: String?

    var resolvedStream: Stream? {
        if let stream { return stream }
        if let wsUrl, let token { return Stream(wsUrl: wsUrl, token: token) }
        return nil
    }
}

struct HeartbeatResponse: Decodable {
    let session: Session?
    let remainingSeconds: Int?
    let shouldStop: Bool?
}

/// 列表接口的容错外壳：data 可能是数组，也可能是 {"list":[...]} / {"sessions":[...]} / {"games":[...]}。
struct ListEnvelope<T: Decodable>: Decodable {
    let items: [T]

    private enum CodingKeys: String, CodingKey {
        case list, sessions, games, items
    }

    init(from decoder: Decoder) throws {
        let single = try decoder.singleValueContainer()
        if let list = try? single.decode([T].self) {
            items = list
            return
        }
        let container = try decoder.container(keyedBy: CodingKeys.self)
        if let value = try container.decodeIfPresent([T].self, forKey: .list) {
            items = value
        } else if let value = try container.decodeIfPresent([T].self, forKey: .sessions) {
            items = value
        } else if let value = try container.decodeIfPresent([T].self, forKey: .games) {
            items = value
        } else if let value = try container.decodeIfPresent([T].self, forKey: .items) {
            items = value
        } else {
            items = []
        }
    }
}
