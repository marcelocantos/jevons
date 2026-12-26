// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI

/// What the owner typed into each secret_field, kept here and nowhere else (SecretAnswer): not
/// in the view tree, not in TypedText, never handed to Luau. A field that leaves the tree is
/// forgotten (sweep), and the fields of a card the service took are cleared.
@MainActor
final class SecretFields {
    static let shared = SecretFields()
    private var text: [String: String] = [:]
    private var filled: [String: Bool] = [:]
    /// The secret_field ids in the tree now drawn.
    private(set) var present: Set<String> = []

    /// Whether a secret field is on screen: view capture refuses while one is.
    var onScreen: Bool { !present.isEmpty }

    /// The field's text, for the field itself; `report` tells the module when it becomes
    /// filled or empty, and nothing more.
    func binding(_ id: String, report: @escaping (Bool) -> Void) -> Binding<String> {
        Binding(get: { [weak self] in self?.text[id] ?? "" }, set: { [weak self] value in
            guard let self else { return }
            self.text[id] = value
            let now = !value.trimmingCharacters(in: .whitespaces).isEmpty
            if self.filled[id] != now {
                self.filled[id] = now
                report(now)
            }
        })
    }

    /// Forgets every field not in the tree just drawn.
    func sweep(_ tree: Any?) {
        var ids = Set<String>()
        SecretAnswer.fieldIDs(in: tree, into: &ids)
        present = ids
        if !ids.isEmpty { SecretKeyboard.shared.start() }
        FieldCommands.shared.secretFields = ids
        SecretShots.shared.fields(!ids.isEmpty)
        for id in Array(text.keys) where !ids.contains(id) {
            text[id] = nil
            filled[id] = nil
        }
    }

    private func clear(_ ids: [String]) {
        for id in ids {
            text[id] = nil
            filled[id] = nil
        }
    }

    /// The typed pairing code, while its field is on screen (Pairing). For the host alone.
    var pairingCode: String? { present.contains(Pairing.field) ? text[Pairing.field] : nil }

    /// The code is spent.
    func clearPairing() { clear([Pairing.field]) }

    #if JEVONS_MAC_LAB
    /// The lab's owner types the code: into the field, as a person does, never through the module.
    func labType(_ code: String) { text[Pairing.field] = code }
    #endif

    /// host.secret_answer: reads the card's fields, posts them, clears them once the service
    /// took them, and answers {status} or {problem}.
    func answer(_ raw: [String: Any]) async -> [String: Any] {
        let ask = SecretAnswer.Ask(raw)
        if let problem = ask.problem { return ["problem": problem] }
        var sent: [String] = []
        guard let body = SecretAnswer.body(ask, read: { id in
            guard self.present.contains(id), let t = self.text[id] else { return nil }
            sent.append(t)
            return t
        }) else { return ["problem": "Fill in every field first."] }
        let result: [String: Any]
        do {
            let (status, reply) = try await DaemonClient(PadToken.load()).secretAnswer(body)
            result = SecretAnswer.outcome(status: status, reply: reply, sent: sent)
        } catch {
            result = ["problem": "Couldn't reach the Mac. Check the connection and try again."]
        }
        if result["status"] != nil { clear(ask.fields.map(\.field)) }
        return result
    }
}
