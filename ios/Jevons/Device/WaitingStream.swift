// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// What a hosted listen streams to: the relay through the Mac (SpeechPipe)
/// or the provider itself (DirectSpeechPipe). Both speak the same records.
@MainActor
protocol VoiceStream: AnyObject {
    var receive: ([String: Any]) -> Void { get set }
    var failure: () -> Void { get set }
    func send(_ value: [String: Any])
    func close(cancel: Bool)
}

/// A hands-free listen's stream until its first words (🎯T1519). While
/// nobody speaks there is no connection to a recogniser at all: the sound
/// is judged here and dropped (FirstSpeech). When a voice begins, the real
/// stream is made, and gets the second before the voice and then
/// everything after, in order.
///
/// A noise can open it too. When the recogniser says it has heard all of
/// the noise and there were no words in it, the connection is closed and
/// the wait goes on. That is never decided by a clock, so a slow link
/// cannot cost the owner's words: until the recogniser has said so, or if
/// it never does, everything goes on being sent. Once there is a word, it
/// is an ordinary stream.
///
/// In a noisy room (a car) that would open one connection after another, so
/// there it is as if nothing waited: see NoiseAround.
@MainActor
final class WaitingStream: VoiceStream {
    /// Seconds without a voice before a noise is taken to be over.
    static let over = NoiseAround.over
    /// Seconds the recogniser must have heard past the end of the noise.
    static let past = 1.0
    /// Marks the start fields: the first frames are the past, and may go faster than real time.
    static let waited = "waited"

    private let room: NoiseAround
    private let make: () -> VoiceStream?
    /// Told each time a connection is opened for a voice (true) or closed after a noise (false).
    private let opening: (Bool) -> Void
    private var ears = FirstSpeech()
    private var start: [String: Any] = [:]
    /// The stream in use, or nil while waiting.
    private(set) var stream: VoiceStream?
    private var words = false, stopped = false, closed = false
    /// The latest voice was a noise, and the room knows; or there was none yet.
    private var counted = false
    /// Bytes given to the stream, and how many when a voice was last under way.
    private var bytes = 0, voiceBytes = 0

    var receive: ([String: Any]) -> Void = { _ in }
    var failure: () -> Void = {}

    init(room: NoiseAround, opening: @escaping (Bool) -> Void, make: @escaping () -> VoiceStream?) {
        self.room = room
        self.opening = opening
        self.make = make
    }

    func send(_ value: [String: Any]) {
        guard !closed, !stopped else { return }
        switch value["type"] as? String {
        case "start":
            start = value
            start[Self.waited] = true
        case "audio":
            if words { stream?.send(value) } else { audio(value) }
        case "stop":
            stopped = true
            if let stream { return stream.send(value) }
            // Nobody spoke, and that is known: there is nothing to wait for.
            // (Answered after the stop returns, as a real stream would.)
            Task { receive(["type": "end", "reason": "stopped", "complete": true]) }
        default:
            stream?.send(value)
        }
    }

    private func audio(_ value: [String: Any]) {
        guard let text = value["data"] as? String, let frame = Data(base64Encoded: text) else { return }
        let voice = ears.take(frame)
        if stream != nil {
            give(frame)
            if voice {
                voiceBytes = bytes
                counted = false
            }
            room.frame(voice, Self.seconds(frame.count))
            return
        }
        let begun = ears.begun()
        room.frame(begun != nil, Self.seconds(frame.count))
        guard begun != nil || room.noisy else { return }
        counted = begun == nil
        guard let made = make() else { return failure() }
        stream = made
        bytes = 0
        made.receive = { [weak self, weak made] in self?.heard(made, $0) }
        made.failure = { [weak self, weak made] in
            guard let self, let made, made === self.stream else { return }
            self.failure()
        }
        opening(true)
        made.send(start)
        for frame in begun ?? [frame] { give(frame) }
        voiceBytes = counted ? 0 : bytes
    }

    private static func seconds(_ bytes: Int) -> Double { Double(bytes) / Double(RecoveringStream.bytesPerSecond) }

    private func give(_ frame: Data) {
        bytes += frame.count
        stream?.send(["type": "audio", "data": frame.base64EncodedString()])
    }

    /// A record from a stream: words settle it; "heard" says how much has been listened to.
    private func heard(_ from: VoiceStream?, _ record: [String: Any]) {
        guard !closed, let from, from === stream else { return }
        guard record["type"] as? String == "heard" else {
            if !words, RecoveringStream.hasWords(record) {
                words = true
                room.words()
            }
            return receive(record)
        }
        let seconds = (record["seconds"] as? NSNumber)?.doubleValue ?? 0
        guard !words, !stopped, ears.quiet >= Self.over,
              seconds - Self.seconds(voiceBytes) >= Self.past else { return }
        if !counted { room.noise() }
        counted = true
        guard !room.noisy else { return }
        from.close(cancel: true)
        stream = nil
        ears.again()
        opening(false)
    }

    func close(cancel: Bool) {
        guard !closed else { return }
        closed = true
        receive = { _ in }
        failure = {}
        stream?.close(cancel: cancel)
    }
}

/// Replays from the most recent confirmed pause. Until there is such a
/// pause a fresh grant must replay from the start, with a bounded audio buffer.
@MainActor
final class RecoveringStream: VoiceStream {
    // 100 ms of mono 16 kHz PCM per frame. Reserve a second for a stop's tail.
    static let bytesPerSecond = FirstSpeech.frameBytes * 10
    static let sealFrames = 179 * 10
    static let grace: Duration = .seconds(12)
    /// After a stop, how long the listen is kept with the provider hearing
    /// nothing more of it. Longer than a stall watch, so a change of network
    /// does not spend it. A long replay that is moving is never cut.
    static let noProgress: Duration = .seconds(20)
    /// After a stop, how many links that were hearing the recording may drop
    /// before it is given up.
    static let maxDrops = 3
    typealias Record = [String: Any]
    var receive: (Record) -> Void = { _ in }
    var failure: () -> Void = {}
    private let make: () -> VoiceStream?
    private(set) var current: VoiceStream?
    private var start: Record = [:]
    private var frames: [Record] = []
    private var stopped = false, closed = false, recovering = false
    private var finalWords = false, spoke = false, owesWords = false, askedAgain = false
    private var sealed = false
    private var carried = "", settled = ""
    private var sentFrames = 0, droppedFrames = 0
    private var ears = FirstSpeech()
    private var quietSeconds = 0
    private var stoppedAt: ContinuousClock.Instant?
    private var processed = 0.0
    private var lastAnswer = ContinuousClock.now
    private var lostAt: ContinuousClock.Instant?
    /// When a provider last heard more of the listen: the bound after a stop.
    private var progressAt: ContinuousClock.Instant?
    /// Whether the current link has heard any of the audio.
    private var linkHeard = false
    private var drops = 0
    /// A key the provider would not take has had its new grant.
    private var renewed = false
    /// The clock and the wait before a redial, replaced by a test.
    var now: () -> ContinuousClock.Instant = { .now }
    var backoff: (Duration) async -> Void = { try? await Task.sleep(for: $0) }
    private var pending: Task<Void, Never>?
    private var latest: Record?
    private var previousText = ""
    private var serial = 0

    init(make: @escaping () -> VoiceStream?) {
        self.make = make
    }

    func send(_ value: Record) {
        guard !closed, !stopped else { return }
        switch value["type"] as? String {
        case "start":
            start = value
            start["progress"] = true
            start["recover"] = true
            dial()
        case "audio":
            frames.append(value)
            sentFrames += 1
            current?.send(value)
            if !sealed, frames.count >= Self.sealFrames {
                sealed = true
                receive(["type": "capacity"])
            } else if let data = value["data"] as? String, let frame = Data(base64Encoded: data) {
                _ = ears.take(frame)
                let seconds = Int(ears.quiet)
                if recovering, seconds > quietSeconds { receive(["type": "local_quiet", "seconds": seconds]) }
                quietSeconds = seconds
            }
        case "stop":
            stopped = true
            stoppedAt = now()
            // A stopped link has its full grace to say its last words.
            lastAnswer = now()
            current?.send(value)
        default: break
        }
    }

    private func dial() {
        guard !closed else { return }
        // Only what the provider has stopped hearing more of is given up:
        // catching up, then losing the link again, does not start the count anew.
        if let stoppedAt, now() - max(stoppedAt, progressAt ?? stoppedAt) >= Self.noProgress {
            return endUnconfirmed()
        }
        serial += 1
        guard let next = make() else { return lost() }
        current = next
        lastAnswer = now()
        linkHeard = false
        processed = 0
        finalWords = false
        settled = ""
        droppedFrames = 0
        sentFrames = frames.count
        previousText = ""
        latest = nil
        next.receive = { [weak self, weak next] record in
            guard let self, let next, self.current === next else { return }
            self.heard(record)
        }
        next.failure = { [weak self, weak next] in
            guard let self, let next, self.current === next else { return }
            self.dropped()
        }
        // Both transports pace the backlog. A new attempt receives the same
        // start fields, then all frames in capture order, then the pending stop.
        var fields = start
        if !carried.isEmpty { fields["carried"] = true }
        if askedAgain { fields["retried"] = true }
        next.send(fields)
        for frame in frames {
            guard current === next else { return }
            next.send(frame)
        }
        if stopped, current === next { next.send(["type": "stop"]) }
        if current === next { watch(serial) }
    }

    // The same check covers a hanging open, an established socket that
    // silently blackholes audio and a stop with no final. A long replay
    // which is making progress never expires.
    private func watch(_ mine: Int) {
        pending = Task { [weak self] in
            while !Task.isCancelled {
                // Until the grace runs out, from the latest answer (never less than a second).
                let wait = self.map { max(.seconds(1), Self.grace - ($0.now() - $0.lastAnswer)) } ?? .seconds(1)
                try? await Task.sleep(for: wait)
                guard !Task.isCancelled, let self, mine == self.serial else { return }
                if self.expire(at: self.now()) { return }
            }
        }
    }

    @discardableResult func expire(at when: ContinuousClock.Instant) -> Bool {
        guard !closed, current != nil, stopped || !frames.isEmpty,
              when - lastAnswer >= Self.grace else { return false }
        if stopped { concluded() } else { lost() }
        return true
    }

    /// The link went without an end of its own. After a stop, one that had
    /// heard the audio counts: a connection that keeps dropping half way
    /// through a replay must not keep the listen for ever.
    private func dropped() {
        if stopped, linkHeard {
            drops += 1
            if drops >= Self.maxDrops { return endUnconfirmed() }
        }
        lost()
    }

    /// A stopped link came to its end without confirming it. One that had
    /// heard the audio is asked once more; the next such end is told. One that
    /// heard nothing is bounded by progress.
    private func concluded() {
        if linkHeard {
            if askedAgain { return endUnconfirmed() }
            askedAgain = true
        }
        lost()
    }

    private func lost() {
        guard !closed else { return }
        detach(cancel: true)
        carried = Self.join(carried, settled)
        settled = ""
        let at = now()
        let delay: Duration
        if let lostAt {
            delay = at - lostAt >= .seconds(20) ? .seconds(10) : .seconds(1)
        } else {
            lostAt = at
            delay = .zero
        }
        if !recovering {
            recovering = true
            receive(["type": "mending", "mending": true])
        }
        start[WaitingStream.waited] = true
        pending = Task { [weak self, backoff] in
            await backoff(delay)
            if !Task.isCancelled { self?.dial() }
        }
    }

    static func hasWords(_ record: Record) -> Bool {
        ["final", "partial"].contains { key in
            guard let text = record[key] as? String else { return false }
            return !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        }
    }

    private static func join(_ a: String, _ b: String) -> String {
        if a.isEmpty || b.isEmpty || a.last?.isWhitespace == true || b.first?.isWhitespace == true { return a + b }
        return a + " " + b
    }

    private func heard(_ record: Record) {
        guard let kind = record["type"] as? String else { return lost() }
        if kind == "end" {
            let reason = record["reason"] as? String
            let failure = record["failure"] as? String
            if reason == "cancelled" || reason == "replaced" ||
                ["unavailable", "invalid_audio", "limit"].contains(failure ?? "") {
                return terminal(record)
            }
            if failure == "credential" {
                // A temporary key the provider would not take is a new grant's
                // to fix, once. The Mac refuses a revoked key at that grant.
                if !renewed {
                    renewed = true
                    return lost()
                }
                var refused = record
                refused["failure"] = "unavailable"
                return terminal(refused)
            }
            let complete = reason == "stopped" && record["complete"] as? Bool == true
            if stopped, failure == "unconfirmed" || (complete && owesWords && !finalWords) {
                if askedAgain { return endUnconfirmed() }
                askedAgain = true
                return lost()
            }
            guard stopped, complete else {
                if record["dropped"] as? Bool == true { return dropped() }
                return stopped ? concluded() : lost()
            }
            caughtUp()
            return terminal(record)
        }
        if kind == "text" {
            let final = record["final"] as? String ?? ""
            let partial = record["partial"] as? String ?? ""
            finalWords = !final.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            if Self.hasWords(record) {
                spoke = true
                owesWords = true
                var words = record
                if !carried.isEmpty { words["final"] = Self.join(carried, final) }
                if final.isEmpty && !carried.isEmpty {
                    words["partial"] = String(Self.join(carried, partial).dropFirst(carried.count))
                }
                latest = words
                let text = final + partial
                if previousText != text { progress() }
                previousText = text
            }
            trimFrames(record, final: final, partial: partial)
        }
        let heard = kind == "heard" ? (record["seconds"] as? NSNumber)?.doubleValue ?? 0
            : ((record["heard_ms"] as? NSNumber)?.doubleValue ?? 0) / 1000
        if heard > processed {
            processed = heard
            progress()
        }
        if recovering {
            if processed + 1 >= Double(sentFrames) / 10, !owesWords || latest != nil { caughtUp() }
        } else if let latest {
            self.latest = nil
            receive(latest)
        }
        if kind == "heard", !recovering, !spoke { receive(record) }
    }

    private func progress() {
        lastAnswer = now()
        progressAt = lastAnswer
        linkHeard = true
    }

    private func trimFrames(_ record: Record, final: String, partial: String) {
        guard finalWords, final.hasPrefix(settled),
              let finalMs = (record["final_ms"] as? NSNumber)?.doubleValue,
              let wordEnd = (record["final_word_end_ms"] as? NSNumber)?.doubleValue,
              wordEnd.isFinite, finalMs.isFinite, wordEnd >= 0, finalMs - wordEnd >= 450 else { return }
        // Keep the audio after the middle of the confirmed pause, rounded
        // down to a frame. Refuse positions outside the captured audio.
        let cut = (wordEnd + (finalMs - wordEnd) / 2) / 100
        guard cut <= Double(sentFrames), Int(cut) > droppedFrames else { return }
        let count = Int(cut) - droppedFrames
        frames.removeFirst(count)
        droppedFrames += count
        settled = final
        if partial.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { owesWords = false }
    }

    private func endUnconfirmed() {
        terminal(["type": "end", "reason": "error", "complete": false, "failure": "unconfirmed",
                  "message": "the last words did not arrive"])
    }

    private func terminal(_ record: Record) {
        let tell = receive
        close(cancel: false)
        tell(record)
    }

    private func caughtUp() {
        guard recovering else { return }
        recovering = false
        lostAt = nil
        receive(["type": "mending", "mending": false])
        if let latest {
            self.latest = nil
            receive(latest)
        }
    }

    private func detach(cancel: Bool) {
        serial += 1
        pending?.cancel()
        pending = nil
        let old = current
        current = nil
        old?.close(cancel: cancel)
    }

    func close(cancel: Bool) {
        guard !closed else { return }
        closed = true
        detach(cancel: cancel)
        frames.removeAll()
        ears = FirstSpeech()
        settled = ""
        carried = ""
        previousText = ""
        latest = nil
        receive = { _ in }
        failure = {}
    }
}
