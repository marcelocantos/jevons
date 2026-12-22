// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// FieldCommands (docs/design/secret-cards.md): a module moves focus neither onto a secret field
// nor off one, nor anywhere while one has the keyboard.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let secret = "secrets.field.t/i.1", other = "secrets.field.t/i.2"

@MainActor func run() {
    let fields = FieldCommands()
    var heard: [FieldCommands.Request] = []
    let listening = fields.asked.sink { heard.append($0) }
    defer { listening.cancel() }
    fields.secretFields = [secret, other]

    // With no secret field taken up, the message box is the module's to focus and blur.
    _ = fields.run("chat.draft", ["command": "focus"])
    check("focus is asked for", heard.last?.focus == true && fields.request?.id == "chat.draft")
    _ = fields.run("chat.draft", ["command": "blur"])
    check("blur is asked for", heard.last?.focus == false)

    // Never onto or off a secret field.
    heard = []
    for command in ["focus", "blur", "insert"] {
        check("\(command) on a secret field answers nothing", fields.run(secret, ["command": command]) == nil)
    }
    check("nothing is asked of a secret field", heard.isEmpty)

    // A request still waiting when the owner takes a secret field up is over.
    _ = fields.run("chat.draft", ["command": "focus"])
    fields.secret(secret, focused: true)
    check("a waiting request is dropped", fields.request == nil)

    // Nor anywhere while one has the keyboard.
    heard = []
    _ = fields.run("chat.draft", ["command": "focus"])
    _ = fields.run("chat.draft", ["command": "blur"])
    check("nothing is asked while a secret field has the keyboard", heard.isEmpty && fields.request == nil)

    // Another field giving the keyboard up late does not release it.
    fields.secret(other, focused: false)
    _ = fields.run("chat.draft", ["command": "blur"])
    check("still held by the first", heard.isEmpty)

    fields.secret(secret, focused: false)
    _ = fields.run("chat.draft", ["command": "blur"])
    check("asked again once it is given up", heard.count == 1)

    // No module is given a hardware key while a secret field has the keyboard (HostSurface.key).
    check("a module may have keys while none is taken up", fields.moduleMayHaveKey && !fields.keepsKeyboard)
    fields.secret(secret, focused: true)
    check("no module has a key while a secret field has the keyboard", !fields.moduleMayHaveKey && fields.keepsKeyboard)
    fields.secret(secret, focused: false)
    check("a module has keys again once it is given up", fields.moduleMayHaveKey)

    // The owner's touch on another field lets it take the keyboard, once.
    fields.secret(secret, focused: true)
    heard = []
    fields.ownerTouched("chat.draft")
    check("a touch frees the keyboard for the field touched", !fields.keepsKeyboard && heard.last?.id == "chat.draft" && heard.last?.focus == true)
    check("the touch is counted once", fields.consumeOwnerTouch() && !fields.consumeOwnerTouch())
    fields.done(heard[0])

    // A field that left the tree holds nothing, whatever it last said.
    fields.secret(secret, focused: true)
    fields.secretFields = []
    heard = []
    _ = fields.run("chat.draft", ["command": "focus"])
    check("a field gone from the tree holds nothing", heard.count == 1)
}

MainActor.assumeIsolated { run() }
if !failures.isEmpty {
    for f in failures { print("FAIL \(f)") }
    exit(1)
}
print("ok field commands: none moves focus onto, off or away from a secret field")
