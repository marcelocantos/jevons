// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// SecretShots on iOS (docs/design/secret-cards.md): a screenshot taken while a secret field was
// on screen is neither offered back nor read. The library is a stand-in with one synthetic image.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let pixels = Data("SYNTHETIC-screenshot-7f3a9c21".utf8)
var now = 10_000.0
var loads = 0

func holdsBytes(_ o: Any?) -> Bool {
    if o is Data { return true }
    if let d = o as? [String: Any] { return d.values.contains(where: holdsBytes) }
    if let a = o as? [Any] { return a.contains(where: holdsBytes) }
    return false
}

@MainActor func shot(_ taken: Double?) -> SecretShots.Shot {
    SecretShots.Shot(taken: taken.map { Date(timeIntervalSince1970: $0) }) {
        loads += 1
        return ["image": ["data": pixels]]
    }
}

@MainActor func latest(_ gate: SecretShots, _ taken: Double?) async -> [String: Any] {
    await gate.latest(access: "granted") { shot(taken) }
}

@MainActor func read(_ gate: SecretShots, _ taken: Double?) async -> [String: Any] {
    await gate.read { shot(taken) }
}

@MainActor func withheld(_ what: String, _ gate: SecretShots, _ taken: Double?) async {
    loads = 0
    let offered = await latest(gate, taken), got = await read(gate, taken)
    check("\(what): not offered", offered["screenshot"] == nil && !holdsBytes(offered))
    check("\(what): read refused", got["error"] as? String == SecretShots.refused && !holdsBytes(got))
    check("\(what): nothing loaded", loads == 0)
}

@MainActor func given(_ what: String, _ gate: SecretShots, _ taken: Double) async {
    let offered = await latest(gate, taken), got = await read(gate, taken)
    check("\(what): offered", holdsBytes(offered["screenshot"]))
    check("\(what): read", holdsBytes(got))
}

/// A gate launched at 10000 whose field was on screen from 10100 to 10130.
@MainActor func clipboardWhileAFieldShows() {
    var reads = 0
    let gate = SecretShots(clock: { now })
    let read: () -> String? = { reads += 1; return "SYNTHETIC-clip-5d1e" }
    gate.fields(true)
    let held = gate.clipboardText(read)
    check("clipboard text is withheld while a field shows",
          held["error"] as? String == SecretShots.refused && held["text"] == nil && reads == 0)
    gate.fields(false)
    check("and given once none does", gate.clipboardText(read)["text"] as? String == "SYNTHETIC-clip-5d1e")
    check("an empty clipboard answers nothing", gate.clipboardText({ nil }).isEmpty)
}

@MainActor func aCardCameAndWent() -> SecretShots {
    now = 10_000
    let gate = SecretShots(clock: { now })
    now = 10_100
    gate.fields(true)
    now = 10_130
    gate.fields(false)
    now = 10_200
    return gate
}

var gate = aCardCameAndWent()
await withheld("taken while the field showed", gate, 10_115)
await withheld("a moment before", gate, 10_100 - SecretShots.before)
await withheld("saved a moment after", gate, 10_130 + SecretShots.after)
await withheld("no creation time", gate, nil)
await given("taken after", gate, 10_140)
await given("taken before", gate, 10_090)
now = 10_130 + 3600
await withheld("an hour later", gate, 10_115)

// A card still waiting after a restart: the hour before launch is withheld once it shows.
now = 10_000
let fresh = SecretShots(clock: { now })
await given("before any card", fresh, 9_000)
gate = aCardCameAndWent()
await withheld("before launch, a card since", gate, 9_000)
await given("over an hour before launch", gate, 10_000 - 3600 - SecretShots.before - 1)

// While a field is on screen the library is not even asked.
gate.fields(true)
var asked = false
let offered = await gate.latest(access: "granted") { asked = true; return shot(1) }
let got = await gate.read { asked = true; return shot(1) }
check("on screen: latest refused", offered as NSDictionary == ["error": SecretShots.refused])
check("on screen: read refused", got as NSDictionary == ["error": SecretShots.refused])
check("on screen: library not asked", !asked)

// A field that comes on screen while the bytes are read stops them.
now = 10_000
let racing = SecretShots(clock: { now })
let late = await racing.read {
    SecretShots.Shot(taken: Date(timeIntervalSince1970: 9_990)) {
        racing.fields(true)
        return ["image": ["data": pixels]]
    }
}
check("appeared during the read: refused", late["error"] as? String == SecretShots.refused && !holdsBytes(late))

// One that came and went while the newest loaded withholds it, as a read does.
now = 20_000
let passing = SecretShots(clock: { now })
let missed = await passing.latest(access: "granted") {
    SecretShots.Shot(taken: Date(timeIntervalSince1970: 19_999)) {
        passing.fields(true)
        passing.fields(false)
        return ["thumb": pixels]
    }
}
check("came and went while the newest loaded: not offered", missed["screenshot"] == nil && !holdsBytes(missed))

clipboardWhileAFieldShows()

if failures.isEmpty {
    print("SecretShots: ok")
} else {
    for f in failures { print("FAIL: \(f)") }
    exit(1)
}
