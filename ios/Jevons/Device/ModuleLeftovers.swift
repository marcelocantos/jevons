// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import Security

/// What modules kept in the Keychain until 2026-12-25 (host.keychain_set), which nothing can read any
/// more: deleted at the start. A Keychain item outlives even the app's removal, so nothing else ever
/// would. Foundation and Security alone, for the unit test.
enum ModuleLeftovers {
    /// The one service every module's item was under. The pad's token has its own (PadToken).
    static let service = "com.canticode.jevons.module"

    /// Every item of that service, whatever its account, and no other.
    static let query: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: service,
    ]

    /// Off the caller's thread: the Keychain can be slow.
    static func retire(macSecrets: URL?, log: @escaping (String) -> Void) {
        DispatchQueue.global(qos: .utility).async {
            #if targetEnvironment(macCatalyst)
            if let macSecrets, !retire(in: macSecrets) { log("an entry an earlier version kept is not deleted yet; tried again at the next start") }
            #else
            let status = SecItemDelete(query as CFDictionary)
            if status != errSecSuccess, status != errSecItemNotFound {
                log("entries an earlier version kept are not deleted yet (\(status)); tried again at the next start")
            }
            #endif
        }
    }

    /// The Mac app's secrets are files named service.account in one folder (MacSecrets).
    static func retire(in folder: URL) -> Bool {
        let files = (try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil)) ?? []
        var all = true
        for file in files where file.lastPathComponent.hasPrefix(service + ".") {
            do { try FileManager.default.removeItem(at: file) } catch { all = false }
        }
        return all
    }
}
