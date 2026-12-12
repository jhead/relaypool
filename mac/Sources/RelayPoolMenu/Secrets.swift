import Foundation
import Security

enum Secrets {
    private static let service = "app.relaypool.menu.backend"
    private static let accountList = "relaypool.keychainAccounts"
    private static var accounts: [String] { UserDefaults.standard.stringArray(forKey: accountList) ?? [] }
    private static func query(_ account: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service, kSecAttrAccount as String: account]
    }
    private static func allowedAccount(_ account: String) -> Bool {
        account.range(of: #"^RELAYPOOL_BACKEND_[A-Z0-9_]+$"#, options: .regularExpression) != nil
    }
    static func environment() async throws -> [String: String] {
        var result = [String: String]()
        for account in accounts where allowedAccount(account) {
            var lookup = query(account)
            lookup[kSecReturnData as String] = true
            var value: CFTypeRef?
            let status = SecItemCopyMatching(lookup as CFDictionary, &value)
            if status == errSecItemNotFound { continue }
            guard status == errSecSuccess, let data = value as? Data, let string = String(data: data, encoding: .utf8) else {
                throw LocalError.message("Unlock Keychain to start the router with your saved backend key.")
            }
            result[account] = string
        }
        return result
    }
    static func put(_ value: String, account: String) async throws {
        guard allowedAccount(account) else {
            throw LocalError.message("Use a variable beginning with RELAYPOOL_BACKEND_ for a key managed by this app.")
        }
        let attributes = query(account)
        let data = Data(value.utf8)
        var status = SecItemUpdate(attributes as CFDictionary, [kSecValueData as String: data] as CFDictionary)
        if status == errSecItemNotFound {
            var insert = attributes
            insert[kSecValueData as String] = data
            insert[kSecAttrAccessible as String] = kSecAttrAccessibleWhenUnlockedThisDeviceOnly
            status = SecItemAdd(insert as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw LocalError.message("Keychain could not save this key (\(status)).") }
        UserDefaults.standard.set(Array(Set(accounts + [account])).sorted(), forKey: accountList)
    }
}
