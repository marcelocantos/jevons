// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import os

/// The one logger on iOS, as HostLog.java is on Android (🎯T1483). Every line the app chooses to
/// emit, native or a module's host.log, goes through here and nowhere else: it is redacted, written
/// to the unified log and to stderr (where NSLog wrote, and the Mac labs read), and added to pad_log in the device replica, so it reaches the Mac the way
/// the pad's other facts do. The gate refuses a direct NSLog, os_log or print anywhere else in the
/// app. Before the replica opens, lines wait here, bounded; what the bound turns away is counted
/// and the count is the next line written.
enum HostLog {
    static let debug = "debug", info = "info", warn = "warn", error = "error"
    static let redacted = "[redacted]"
    /// A value shorter than this is not treated as a secret: it would blank ordinary words.
    static let minSecret = 8
    /// Lines held while no replica is open (start-up, before pairing): the oldest go first.
    static let waitingLimit = 2000

    private static let lock = NSLock()
    private static var secrets = Set<String>()
    private static var waiting: [String] = []
    private static var dropped = 0
    private static var sink: (([String]) -> Void)?
    private static let system = Logger(subsystem: "com.canticode.jevons", category: "host")

    static func i(_ tag: String, _ message: String, _ fields: [String: Any]? = nil) {
        write(info, tag, message, fields)
    }
    static func w(_ tag: String, _ message: String, _ fields: [String: Any]? = nil) {
        write(warn, tag, message, fields)
    }
    static func e(_ tag: String, _ message: String, _ fields: [String: Any]? = nil) {
        write(error, tag, message, fields)
    }

    /// host.log(...): a module's line, at level info with tag "module".
    static func module(_ args: [Any]) {
        let text = args.map { value -> String in
            if value is NSNull { return "nil" }
            if value is [String: Any] || value is [Any],
               let data = try? JSONSerialization.data(withJSONObject: redactValue(value), options: [.sortedKeys]) {
                return String(decoding: data, as: UTF8.self)
            }
            return String(describing: value)
        }.joined(separator: " ")
        write(info, "module", text, nil)
    }

    /// Where lines go once the device replica is open: called on the main actor's queue, in the
    /// order they were written. The lines that waited go first.
    static func attach(_ deliver: @escaping ([String]) -> Void) {
        let held: [String] = locked {
            sink = deliver
            defer { waiting.removeAll(); dropped = 0 }
            return dropCount() + waiting
        }
        if !held.isEmpty { DispatchQueue.main.async { deliver(held) } }
    }
    /// The replica could not take these lines: they are counted, and the count is written next.
    static func unwritten(_ count: Int) {
        locked { dropped += count }
    }

    /// A value that must never leave the device in a log line: the pad token and what is kept in
    /// the Keychain. Lines are searched for each before they are written.
    static func secret(_ value: String?) {
        guard let value, value.count >= minSecret else { return }
        _ = locked { secrets.insert(value) }
    }
    /// The private path segment of the service address: blanked wherever it appears.
    static func secretURL(_ url: URL) {
        let first = url.pathComponents.dropFirst().first ?? ""
        if !publicSegments.contains(first) { secret(first) }
    }

    static let publicSegments: Set<String> = ["v1", "pad", "pair", "mcp", "healthz", "debug"]
    /// Field names whose text value is a credential, whatever it looks like.
    static let secretFields: Set<String> = ["token", "pad_token", "daemon_token", "authorization",
                                            "password", "secret", "pairing_code"]
    private static let padToken = try! NSRegularExpression(pattern: "opd_[A-Za-z0-9_-]{16,}")
    private static let bearer = try! NSRegularExpression(pattern: "(?i)\\b(bearer)\\s+[A-Za-z0-9._~+/=-]{8,}")
    private static let urlSegment = try! NSRegularExpression(
        pattern: "([A-Za-z][A-Za-z0-9+.-]*://[^/\\s\"'<>]+/+)([^/?#\\s\"'<>]+)")

    /// The one redaction pass, the same as Android's: registered secrets, pad tokens, bearer
    /// credentials and the private path segment of any URL.
    static func redact(_ input: String) -> String {
        var text = input
        for secret in locked({ secrets }) where text.contains(secret) {
            text = text.replacingOccurrences(of: secret, with: redacted)
        }
        if text.contains("opd_") {
            text = padToken.stringByReplacingMatches(
                in: text, range: NSRange(text.startIndex..., in: text), withTemplate: "opd_" + redacted)
        }
        text = bearer.stringByReplacingMatches(
            in: text, range: NSRange(text.startIndex..., in: text), withTemplate: "$1 " + redacted)
        if text.contains("://") {
            let ns = text as NSString
            var out = ""
            var from = 0
            for m in urlSegment.matches(in: text, range: NSRange(location: 0, length: ns.length)) {
                let segment = ns.substring(with: m.range(at: 2))
                out += ns.substring(with: NSRange(location: from, length: m.range.location - from))
                out += publicSegments.contains(segment) || segment == redacted
                    ? ns.substring(with: m.range) : ns.substring(with: m.range(at: 1)) + redacted
                from = m.range.location + m.range.length
            }
            text = out + ns.substring(from: from)
        }
        return text
    }

    /// redact over a value: strings redacted, credential fields blanked, tables and lists walked.
    static func redactValue(_ value: Any) -> Any {
        switch value {
        case let s as String:
            return redact(s)
        case let table as [String: Any]:
            var out: [String: Any] = [:]
            for (k, v) in table {
                let key = redact(k)
                if let s = v as? String, !s.isEmpty, secretFields.contains(key.lowercased()) {
                    out[key] = redacted
                } else {
                    out[key] = redactValue(v)
                }
            }
            return out
        case let list as [Any]:
            return list.map(redactValue)
        default:
            return value
        }
    }

    /// The pad_log line for one entry: {t, level, tag, message, fields?}, as Android writes it.
    static func line(_ level: String, _ tag: String, _ message: String, _ fields: [String: Any]?,
                     at t: Int64 = Int64(Date().timeIntervalSince1970 * 1000), redacting: Bool = true) -> String {
        var row: [String: Any] = ["t": t, "level": level, "tag": redacting ? redact(tag) : tag,
                                  "message": redacting ? redact(message) : message]
        if let fields, !fields.isEmpty, JSONSerialization.isValidJSONObject(fields) {
            row["fields"] = redacting ? redactValue(fields) : fields
        }
        guard let data = try? JSONSerialization.data(withJSONObject: row, options: [.sortedKeys]) else {
            return "{\"level\":\"warn\",\"tag\":\"host_log\",\"message\":\"a line that is not JSON was left out\"}"
        }
        return String(decoding: data, as: UTF8.self)
    }

    private static func write(_ level: String, _ tag: String, _ message: String, _ fields: [String: Any]?) {
        let entry = line(level, tag, message, fields)
        let shown = redact(tag) + ": " + redact(message)
        switch level {
        case warn: system.warning("\(shown, privacy: .public)")
        case error: system.error("\(shown, privacy: .public)")
        default: system.info("\(shown, privacy: .public)")
        }
        FileHandle.standardError.write(Data((shown + "\n").utf8))
        let (deliver, lines): ((([String]) -> Void)?, [String]) = locked {
            guard let sink else {
                // The count of what the bound turns away waits too, and leads what is delivered.
                waiting.append(entry)
                if waiting.count > waitingLimit {
                    let over = waiting.count - waitingLimit
                    waiting.removeFirst(over)
                    dropped += over
                }
                return (nil, [])
            }
            defer { dropped = 0 }
            return (sink, dropCount() + [entry])
        }
        if let deliver { DispatchQueue.main.async { deliver(lines) } }
    }

    /// The line that says how many were lost, if any. Called holding the lock, so built without
    /// redact, which takes it; the count holds no secret.
    private static func dropCount() -> [String] {
        dropped > 0 ? [line(warn, "host_log", "\(dropped) earlier lines could not be kept", nil, redacting: false)] : []
    }

    private static func locked<T>(_ body: () -> T) -> T {
        lock.lock()
        defer { lock.unlock() }
        return body()
    }
}
