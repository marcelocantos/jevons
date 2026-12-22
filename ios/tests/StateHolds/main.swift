// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The ownership rule for host holds (🎯T1483), as PadRuntime drives it at a reload: the new
// state is made current before its init; a failed load makes the survivor current again and the
// new state goes; a committed load lets the old state go. Standing asks follow the current
// state; a listen belongs to the state that started it.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

final class State {}
/// The platform as the holds leave it: what apply last made it hold.
var platform: Set<String> = []
var applies = 0
/// Whether the microphone is live, and how often a listen was ended for a state that went.
var microphone = false
var ended = 0

func makeHolds() -> StateHolds<Set<String>> {
    StateHolds<Set<String>>(empty: { [] }, apply: { from, to in
        applies += 1
        platform.subtract(from.subtracting(to))
        platform.formUnion(to.subtracting(from))
    })
}
func listen(_ holds: StateHolds<Set<String>>) {
    microphone = true // a new listen replaces whatever was listening
    holds.own("microphone") { microphone = false; ended += 1 }
}

// A committed load: the new state's asks and listen are kept; the old state's go.
do {
    platform = []; microphone = false; ended = 0
    let holds = makeHolds()
    let previous = State(), fresh = State()
    holds.makeCurrent(previous)
    holds.ask { $0.insert("keep_awake") }
    holds.ask { $0.insert("motion") }
    listen(holds)
    holds.makeCurrent(fresh)
    check("a new state starts holding nothing", platform.isEmpty)
    check("making a new state current does not end the survivor's listen", microphone && ended == 0)
    holds.ask { $0.insert("media_session") }
    listen(holds)
    holds.gone(previous)
    check("a committed load holds what the new state asked for", platform == ["media_session"])
    check("a committed load keeps the listen the new state started in init", microphone && ended == 0)
    check("the new state owns the microphone", holds.owner("microphone") == ObjectIdentifier(fresh))
}

// A committed load whose new state never listened: the old state's listen ends.
do {
    platform = []; microphone = false; ended = 0
    let holds = makeHolds()
    let previous = State(), fresh = State()
    holds.makeCurrent(previous)
    listen(holds)
    holds.makeCurrent(fresh)
    holds.gone(previous)
    check("the replaced state's listen ends with it", !microphone && ended == 1)
}

// A failed load: what the new state asked for and started goes; the survivor's comes back.
do {
    platform = []; microphone = false; ended = 0
    let holds = makeHolds()
    let previous = State(), fresh = State()
    holds.makeCurrent(previous)
    holds.ask { $0.formUnion(["keep_awake", "audio_session"]) }
    holds.makeCurrent(fresh)
    holds.ask { $0.formUnion(["motion", "media_session"]) }
    listen(holds)
    holds.makeCurrent(previous)
    holds.gone(fresh)
    check("a failed load restores the survivor's holds", platform == ["keep_awake", "audio_session"])
    check("a failed load ends the listen its init started", !microphone && ended == 1)
    check("nobody owns the microphone after it", holds.owner("microphone") == nil)
}

// A failed load that never listened leaves the survivor's listen running.
do {
    platform = []; microphone = false; ended = 0
    let holds = makeHolds()
    let previous = State(), fresh = State()
    holds.makeCurrent(previous)
    listen(holds)
    holds.makeCurrent(fresh)
    holds.makeCurrent(previous)
    holds.gone(fresh)
    check("a failed load leaves the survivor's listen alone", microphone && ended == 0)
    check("the survivor still owns it", holds.owner("microphone") == ObjectIdentifier(previous))
}

// Stopping disowns; an ask already carried out is recorded, not applied again; with no state,
// nothing is held and an activity ends at once.
do {
    platform = []; microphone = false; ended = 0
    let holds = makeHolds()
    let only = State()
    holds.makeCurrent(only)
    listen(holds)
    microphone = false
    holds.disown("microphone")
    holds.gone(only)
    check("a listen that was stopped is not ended again", ended == 0)
    let again = State()
    holds.makeCurrent(again)
    let before = applies
    holds.did { $0.insert("audio_session") }
    check("an ask the caller carried out is not applied again", applies == before)
    holds.ask { $0.insert("motion") }
    check("the next change applies only what differs", platform == ["motion"])
    holds.makeCurrent(nil)
    check("with no current state nothing is held", platform.isEmpty)
    holds.ask { $0.insert("motion") }
    check("an ask with no current state holds nothing", platform.isEmpty)
    listen(holds)
    check("a listen with no state to own it ends at once", !microphone && ended == 1)
}

if failures.isEmpty {
    print("ok StateHolds: committed loads keep the new state's holds, failed ones restore the survivor's")
} else {
    for f in failures { print("FAIL " + f) }
    exit(1)
}
