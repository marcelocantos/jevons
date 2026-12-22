// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// What one listen's wait leaves for the next to know. A room is noisy once
/// connections have opened `limit` times for nothing with no `enough` seconds
/// of quiet between: the last of them stays open, and each listen after
/// connects at once. That much quiet, counted only while waiting, ends it.
/// The same rule, and the reason for it, is WaitingLink.Room in Java.
final class NoiseAround {
    static let limit = 2
    static let enough = 60.0
    /// Seconds without a voice before it is over (WaitingStream.over).
    static let over = 2.0
    private var noises = 0
    /// Seconds since the last noise, and before a voice not yet known to be words or noise.
    private var quiet = 0.0, before = 0.0
    private var unknown = false

    var noisy: Bool { noises >= Self.limit }

    func frame(_ voice: Bool, _ seconds: Double) {
        if voice {
            if !unknown { before = quiet }
            unknown = true
            quiet = 0
            return
        }
        quiet += seconds
        if quiet >= Self.over { unknown = false }
        if quiet >= Self.enough { noises = 0 }
    }

    func noise() { noises += 1 }

    /// It was words, not a noise.
    func words() {
        if unknown { quiet = before }
        unknown = false
    }
}

/// Finds where someone begins to speak in a hands-free listen's microphone,
/// and keeps the sound from just before it, so nothing is sent while nobody
/// speaks and no opening word is lost. Pure: bytes in, frames to send out.
/// The same rules, and the reasons for them, are in FirstSpeech.java.
struct FirstSpeech {
    static let frameBytes = 3200
    /// 20 ms of signed 16-bit mono, the unit of loudness.
    static let unit = 640
    /// The quietest level counted as a voice, and how far above the room it must be.
    static let floor = 30.0, ratio = 1.8
    static let window = 6, needed = 4
    /// Units looked back over while the room is not known; the room is their quietest.
    static let learning = 150
    /// Units the microphone takes to settle: they say nothing about the room.
    static let settle = 5
    /// Units sent from before the first loud one (1 s).
    static let lead = 50
    /// Frames kept: everything learning and lead can reach back to.
    static let kept = (learning + lead) * unit / frameBytes + 1

    /// 2nd-order Butterworth high-pass, 300 Hz at 16 kHz.
    private static let b = 0.9200661584, a1 = -1.8337326589, a2 = 0.8465319748
    private var x1 = 0.0, x2 = 0.0, y1 = 0.0, y2 = 0.0

    /// The latest levels, by unit number modulo its length.
    private var levels = [Double](repeating: 0, count: learning)
    private var room = 0.0
    /// Units measured; the first one that may count (after a noise, only what follows it).
    private var units = 0, from = 0
    /// The unit at which a voice was last under way, or -1.
    private var voiced = -1
    private var frames: [(unit: Int, frame: Data)] = []

    /// Takes a frame; answers whether a voice is under way in it.
    mutating func take(_ frame: Data) -> Bool {
        frames.append((units, frame))
        if frames.count > Self.kept { frames.removeFirst() }
        var heard = false
        let pcm = [UInt8](frame)
        for at in stride(from: 0, through: pcm.count - Self.unit, by: Self.unit) {
            levels[units % Self.learning] = level(pcm, at)
            units += 1
            guard units > Self.settle else { continue }
            room = (max(Self.settle, units - Self.learning)..<units).reduce(.infinity) { min($0, levels[$1 % Self.learning]) }
            if firstLoud(max(from, units - Self.window)) != nil {
                voiced = units
                heard = true
            }
        }
        return heard
    }

    /// The unit that begins the first window of a voice from start on.
    private func firstLoud(_ start: Int) -> Int? {
        let least = max(Self.floor, room * Self.ratio)
        var count = 0
        for u in start..<max(start, units) {
            if u - Self.window >= start, levels[(u - Self.window) % Self.learning] > least { count -= 1 }
            if levels[u % Self.learning] > least {
                count += 1
                if count >= Self.needed { return max(start, u - Self.window + 1) }
            }
        }
        return nil
    }

    /// After take: the frames to send if a voice has begun, from a second
    /// before it, the latest included; nil while there is none.
    func begun() -> [Data]? {
        guard units > Self.settle else { return nil }
        var first = firstLoud(units <= Self.learning ? from : max(from, units - Self.window))
        // (A voice in the middle of the latest frame, over by its end.)
        if first == nil, voiced > units - Self.frameBytes / Self.unit { first = max(from, voiced - Self.window) }
        guard let first else { return nil }
        return frames.filter { $0.unit + $0.frame.count / Self.unit > first - Self.lead }.map(\.frame)
    }

    /// Seconds since a voice was last under way.
    var quiet: Double { Double(units - max(voiced, 0)) / 50 }

    /// What was heard was a noise: only what comes after now can be a voice beginning.
    mutating func again() {
        from = units
        voiced = -1
    }

    private mutating func level(_ pcm: [UInt8], _ at: Int) -> Double {
        var sum = 0.0
        for i in stride(from: at, to: at + Self.unit, by: 2) {
            let x = Double(Int16(bitPattern: UInt16(pcm[i]) | UInt16(pcm[i + 1]) << 8))
            let y = Self.b * (x - 2 * x1 + x2) - Self.a1 * y1 - Self.a2 * y2
            (x2, x1, y2, y1) = (x1, x, y1, y)
            sum += y * y
        }
        return (sum / Double(Self.unit / 2)).squareRoot()
    }
}
