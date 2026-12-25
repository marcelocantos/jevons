// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import UIKit
import UserNotifications

/// host.notify, app.on_notification, and APNs remote push registration.
/// The delegate is installed before launch finishes (AppDelegate), so a
/// notification that launches the app is not lost; ids opened before anyone
/// listens are held.
@MainActor
final class NotificationRelay: NSObject, UNUserNotificationCenterDelegate {
    static let shared = NotificationRelay()

    private var pending: [(String, [String: Any]?)] = []
    private var lastRemoteToken: String?
    /// Receives the id of each notification the owner opens, and for a
    /// button or a typed reply {id, action, text?}.
    var onOpen: ((String, [String: Any]?) -> Void)? {
        didSet {
            guard let onOpen else { return }
            let held = pending
            pending = []
            held.forEach { onOpen($0.0, $0.1) }
        }
    }
    /// Receives the hex APNs device token once registered.
    var onRemoteToken: ((String) -> Void)? {
        didSet {
            if let token = lastRemoteToken, let onRemoteToken {
                onRemoteToken(token)
            }
        }
    }

    func install() {
        UNUserNotificationCenter.current().delegate = self
    }

    /// Register silently with APNs so the daemon has this device's token
    /// without prompting at launch; alert permission is requested only when
    /// needed.
    func registerForRemoteNotifications() {
        #if !targetEnvironment(macCatalyst)
        UIApplication.shared.registerForRemoteNotifications()
        #endif
    }

    func registrationFailed() { onRegistrationFailure?() }
    var onRegistrationFailure: (() -> Void)?

    func receivedRemoteToken(_ token: String) {
        guard !token.isEmpty else { return }
        lastRemoteToken = token
        onRemoteToken?(token)
    }

    /// Asks the owner to let agent pushes appear while the app is closed
    /// The bundle calls this on the first push, never at launch.
    func allow() async -> [String: Any] {
        let center = UNUserNotificationCenter.current()
        switch await center.notificationSettings().authorizationStatus {
        case .denied:
            return Media.denied
        case .notDetermined:
            let granted = (try? await center.requestAuthorization(options: [.alert])) ?? false
            return granted ? ["granted": true] : Media.denied
        default:
            return ["granted": true]
        }
    }

    func opened(_ id: String, _ ev: [String: Any]? = nil) {
        if let onOpen {
            onOpen(id, ev)
        } else {
            pending.append((id, ev))
        }
    }

    // MARK: Notifications by full spec

    /// host.notification_categories({{id, actions = {{id, title, input?,
    /// destructive?, foreground?}}}}): iOS shows only the buttons of a
    /// category registered ahead of time. The system keeps them across
    /// launches, so a push can name one while the app is not running.
    func register(categories: [[String: Any]]) {
        var made: Set<UNNotificationCategory> = []
        for c in categories {
            guard let id = c["id"] as? String, !id.isEmpty else { continue }
            let actions = PadValue.list(c["actions"]).compactMap { raw -> UNNotificationAction? in
                guard let a = raw as? [String: Any], let aid = a["id"] as? String, !aid.isEmpty else { return nil }
                let title = (a["title"] as? String) ?? aid
                var options: UNNotificationActionOptions = []
                if PadValue.bool(a["destructive"]) { options.insert(.destructive) }
                if PadValue.bool(a["foreground"]) { options.insert(.foreground) }
                if PadValue.bool(a["auth"]) { options.insert(.authenticationRequired) }
                if let input = a["input"], !(input is NSNull), (input as? NSNumber)?.boolValue != false {
                    return UNTextInputNotificationAction(identifier: aid, title: title, options: options,
                                                         textInputButtonTitle: title,
                                                         textInputPlaceholder: (input as? String) ?? "")
                }
                return UNNotificationAction(identifier: aid, title: title, options: options)
            }
            made.insert(UNNotificationCategory(identifier: id, actions: actions, intentIdentifiers: []))
        }
        UNUserNotificationCenter.current().setNotificationCategories(made)
    }

    /// The category for a spec: the one it names, or one made from its own
    /// actions and registered beside those already there.
    private func category(for spec: [String: Any], id: String) async -> String? {
        if let named = spec["category"] as? String { return named }
        let actions = PadValue.list(spec["actions"])
        guard !actions.isEmpty else { return nil }
        let center = UNUserNotificationCenter.current()
        let existing = await center.notificationCategories()
        let name = "spec." + id
        var all = existing.filter { $0.identifier != name }.map { c -> [String: Any] in
            ["id": c.identifier, "actions": c.actions.map { a -> [String: Any] in
                var m: [String: Any] = ["id": a.identifier, "title": a.title,
                                        "destructive": a.options.contains(.destructive),
                                        "foreground": a.options.contains(.foreground)]
                if let t = a as? UNTextInputNotificationAction { m["input"] = t.textInputPlaceholder }
                return m
            }]
        }
        all.append(["id": name, "actions": actions])
        register(categories: all)
        return name
    }

    /// host.notify(spec): {id, title, body, subtitle?, actions?, category?,
    /// group?, level?, silent?, badge?, at?, image?}. The same
    /// table a push carries. {ok = true}, or {error}.
    func post(_ spec: [String: Any]) async -> [String: Any] {
        posting += 1
        defer { posting -= 1 }
        return await place(spec)
    }

    /// Posts under way. A background wake finishes only after they land (idle()).
    private var posting = 0

    /// Returns once no post is under way, or after two seconds.
    func idle() async {
        for _ in 0..<20 where posting > 0 {
            try? await Task.sleep(for: .milliseconds(100))
        }
    }

    private func place(_ spec: [String: Any]) async -> [String: Any] {
        guard let id = spec["id"] as? String, !id.isEmpty else { return ["error": "notify needs an id"] }
        let center = UNUserNotificationCenter.current()
        switch await center.notificationSettings().authorizationStatus {
        case .denied:
            return Media.denied
        case .notDetermined:
            let granted = (try? await center.requestAuthorization(options: [.alert, .badge])) ?? false
            if !granted { return Media.denied }
        default:
            break
        }
        let content = UNMutableNotificationContent()
        content.title = (spec["title"] as? String) ?? ""
        content.body = (spec["body"] as? String) ?? ""
        if let subtitle = (spec["subtitle"] ?? spec["subtext"]) as? String { content.subtitle = subtitle }
        if let group = spec["group"] as? String { content.threadIdentifier = group }
        if let badge = PadValue.num(spec["badge"]) { content.badge = NSNumber(value: Int(badge)) }
        switch spec["level"] as? String {
        case "passive": content.interruptionLevel = .passive
        case "time_sensitive": content.interruptionLevel = .timeSensitive
        default: content.interruptionLevel = .active
        }
        if let category = await category(for: spec, id: id) { content.categoryIdentifier = category }
        content.userInfo = ["spec_id": id]
        if let image = spec["image"] as? [String: Any], let m = try? Media.decode(image),
           let url = try? HostFiles.create(named: Media.filename(m.filename, mime: m.mime)),
           (try? m.data.write(to: url)) != nil,
           let attachment = try? UNNotificationAttachment(identifier: "image", url: url) {
            content.attachments = [attachment]
        }
        var trigger: UNNotificationTrigger?
        if let at = PadValue.num(spec["at"]) {
            trigger = UNTimeIntervalNotificationTrigger(timeInterval: max(1, at - Date().timeIntervalSince1970), repeats: false)
        }
        // An alert wake the extension showed for this same alert is under Apple's id: this post
        // takes its place, so the owner sees one.
        let delivered = await center.deliveredNotifications()
        let shownByWake = delivered
            .filter { $0.request.identifier != id && Self.specID($0) == id }
            .map(\.request.identifier)
        // The same words already showing: update in place without presenting again. An alert
        // alerts once for what it says (Android: setOnlyAlertOnce).
        if delivered.contains(where: {
            ($0.request.identifier == id || Self.specID($0) == id)
                && $0.request.content.title == content.title && $0.request.content.body == content.body
        }) {
            content.interruptionLevel = .passive
        }
        if !shownByWake.isEmpty { center.removeDeliveredNotifications(withIdentifiers: shownByWake) }
        do {
            try await center.add(UNNotificationRequest(identifier: id, content: content, trigger: trigger))
            return trigger == nil ? ["ok": true] : ["ok": true, "scheduled": true]
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    /// The id a notification is the bundle's under: the spec id it carries
    /// (an alert wake the extension filled in, docs/design/wake.md), else its
    /// own.
    nonisolated static func specID(_ n: UNNotification) -> String {
        if let spec = n.request.content.userInfo["spec_id"] as? String, !spec.isEmpty { return spec }
        return n.request.identifier
    }

    /// host.cancel_notification(id): takes it down, and forgets it if it
    /// was still to come. An alert wake shown under Apple's id for this
    /// spec id comes down too.
    func cancel(_ id: String) {
        let center = UNUserNotificationCenter.current()
        center.removeDeliveredNotifications(withIdentifiers: [id])
        center.removePendingNotificationRequests(withIdentifiers: [id])
        Task {
            let shownByWake = await center.deliveredNotifications()
                .filter { $0.request.identifier != id && Self.specID($0) == id }
                .map(\.request.identifier)
            if !shownByWake.isEmpty { center.removeDeliveredNotifications(withIdentifiers: shownByWake) }
        }
    }

    /// host.notifications(cb): what is showing now.
    func showing() async -> [[String: Any]] {
        await UNUserNotificationCenter.current().deliveredNotifications().map { n in
            let c = n.request.content
            var m: [String: Any] = ["id": Self.specID(n), "title": c.title, "body": c.body]
            if !c.threadIdentifier.isEmpty { m["group"] = c.threadIdentifier }
            if !c.categoryIdentifier.isEmpty { m["category"] = c.categoryIdentifier }
            return m
        }
    }

    /// Shown while the app is in front too: a module may notify about
    /// something off screen (a sheet, another document).
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        // Nothing of this app's alerts over an approval's words (StepUp.showing).
        completionHandler(StepUp.showing ? [.list] : [.banner, .list])
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                            withCompletionHandler completionHandler: @escaping () -> Void) {
        let content = response.notification.request.content
        let id: String
        if let spec = content.userInfo["spec_id"] as? String, !spec.isEmpty {
            // A push that carried a spec: the id the daemon gave it.
            id = spec
        } else {
            id = response.notification.request.identifier
        }
        let action = response.actionIdentifier
        let open = action == UNNotificationDefaultActionIdentifier
        let text = (response as? UNTextInputNotificationResponse)?.userText
        // An alert wake the extension could not fill in still has only its ref: read it now,
        // so opening it opens that topic.
        let ref = content.userInfo["spec_id"] == nil ? WakeHint.alertRef(content.userInfo) : nil
        Task { @MainActor in
            var id = id
            if let ref {
                // Not read: the chat still opens (the bundle opens it for any notification), on
                // whatever it shows.
                id = ref
                if let token = PadToken.load(),
                   case let (spec?, _) = await AlertWake.resolve(ref: ref, origin: DaemonClient.origin, token: token),
                   let specID = spec["id"] as? String {
                    id = specID
                } else {
                    HostLog.w("wake", "an alert opened before its words were read, and they still cannot be")
                }
            }
            if open {
                self.opened(id)
            } else if action != UNNotificationDismissActionIdentifier {
                var ev: [String: Any] = ["id": id, "action": action]
                if let text { ev["text"] = text }
                self.opened(id, ev)
            }
            completionHandler()
        }
    }
}
