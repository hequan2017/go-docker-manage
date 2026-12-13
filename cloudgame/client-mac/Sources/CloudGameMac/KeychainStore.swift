import Foundation
import Security

/// 控制面 JWT 的 Keychain 存储（Security.framework，generic password）。
///
/// JWT 属于登录凭据，不能放 UserDefaults（明文 plist，能读用户目录的进程都能拿到）。
/// 这里统一走系统钥匙串：启动读取、登录写入、退出删除；旧版本存在 UserDefaults 的
/// 明文令牌只在启动时做一次性迁移，读完即删除（迁移失败也不留在 UserDefaults）。
struct KeychainStore {
    /// Keychain 操作失败；errorDescription 直接展示给用户（中文）。
    enum Failure: LocalizedError {
        case malformedToken
        case status(OSStatus, String)

        var errorDescription: String? {
            switch self {
            case .malformedToken:
                return "登录令牌无法编码"
            case .status(let status, let operation):
                return "\(operation)（OSStatus \(status)）"
            }
        }
    }

    let service: String
    let account: String

    static let shared = KeychainStore(service: "com.cloudgame.client-mac", account: "jwt")

    init(service: String, account: String) {
        self.service = service
        self.account = account
    }

    /// generic password 的唯一标识：service + account。
    private var baseQuery: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
    }

    /// 读取令牌；没有条目时返回 nil（不是错误）。
    func read() throws -> String? {
        var query = baseQuery
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne

        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        switch status {
        case errSecSuccess:
            guard let data = item as? Data, let token = String(data: data, encoding: .utf8) else {
                return nil
            }
            return token.isEmpty ? nil : token
        case errSecItemNotFound:
            return nil
        default:
            throw Failure.status(status, "读取 Keychain 失败")
        }
    }

    /// 写入或更新令牌（先 update，条目不存在再 add）。
    func save(_ token: String) throws {
        guard let data = token.data(using: .utf8) else {
            throw Failure.malformedToken
        }

        let attributes: [String: Any] = [kSecValueData as String: data]
        let updateStatus = SecItemUpdate(baseQuery as CFDictionary, attributes as CFDictionary)
        switch updateStatus {
        case errSecSuccess:
            return
        case errSecItemNotFound:
            var add = baseQuery
            add[kSecValueData as String] = data
            // 首次解锁后可读；数据保护钥匙串会在锁屏期间阻止读取。
            add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
            var status = SecItemAdd(add as CFDictionary, nil)
            if status == errSecParam {
                // 个别环境（非数据保护钥匙串）不接受 kSecAttrAccessible，退回默认访问级别。
                add.removeValue(forKey: kSecAttrAccessible as String)
                status = SecItemAdd(add as CFDictionary, nil)
            }
            guard status == errSecSuccess else {
                throw Failure.status(status, "写入 Keychain 失败")
            }
        default:
            throw Failure.status(updateStatus, "更新 Keychain 失败")
        }
    }

    /// 删除令牌；条目本来就不存在时视作成功。
    func delete() throws {
        let status = SecItemDelete(baseQuery as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw Failure.status(status, "删除 Keychain 凭据失败")
        }
    }
}
