// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import Security

/// Where the Mac app keeps what the iPad keeps in its Keychain.
/// The Mac app is signed with a Developer ID and no provisioning profile,
/// so it has no keychain entitlement, and Mac Catalyst always uses the
/// keychain that needs one (it ignores kSecUseDataProtectionKeychain):
/// every write was refused, and a pairing lasted until the app quit. On
/// the Mac each item is a file only the owner can read, beside the app's
/// support files.
enum MacSecrets {
    private static var folder: URL? {
        FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first?
            .appendingPathComponent("com.canticode.jevons/secrets", isDirectory: true)
    }

    private static func file(_ service: String, _ account: String) -> URL? {
        guard !account.contains("/"), !account.contains("\0") else { return nil }
        return folder?.appendingPathComponent("\(service).\(account)")
    }

    static func load(service: String, account: String) -> String? {
        guard let url = file(service, account),
              let s = try? String(contentsOf: url, encoding: .utf8), !s.isEmpty else { return nil }
        return s
    }

    @discardableResult
    static func save(service: String, account: String, _ value: String?) -> Bool {
        guard let dir = folder, let url = file(service, account) else { return false }
        guard let value, !value.isEmpty else {
            try? FileManager.default.removeItem(at: url)
            return true
        }
        do {
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true,
                                                    attributes: [.posixPermissions: 0o700])
            try Data(value.utf8).write(to: url, options: .atomic)
            try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
            return true
        } catch {
            return false
        }
    }
}

/// Generic-password Keychain items for this app, by service. Values are
/// never logged.
private enum KeychainItem {
    static func load(service: String, account: String) -> String? {
        #if targetEnvironment(macCatalyst)
        let value = MacSecrets.load(service: service, account: account)
        HostLog.secret(value)
        return value
        #else
        let q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess,
              let data = out as? Data, let s = String(data: data, encoding: .utf8), !s.isEmpty
        else { return nil }
        HostLog.secret(s)
        return s
        #endif
    }

    /// Saves a value, or removes it when nil or empty. Returns false when
    /// the Keychain refused to store it (an unsigned simulator build has
    /// no Keychain access).
    @discardableResult
    static func save(service: String, account: String, _ value: String?) -> Bool {
        #if targetEnvironment(macCatalyst)
        HostLog.secret(value)
        return MacSecrets.save(service: service, account: account, value)
        #else
        let base: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        SecItemDelete(base as CFDictionary)
        guard let value, !value.isEmpty else { return true }
        HostLog.secret(value)
        var add = base
        add[kSecValueData as String] = Data(value.utf8)
        add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
        return SecItemAdd(add as CFDictionary, nil) == errSecSuccess
        #endif
    }
}

/// This pad's device token from `jevons pad pair`, sent as
/// `X-Jevons-Pad-Token` on every daemon call.
/// The pairing screen is a module's; it hands the token to the kernel
/// (host.set_pad_token), which keeps it here so the kernel's own calls
/// carry it before any module has loaded.
enum PadToken {
    static let header = "X-Jevons-Pad-Token"
    private static let service = "com.canticode.jevons.pad-token"
    private static let account = "daemon"

    private static let queue = DispatchQueue(label: "com.canticode.jevons.pad-token", qos: .userInitiated)
    private static let lock = NSLock()
    /// What was asked to be stored and the Keychain has not confirmed (.some(nil) is a removal),
    /// and the token when the Keychain refused it, so a pairing still lasts until the app quits
    /// rather than vanishing at once.
    private static var held: String??

    private static func locked<T>(_ body: () -> T) -> T {
        lock.lock()
        defer { lock.unlock() }
        return body()
    }

    static func load() -> String? {
        if let pending = locked({ held }) { return pending }
        return KeychainItem.load(service: service, account: account)
    }

    private static func tidy(_ token: String?) -> String? { token?.trimmingCharacters(in: .whitespacesAndNewlines) }

    /// Saves (nil: removes) the token and waits for the Keychain. Returns false when it is kept
    /// for this session only. Never inside a Luau handler: the Keychain can take as long as the
    /// handler has (🎯T1461), so a handler uses saveLater.
    @discardableResult
    static func save(_ token: String?) -> Bool {
        let t = tidy(token)
        locked { held = .some(t) }
        let stored = KeychainItem.save(service: service, account: account, t)
        locked { if held == .some(t) { held = stored ? nil : .some(t) } }
        return stored
    }

    /// Takes the token now, so every reader sees it at once, and writes it to the Keychain on its
    /// own queue. `done` (on the main actor) gets false when the Keychain refused it.
    static func saveLater(_ token: String?, done: @escaping @MainActor (Bool) -> Void) {
        let t = tidy(token)
        locked { held = .some(t) }
        queue.async {
            let stored = KeychainItem.save(service: service, account: account, t)
            locked { if held == .some(t) { held = stored ? nil : .some(t) } }
            Task { @MainActor in done(stored) }
        }
    }
}

/// Keychain items modules name for themselves (host.keychain_get/set/
/// delete). One service for all of them, so no module name reaches an
/// item the kernel keeps (PadToken).
enum ModuleKeychain {
    private static let service = "com.canticode.jevons.module"

    static func load(_ name: String) -> String? { KeychainItem.load(service: service, account: name) }
    @discardableResult
    static func save(_ name: String, _ value: String?) -> Bool { KeychainItem.save(service: service, account: name, value) }

    /// One queue for every module item, so a module's writes land in the order it asked and a
    /// slow Keychain never holds a Luau handler (🎯T1461).
    static let queue = DispatchQueue(label: "com.canticode.jevons.module-keychain", qos: .userInitiated)
}
