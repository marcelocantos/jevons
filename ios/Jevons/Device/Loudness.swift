// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// How loud the listen under way has just been: what a level_meter node
/// draws (LevelMeterNode). The host keeps it, not the module, so a meter
/// moves ten times a second without a call into Luau or a redraw of the
/// sheet. Levels only: no audio is kept here, and nothing opens a
/// microphone for it. The same rules as Android's Loudness.java.
@MainActor
final class Loudness: ObservableObject {
    static let shared = Loudness()

    /// At most this often is a level taken.
    nonisolated static let every: TimeInterval = 0.05
    /// With no level for this long the bars fall to rest: they never hold a
    /// sound that has ended.
    nonisolated static let stale: TimeInterval = 0.35
    /// The most bars a meter can ask for.
    nonisolated static let kept = 16
    /// The quietest and the loudest a room's own noise is taken to be, and
    /// how fast that is unlearnt.
    nonisolated static let floorRange = 0.01...0.12
    nonisolated static let floorRise = 1.01

    /// The last levels, newest last; empty when no capture has been heard from.
    private(set) var levels: [Double] = []
    /// The room's own noise, as last heard: a listen that takes up from
    /// another keeps it.
    private var floor: Double?
    private var at: TimeInterval = 0
    /// The bars going round the microphone.
    var orbit = Orbit()
    private var settle: Task<Void, Never>?

    /// The microphone's level just now, 0..1 (the square root of the RMS).
    func heard(_ level: Double, now: TimeInterval = ProcessInfo.processInfo.systemUptime) {
        // Every level counts towards the ring, however close to the last.
        if !level.isNaN { orbit.heard(min(max(level, 0), 1)) }
        guard levels.isEmpty || now - at >= Self.every else { return }
        let v = level.isNaN ? 0 : min(max(level, 0), 1)
        floor = min(max(floor.map { min(v, $0 * Self.floorRise) } ?? v, Self.floorRange.lowerBound), Self.floorRange.upperBound)
        objectWillChange.send()
        levels.append(v)
        if levels.count > Self.kept { levels.removeFirst() }
        at = now
        // Should no further level come, the bars still fall.
        settle?.cancel()
        settle = Task { [weak self] in
            try? await Task.sleep(for: .seconds(Self.stale + 0.01))
            if !Task.isCancelled { self?.objectWillChange.send() }
        }
    }

    /// What counts as silence: `over` times the room's own noise.
    func quiet(_ over: Double) -> Double { over * (floor ?? Self.floorRange.lowerBound) }

    /// The capture ended: nothing is drawn until the next one hears.
    func ended() {
        settle?.cancel()
        settle = nil
        guard !levels.isEmpty else { return }
        objectWillChange.send()
        levels = []
    }

    /// The last n levels as heights 0..1, newest last, or none before the
    /// microphone has been heard from. Up to `over` times the room's own
    /// noise is silence, 0; `full` and louder is 1.
    func heights(_ n: Int, over: Double, full: Double, now: TimeInterval = ProcessInfo.processInfo.systemUptime) -> [Double] {
        guard !levels.isEmpty, let floor else { return [] }
        let n = min(max(n, 1), Self.kept)
        guard now - at < Self.stale else { return Array(repeating: 0, count: n) }
        let quiet = over * floor
        let span = max(0.05, full - quiet)
        let last = levels.suffix(n).map { min(max(($0 - quiet) / span, 0), 1) }
        return Array(repeating: 0, count: n - last.count) + last
    }
}

/// The bars going round the microphone (LevelMeterNode). Each enters at 12
/// o'clock and leaves when it has been once round, which takes the pause that
/// ends a turn. While a pause is counted no silent bar enters, so the ring
/// empties as the pause runs out. A sound still enters: words lag the voice.
/// The same rules as Android's Orbit.java.
struct Orbit {
    /// How late, at most, the module says that a pause has begun to be counted: its beat.
    static let told: TimeInterval = 0.25

    struct Bar {
        let born: TimeInterval
        /// 0 for a silent dot, else how loud, up to 1.
        let height: Double
    }

    private(set) var bars: [Bar] = []
    private var next: TimeInterval = 0
    /// The loudest level since the last bar entered.
    private var peak = 0.0
    private var counted = false

    mutating func heard(_ level: Double) { peak = max(peak, level) }

    /// The ring at `now`, oldest first, for a turn of `period` seconds and `count` places.
    mutating func at(_ now: TimeInterval, period: TimeInterval, count: Int, counting: Bool, quiet: Double, full: Double) -> [Bar] {
        let slot = period / Double(max(1, count))
        // New, or not looked at for a whole turn: a full ring of silent dots, unless one is being emptied.
        if now - next > period || (bars.isEmpty && !counting) {
            bars = counting ? [] : stride(from: count - 1, to: 0, by: -1).map { Bar(born: now - Double($0) * slot, height: 0) }
            next = now
        }
        // The pause began before this was told of it: the dots that entered since do not belong.
        if counting && !counted { bars.removeAll { $0.height == 0 && $0.born > now - Self.told } }
        counted = counting
        while next <= now {
            let height = min(max((peak - quiet) / max(0.05, full - quiet), 0), 1)
            peak = 0
            if height > 0 || !counting { bars.append(Bar(born: next, height: height)) }
            next += slot
        }
        bars.removeAll { now - $0.born >= period }
        return bars
    }
}
