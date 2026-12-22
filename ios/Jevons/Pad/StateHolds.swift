// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// What each Luau state asked the host to hold, kept per state (🎯T1483; Android: StateHolds.java).
///
/// The rule: a host resource a bundle asks for belongs to the Luau state that asked. When a state
/// goes, whether a reload committed and replaced it or failed and was rolled back, what it holds
/// goes with it, and the survivor's holds are what the platform holds again. Nothing is reset by
/// hand at a reload, so no path can leak a hold or drop one.
///
/// Two kinds of hold:
/// - Standing asks (watches, window fields, the audio session, a media session, motion): the
///   platform holds what the *current* state asked for. `apply(from, to)` makes the platform
///   match, changing only what differs.
/// - Owned activities (a listen on the microphone): they belong to the state that started them
///   and end only when that state goes or stops them; making another state current does not end
///   one, so the survivor's listen runs on while a new bundle loads.
///
/// Foundation only, so the rule is unit-tested (ios/tests/StateHolds).
final class StateHolds<Asks> {
    private var asks: [ObjectIdentifier: Asks] = [:]
    private(set) var current: ObjectIdentifier?
    private var applied: Asks
    private let empty: () -> Asks
    private let apply: (_ from: Asks, _ to: Asks) -> Void
    /// Each owned activity: its owner and how to end it.
    private var owned: [String: (owner: ObjectIdentifier, release: () -> Void)] = [:]

    init(empty: @escaping () -> Asks, apply: @escaping (_ from: Asks, _ to: Asks) -> Void) {
        self.empty = empty
        self.apply = apply
        applied = empty()
    }

    /// The runtime made this state current: a load, before its init, or a rollback to the
    /// survivor. The platform now holds what it asked for.
    func makeCurrent(_ state: AnyObject?) {
        current = state.map(ObjectIdentifier.init)
        if let id = current, asks[id] == nil { asks[id] = empty() }
        reconcile()
    }

    /// The state is gone: its asks go, and what it owns ends.
    func gone(_ state: AnyObject) {
        let id = ObjectIdentifier(state)
        asks[id] = nil
        if current == id { current = nil }
        for (name, hold) in owned where hold.owner == id {
            owned[name] = nil
            hold.release()
        }
        reconcile()
    }

    /// The current state asks for something; the platform is made to match.
    func ask(_ change: (inout Asks) -> Void) {
        guard let id = current, var a = asks[id] else { return } // No state to own it: held by nobody.
        change(&a)
        asks[id] = a
        reconcile()
    }

    /// The current state's ask, which the caller has already carried out on the platform.
    func did(_ change: (inout Asks) -> Void) {
        guard let id = current, var a = asks[id] else { return }
        change(&a)
        asks[id] = a
        applied = a
    }

    /// The current state's ask as it stands, or an empty one.
    var wanted: Asks { current.flatMap { asks[$0] } ?? empty() }

    /// The current state started an activity that ends when it goes. A new one of the same name
    /// replaces another state's (the platform has one microphone): that state no longer owns it.
    func own(_ name: String, release: @escaping () -> Void) {
        guard let id = current else {
            release() // No state to own it: it ends at once.
            return
        }
        owned[name] = (id, release)
    }
    /// The activity ended on its own or was stopped: nobody owns it.
    func disown(_ name: String) {
        owned[name] = nil
    }
    /// Who owns the activity, for tests and facts.
    func owner(_ name: String) -> ObjectIdentifier? { owned[name]?.owner }

    private func reconcile() {
        let want = wanted
        let from = applied
        applied = want
        apply(from, want)
    }
}
