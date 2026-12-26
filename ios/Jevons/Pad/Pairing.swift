// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// Pairing, kept from the pad's Luau (docs/design/secret-cards.md, "Pairing"). A pairing code and
/// the token it is traded for are this host's alone. Luau says when to pair and by which way
/// (host.pair({via}, cb, stored)) and hears only what came of it: {status = "paired", device} or
/// {status = "failed", http, reason}. It never holds, sees or passes a code or a token.
///
/// A code comes three ways, and each stays here: typed into the one secret_field this host reads
/// for it (`field`, a name the module cannot change), put in the app's launch environment by a
/// device tool on the owner's Mac, or carried by a jevons://pair link. Of the last two Luau is told
/// only that one came (app.on_pairing({via, filled = true})).
///
/// The parts that touch no view or socket are here, Foundation alone, for the unit test. Android's
/// are Pairing.java, to the same rules.
final class Pairing {
    /// The secret_field a typed code is read from, and no other.
    static let field = "pairing.code"
    static let codePath = "v1/pad/pair", tailnetPath = "v1/pad/pair/tailnet"
    static let timeout: TimeInterval = 30
    private static let maxCode = 64, maxReason = 200

    /// How a code came, or that none is needed.
    enum Via: String { case field, delivered, link, tailnet }

    private var delivered = "", linked = ""

    /// Keeps a code that came by via; false, keeping nothing, when it is not one.
    func keep(_ via: Via, _ given: String) -> Bool {
        let code = Self.tidy(given)
        if via == .link { linked = code } else { delivered = code }
        return !code.isEmpty
    }

    /// Forgets the code that came by via.
    func drop(_ via: Via) {
        if via == .link { linked = "" } else { delivered = "" }
    }

    /// The code to redeem for via, or "" when there is none. A delivered code is taken: it is
    /// tried once, and the tool delivers another. A link's stays for another tap until it is spent.
    func code(_ via: Via, typed: String?) -> String {
        switch via {
        case .field: return Self.tidy(typed ?? "")
        case .link: return linked
        case .delivered:
            defer { delivered = "" }
            return delivered
        case .tailnet: return ""
        }
    }

    /// A redeeming of code has ended: a link's code is dropped once the service has judged it.
    func ended(_ via: Via, _ code: String, _ outcome: Outcome) {
        if via == .link, linked == code, outcome.token != nil || outcome.http == 403 || outcome.http == 410 { linked = "" }
    }

    /// A code without the spaces round it; "" when it is not a line of plain characters.
    static func tidy(_ code: String) -> String {
        let code = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard code.unicodeScalars.count <= maxCode, code.unicodeScalars.allSatisfy({ (32...126).contains($0.value) }) else { return "" }
        return code
    }

    /// Whether url is a pairing link: jevons://pair, whatever follows.
    static func isLink(_ url: String) -> Bool {
        let head = "jevons://pair"
        guard url.lowercased().hasPrefix(head) else { return false }
        guard let next = url.dropFirst(head.count).first else { return true }
        return "/?#".contains(next)
    }

    /// The code a pairing link carries, or "". Its other fields are ignored: a link cannot say
    /// which service to pair with.
    static func linkCode(_ url: String) -> String {
        let query = url.prefix { $0 != "#" }.split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false)
        guard query.count == 2 else { return "" }
        var found = ""
        for part in query[1].split(separator: "&") where part.hasPrefix("code=") {
            found = part.dropFirst(5).replacingOccurrences(of: "+", with: " ").removingPercentEncoding ?? ""
        }
        return tidy(found)
    }

    /// The body to post. With no code (tailnet) the service knows the device by its node.
    static func body(code: String, pad: String, name: String) -> Data? {
        var out = ["pad": pad, "name": name]
        if !code.isEmpty { out["code"] = code }
        return try? JSONSerialization.data(withJSONObject: out)
    }

    /// What the service answered. The token leaves this value only for the Keychain.
    struct Outcome: CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
        let http: Int
        let token: String?
        let bundleHash: String
        private let id: String, name: String, reason: String

        /// No code to redeem: said without asking the service.
        static let noCode = Outcome(http: 400, reason: "There is no pairing code to use.")
        static let unreachable = Outcome(http: 0, reason: "")

        private init(http: Int, token: String? = nil, bundleHash: String = "", id: String = "", name: String = "", reason: String = "") {
            self.http = http
            self.token = token
            self.bundleHash = bundleHash
            self.id = id
            self.name = name
            self.reason = reason
        }

        /// Reads the service's answer. code is what was sent: words that hold it are not repeated, and
        /// what is repeated goes through redact (HostLog.redact), as on Android.
        init(status: Int, reply: Data, code: String, redact: (String) -> String) {
            let got = (try? JSONSerialization.jsonObject(with: reply)) as? [String: Any] ?? [:]
            let token = got["token"] as? String ?? ""
            let good = (200..<300).contains(status)
            if good, !token.isEmpty, let device = got["device"] as? [String: Any] {
                self.init(http: status, token: token, bundleHash: got["bundle_hash"] as? String ?? "",
                          id: device["id"] as? String ?? "", name: device["name"] as? String ?? "")
                return
            }
            let said = (got["problem"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let repeats = !code.isEmpty && said.contains(code) || !token.isEmpty
            self.init(http: good ? 502 : status, reason: repeats || said.count > Pairing.maxReason ? "" : redact(said))
        }

        /// What Luau hears.
        var told: [String: Any] {
            token == nil ? ["status": "failed", "http": http, "reason": reason]
                : ["status": "paired", "device": ["id": id, "name": name]]
        }

        /// Never the token, however it is printed or dumped.
        var description: String { "Pairing[\(token == nil ? "failed \(http)" : "paired")]" }
        var debugDescription: String { description }
        var customMirror: Mirror { Mirror(self, children: ["http": http]) }
    }
}
