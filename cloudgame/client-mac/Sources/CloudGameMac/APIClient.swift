import Foundation

/// 控制面客户端错误；errorDescription 直接展示给用户（中文）。
enum APIError: LocalizedError {
    case invalidURL
    case transport(String)
    case server(code: Int, message: String)
    case unauthorized
    case timeout
    case decoding(String)

    var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "服务器地址不合法，示例：http://127.0.0.1:8090"
        case .transport(let message):
            return message
        case .server(_, let message):
            return message
        case .unauthorized:
            return "登录已过期，请重新登录"
        case .timeout:
            return "请求超时，请检查网络或控制面状态"
        case .decoding(let message):
            return message
        }
    }
}

/// 控制面 HTTP 客户端：统一处理 {code,msg,data} 包装、Bearer 令牌与错误映射。
final class APIClient {
    private(set) var baseURL: URL
    var token: String?

    private let session: URLSession

    init(baseURL: URL, token: String?) {
        self.baseURL = baseURL
        self.token = token

        let configuration = URLSessionConfiguration.ephemeral
        configuration.timeoutIntervalForRequest = 20
        configuration.timeoutIntervalForResource = 30
        configuration.httpAdditionalHeaders = [
            "Accept": "application/json",
            "User-Agent": "CloudGameMac/1.0"
        ]
        self.session = URLSession(configuration: configuration)
    }

    func update(baseURL: URL, token: String?) {
        self.baseURL = baseURL
        self.token = token
    }

    /// timeout 覆盖 URLSession 的默认 20 秒；关闭窗口/退出等路径用它限制等待时间。
    func request<T: Decodable>(
        _ method: String,
        _ path: String,
        json: [String: Any]? = nil,
        timeout: TimeInterval? = nil
    ) async throws -> T {
        guard let payload = try await perform(method, path, json: json, timeout: timeout) else {
            throw APIError.decoding("响应缺少 data 字段")
        }
        do {
            return try JSONDecoder().decode(T.self, from: payload)
        } catch {
            throw APIError.decoding("响应解析失败：\(error.localizedDescription)")
        }
    }

    func requestVoid(
        _ method: String,
        _ path: String,
        json: [String: Any]? = nil,
        timeout: TimeInterval? = nil
    ) async throws {
        _ = try await perform(method, path, json: json, timeout: timeout)
    }

    /// 返回 data 字段的原始 JSON；没有 data（例如 stop 接口）时返回 nil。
    private func perform(
        _ method: String,
        _ path: String,
        json: [String: Any]?,
        timeout: TimeInterval?
    ) async throws -> Data? {
        guard let url = URL(string: path, relativeTo: baseURL)?.absoluteURL else {
            throw APIError.invalidURL
        }

        // 登录/注册本身也用 401 表示“用户名或密码错误”，不能当成令牌过期，
        // 否则用户看到的是“登录已过期”而不是服务端的中文提示。
        let isAuthEndpoint = path.hasPrefix("api/auth/")

        var request = URLRequest(url: url)
        request.httpMethod = method
        if let timeout, timeout > 0 {
            request.timeoutInterval = timeout
        }
        if let token, !token.isEmpty {
            request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization")
        }
        if let json {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            do {
                request.httpBody = try JSONSerialization.data(withJSONObject: json)
            } catch {
                throw APIError.decoding("请求参数序列化失败")
            }
        }

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            // 超时单独分类：调用方（关闭窗口/退出）要给用户明确提示，而不是“网络请求失败”。
            if let urlError = error as? URLError, urlError.code == .timedOut {
                throw APIError.timeout
            }
            throw APIError.transport("网络请求失败：\(error.localizedDescription)")
        }

        guard let http = response as? HTTPURLResponse else {
            throw APIError.transport("未收到 HTTP 响应")
        }
        if http.statusCode == 401 && !isAuthEndpoint {
            throw APIError.unauthorized
        }

        let body = try? JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])
        if let dict = body as? [String: Any] {
            let code = integer(dict["code"]) ?? (http.statusCode == 200 ? 0 : http.statusCode)
            let message = (dict["msg"] as? String) ?? (dict["message"] as? String)
            if code == 401 && !isAuthEndpoint {
                throw APIError.unauthorized
            }
            if code != 0 {
                throw APIError.server(code: code, message: message ?? "服务返回错误（code=\(code)）")
            }
            if let payload = dict["data"], !(payload is NSNull) {
                do {
                    return try JSONSerialization.data(withJSONObject: payload, options: [.fragmentsAllowed])
                } catch {
                    throw APIError.decoding("响应 data 无法序列化")
                }
            }
            return nil
        }

        guard (200..<300).contains(http.statusCode) else {
            throw APIError.server(code: http.statusCode, message: "HTTP \(http.statusCode)")
        }
        return data.isEmpty ? nil : data
    }

    private func integer(_ value: Any?) -> Int? {
        if let number = value as? NSNumber { return number.intValue }
        if let text = value as? String { return Int(text) }
        return nil
    }
}
