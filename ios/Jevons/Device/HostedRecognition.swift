// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import AVFoundation
import Foundation

/// Raw microphone audio cut into the frames the daemon's recognition
/// stream takes: signed 16-bit little-endian PCM, 16 kHz, mono.
/// Pure, so it is tested without a microphone.
struct PCMChunker {
    /// The audio the daemon is sent: 16 kHz, mono, 16-bit.
    static let sampleRate: Double = 16_000
    /// 100 ms of it: short enough for words to come back as they are
    /// said, and well under the daemon's frame limit (16,000 bytes).
    static let frameBytes = 3_200

    private var pending = Data()

    /// Adds audio and returns the whole frames now complete.
    mutating func append(_ pcm: Data) -> [Data] {
        pending.append(pcm)
        var frames: [Data] = []
        while pending.count >= Self.frameBytes {
            frames.append(pending.prefix(Self.frameBytes))
            pending = Data(pending.dropFirst(Self.frameBytes))
        }
        return frames
    }

    /// What is left that does not make a whole frame, and empties it: a
    /// stop sends it rather than drop the end of the owner's last word.
    mutating func flush() -> Data? {
        guard !pending.isEmpty else { return nil }
        defer { pending = Data() }
        return pending
    }

    /// Loudness of 16-bit little-endian samples on a 0...1 scale: the RMS
    /// as a fraction of full scale, lifted so that speech at a normal
    /// distance reaches the middle of the range.
    static func level(of pcm: Data) -> Double {
        let n = pcm.count / 2
        guard n > 0 else { return 0 }
        var sum = 0.0
        pcm.withUnsafeBytes { raw in
            let samples = raw.bindMemory(to: Int16.self)
            for i in 0..<n {
                let s = Double(Int16(littleEndian: samples[i])) / 32768
                sum += s * s
            }
        }
        // sqrt(x) of the RMS compresses the range so quiet speech shows.
        return min(1, (sum / Double(n)).squareRoot().squareRoot())
    }
}

/// How the daemon's words become app.on_speech events. Pure, so the protocol is tested without opening the microphone.
enum HostedMessages {
    /// What a module is told, if anything, of one message from the daemon
    /// while listening; `end` is set when the message ended the session.
    struct Outcome {
        var event: [String: Any]?
        var ended = false
    }

    /// What the module is told when a stopped listen ends without the
    /// daemon's last words.
    static let unfinished = "hosted: the last words did not arrive"

    /// The words so far: what the daemon calls final, then its provisional
    /// tail, as one string.
    static func words(_ m: [String: Any]) -> String {
        let text = ((m["final"] as? String) ?? "") + ((m["partial"] as? String) ?? "")
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// The words the recogniser was unsure of, when the daemon said so:
    /// lower-case words, in the order they were said, for the module to mark.
    static func withDoubts(_ event: [String: Any], _ m: [String: Any]) -> [String: Any] {
        let doubts = ((m["doubts"] as? [Any]) ?? []).compactMap { $0 as? String }.filter { !$0.isEmpty }
        guard !doubts.isEmpty else { return event }
        var e = event
        e["doubts"] = doubts
        return e
    }

    /// Which way the words came (engine: "hosted" through the Mac, "direct"
    /// from the provider) and, for a direct dictation, its session id and at
    /// the end the seconds of audio sent, which the module reports for the
    /// day's allowance.
    static func withLink(_ event: [String: Any], _ m: [String: Any]) -> [String: Any] {
        var e = event
        let engine = (m["engine"] as? String) ?? ""
        e["engine"] = engine.isEmpty ? "hosted" : engine
        if let session = m["session"] as? String, !session.isEmpty { e["session"] = session }
        if let seconds = m["seconds"] as? Double { e["seconds"] = seconds }
        return e
    }

    /// heard: the latest words (from the last text message).
    static func handle(_ m: [String: Any], heard: inout String) -> Outcome {
        switch m["type"] as? String {
        case "text":
            heard = words(m)
            return Outcome(event: withLink(withDoubts(["text": heard, "final": false], m), m))
        case "end":
            let reason = (m["reason"] as? String) ?? ""
            switch reason {
            case "stopped", "quiet", "limit", "replaced":
                // The session is over, not the failure of one: what was heard
                // is its final words (a module that is not finished listening
                // starts the next session). confirmed: the daemon says the
                // provider itself finished (complete). Without that (its
                // deadline passed, the provider went away, another listen
                // replaced this one) the last words are not known, and the
                // module does not send them by itself.
                let confirmed = (m["complete"] as? Bool) == true
                return Outcome(event: withLink(withDoubts(["text": heard, "final": true, "confirmed": confirmed], m), m), ended: true)
            default:
                // The daemon's fixed sentence, for the owner to read.
                let why = (m["message"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? "hosted recognition stopped"
                var failed: [String: Any] = ["error": "hosted: " + why]
                if let failure = m["failure"] as? String { failed["failure"] = failure }
                // A relayed failure says nothing more, as before; a direct one
                // names its link and the seconds already sent.
                return Outcome(event: m["engine"] == nil ? failed : withLink(failed, m), ended: true)
            }
        default:
            return Outcome()
        }
    }
}

/// Only the current listen owns these two databases. Microphone bytes
/// and transcripts never enter the persistent device or chat replicas.
@MainActor
final class SpeechPipe {
    private let session = PadReplica.newSession()
    private let client: DaemonClient
    private let mic: OutgoingRows
    private let words: PadReplica
    private var next = 1
    private var cursor: Int64 = 0
    private var dirty = false
    private var closing = false
    private var worker: Task<Void, Never>?
    private var poll: Task<Void, Never>?
    var receive: ([String: Any]) -> Void = { _ in }
    var failure: () -> Void = {}

    init(client: DaemonClient) throws {
        self.client = client
        mic = try OutgoingRows(path: ":memory:", ddl: "CREATE TABLE mic (pk INTEGER PRIMARY KEY, value TEXT NOT NULL)")
        words = try PadReplica(path: ":memory:", tables: ["words"])
    }

    func send(_ value: [String: Any]) {
        guard !closing else { return }
        do {
            let encoded = try JSONSerialization.data(withJSONObject: value)
            try mic.exec("INSERT INTO mic(pk,value) VALUES(?,?)", [String(next), String(decoding: encoded, as: UTF8.self)])
            next += 1
            dirty = true
            guard worker == nil else { return }
            worker = Task {
                defer { worker = nil }
                do {
                    while dirty {
                        dirty = false
                        _ = try await mic.send(to: client, kind: .mic, session: session)
                        if poll == nil && !closing { poll = Task { await listen() } }
                    }
                } catch { failed(error) }
            }
        } catch { failure() }
    }

    private func listen() async {
        do {
            while !Task.isCancelled {
                if try await client.pull(words, kind: .words, session: session) {
                    let rows = try words.query("SELECT pk,value FROM words WHERE pk>? ORDER BY pk", [Int(cursor)], readOnly: true)
                    for row in rows {
                        guard !closing else { return }
                        guard let key = row["pk"] as? Int64, key == cursor + 1,
                              let body = row["value"] as? String,
                              let value = try JSONSerialization.jsonObject(with: Data(body.utf8)) as? [String: Any]
                        else { throw URLError(.cannotParseResponse) }
                        cursor = key
                        receive(value)
                    }
                }
                try await Task.sleep(for: .milliseconds(100))
            }
        } catch { failed(error) }
    }

    private func failed(_ error: Error) {
        guard !closing else { return }
        if let refused = error as? DaemonClient.Failure, let words = DirectVoice.accessRefusal(refused.status) {
            receive(["type": "end", "reason": "error", "complete": false, "failure": "unavailable", "message": words])
        } else {
            failure()
        }
    }

    func close(cancel: Bool) {
        guard !closing else { return }
        receive = { _ in }
        failure = {}
        poll?.cancel()
        poll = nil
        if cancel { send(["type": "cancel"]) }
        closing = true
    }
}

@MainActor
final class HostedListener {
    var onEvent: ([String: Any]) -> Void = { _ in }
    var onLevel: (Double) -> Void = { _ in }

    var makePipe: () -> SpeechPipe? = { nil }
    /// The direct link for one dictation (DirectSpeechPipe), which falls
    /// back to makePipe's relay when it cannot be made.
    var makeDirect: (String) -> VoiceStream? = { _ in nil }
    private var pipe: VoiceStream?
    /// When the listen was asked for, its first words came, and the owner
    /// stopped: for the timing log.
    private var asked = ContinuousClock.now
    private var firstWords = false
    private var stoppedAt: ContinuousClock.Instant?
    private var tapInstalled = false
    /// Asks for the microphone (the owner may be a while answering); a
    /// refusal is the event to tell the module. Tests replace it.
    #if JEVONS_MAC_LAB
    private func requestPermission() async -> [String: Any]? { nil }
    private func openCapture(_ listener: HostedListener, _ mine: Int) throws {
        sendAudio(Data(count: PCMChunker.frameBytes))
    }
    #elseif targetEnvironment(simulator) && JEVONS_SIM_LAB
    private func requestPermission() async -> [String: Any]? { nil }
    /// The simulator lab's microphone is a file (SimLab.microphone), never
    /// the Mac's: played at the speed it was spoken, then silence.
    private func openCapture(_ listener: HostedListener, _ mine: Int) throws {
        let audio = SimLab.microphone()
        let capture = Capture()
        self.capture = capture
        Task { [weak self] in
            let clock = ContinuousClock()
            var due = clock.now, at = 0
            while let self, mine == self.session, self.live, self.capture === capture, !self.stopping || self.tailing {
                due += .milliseconds(100)
                try? await clock.sleep(until: due)
                guard mine == self.session, self.live, !self.stopping || self.tailing else { return }
                var frame = audio.subdata(in: min(at, audio.count)..<min(at + PCMChunker.frameBytes, audio.count))
                at += PCMChunker.frameBytes
                frame.append(Data(count: PCMChunker.frameBytes - frame.count))
                self.sendAudio(frame)
                self.onLevel(PCMChunker.level(of: frame))
            }
        }
    }
    #else
    var requestPermission: () async -> [String: Any]? = { await Microphone.permission() }
    /// Opens the microphone for a session. Tests replace it.
    var openCapture: ((HostedListener, Int) throws -> Void) = { try $0.startCapture($1) }

    #endif
    private let engine = AVAudioEngine()
    /// Each listen is a session; callbacks from an older one are ignored.
    private var session = 0
    private var live = false
    private var stopping = false
    /// The owner stopped and the microphone is still sending its tail
    /// (stopTail): the words said just before the tap.
    private var tailing = false
    private var capture: Capture?
    private var heard = ""

    /// How long the microphone still sends after a stop. A stop is the
    /// end of the audio, never a drop of it: the owner's last word is in
    /// the buffers on their way when they tap (2026-12-18, a dictation
    /// ended "…for it to not" and lost "happen.").
    static let stopTail: Duration = .milliseconds(500)

    /// The owner's audio is sent only while listening.
    var isListening: Bool { live }

    /// direct: the module asks for the direct link (owner, 2026-12-14);
    /// dictation is its own id for this dictation, which the service's
    /// credential and the usage report carry. wait: a hands-free turn nobody
    /// has spoken in yet: nothing is sent until someone does (WaitingStream).
    func listen(topic: String?, thread: String?, direct: Bool = false, dictation: String? = nil, wait: Bool = false) {
        end(emit: nil)
        session += 1
        let mine = session
        live = true
        stopping = false
        heard = ""
        asked = .now
        firstWords = false
        stoppedAt = nil
        let id = direct ? ((dictation?.isEmpty ?? true) ? UUID().uuidString : dictation) : nil
        Task { await start(mine, topic: topic, thread: thread, direct: id, wait: wait) }
    }

    /// The owner is done: no more audio, and the daemon sends the rest.
    func stop() {
        guard !stopping else { return }
        guard live else {
            session += 1 // a listen still asking for permission does not start
            return
        }
        stopping = true
        stoppedAt = .now
        guard pipe != nil else {
            stopCapture()
            // The owner is done before the microphone was opened (the
            // permission prompt is still up): nothing will be opened, and
            // the module hears once that there was nothing.
            finish(["text": heard, "final": true, "confirmed": true, "engine": "hosted"])
            return
        }
        guard tapInstalled else {
            stopPipe()
            return
        }
        // The microphone sends its tail, then the stop goes.
        tailing = true
        let mine = session
        Task { [weak self] in
            try? await Task.sleep(for: Self.stopTail)
            guard let self, mine == self.session, self.live, self.stopping, self.tailing else { return }
            self.stopPipe()
        }
    }

    /// The tail is sent: the capture ends, what did not make a whole frame
    /// goes, and the daemon is told to send the rest.
    private func stopPipe() {
        tailing = false
        stopCapture()
        if let rest = capture?.chunker.flush() { sendAudio(rest) }
        capture = nil
        send(["type": "stop"])
    }

    /// The app is leaving the foreground, or the module that asked is gone:
    /// close everything now and say nothing, as the platform recogniser's
    /// listen does; the module's own handlers (on_lifecycle, reset) take it
    /// from there.
    func interrupt() {
        guard live else { return }
        end(emit: nil)
    }

    private func start(_ mine: Int, topic: String?, thread: String?, direct: String?, wait: Bool) async {
        guard mine == session, live, !stopping else { return }
        if let refused = await requestPermission() { return fail(mine, refused) }
        // The owner may have stopped, closed the sheet or started playback
        // while the prompt was up: then nothing is opened, however it ended.
        guard mine == session, live, !stopping else { return }
        let link: () -> VoiceStream? = { [weak self] in
            if let direct { return self?.makeDirect(direct) }
            return self?.makePipe()
        }
        let make: () -> VoiceStream? = { RecoveringStream(make: link) }
        let made: VoiceStream?
        if wait {
            made = WaitingStream(room: room, opening: { [weak self] in self?.opening($0) }, make: make)
            HostLog.i("voice", "hands-free waits for a voice; nothing is sent")
        } else {
            made = make()
        }
        guard let conversation = made else { return fail(mine, ["error": "hosted: unavailable"]) }
        pipe = conversation
        conversation.failure = { [weak self] in self?.fail(mine, ["error": "hosted: connection interrupted"]) }
        conversation.receive = { [weak self] value in
            guard let self, mine == self.session, self.live else { return }
            if let on = value["mending"] as? Bool { return self.onEvent(["mending": on]) }
            if value["type"] as? String == "local_quiet" {
                return self.onEvent(["local_quiet": value["seconds"] as? Int ?? 0])
            }
            if value["type"] as? String == "capacity" {
                self.stop()
                self.onEvent(["capacity": true])
                return
            }
            let outcome = HostedMessages.handle(value, heard: &self.heard)
            var event = outcome.event
            // The direct link was not made and the relay stood in: the module shows why.
            if event != nil, let why = self.direct?.problem { event?["relayed"] = why }
            let engine = (event?["engine"] as? String) ?? "hosted"
            if event?["text"] != nil, !self.firstWords, !self.unspoken {
                self.firstWords = true
                let ms = DirectVoice.ms(self.asked, .now)
                HostLog.i("voice", "timing: dictation \(engine) first_words_ms=\(ms)")
                // For the dictation's state (the module writes it); never shown to the owner.
                event?["first_words_ms"] = ms
                if let warm = self.direct?.warm { event?["warm"] = warm }
            }
            if outcome.ended {
                if let stoppedAt = self.stoppedAt {
                    HostLog.i("voice", "timing: dictation \(engine) stop_to_final_ms=\(DirectVoice.ms(stoppedAt, .now))")
                }
                self.finish(event)
            } else if let event { self.onEvent(event) }
        }
        var begin: [String: Any] = ["type": "start"]
        if let topic, !topic.isEmpty { begin["topic"] = topic }
        // The thread the chat is bound to: the daemon puts the conversation
        // into the brief only for the thread it is bound to, and not
        // without this.
        if let thread, !thread.isEmpty { begin["thread"] = thread }
        send(begin)
        do {
            try openCapture(self, mine)
        } catch {
            return fail(mine, ["error": Self.captureFailed])
        }
        // The microphone is open: only now is the owner being listened to.
        if mine == session, live { onEvent(["started": true]) }
    }

    /// The direct link in use, or nil: relayed, or nobody has spoken yet.
    private var direct: DirectSpeechPipe? {
        let active = (pipe as? WaitingStream)?.stream ?? pipe
        return (active as? RecoveringStream)?.current as? DirectSpeechPipe
    }

    /// Still waiting for a voice: an end now has no words to time.
    private var unspoken: Bool { (pipe as? WaitingStream).map { $0.stream == nil } ?? false }

    /// What the waits have learnt of the noise around, from one listen to the next.
    private let room = NoiseAround()

    /// A voice (or a noise like one) began, or was a noise after all: for the
    /// log and the timings.
    private func opening(_ open: Bool) {
        let ms = DirectVoice.ms(asked, .now)
        HostLog.i("voice", open ? "hands-free heard a voice after waiting ms=\(ms)"
            : "hands-free heard a noise, no words; waits again, sent for ms=\(ms)")
        // The time to the first words is counted from the voice, not from the start of the wait.
        asked = .now
    }

    /// What the module is told when the microphone could not be opened.
    static let captureFailed = "hosted: the microphone could not be opened"

    fileprivate func startCapture(_ mine: Int) throws {
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0,
              let target = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: PCMChunker.sampleRate, channels: 1, interleaved: true),
              let converter = AVAudioConverter(from: format, to: target)
        else { throw HostedError.noMicrophone }
        try AVAudioSession.sharedInstance().setCategory(.record, mode: .measurement, options: .duckOthers)
        try AVAudioSession.sharedInstance().setActive(true, options: .notifyOthersOnDeactivation)
        let ratio = PCMChunker.sampleRate / format.sampleRate
        let capture = Capture()
        self.capture = capture
        input.installTap(onBus: 0, bufferSize: 1024, format: format) { [weak self] buffer, _ in
            let capacity = AVAudioFrameCount(Double(buffer.frameLength) * ratio) + 32
            guard let out = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: capacity) else { return }
            var given = false
            var failure: NSError?
            converter.convert(to: out, error: &failure) { _, status in
                if given { status.pointee = .noDataNow; return nil }
                given = true
                status.pointee = .haveData
                return buffer
            }
            guard failure == nil, out.frameLength > 0, let samples = out.int16ChannelData else { return }
            let pcm = Data(bytes: samples[0], count: Int(out.frameLength) * 2)
            let frames = capture.chunker.append(pcm)
            DispatchQueue.main.async { [weak self] in
                guard let self, mine == self.session, self.live, !self.stopping || self.tailing else { return }
                // A level for each frame, ten a second: not for each buffer.
                for frame in frames {
                    self.sendAudio(frame)
                    self.onLevel(PCMChunker.level(of: frame))
                }
            }
        }
        tapInstalled = true
        engine.prepare()
        try engine.start()
        BusyState.shared.capturing = true
    }

    private final class Capture: @unchecked Sendable {
        var chunker = PCMChunker()
    }

    private func fail(_ mine: Int, _ event: [String: Any]) {
        guard mine == session else { return }
        finish(event)
    }

    /// Ends the session and tells the module once.
    private func finish(_ event: [String: Any]?) {
        end(emit: event)
    }

    private func end(emit event: [String: Any]?) {
        let wasLive = live
        live = false
        tailing = false
        stopCapture()
        capture = nil
        pipe?.close(cancel: event == nil || event?["error"] != nil)
        pipe = nil
        if wasLive {
            session += 1
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            if let event { onEvent(event) }
        }
    }

    private func stopCapture() {
        if engine.isRunning { engine.stop() }
        if tapInstalled {
            engine.inputNode.removeTap(onBus: 0)
            tapInstalled = false
        }
        BusyState.shared.capturing = false
        Loudness.shared.ended()
    }

    private func send(_ m: [String: Any]) {
        pipe?.send(m)
    }

    /// One frame of audio. RecoveringStream owns the in-memory copy until completion.
    private func sendAudio(_ frame: Data) {
        send(["type": "audio", "data": frame.base64EncodedString()])
    }

    private enum HostedError: LocalizedError {
        case noMicrophone
        var errorDescription: String? { "no microphone is available" }
    }
}
