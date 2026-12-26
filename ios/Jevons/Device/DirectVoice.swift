// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import UIKit

/// The direct voice link (owner, 2026-12-14): this device reaches the recognition
/// provider itself with a credential the service issues for one session.
///
/// The credential is this file's alone. It is fetched over the authenticated
/// HTTPS channel (never sqlpipe), held in a `VoiceGrant` in memory for the one
/// session it is for, and dropped with it. It is never handed to Luau, written
/// to a replica, defaults, file or the keychain, logged, or put in an error's
/// words: `VoiceGrant.description` names only the provider, and a
/// `VoiceProblem` carries only words the owner can act on.
enum DirectVoice {
    /// Whether a provider address may be used (ProviderAddress). The Mac
    /// and simulator labs also take loopback, where a fake provider runs.
    static func secure(_ url: String) -> Bool {
        #if JEVONS_MAC_LAB || (targetEnvironment(simulator) && JEVONS_SIM_LAB)
        return ProviderAddress.allowed(url, lab: true)
        #else
        return ProviderAddress.allowed(url, lab: false)
        #endif
    }

    /// When a report goes unanswered it is sent again after these waits:
    /// about a minute in all, well inside the ten minutes the service still
    /// takes it (credential.go, reportGrace).
    static let reportRetry: [Duration] = [.seconds(15), .seconds(45)]

    /// Tells the service how a recognition grant was used: when it ended,
    /// with the seconds of audio sent. The
    /// service holds the most the grant allows until it hears, so a report
    /// that goes unanswered is sent again: the report is idempotent and
    /// names the grant by its id alone. It may be sent as the app leaves the
    /// foreground, so it asks for the time to finish. afterFirstTry runs once
    /// the first try is answered or has failed.
    @MainActor
    static func report(_ client: DaemonClient, grant: String, dictation: String, seconds: Double, ended: Bool,
                       afterFirstTry: (() -> Void)? = nil) {
        let background = BackgroundTime()
        background.id = UIApplication.shared.beginBackgroundTask(withName: "dictation report") {
            MainActor.assumeIsolated { background.end() }
        }
        let body: [String: Any] = ["grant": grant, "session": dictation, "seconds": seconds, "ended": ended]
        Task { @MainActor in
            defer { background.end() }
            var answered = await sendReport(client, body)
            afterFirstTry?()
            for wait in reportRetry where !answered {
                try? await Task.sleep(for: wait)
                answered = await sendReport(client, body)
            }
            if !answered { HostLog.w("voice", "dictation report not delivered; the seconds held for it stay charged for today") }
        }
    }

    /// One try: true once the service has answered for good, false to try again.
    @MainActor
    private static func sendReport(_ client: DaemonClient, _ body: [String: Any]) async -> Bool {
        do {
            let status = try await client.voiceDictation(body)
            if (200..<300).contains(status) { return true }
            if status == 429 || status >= 500 { return false }
            HostLog.w("voice", "dictation report refused (\(status))")
            return true
        } catch {
            return false
        }
    }

    /// Tells the service that dictation is likely, so it keeps a key ready
    /// on the Mac for this device's next tap (DirectAhead). No key comes
    /// back: true when the service took the note.
    @MainActor
    static func likely(_ client: DaemonClient) async -> Bool {
        guard client.padToken != nil else { return false }
        do {
            let (status, _) = try await client.voiceCredential(["kind": "recognition"])
            if status != 204 { HostLog.w("voice", "dictation likely, not noted (\(status))") }
            return status == 204
        } catch {
            HostLog.w("voice", "dictation likely, not noted (the Mac could not be reached)")
            return false
        }
    }

    static func accessRefusal(_ status: Int) -> String? {
        switch status {
        case 401: return "this device is no longer paired"
        case 403: return "chat is off for this device"
        default: return nil
        }
    }

    /// One session's credential from the service, or the owner's words for why not.
    @MainActor
    static func grant(_ client: DaemonClient, _ ask: [String: Any]) async throws -> VoiceGrant {
        guard client.padToken != nil else { throw VoiceProblem("this device is not paired", unavailable: true) }
        let status: Int
        let body: Data
        do {
            (status, body) = try await client.voiceCredential(ask)
        } catch {
            throw VoiceProblem("the Mac could not be reached for the voice link")
        }
        let answer = ((try? JSONSerialization.jsonObject(with: body)) as? [String: Any]) ?? [:]
        guard (200..<300).contains(status) else {
            let why = (answer["problem"] as? String) ?? ""
            if let access = accessRefusal(status) { throw VoiceProblem(access, unavailable: true) }
            switch status {
            case 404: throw VoiceProblem("the Mac does not offer a direct voice link yet")
            case 400, 409, 422: throw VoiceProblem(why.isEmpty ? "declined (\(status))" : why, declined: true)
            default:
                if answer["failure"] as? String == "unavailable" { throw VoiceProblem(why, unavailable: true) }
                if answer["quiet"] as? Bool == true { throw VoiceProblem(why, quiet: true) }
                throw VoiceProblem(why.isEmpty ? "the Mac refused the voice link (\(status))" : why)
            }
        }
        return try VoiceGrant(answer)
    }

    static func ms(_ from: ContinuousClock.Instant, _ to: ContinuousClock.Instant) -> Int {
        let d = to - from
        return Int(d.components.seconds * 1000 + d.components.attoseconds / 1_000_000_000_000_000)
    }
}

/// Time asked for to finish a request as the app leaves the foreground.
@MainActor
private final class BackgroundTime {
    var id = UIBackgroundTaskIdentifier.invalid
    func end() {
        guard id != .invalid else { return }
        UIApplication.shared.endBackgroundTask(id)
        id = .invalid
    }
}

/// What went wrong, in words the owner can act on. Never a credential or a provider body.
struct VoiceProblem: Error, CustomStringConvertible {
    let words: String
    /// The service declined this session (a reply not to be read, a bad
    /// request): no relay either.
    let declined: Bool
    /// The service expects the relay to carry this dictation (the device
    /// has its three live keys): nothing went wrong, so the owner is told
    /// nothing. The words are for the log.
    let quiet: Bool
    let unavailable: Bool
    init(_ words: String, declined: Bool = false, quiet: Bool = false, unavailable: Bool = false) {
        self.words = words
        self.declined = declined
        self.quiet = quiet
        self.unavailable = unavailable
    }
    var description: String { words }
}

/// One session's credential and how to use it.
struct VoiceGrant: CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
    /// The service's name for a recognition grant, for this host's reports on it. Not secret.
    let id: String
    let provider, url, body: String
    let header: [String: String]
    let maxSeconds: Int
    let relayForSeconds: Int
    /// The key was kept warm on the Mac ahead of the tap: for the timing log.
    let warm: Bool

    init(_ m: [String: Any]) throws {
        relayForSeconds = m["relay_for_seconds"] as? Int ?? 0
        warm = m["warm"] as? Bool ?? false
        id = (m["id"] as? String) ?? ""
        provider = (m["provider"] as? String) ?? ""
        url = (m["url"] as? String) ?? ""
        body = (m["body"] as? String) ?? ""
        maxSeconds = Int(PadValue.num(m["max_seconds"]) ?? 0)
        var h: [String: String] = [:]
        for (k, v) in (m["header"] as? [String: Any]) ?? [:] { h[k] = "\(v)" }
        header = h
        // A credential with no end is a key that was not made for this session: it is not used,
        // and the relay carries the dictation. When it ends is the provider's to enforce, never
        // judged here by this device's clock.
        let expires = m["expires"] as? String ?? ""
        guard !provider.isEmpty, DirectVoice.secure(url), !expires.isEmpty else { throw VoiceProblem("the Mac gave an unusable voice link") }
    }

    func request(_ to: URL) -> URLRequest {
        var r = URLRequest(url: to, timeoutInterval: 15)
        for (k, v) in header { r.setValue(v, forHTTPHeaderField: k) }
        return r
    }

    /// Never the credential, however the grant is printed or dumped.
    var description: String { "VoiceGrant[\(provider)]" }
    var debugDescription: String { description }
    var customMirror: Mirror { Mirror(self, children: ["provider": provider]) }
}

/// The words a recogniser was unsure of, as internal/voice/provider.go's
/// Doubts finds them for the relay, so a direct dictation marks the same words.
enum VoiceWords {
    /// The confidence below which a word is shown as one the recogniser may have misheard.
    static let doubtThreshold = 0.75

    struct Token {
        let text: String
        let confidence: Double?
    }

    /// The doubted words in the order said, lower case and without the
    /// punctuation around them. A word made of several pieces (a piece with no
    /// leading space continues the word before it) takes the least confidence
    /// of its pieces; pieces of unknown confidence are never doubted.
    static func doubts(_ tokens: [Token]) -> [String] {
        var out: [String] = []
        var word = ""
        var low = false, known = false
        func flush() {
            let w = normal(word)
            if !w.isEmpty && known && low { out.append(w) }
            word = ""
        }
        for t in tokens where !t.text.isEmpty {
            if let first = t.text.first, first == " " || first == "\n" {
                flush()
                low = false
                known = false
            }
            word += t.text
            if let c = t.confidence {
                known = true
                if c < doubtThreshold { low = true }
            }
        }
        flush()
        return out
    }

    /// Lower-case letters and digits, with apostrophes inside the word kept.
    static func normal(_ w: String) -> String {
        var s = ""
        for scalar in w.lowercased().unicodeScalars {
            if CharacterSet.letters.contains(scalar) || CharacterSet.decimalDigits.contains(scalar) || scalar == "'" {
                s.unicodeScalars.append(scalar)
            } else if scalar == "\u{2019}" {
                s.append("'")
            }
        }
        return s.trimmingCharacters(in: CharacterSet(charactersIn: "'"))
    }
}

/// Soniox's responses as the relay's records (internal/voice/soniox.go reads
/// them the same way): the words made final so far, the provisional tail, the
/// doubted words, and the end. Pure, so it is tested without a network.
struct SonioxReader {
    private var finalText = ""
    var empty: Bool { finalText.isEmpty }
    private var finalTokens: [VoiceWords.Token] = []
    var maxSeconds = 0
    /// A waiting or recovering listen needs progress during quiet stretches.
    var waited = false

    static func seconds(_ bytes: Int) -> Double { Double(bytes) / (2 * PCMChunker.sampleRate) }

    /// The error a Soniox response carries; 0 for none or an unreadable one.
    static func errorCode(_ text: String) -> Int {
        guard let r = (try? JSONSerialization.jsonObject(with: Data(text.utf8))) as? [String: Any] else { return 0 }
        return Int(PadValue.num(r["error_code"]) ?? 0)
    }

    private var finalWordEnd: Double?
    private var finalAudio: Double?

    static func unavailable(_ status: Int) -> Bool { status == 401 || status == 402 || status == 403 }

    mutating func read(_ text: String, stopping: Bool, bytesSent: Int) -> [[String: Any]] {
        guard let r = (try? JSONSerialization.jsonObject(with: Data(text.utf8))) as? [String: Any] else {
            return [end("error", complete: false, message: "Soniox sent something unreadable", bytesSent: bytesSent)]
        }
        let code = Int(PadValue.num(r["error_code"]) ?? 0)
        if code != 0 {
            let type = r["error_type"] as? String ?? ""
            var record = end("error", complete: false, message: refusal(code, type), bytesSent: bytesSent)
            if Self.unavailable(code), type != "temp_api_key_session_expired" { record["failure"] = "unavailable" }
            return [record]
        }
        var out: [[String: Any]] = []
        let tokens = (r["tokens"] as? [Any]) ?? []
        var partial = ""
        if let ms = PadValue.num(r["final_audio_proc_ms"]) { finalAudio = max(finalAudio ?? 0, ms) }
        var partialTokens: [VoiceWords.Token] = []
        for case let t as [String: Any] in tokens {
            let piece = (t["text"] as? String) ?? ""
            if piece == "<fin>" || piece == "<end>" { continue }
            let token = VoiceWords.Token(text: piece, confidence: (t["confidence"] as? NSNumber)?.doubleValue)
            if PadValue.bool(t["is_final"]) {
                finalText += piece
                finalTokens.append(token)
                if let end = PadValue.num(t["end_ms"]) { finalWordEnd = end }
                else if piece.contains(where: { $0.isLetter || $0.isNumber }) { finalWordEnd = nil }
            } else {
                partial += piece
                partialTokens.append(token)
            }
        }
        if !tokens.isEmpty {
            var words: [String: Any] = ["type": "text", "final": finalText, "partial": partial]
            words["heard_ms"] = r["total_audio_proc_ms"]
            words["final_ms"] = finalAudio
            words["final_word_end_ms"] = finalWordEnd
            let doubts = VoiceWords.doubts(finalTokens + partialTokens)
            if !doubts.isEmpty { words["doubts"] = doubts }
            out.append(words)
        } else if waited, let heard = (r["total_audio_proc_ms"] as? NSNumber)?.doubleValue {
            // Listened to, and no words so far: a hands-free wait goes on after a noise (WaitingStream).
            out.append(["type": "heard", "seconds": heard / 1000])
        }
        if PadValue.bool(r["finished"]) {
            if stopping {
                out.append(["type": "text", "final": finalText, "partial": ""])
                out.append(end("stopped", complete: true, message: "", bytesSent: bytesSent))
            } else {
                out.append(end("error", complete: false, message: "Soniox ended the dictation early", bytesSent: bytesSent))
            }
        }
        return out
    }

    func end(_ reason: String, complete: Bool, message: String, bytesSent: Int) -> [String: Any] {
        var m: [String: Any] = ["type": "end", "reason": reason, "complete": complete, "seconds": Self.seconds(bytesSent)]
        if !message.isEmpty { m["message"] = message }
        let doubts = VoiceWords.doubts(finalTokens)
        if !doubts.isEmpty { m["doubts"] = doubts }
        return m
    }

    /// Soniox's refusal in the owner's words; its own message is the service's, kept out.
    func refusal(_ code: Int, _ type: String) -> String {
        if type == "temp_api_key_session_expired" {
            return "Dictation reached its \(max(1, maxSeconds / 60))-minute limit. Review the draft."
        }
        if Self.unavailable(code) { return "Soniox refused the dictation credential (\(code))" }
        if code == 429 { return "Soniox is busy (429). Try again shortly." }
        return "Soniox stopped the dictation (\(code))"
    }
}

/// Tells the service, while dictation is likely, that it is (the Overseer,
/// 2026-12-14), so it keeps a recognition key ready on the Mac for this
/// device's next tap and the first words are not held up by a key request
/// to Soniox. Luau says when (host.prepare_listen); while it is and the app
/// is active, a note goes every 20 s, and again just after a tap, so the
/// next dictation finds a key too. No key comes back: the key leaves the Mac
/// only as a tap's own credential, so nothing made ahead is on this device.
@MainActor
final class DirectAhead {
    /// How often the note goes while dictation is likely: inside the service's 45 s.
    static let every: Duration = .seconds(20)

    /// The paired client, or nil when there is none.
    var client: () -> DaemonClient? = { nil }
    /// The most the service can ask the pad to dictate through the relay: a key's whole life
    /// (credential.go keyLife, 335 s) with room to spare. A hint is a waiting time, never a
    /// sentence. (The same bound as DirectVoice.Ahead.MAX_RELAY_FOR_SECONDS on Android.)
    static let maxRelayFor = 600

    /// When the service frees its oldest direct slot, counted on a clock that runs through
    /// sleep (ContinuousClock), as the service counts it: never read from the wall clock.
    private var relayUntil: ContinuousClock.Instant?
    var useRelay: Bool { relayUntil.map { $0 > .now } ?? false }

    func routeNext(_ seconds: Int) {
        if seconds > 0 { relayUntil = .now + .seconds(min(seconds, Self.maxRelayFor)) }
    }

    private var wanted = false
    private var active = true
    private var sending = false
    private var timer: Task<Void, Never>?
    /// When the service last took a note: the lab waits on it before a tap.
    private(set) var noted: ContinuousClock.Instant?

    /// Whether dictation is likely now.
    func want(_ on: Bool) {
        wanted = on
        if on { note() } else { stop() }
    }

    /// The app left the foreground: no note goes until it is back.
    func pause() {
        active = false
        stop()
    }

    func resume() {
        active = true
        if wanted { note() }
    }

    /// A tap took the warm key: another is asked for now.
    func tapped() {
        noted = nil
        if wanted, active { note() }
    }

    private func stop() {
        timer?.cancel()
        timer = nil
        noted = nil
    }

    private func note() {
        timer?.cancel()
        timer = Task { [weak self] in
            try? await Task.sleep(for: Self.every)
            guard !Task.isCancelled else { return }
            self?.note()
        }
        guard wanted, active, !sending, !useRelay, let client = client() else { return }
        sending = true
        Task {
            let took = await DirectVoice.likely(client)
            sending = false
            if took, wanted, active { noted = .now }
        }
    }
}

extension SpeechPipe: VoiceStream {}

/// One hosted listen over the direct link: the microphone goes from this
/// device to Soniox's real-time WebSocket with a credential the service
/// issued for this dictation alone.
///
/// Each record it hands on also says engine = "direct", the dictation's
/// session id and, at the end, the seconds of audio sent. This pipe, not
/// the module, tells the service how its grant was used (DirectVoice.report),
/// however the listen ends, the app leaving the foreground included.
///
/// Audio captured before the provider's stream is open waits here. If the
/// link cannot be made before the stream opens, the waiting audio and the
/// rest go through the relay instead, nothing lost, and `problem` says why,
/// for the owner to see. The audio sent is kept until the provider first
/// answers, up to `maxReplay` frames, so a refusal of the stream's start
/// (its context, its key) before any answer goes the relayed way too, that
/// audio first. Once it has answered, RecoveringStream owns replay after
/// a failure, including a failure while the last words are outstanding.
///
/// The start message tells the recogniser the owner's context; the service
/// makes it at the tap, with the credential. The credential is the key the
/// service kept warm on the Mac when dictation was likely (DirectAhead), or
/// one made for the tap. When the device has its three live keys the service
/// says to use the relay, quietly: the owner is shown nothing.
@MainActor
final class DirectSpeechPipe: VoiceStream {
    /// A redial may bring the entire recording at once, including its stop tail.
    static let maxWaiting = RecoveringStream.sealFrames + 10
    /// Audio kept for the relay for one retry: fifteen seconds.
    static let maxReplay = 150
    /// The longest the relay waits for the service to answer the grant's ending report.
    static let preRelayReport: Duration = .milliseconds(2500)

    let dictation: String
    private let client: DaemonClient
    /// Told when a tap took the key kept warm, so another is asked for.
    private let ahead: DirectAhead?
    private let makeRelay: () -> SpeechPipe?
    private var reader = SonioxReader()
    private var start: [String: Any]?
    private var waiting: [[String: Any]] = []
    private var socket: URLSessionWebSocketTask?
    private var urlSession: URLSession?
    private var relay: SpeechPipe?
    private var open = false, stopped = false, closed = false, done = false
    private var bytes = 0
    /// The grant in use; whether its end has been reported.
    private var grantID = ""
    private var reported = false
    /// The relay is about to stand in: nothing more goes to the provider.
    private var relaying = false
    /// Complete audio sent so far, or nil past maxReplay.
    private var sent: [[String: Any]]? = []
    private let asked = ContinuousClock.now
    /// Why the direct link was not used, when the relay stood in; nil otherwise.
    private(set) var problem: String?
    /// Whether the key this dictation used was kept warm on the Mac; nil
    /// until it has one.
    private(set) var warm: Bool?

    var receive: ([String: Any]) -> Void = { _ in } {
        didSet { relay?.receive = receive }
    }
    var failure: () -> Void = {} {
        didSet { relay?.failure = failure }
    }

    init(client: DaemonClient, ahead: DirectAhead?, dictation: String, makeRelay: @escaping () -> SpeechPipe?) {
        self.client = client
        self.ahead = ahead
        self.dictation = dictation
        self.makeRelay = makeRelay
    }

    /// The seconds of audio sent to the provider so far.
    var seconds: Double { SonioxReader.seconds(bytes) }

    /// The seconds of audio in frames, rounded up: what a relay is told it
    /// gets at once.
    static func backlogSeconds(_ frames: [[String: Any]]) -> Int {
        let bytes = frames.reduce(0) { $0 + ((($1["data"] as? String).flatMap { Data(base64Encoded: $0) })?.count ?? 0) }
        let perSecond = Int(2 * PCMChunker.sampleRate)
        return (bytes + perSecond - 1) / perSecond
    }

    func send(_ value: [String: Any]) {
        guard !closed else { return }
        if let relay { return relay.send(value) }
        switch value["type"] as? String {
        case "start":
            start = value
            waited = PadValue.bool(value[WaitingStream.waited])
            reader.waited = waited || PadValue.bool(value["progress"])
            Task { await connect() }
        case "audio":
            // Once the listen has ended (it fell behind), nothing more is taken.
            guard !stopped, !done else { return }
            guard waiting.count < (relaying ? Self.maxWaiting + Self.maxReplay : Self.maxWaiting) + (waited ? FirstSpeech.kept : 0) else {
                return fellBehind()
            }
            waiting.append(value)
            pump()
        case "stop":
            guard !stopped else { return }
            stopped = true
            pump()
        default:
            break
        }
    }

    private func connect() async {
        if ahead?.useRelay == true { return toRelay("scheduled relay", quiet: true) }
        let grant: VoiceGrant
        do {
            grant = try await DirectVoice.grant(client, ["kind": "recognition", "session": dictation])
        } catch let p as VoiceProblem {
            if p.unavailable || p.declined { return lost(p.words, failure: "unavailable") }
            return toRelay(p.words, quiet: p.quiet)
        } catch {
            return toRelay("the voice link could not be made")
        }
        HostLog.i("voice", "timing: dictation direct credential_ms=\(DirectVoice.ms(asked, .now)) ahead=\(grant.warm ? 1 : 0)")
        // The key kept warm went to this dictation: the next one is asked for now.
        ahead?.routeNext(grant.relayForSeconds)
        if grant.warm { ahead?.tapped() }
        warm = grant.warm
        // From here the service hears how this grant ended, whichever way that is.
        grantID = grant.id
        // Closed while the grant was on its way: nothing was sent.
        guard !closed else { return reportEnd() }
        guard let url = URL(string: grant.url) else { return toRelay("the Mac gave an unusable voice link") }
        reader.maxSeconds = grant.maxSeconds
        let events = SocketEvents()
        let task = URLSession(configuration: .ephemeral, delegate: events, delegateQueue: nil)
        let ws = task.webSocketTask(with: grant.request(url))
        // The start message was made by the service at the tap: the owner's context as of now.
        let body = grant.body
        events.opened = { [weak self, weak ws] in
            Task { @MainActor in
                guard let self, let ws, ws === self.socket else { return }
                self.opened(ws, startMessage: body)
            }
        }
        events.ended = { [weak self, weak ws] why, status in
            Task { @MainActor in
                guard let self, let ws, ws === self.socket else { return }
                self.ended(why, status: status)
            }
        }
        urlSession = task
        socket = ws
        ws.resume()
    }

    private func opened(_ ws: URLSessionWebSocketTask, startMessage: String) {
        guard !closed else { return }
        open = true
        HostLog.i("voice", "timing: dictation direct open_ms=\(DirectVoice.ms(asked, .now))")
        ws.send(.string(startMessage)) { _ in }
        pump()
        listen(ws)
    }

    // Match the relay: 100 ms PCM frames, with a small margin to catch up.
    static let frameDelay: Duration = .milliseconds(90)
    /// How late a frame may go and the next still keep its time. The time
    /// between frames is counted from when each was due, not from when it
    /// went: counted from when it went, every delay was added to all the
    /// audio after it, and the words came later and later (the Fold, 9 s
    /// after a 23 s dictation, 2026-12-25).
    static let late: Duration = .milliseconds(500)
    private var due: ContinuousClock.Instant?
    private var pacing = false
    /// What a listen heard while its link opened is already past: the time
    /// the link took, and in hands-free the second before the voice. It goes at five times the speed it was spoken, at most
    /// quickFrames of it, so the first words are not late (Soniox takes brief
    /// bursts and catches up: docs.soniox.com/stt/rt/error-handling). The
    /// relay does the same (voice.go).
    static let quickFrames = 30
    static let quickDelay: Duration = .milliseconds(20)
    private var paced = 0
    private var waited = false
    private var sentStop = false

    private func pump() {
        guard open, !closed, !done, !relaying, !pacing, let socket else { return }
        guard !waiting.isEmpty else {
            if stopped && !sentStop {
                sentStop = true
                sendStop()
            }
            return
        }
        pacing = true
        sendAudio(waiting.removeFirst())
        let now = ContinuousClock.now
        let next = max(due ?? now, now - Self.late)
            + (!waiting.isEmpty && paced < Self.quickFrames ? Self.quickDelay : Self.frameDelay)
        due = next
        paced += 1
        Task { [weak self] in
            try? await Task.sleep(until: next, clock: .continuous)
            guard let self, self.socket === socket else { return }
            self.pacing = false
            self.pump()
        }
    }

    private func listen(_ ws: URLSessionWebSocketTask) {
        ws.receive { [weak self] result in
            Task { @MainActor in
                guard let self, ws === self.socket, !self.closed else { return }
                switch result {
                case .success(.string(let text)):
                    self.message(text)
                    if !self.done { self.listen(ws) }
                case .success(.data(let data)):
                    self.message(String(decoding: data, as: UTF8.self))
                    if !self.done { self.listen(ws) }
                case .success:
                    self.listen(ws)
                case .failure:
                    self.ended("Soniox closed the dictation", status: (ws.response as? HTTPURLResponse)?.statusCode ?? 0)
                }
            }
        }
    }

    /// The provider's socket ended. Before the provider has answered,
    /// nothing it heard is lost: the relay takes over with the audio so far.
    /// After, the listen ends with why.
    private func ended(_ why: String, status: Int = 0) {
        // A temporary key the provider will not take is a new grant's to fix:
        // the keeper makes one, once. A revoked key is refused by the Mac then.
        if status == 401, recovering { return lost(reader.refusal(status, ""), failure: "credential") }
        if SonioxReader.unavailable(status) { return lost(reader.refusal(status, ""), failure: "unavailable") }
        if open && sent == nil { lost(why, dropped: true) } else { toRelay(why) }
    }

    /// Whether the listen's keeper (RecoveringStream) owns the audio.
    private var recovering: Bool { PadValue.bool(start?["recover"]) }

    private func sendAudio(_ value: [String: Any]) {
        guard let socket, let b64 = value["data"] as? String, let frame = Data(base64Encoded: b64) else { return }
        bytes += frame.count
        if sent != nil {
            if sent!.count < Self.maxReplay { sent!.append(value) } else { sent = nil }
        }
        socket.send(.data(frame)) { [weak self] error in
            guard error != nil else { return }
            Task { @MainActor in self?.ended("Soniox stopped taking audio") }
        }
    }

    /// An empty text frame ends Soniox's stream; it then finishes what it heard.
    private func sendStop() {
        socket?.send(.string("")) { [weak self] error in
            guard error != nil else { return }
            Task { @MainActor in self?.ended("Soniox stopped taking audio") }
        }
    }

    /// Before the provider answered: everything goes the relayed way, the
    /// audio already sent (if the stream had opened) and the waiting audio
    /// first. The grant's use is reported first, the seconds sent to the
    /// provider and no more, so the relay does not find the day's allowance
    /// held by a stream that is over (credential.go).
    /// quiet: the service expected the relay to carry it; the owner is told nothing.
    private func toRelay(_ why: String, quiet: Bool = false) {
        guard !closed, relay == nil, !relaying else { return }
        relaying = true
        dropSocket()
        if !quiet { problem = why }
        HostLog.w("voice", "direct dictation link not made (\(why)); relayed through the Mac\(quiet ? " quietly" : "")")
        waiting.insert(contentsOf: sent ?? [], at: 0)
        sent = nil
        let id = reported ? "" : grantID
        reported = true
        if id.isEmpty { return startRelay() }
        // The relay waits for the report's first answer, so the day's
        // allowance is not held by this grant when it starts, but no longer
        // than preRelayReport: the retries cover a slow service, and the
        // audio waits here meanwhile.
        DirectVoice.report(client, grant: id, dictation: dictation, seconds: seconds, ended: true) { [weak self] in
            self?.startRelay()
        }
        Task { [weak self] in
            try? await Task.sleep(for: Self.preRelayReport)
            self?.startRelay()
        }
    }

    private func startRelay() {
        guard !closed, relay == nil, !done else { return }
        guard let r = makeRelay() else {
            done = true
            return failure()
        }
        relay = r
        r.receive = receive
        r.failure = failure
        if var start {
            // The audio that waited goes at once behind the start: the
            // relay is told how much, so it does not take it for audio
            // arriving too quickly (voice.go).
            start["backlog"] = Self.backlogSeconds(waiting)
            start["retried"] = bytes > 0 || PadValue.bool(start["retried"])
            r.send(start)
        }
        for frame in waiting { r.send(frame) }
        waiting.removeAll()
        if stopped { r.send(["type": "stop"]) }
    }

    private func message(_ text: String) {
        guard !closed, relay == nil, !relaying, !done else { return }
        var records = reader.read(text, stopping: sentStop, bytesSent: bytes)
        let kept = recovering
        if kept, SonioxReader.errorCode(text) == 401 {
            records = records.map { record in
                guard record["failure"] as? String == "unavailable" else { return record }
                return record.merging(["failure": "credential"]) { _, new in new }
            }
        }
        if sent != nil, records.contains(where: { $0["type"] as? String == "end"
            && !["unavailable", "credential"].contains($0["failure"] as? String ?? "")
            && ($0["reason"] as? String == "error" || (!kept && bytes > 0 && reader.empty)) }) {
            return toRelay("Soniox did not finish the dictation")
        }
        for var record in records {
            record["engine"] = "direct"
            record["session"] = dictation
            if record["type"] as? String == "end" {
                done = true
                HostLog.i("voice", "timing: dictation direct end reason=\((record["reason"] as? String) ?? "")")
            }
            receive(record)
        }
    }

    /// The audio could not be kept: the listen ends with words, whichever way
    /// it was going. lost() is not enough here: while the relay is taking
    /// over it says nothing, and the owner's audio would go nowhere unseen.
    private func fellBehind() {
        guard !closed, !done, relay == nil else { return }
        done = true
        waiting.removeAll()
        sent = nil
        // Nothing more goes to the provider.
        dropSocket()
        receive(reader.end("error", complete: false, message: "the voice connection fell behind", bytesSent: bytes)
            .merging(["engine": "direct", "session": dictation]) { _, new in new })
    }

    /// The stream failed after it opened: the listen ends with the owner's
    /// words for why, and the seconds already sent, which still count.
    private func lost(_ why: String, failure: String? = nil, dropped: Bool = false) {
        guard !closed, !done, relay == nil, !relaying else { return }
        done = true
        var record = reader.end("error", complete: false, message: why, bytesSent: bytes)
        if let failure { record["failure"] = failure }
        // A connection that went, not an end the provider gave.
        if dropped { record["dropped"] = true }
        receive(record.merging(["engine": "direct", "session": dictation]) { _, new in new })
    }

    func close(cancel: Bool) {
        guard !closed else { return }
        closed = true
        reportEnd()
        // No audio outlives the dictation.
        waiting.removeAll()
        sent = nil
        receive = { _ in }
        failure = {}
        relay?.close(cancel: cancel)
        relay = nil
        dropSocket()
    }

    /// However the dictation ends (the owner stopped, it failed, the app left
    /// the foreground, a new listen replaced it), the service hears once how
    /// much audio went, so it can give back what its hold did not use.
    private func reportEnd() {
        guard !reported, !grantID.isEmpty else { return }
        reported = true
        DirectVoice.report(client, grant: grantID, dictation: dictation, seconds: seconds, ended: true)
    }

    private func dropSocket() {
        socket?.cancel(with: .normalClosure, reason: nil)
        socket = nil
        urlSession?.invalidateAndCancel()
        urlSession = nil
    }
}

/// The provider socket's open and end, from URLSession's delegate queue. It
/// never follows a redirect: the credential rides in the request's header.
private final class SocketEvents: NSObject, URLSessionWebSocketDelegate, @unchecked Sendable {
    var opened: () -> Void = {}
    var ended: (String, Int) -> Void = { _, _ in }

    func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask, didOpenWithProtocol protocol: String?) {
        opened()
    }

    func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask,
                    didCloseWith closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {
        ended("Soniox closed the dictation", 0)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        guard error != nil else { return }
        if let http = task.response as? HTTPURLResponse, http.statusCode != 101 {
            ended("Soniox refused the dictation (\(http.statusCode))", http.statusCode)
        } else {
            ended("Soniox could not be reached", 0)
        }
    }

    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}
