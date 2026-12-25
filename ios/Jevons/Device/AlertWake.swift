// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import UserNotifications

/// An alert wake's words (docs/design/wake.md, "Alert wakes"). Apple carries
/// one fixed line and an opaque ref. The notification extension asks the
/// service for the alert the ref names, over the pad's own token, and gets
/// the topic's row and the bundle's topicpush module, whose `alert` makes
/// the notification exactly as the pad's own post would. The app uses the
/// same to read a ref the extension could not, when the owner opens it.
/// Shared by the app and the extension: Foundation, UserNotifications and
/// the Luau bridge only.
enum AlertWake {
    /// The most the service's answer may be: a row and one module.
    static let maxReplyBytes = 256 << 10
    /// The extension has about 30 s in all; this leaves time to run the
    /// module and hand the notification back.
    static let fetchTimeout: TimeInterval = 20

    struct Failure: Error { let status: Int }

    private final class RefusesRedirects: NSObject, URLSessionTaskDelegate {
        func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
            completionHandler(nil)
        }
    }

    private static let session = URLSession(configuration: .ephemeral, delegate: RefusesRedirects(), delegateQueue: nil)

    /// GET /v1/pad/alert?ref=: {row, module}. Throws Failure with the HTTP
    /// status when the service refuses (404: the topic is gone).
    static func fetch(ref: String, origin: URL, token: String) async throws -> (row: [String: Any], module: String) {
        var url = origin.appendingPathComponent("v1/pad/alert")
        url.append(queryItems: [URLQueryItem(name: "ref", value: ref)])
        var request = URLRequest(url: url, timeoutInterval: fetchTimeout)
        request.setValue("ios", forHTTPHeaderField: "X-Jevons-Client")
        request.setValue(token, forHTTPHeaderField: "X-Jevons-Pad-Token")
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        guard http.statusCode == 200 else { throw Failure(status: http.statusCode) }
        guard data.count <= maxReplyBytes,
              let reply = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              let row = reply["row"] as? [String: Any], let module = reply["module"] as? String, !module.isEmpty
        else { throw URLError(.cannotParseResponse) }
        return (row, module)
    }

    /// topicpush.alert(row, "ios") in a VM of its own, with no host at all:
    /// the module is pure. nil when it fails or gives nothing.
    @MainActor
    static func spec(row: [String: Any], module: String) -> [String: Any]? {
        let vm = LuauVM(hostFunctions: []) { _, _, error in
            error.pointee = "no host in the notification extension"
            return nil
        }
        var error: NSString?
        guard vm.loadSources(["topicpush": module], entry: "topicpush", error: &error, module: nil),
              let spec = vm.callApp("alert", args: [row, "ios"], error: &error) as? [String: Any],
              let id = spec["id"] as? String, !id.isEmpty
        else { return nil }
        return spec
    }

    /// The spec's words on a notification: what host.notify would set from
    /// the same table, and its id as spec_id, which is what the app reports
    /// it showing under and what opening it says (NotificationRelay).
    static func apply(_ spec: [String: Any], to content: UNMutableNotificationContent) {
        content.title = (spec["title"] as? String) ?? ""
        content.body = (spec["body"] as? String) ?? ""
        if let subtitle = (spec["subtitle"] ?? spec["subtext"]) as? String { content.subtitle = subtitle }
        if let group = spec["group"] as? String { content.threadIdentifier = group }
        if let category = spec["category"] as? String { content.categoryIdentifier = category }
        switch spec["level"] as? String {
        case "passive": content.interruptionLevel = .passive
        case "time_sensitive": content.interruptionLevel = .timeSensitive
        default: content.interruptionLevel = .active
        }
        var info = content.userInfo
        info["spec_id"] = spec["id"]
        content.userInfo = info
    }

    /// Fetches and runs the module: the spec, or why not (for the log: a
    /// status, never the ref or any words).
    @MainActor
    static func resolve(ref: String, origin: URL, token: String) async -> (spec: [String: Any]?, why: String) {
        do {
            let (row, module) = try await fetch(ref: ref, origin: origin, token: token)
            guard let spec = spec(row: row, module: module) else { return (nil, "the bundle's module gave no notification") }
            return (spec, "")
        } catch let failure as Failure {
            return (nil, "the service answered HTTP \(failure.status)")
        } catch let error as URLError {
            return (nil, "the service was not reached (\(error.code.rawValue))")
        } catch {
            return (nil, "the service's answer was unreadable")
        }
    }
}
