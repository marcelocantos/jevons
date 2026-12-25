// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import os
import Security
import UserNotifications

/// The notification extension (docs/design/wake.md, "Alert wakes"). iOS runs
/// it for every alert wake, even when the app was swiped away. It turns the
/// fixed line Apple carried into the alert's own words, fetched from the
/// service with the pad's token. When it cannot (not paired, the service not
/// reached in time, the topic gone), the fixed line shows: never nothing.
///
/// It keeps nothing. The token is the app's own Keychain item, read through
/// the access group the app's items are in (JevonsNotify.entitlements).
final class NotificationService: UNNotificationServiceExtension {
    private static let log = Logger(subsystem: "com.canticode.jevons", category: "notify")

    private let lock = NSLock()
    private var handler: ((UNNotificationContent) -> Void)?
    private var content = UNMutableNotificationContent()
    private var work: Task<Void, Never>?

    override func didReceive(_ request: UNNotificationRequest, withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void) {
        let content = (request.content.mutableCopy() as? UNMutableNotificationContent) ?? UNMutableNotificationContent()
        lock.withLock {
            self.content = content
            handler = contentHandler
        }
        guard let ref = WakeHint.alertRef(request.content.userInfo) else {
            Self.log.error("an alert that is not an alert wake: shown as it came")
            finish()
            return
        }
        guard let origin = Self.origin, let token = Self.padToken() else {
            Self.log.error("not paired, or no service address: the fixed line shows")
            finish()
            return
        }
        work = Task { @MainActor [weak self] in
            let (spec, why) = await AlertWake.resolve(ref: ref, origin: origin, token: token)
            guard let self else { return }
            if let spec, !Task.isCancelled {
                self.lock.withLock { AlertWake.apply(spec, to: self.content) }
                await Self.retire(spec["id"] as? String)
                Self.log.info("alert words shown")
            } else if spec == nil {
                Self.log.error("alert words unavailable, the fixed line shows: \(why, privacy: .public)")
            }
            self.finish()
        }
    }

    /// iOS is about to give up on the extension: what is there now shows.
    override func serviceExtensionTimeWillExpire() {
        work?.cancel()
        Self.log.error("alert words not fetched in time: the fixed line shows")
        finish()
    }

    private func finish() {
        let (deliver, content) = lock.withLock { () -> (((UNNotificationContent) -> Void)?, UNNotificationContent) in
            defer { handler = nil }
            return (handler, self.content)
        }
        deliver?(content)
    }

    /// The app's own post of the same alert, if it made one while it ran in
    /// the background: this one replaces it, so the owner sees one.
    private static func retire(_ id: String?) async {
        guard let id, !id.isEmpty else { return }
        let center = UNUserNotificationCenter.current()
        let same = await center.deliveredNotifications()
            .filter { $0.request.identifier == id }
            .map(\.request.identifier)
        if !same.isEmpty { center.removeDeliveredNotifications(withIdentifiers: same) }
    }

    private static let origin: URL? = {
        guard let value = Bundle.main.object(forInfoDictionaryKey: "JevonsOrigin") as? String,
              let url = URL(string: value), url.host != nil else { return nil }
        #if targetEnvironment(simulator) && JEVONS_SIM_LAB
        // The simulator lab's service is plain HTTP on loopback.
        guard url.scheme == "https" || url.scheme == "http" && url.host == "127.0.0.1" else { return nil }
        #else
        guard url.scheme == "https" else { return nil }
        #endif
        return url
    }()

    /// The pad's token: the app's Keychain item (PadToken), in the app's
    /// access group, which is this extension's only one.
    private static func padToken() -> String? {
        guard let group = Bundle.main.object(forInfoDictionaryKey: "JevonsKeychainGroup") as? String, !group.isEmpty else { return nil }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: "com.canticode.jevons.pad-token",
            kSecAttrAccount as String: "daemon",
            kSecAttrAccessGroup as String: group,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var out: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &out)
        guard status == errSecSuccess, let data = out as? Data,
              let token = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines), !token.isEmpty
        else {
            log.error("pad token unreadable (Keychain status \(status, privacy: .public))")
            return nil
        }
        return token
    }
}
