// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// The host's production recording and replay, without a microphone or network.
@MainActor
private final class Attempt: VoiceStream {
    var receive: ([String: Any]) -> Void = { _ in }
    var failure: () -> Void = {}
    var records: [[String: Any]] = []
    var closed = false
    func send(_ value: [String: Any]) { records.append(value) }
    func close(cancel: Bool) { closed = true }
}

@main
struct RecoveryCases {
    @MainActor static func main() async {
        let stop = ["type": "stop"]
        let done: [String: Any] = ["type": "end", "reason": "stopped", "complete": true]
        func frame(_ mark: Int) -> [String: Any] {
            ["type": "audio", "data": Data(repeating: UInt8(truncatingIfNeeded: mark),
                                          count: FirstSpeech.frameBytes).base64EncodedString()]
        }
        for fault in ["no first word", "drop", "missing final", "empty twice", "limit", "silent socket", "capacity", "cancel"] {
            var attempts: [Attempt] = []
            var events: [[String: Any]] = []
            let stream = RecoveringStream {
                let attempt = Attempt()
                attempts.append(attempt)
                return attempt
            }
            stream.receive = { events.append($0) }
            stream.send(["type": "start", "topic": "private"])
            let first = attempts[0]
            stream.send(frame(0))
            if fault != "no first word" { first.receive(["type": "text", "partial": "Thursday but"]) }
            switch fault {
            case "limit": first.receive(["type": "end", "reason": "limit"])
            case "missing final", "empty twice":
                stream.send(stop)
                first.receive(["type": "text", "final": ""])
                first.receive(done)
            case "silent socket":
                precondition(!stream.expire(at: .now))
                precondition(stream.expire(at: .now + .seconds(15)))
            default: first.failure()
            }
            precondition(first.closed && events.last?["mending"] as? Bool == true)
            first.receive(["type": "text", "final": "Stale"])
            let count = fault == "capacity" ? RecoveringStream.sealFrames : (["missing final", "empty twice"].contains(fault) ? 1 : 30)
            for i in 1..<count { stream.send(frame(i)) }
            stream.send(stop)
            if fault == "cancel" {
                stream.close(cancel: true)
                await Task.yield()
                precondition(attempts.count == 1)
                continue
            }
            let until = ContinuousClock.now + .seconds(2)
            while attempts.count == 1 && ContinuousClock.now < until { await Task.yield() }
            precondition(attempts.count == 2)
            let second = attempts[1]
            precondition(second.records.count == count + 2)
            precondition(second.records.first?["topic"] as? String == "private")
            for i in 0..<count {
                precondition(second.records[i + 1]["data"] as? String == frame(i)["data"] as? String)
            }
            precondition(second.records.last?["type"] as? String == "stop")
            precondition(events.filter { $0["type"] as? String == "capacity" }.count == (fault == "capacity" ? 1 : 0))
            if count == RecoveringStream.sealFrames {
                precondition(events.contains { $0["type"] as? String == "local_quiet" && ($0["seconds"] as? Int ?? 0) >= 3 })
            }
            if count > 10 {
                second.receive(["type": "heard", "seconds": 1.0])
                precondition(events.last?["type"] as? String != "heard")
                second.receive(["type": "text", "partial": "Thursday", "heard_ms": 200])
                precondition(events.last?["partial"] == nil)
            }
            if fault == "empty twice" {
                second.receive(["type": "text", "final": "", "partial": "Thursday"])
                second.receive(done)
                precondition(events.last?["failure"] as? String == "unconfirmed")
                precondition(events.last?["complete"] as? Bool == false)
                precondition(events.contains { $0["partial"] as? String == "Thursday but" })
                second.failure()
                await Task.yield()
                precondition(second.closed && attempts.count == 2)
                continue
            }
            let script = "Thursday but not before two"
            second.receive(["type": "text", "final": script, "heard_ms": count * 100])
            second.receive(done)
            precondition(events.compactMap { $0["mending"] as? Bool } == [true, false])
            precondition((events.compactMap { $0["final"] as? String }.filter { !$0.isEmpty }) == [script])
            precondition(events.last?["complete"] as? Bool == true)
            stream.close(cancel: false)
            precondition(second.closed)
        }
        var attempts: [Attempt] = []
        var events: [[String: Any]] = []
        let stream = RecoveringStream {
            let attempt = Attempt()
            attempts.append(attempt)
            return attempt
        }
        stream.receive = { events.append($0) }
        stream.send(["type": "start"])
        let first = attempts[0]
        for i in 0..<10 { stream.send(frame(i)) }
        first.receive(["type": "text", "final": "Keep this.", "heard_ms": 1000,
                       "final_ms": 1000, "final_word_end_ms": 600])
        // This was not a confirmed pause, so all frames remain. The next
        // final advances the confirmed pause by seven complete frames.
        first.receive(["type": "text", "final": "Keep this.", "heard_ms": 1000,
                       "final_ms": 1000, "final_word_end_ms": 400])
        for i in 10..<(RecoveringStream.sealFrames + 1) { stream.send(frame(i)) }
        precondition(!events.contains { $0["type"] as? String == "capacity" })
        first.failure()
        let until = ContinuousClock.now + .seconds(2)
        while attempts.count == 1 && ContinuousClock.now < until { await Task.yield() }
        precondition(attempts.count == 2)
        let second = attempts[1]
        precondition(second.records[1]["data"] as? String == frame(7)["data"] as? String)
        second.receive(["type": "text", "final": "And this.", "heard_ms": RecoveringStream.sealFrames * 100])
        precondition(events.last?["final"] as? String == "Keep this. And this.")
        second.receive(["type": "end", "reason": "error", "failure": "unavailable", "message": "A new translation"])
        precondition(events.last?["failure"] as? String == "unavailable")
        precondition(second.closed)
        await bounds(frame)
        print("iOS dictation verified bounded re-ask, progress bound, key renewal, replay, cancellation, capacity and permanent refusal")
    }

    /// A stream under a clock the test turns, with the attempts it makes.
    @MainActor private final class Rig {
        var attempts: [Attempt] = []
        var events: [[String: Any]] = []
        var at = ContinuousClock.now
        lazy var stream: RecoveringStream = {
            let stream = RecoveringStream { [unowned self] in
                let attempt = Attempt()
                attempts.append(attempt)
                return attempt
            }
            stream.now = { [unowned self] in at }
            stream.backoff = { _ in await Task.yield() }
            stream.receive = { [unowned self] in events.append($0) }
            return stream
        }()
        var end: [String: Any]? { events.last { $0["type"] as? String == "end" } }
        var last: Attempt { attempts[attempts.count - 1] }
        func pass(_ seconds: Int) { at += .seconds(seconds) }
        /// Waits for the redial (its first delay is nothing, later ones a second).
        func redial(_ count: Int) async {
            let until = ContinuousClock.now + .seconds(3)
            while attempts.count < count && end == nil && ContinuousClock.now < until {
                try? await Task.sleep(for: .milliseconds(5))
            }
        }
    }

    @MainActor static func bounds(_ frame: (Int) -> [String: Any]) async {
        let untyped: [String: Any] = ["type": "end", "reason": "error", "complete": false,
                                      "message": "Soniox ended the dictation early"]
        // Whatever the shape of an end nobody confirmed, one replacement is asked once more.
        for shape in ["silent", "untyped error", "typed unconfirmed", "empty final"] {
            let rig = Rig()
            rig.stream.send(["type": "start"])
            for i in 0..<10 { rig.stream.send(frame(i)) }
            rig.last.receive(["type": "text", "partial": "Tell Anna", "heard_ms": 1000])
            rig.stream.send(["type": "stop"])
            for n in 1...5 where rig.end == nil {
                if n > 1 { rig.last.receive(["type": "text", "partial": "Tell Anna I am late", "heard_ms": 1000]) }
                switch shape {
                case "silent": rig.pass(13); _ = rig.stream.expire(at: rig.at)
                case "untyped error": rig.last.receive(untyped)
                case "typed unconfirmed": rig.last.receive(["type": "end", "reason": "error", "failure": "unconfirmed"])
                default:
                    rig.last.receive(["type": "text", "final": "", "partial": ""])
                    rig.last.receive(["type": "end", "reason": "stopped", "complete": true])
                }
                await rig.redial(n + 1)
            }
            precondition(rig.end?["failure"] as? String == "unconfirmed", shape)
            precondition(rig.attempts.count == 2, "\(shape): \(rig.attempts.count) attempts")
            rig.stream.close(cancel: true)
        }
        // A long recording whose replay keeps moving and drops once is finished.
        do {
            let rig = Rig()
            rig.stream.send(["type": "start"])
            for i in 0..<600 { rig.stream.send(frame(i)) }
            rig.last.receive(["type": "text", "partial": "Tell Anna", "heard_ms": 55_000])
            rig.last.failure()
            rig.stream.send(["type": "stop"])
            await rig.redial(2)
            for second in 1...27 {
                rig.pass(1)
                rig.last.receive(["type": "text", "partial": "Tell Anna \(second)", "heard_ms": second * 1100])
            }
            rig.last.failure()
            await rig.redial(3)
            for second in 1...55 {
                rig.pass(1)
                rig.last.receive(["type": "text", "partial": "Tell Anna \(second)", "heard_ms": second * 1100])
            }
            rig.last.receive(["type": "text", "final": "Tell Anna I am late.", "heard_ms": 60_000])
            rig.last.receive(["type": "end", "reason": "stopped", "complete": true])
            precondition(rig.end?["complete"] as? Bool == true)
            precondition(rig.attempts.count == 3)
        }
        // Links that keep dropping half way through do not keep it for ever.
        do {
            let rig = Rig()
            rig.stream.send(["type": "start"])
            for i in 0..<100 { rig.stream.send(frame(i)) }
            rig.last.receive(["type": "text", "partial": "Tell Anna", "heard_ms": 1000])
            rig.last.failure()
            rig.stream.send(["type": "stop"])
            var n = 1
            while rig.end == nil && n < 10 {
                n += 1
                await rig.redial(n)
                if rig.end != nil { break }
                rig.last.receive(["type": "text", "partial": "Tell Anna \(n)", "heard_ms": 2000])
                rig.last.receive(untyped.merging(["dropped": true]) { _, new in new })
            }
            precondition(rig.end?["failure"] as? String == "unconfirmed")
            precondition(rig.attempts.count <= 1 + RecoveringStream.maxDrops)
        }
        // Catching up and losing the link again does not restart the count.
        do {
            let rig = Rig()
            rig.stream.send(["type": "start"])
            for i in 0..<100 { rig.stream.send(frame(i)) }
            rig.last.receive(["type": "text", "partial": "Tell Anna", "heard_ms": 1000])
            rig.last.failure()
            rig.stream.send(["type": "stop"])
            await rig.redial(2)
            rig.pass(5)
            rig.last.receive(["type": "text", "partial": "Tell Anna I am late", "heard_ms": 10_000])
            rig.pass(20)
            rig.last.failure()
            await rig.redial(3)
            precondition(rig.end?["failure"] as? String == "unconfirmed", "the bound started again")
            precondition(rig.attempts.count == 2)
        }
        // A temporary key refused gets one new grant with the recording; a second says why.
        do {
            let refused: [String: Any] = ["type": "end", "reason": "error", "complete": false,
                "failure": "credential", "message": "Soniox refused the dictation credential (401)"]
            let rig = Rig()
            rig.stream.send(["type": "start"])
            for i in 0..<5 { rig.stream.send(frame(i)) }
            rig.last.receive(refused)
            await rig.redial(2)
            precondition(rig.attempts.count == 2 && rig.end == nil)
            precondition(rig.last.records.count == 6)
            rig.last.receive(refused)
            precondition(rig.end?["failure"] as? String == "unavailable")
            precondition(rig.attempts.count == 2)
        }
    }
}
