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

    private static func seconds(_ bytes: Int) -> Double { Double(bytes) / (2 * PCMChunker.sampleRate) }

    private func give(_ frame: Data) {
        bytes += frame.count
        stream?.send(["type": "audio", "data": frame.base64EncodedString()])
    }

    /// A record from a stream: words settle it; "heard" says how much has been listened to.
    private func heard(_ from: VoiceStream?, _ record: [String: Any]) {
        guard !closed, let from, from === stream else { return }
        guard record["type"] as? String == "heard" else {
            if !words, !HostedMessages.words(record).isEmpty {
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
