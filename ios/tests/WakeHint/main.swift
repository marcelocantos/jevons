// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

func check(_ condition: Bool, line: Int = #line) {
    if !condition { fputs("Wake hint failed at line \(line)\n", stderr); exit(1) }
}

// The one payload the service sends.
check(WakeHint.isSync(["aps": ["content-available": 1]]))
// Anything that carries more, or other, is not a wake: no words, no ids, no alert.
check(!WakeHint.isSync(["aps": ["content-available": 1], "cancel": "topic:walk"]))
check(!WakeHint.isSync(["aps": ["content-available": 1, "alert": "Jevons"]]))
check(!WakeHint.isSync(["aps": ["content-available": 0]]))
check(!WakeHint.isSync(["aps": ["alert": "x"]]))
check(!WakeHint.isSync(["cancel": "topic:walk"]))
check(!WakeHint.isSync([:]))
// An alert wake: its ref, only when it is an opaque digest.
let ref = String(repeating: "0f", count: 16)
check(WakeHint.alertRef(["aps": ["alert": ["body": "Jevons needs you"], "mutable-content": 1], "ref": ref]) == ref)
check(WakeHint.alertRef(["aps": ["alert": ["body": "x"]], "ref": "topic:walk"]) == nil)
check(WakeHint.alertRef(["aps": ["alert": ["body": "x"]], "ref": ref.uppercased()]) == nil)
check(WakeHint.alertRef(["aps": ["alert": ["body": "x"]], "ref": ref + "00"]) == nil)
check(WakeHint.alertRef(["aps": ["alert": ["body": "x"]], "ref": ref, "spec_id": "topic:walk"]) == nil)
check(WakeHint.alertRef(["ref": ref]) == nil)
check(!WakeHint.isSync(["aps": ["alert": ["body": "x"], "mutable-content": 1], "ref": ref]))
print("wake hint ok")
