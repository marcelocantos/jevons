// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// When a secret_field was on screen, and the one way a screenshot gets from the library to a
/// module (docs/design/secret-cards.md). A screenshot taken while one was on screen may show
/// what was typed, so it is never offered back and never read. Unlike Android's, an interval
/// stays open while the app is in the background: the app switcher goes on showing the field.
///
/// The intervals are held for the life of the process and nowhere else. They are never
/// pruned: each is two numbers, and a card adds one. Foundation alone, for the unit test.
@MainActor
final class SecretShots {
    /// What capture_view, latest_screenshot and read_screenshot answer while a field is on screen.
    static let refused = "a private request is on screen"
    /// Seconds around an interval that count as inside it. A screenshot's time is set as it is
    /// saved, a moment from the screen it shows.
    static let before = 2.0, after = 5.0
    /// How far back the attach row offers a screenshot (chat.luau RECENT_SHOT_MAX_SECONDS).
    static let recent = 3600.0

    static let shared = SecretShots()

    /// A screenshot the library holds: when it was made, and its content, not loaded yet.
    struct Shot {
        var taken: Date?
        var load: () async -> [String: Any]
    }

    private let clock: () -> Double
    private let launched: Double
    /// In seconds since 1970; `to` is infinite while the interval is open.
    private var intervals: [(from: Double, to: Double)] = []
    /// Whether the tree now drawn holds a secret field.
    private(set) var refusing = false

    init(clock: @escaping () -> Double = { Date().timeIntervalSince1970 }) {
        self.clock = clock
        launched = clock()
    }

    func fields(_ present: Bool) {
        if present == refusing { return }
        refusing = present
        if !present {
            intervals[intervals.count - 1].to = clock()
            return
        }
        // The first field this process shows may be a card that was already waiting when the
        // app restarted, and what an earlier process showed is not remembered.
        if intervals.isEmpty { intervals.append((launched - Self.recent, launched)) }
        intervals.append((clock(), .infinity))
    }

    /// Whether a screenshot's time falls while a field was on screen. No time: it might.
    func covers(_ taken: Date?) -> Bool {
        guard let t = taken?.timeIntervalSince1970 else { return !intervals.isEmpty }
        return intervals.contains { t >= $0.from - Self.before && t <= $0.to + Self.after }
    }

    /// host.clipboard's answer for text. While a field is on screen the text is not given, since
    /// it may be what goes into the field, and `read` is not called, so it is not even read.
    func clipboardText(_ read: () -> String?) -> [String: Any] {
        if refusing { return ["error": Self.refused] }
        guard let text = read() else { return [:] }
        return ["text": text]
    }

    /// latest_screenshot's answer. `newest` finds the library's newest and loads nothing.
    func latest(access: String, newest: () async -> Shot?) async -> [String: Any] {
        if refusing { return ["error": Self.refused] }
        let shot = await newest()
        var loaded: [String: Any]?
        if let shot, !covers(shot.taken) { loaded = await shot.load() }
        // Asked again: a field may have come on screen while the library was read.
        if refusing { return ["error": Self.refused] }
        var result: [String: Any] = ["access": access]
        // Covered again too: a field may have come and gone meanwhile.
        if let shot, let loaded, !covers(shot.taken) { result["screenshot"] = loaded }
        return result
    }

    /// read_screenshot's answer: {image}, or {error} and no bytes. `find` loads nothing.
    func read(_ find: () async -> Shot?) async -> [String: Any] {
        if refusing { return ["error": Self.refused] }
        guard let shot = await find() else { return ["error": "no such screenshot"] }
        if covers(shot.taken) { return ["error": Self.refused] }
        let loaded = await shot.load()
        return refusing || covers(shot.taken) ? ["error": Self.refused] : loaded
    }
}
