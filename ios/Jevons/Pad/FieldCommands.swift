// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Combine

/// Focus commands for the text fields in the view tree (host.field).
/// SwiftUI text fields take focus and give it up; selection and inserting
/// at the caret are not built on iOS yet.
///
/// A module moves focus neither onto a secret_field nor off one, nor anywhere while one has the
/// keyboard (docs/design/secret-cards.md, as Android's PadViews.fieldCommand).
@MainActor
final class FieldCommands: ObservableObject {
    static let shared = FieldCommands()

    struct Request: Equatable {
        var id: String
        var focus: Bool
        var token: Int
    }

    /// What was asked and has not happened yet. It is dropped once the field
    /// has done it, so a field that is enabled or built again afterwards
    /// does not do it twice.
    private(set) var request: Request?
    /// Says that `request` was set, after it is: a field that hears of it
    /// can take it at once.
    let asked = PassthroughSubject<Request, Never>()
    /// The field that has the keyboard, as the view tree last said.
    var focused: String?
    /// The secret_field ids in the tree now drawn (SecretFields).
    var secretFields: Set<String> = [] {
        didSet { if let id = secretFocused, !secretFields.contains(id) { secretFocused = nil } }
    }
    /// The secret_field that has the keyboard, as the view tree last said. Views follow it: no
    /// other text field takes the keyboard while it is set (`keepsKeyboard`).
    @Published private(set) var secretFocused: String?
    private var token = 0

    /// A secret field took the keyboard or gave it up. A request still waiting when the owner
    /// takes one up is over: it must not move the keyboard when its field is ready.
    func secret(_ id: String, focused now: Bool) {
        if now {
            secretFocused = id
            request = nil
        } else if secretFocused == id {
            secretFocused = nil
        }
    }

    /// Whether a secret field has the keyboard, which no other text field may take by any key or
    /// focus move: Tab, Shift+Tab, the arrows, the system's focus engine. The fields are then
    /// not enabled, so there is nowhere for them to go (Android's SecretEditText.focusSearch is
    /// the same rule: a key goes to the card's secret fields or nowhere). A touch on one still
    /// works, through `ownerTouched`.
    var keepsKeyboard: Bool { secretFocused != nil }

    /// Whether a module may be given a hardware key (HostSurface.key): not while a secret field
    /// has the keyboard. A host with a key that types nothing could pass it, as Android's
    /// SecretKeys.typesNothing does, but UIKit gives a keyboard press with a `key` only for
    /// keys that type or move, so none is passed.
    var moduleMayHaveKey: Bool { !keepsKeyboard }

    /// The owner touched another text field while a secret field had the keyboard: it is theirs
    /// to give up, so the field takes it once it is enabled again.
    func ownerTouched(_ id: String) {
        touched = true
        secretFocused = nil
        token += 1
        let next = Request(id: id, focus: true, token: token)
        request = next
        asked.send(next)
    }

    /// Set when the owner has touched a text field to take the keyboard from a secret field, until
    /// that field takes it (SecretKeyboard).
    private var touched = false
    func consumeOwnerTouch() -> Bool {
        defer { touched = false }
        return touched
    }

    /// {focused}, or nil for a secret field and for a command this host cannot run.
    func run(_ id: String, _ command: [String: Any]) -> Any? {
        if secretFields.contains(id) { return nil }
        switch command["command"] as? String {
        case "focus", "blur":
            if secretFocused != nil { break }
            token += 1
            let next = Request(id: id, focus: command["command"] as? String == "focus", token: token)
            request = next
            asked.send(next)
        case nil:
            break
        default:
            return ["error": "unavailable", "focused": focused == id]
        }
        return ["focused": focused == id]
    }

    /// The field did what this request asked; a later request stands.
    func done(_ request: Request) {
        if self.request == request { self.request = nil }
    }
}
