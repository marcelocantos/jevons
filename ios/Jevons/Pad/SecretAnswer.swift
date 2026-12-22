// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// An agent's secret prompt, answered from this host (docs/design/secret-cards.md). The pad's
/// Luau draws the card from the service's secret_card row; each input is a `secret_field`
/// whose text this host keeps (SecretFields) and never gives to Luau: the module hears only
/// whether a field is filled. `host.secret_answer(ask, cb)` names the card and which field holds
/// which value; the host reads its fields, posts the values to the service at
/// POST /v1/secrets/answer over the authenticated pad session (the service passes them straight
/// to T3), clears the fields once the service has them, and answers cb with {status} or
/// {problem}, never a value. Nothing here logs, stores or echoes them.
///
/// The parts that touch no view are here, Foundation alone, for the unit test.
enum SecretAnswer {
    static let path = "v1/secrets/answer"
    /// The service answers T3 before it answers here.
    static let timeout: TimeInterval = 25
    static let maxReplyBytes = 4 << 10

    struct Ask {
        let thread: String, item: String, decline: Bool
        /// Field name and the id of the secret_field that holds its value, in the card's order.
        let fields: [(name: String, field: String)]

        init(_ raw: [String: Any]) {
            thread = raw["thread_id"] as? String ?? ""
            item = raw["item_id"] as? String ?? ""
            decline = raw["decline"] as? Bool ?? false
            fields = ((raw["fields"] as? [Any]) ?? []).compactMap {
                guard let f = $0 as? [String: Any], let name = f["name"] as? String, !name.isEmpty,
                      let field = f["field"] as? String, field.hasPrefix("secrets.field.") else { return nil }
                return (name, field)
            }
        }

        /// Why it cannot be sent as asked, in the owner's words; nil when it can.
        var problem: String? {
            if thread.isEmpty || item.isEmpty { return "This request could not be read. Answer it in T3 Code." }
            if !decline && fields.isEmpty { return "This request has no fields to send." }
            return nil
        }
    }

    /// The body to post, or nil when a field is not on screen or is empty.
    static func body(_ ask: Ask, read: (String) -> String?) -> Data? {
        var out: [String: Any] = ["thread_id": ask.thread, "item_id": ask.item]
        if ask.decline {
            out["decline"] = true
        } else {
            var values: [String: String] = [:]
            for f in ask.fields {
                guard let text = read(f.field), !text.trimmingCharacters(in: .whitespaces).isEmpty else { return nil }
                values[f.name] = text
            }
            out["values"] = values
        }
        return try? JSONSerialization.data(withJSONObject: out)
    }

    /// What cb is told of the service's reply: {status} when it took the answer, otherwise
    /// {problem}. A reply that holds a value is not repeated.
    static func outcome(status code: Int, reply: Data, sent: [String]) -> [String: Any] {
        let got = (try? JSONSerialization.jsonObject(with: reply)) as? [String: Any] ?? [:]
        if code == 200, let status = got["status"] as? String, status == "saved" || status == "declined" {
            return ["status": status]
        }
        var problem = got["problem"] as? String ?? ""
        if sent.contains(where: { !$0.isEmpty && problem.contains($0) }) { problem = "" }
        if !problem.isEmpty { return ["problem": problem] }
        switch code {
        case 401: return ["problem": "This device is no longer paired."]
        case 403: return ["problem": "Chat is off for this device."]
        case 410: return ["problem": "This request is no longer waiting."]
        default: return ["problem": "It may not have been sent. Try again."]
        }
    }

    /// Whether an address an agent gave may be opened: https, with a host, and no userinfo to
    /// dress one host up as another. A backslash or a space is refused too, since browsers do
    /// not agree on where the host then ends.
    static func safeLink(_ url: String) -> Bool {
        guard url.hasPrefix("https://"),
              !url.unicodeScalars.contains(where: { $0.value <= 32 || $0 == "\\" || $0.value == 127 })
        else { return false }
        let authority = url.dropFirst(8).prefix { !"/?#".contains($0) }
        return !authority.isEmpty && !authority.contains("@") && !authority.hasPrefix(":")
    }

    /// The ids of the secret fields in a view tree, for forgetting the ones that left it.
    static func fieldIDs(in tree: Any?, into out: inout Set<String>) {
        if let node = tree as? [String: Any] {
            if node["type"] as? String == "secret_field", let id = node["id"] as? String { out.insert(id) }
            for v in node.values { fieldIDs(in: v, into: &out) }
        } else if let list = tree as? [Any] {
            for v in list { fieldIDs(in: v, into: &out) }
        }
    }
}
