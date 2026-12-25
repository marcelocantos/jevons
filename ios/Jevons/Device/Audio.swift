// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import AVFoundation
import Speech

/// Microphone permission, asked on the first call that needs it.
@MainActor
enum Microphone {
    static var isAvailable: Bool { AVAudioSession.sharedInstance().isInputAvailable }

    /// nil when allowed, else the answer to give.
    static func permission() async -> [String: Any]? {
        switch AVAudioApplication.shared.recordPermission {
        case .denied:
            return Media.denied
        case .undetermined:
            return await AVAudioApplication.requestRecordPermission() ? nil : Media.denied
        default:
            return nil
        }
    }
}

/// host.play_audio and host.stop_audio: one playback at a time. Nothing
/// here records: no audio is ever written to the device.
@MainActor
final class AudioDesk: NSObject, AVAudioPlayerDelegate {
    private var player: AVAudioPlayer?
    private var played: CheckedContinuation<[String: Any], Never>?
    /// A sound the module named (playback = id) is being heard.
    var onStarted: (String) -> Void = { _ in }

    override init() {
        super.init()
        _ = BusyState.shared // the app says it is idle from launch, not only after its first sound
    }

    #if JEVONS_MAC_LAB
    private(set) var labClips = 0
    var labPending: Bool { played != nil }
    #endif

    /// Clips arrive inline through the paired replica.
    func play(_ source: [String: Any]) async -> [String: Any] {
        stopPlayback()
        let data: Data
        do { data = try Media.decode(source).data }
        catch { return ["error": "The audio clip could not be read."] }
        #if JEVONS_MAC_LAB
        // Decode the real fixture and exercise the regular stop path.
        // No audio session activation or play call in the lab.
        guard let decoded = try? AVAudioPlayer(data: data), decoded.duration > 0 else {
            fatalError("Invalid audio fixture")
        }
        labClips += 1
        player = decoded
        return await withCheckedContinuation { played = $0 }
        #else
        let p: AVAudioPlayer
        do {
            try AVAudioSession.sharedInstance().setCategory(.playback, mode: .default)
            try AVAudioSession.sharedInstance().setActive(true)
            p = try AVAudioPlayer(data: data)
        } catch {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            return ["error": error.localizedDescription]
        }
        p.delegate = self
        player = p
        return await withCheckedContinuation { c in
            played = c
            if p.play() {
                BusyState.shared.playing = true
                if let id = source["playback"] as? String { onStarted(id) }
            } else {
                finishPlaying(["error": "the audio could not be played"])
            }
        }
        #endif
    }

    nonisolated func audioPlayerDidFinishPlaying(_ player: AVAudioPlayer, successfully flag: Bool) {
        let id = ObjectIdentifier(player)
        Task { @MainActor in
            guard let current = self.player, ObjectIdentifier(current) == id else { return }
            self.finishPlaying(flag ? ["finished": true] : ["error": "playback failed"])
        }
    }

    nonisolated func audioPlayerDecodeErrorDidOccur(_ player: AVAudioPlayer, error: Error?) {
        let message = error?.localizedDescription ?? "the audio could not be decoded"
        let id = ObjectIdentifier(player)
        Task { @MainActor in
            guard let current = self.player, ObjectIdentifier(current) == id else { return }
            self.finishPlaying(["error": message])
        }
    }

    private func finishPlaying(_ result: [String: Any]) {
        player = nil
        BusyState.shared.playing = false
        guard let done = played else { return }
        played = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        done.resume(returning: result)
    }

    private func stopPlayback() {
        guard let p = player else { return }
        p.stop()
        finishPlaying(["stopped": true])
    }

    /// host.stop_audio(): a playback answers {stopped = true}.
    func stop() {
        stopPlayback()
    }
}

/// host.listen / host.stop_listening and app.on_speech: dictation, on
/// the device where the platform can.
@MainActor
final class SpeechListener {
    /// Audio frames per buffer the microphone tap hands the recogniser.
    static let tapBufferFrames: AVAudioFrameCount = 1024

    var onEvent: ([String: Any]) -> Void = { _ in }

    private let engine = AVAudioEngine()
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var task: SFSpeechRecognitionTask?
    /// Each listen is a session; callbacks from an older one are ignored.
    private var session = 0
    private var stopping = false
    private var heard = ""

    static var isAvailable: Bool { SFSpeechRecognizer() != nil }

    /// What a listen that must stay on the device says when it cannot.
    static let notOnDevice = "this device cannot recognise speech without the network"

    /// The most hints given to the recogniser.
    static let maxHints = 100

    /// hints: the owner's own words (names, project terms), which the
    /// recogniser is told to expect.
    func listen(locale: String?, onDevice: Bool, required: Bool = false, hints: [String] = []) {
        end()
        session += 1
        let mine = session
        Task { await start(mine, locale: locale, onDevice: onDevice, required: required, hints: hints) }
    }

    /// A lifecycle interruption cancels permission and recognition callbacks too.
    func interrupt() {
        session += 1
        end()
    }

    /// The owner is done: what was heard arrives as the final result.
    func stop() {
        guard request != nil else {
            session += 1 // a listen still asking for permission does not start
            return
        }
        stopping = true
        stopAudio()
        request?.endAudio()
    }

    private func start(_ mine: Int, locale: String?, onDevice: Bool, required: Bool, hints: [String]) async {
        guard mine == session else { return }
        let status: SFSpeechRecognizerAuthorizationStatus = await withCheckedContinuation { c in
            SFSpeechRecognizer.requestAuthorization { c.resume(returning: $0) }
        }
        guard mine == session else { return }
        guard status == .authorized else { return emit(Media.denied) }
        let refused = await Microphone.permission()
        guard mine == session else { return }
        if let refused { return emit(refused) }
        let recognizer = locale.flatMap { SFSpeechRecognizer(locale: Locale(identifier: $0)) } ?? SFSpeechRecognizer()
        guard let recognizer, recognizer.isAvailable else { return emit(Media.unavailable) }
        if required, !recognizer.supportsOnDeviceRecognition { return emit(["error": Self.notOnDevice]) }

        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else { return emit(Media.unavailable) }
        let req = SFSpeechAudioBufferRecognitionRequest()
        req.shouldReportPartialResults = true
        if !hints.isEmpty { req.contextualStrings = Array(hints.prefix(Self.maxHints)) }
        if onDevice, recognizer.supportsOnDeviceRecognition { req.requiresOnDeviceRecognition = true }
        recognisedBy = req.requiresOnDeviceRecognition ? "device" : "network"
        do {
            try AVAudioSession.sharedInstance().setCategory(.record, mode: .measurement, options: .duckOthers)
            try AVAudioSession.sharedInstance().setActive(true, options: .notifyOthersOnDeactivation)
            let meter = TapMeter()
            input.installTap(onBus: 0, bufferSize: Self.tapBufferFrames, format: format) { [weak self] buffer, _ in
                req.append(buffer)
                guard let level = meter.take(buffer) else { return }
                DispatchQueue.main.async {
                    guard let self, mine == self.session, self.request != nil, !self.stopping else { return }
                    Loudness.shared.heard(level)
                }
            }
            engine.prepare()
            try engine.start()
        } catch {
            input.removeTap(onBus: 0)
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            return emit(["error": error.localizedDescription])
        }
        request = req
        stopping = false
        heard = ""
        BusyState.shared.listening = true
        task = recognizer.recognitionTask(with: req) { [weak self] result, error in
            let text = result?.bestTranscription.formattedString
            let final = result?.isFinal ?? false
            let message = error?.localizedDescription
            Task { @MainActor in self?.recognised(mine, text: text, final: final, error: message) }
        }
        // The microphone is open: only now is the owner being listened to.
        emit(["started": true])
    }

    /// The level of what the tap gives, ten times a second: the square root
    /// of the RMS, as a hosted listen's (PCMChunker.level). It runs on the
    /// tap's own thread.
    private final class TapMeter: @unchecked Sendable {
        private var sum = 0.0
        private var count = 0

        func take(_ buffer: AVAudioPCMBuffer) -> Double? {
            guard let samples = buffer.floatChannelData?[0] else { return nil }
            for i in 0..<Int(buffer.frameLength) { sum += Double(samples[i] * samples[i]) }
            count += Int(buffer.frameLength)
            guard Double(count) >= buffer.format.sampleRate / 10 else { return nil }
            defer { sum = 0; count = 0 }
            return min(1, (sum / Double(count)).squareRoot().squareRoot())
        }
    }

    private func recognised(_ mine: Int, text: String?, final: Bool, error: String?) {
        guard mine == session, request != nil else { return }
        if let text {
            heard = text
            // A final of the recogniser's own is a confirmed one.
            emit(final ? ["text": text, "final": true, "confirmed": true] : ["text": text, "final": false])
            if final { return end() }
        }
        guard let error else { return }
        emit(stopping ? Self.stopped(heard: heard) : ["error": error])
        end()
    }

    /// What a failure that answers a stop means to the module. Stopping
    /// before anything was said ends without a transcript: there are no
    /// words to be unsure of. With words heard and never made final, the
    /// last of them are not known: the words are given, not confirmed, and
    /// the module does not send them by itself.
    static func stopped(heard: String) -> [String: Any] {
        ["text": heard, "final": true, "confirmed": heard.isEmpty]
    }

    /// Where the listen under way is recognised, which every event says.
    private var recognisedBy = "device"

    private func emit(_ ev: [String: Any]) {
        var said = ev
        if said["text"] != nil { said["engine"] = recognisedBy }
        onEvent(said)
    }

    private func stopAudio() {
        if engine.isRunning { engine.stop() }
        engine.inputNode.removeTap(onBus: 0)
    }

    /// Tears the session down without saying anything more.
    private func end() {
        guard request != nil || task != nil else { return }
        stopAudio()
        task?.cancel()
        task = nil
        request = nil
        BusyState.shared.listening = false
        Loudness.shared.ended()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }
}

/// host.speak / host.stop_speaking: the system's speech
/// synthesiser, on the device. One utterance at a time; a new one stops
/// the one before it.
@MainActor
final class SpeechVoice: NSObject, AVSpeechSynthesizerDelegate {
    /// host.speak's rate is a multiple of the system's normal rate, kept
    /// within what stays intelligible.
    static let rateRange: ClosedRange<Double> = 0.5...2

    private let synthesizer = AVSpeechSynthesizer()
    private var current: ObjectIdentifier?
    private var spoken: CheckedContinuation<[String: Any], Never>?
    /// Speech the module named (playback = id) is being heard.
    var onStarted: (String) -> Void = { _ in }
    private var playback: String?

    override init() {
        super.init()
        synthesizer.delegate = self
        // Ready before the owner opens the voice picker or the first
        // reply is spoken; neither waits for it.
        Self.discover()
    }

    /// Novelty voices (bells, whispers) and the owner's Personal Voice
    /// are never chosen for them and are left out of the list.
    nonisolated static func ordinary(_ voice: AVSpeechSynthesisVoice) -> Bool {
        if #available(iOS 17.0, *) {
            return !voice.voiceTraits.contains(.isNoveltyVoice) && !voice.voiceTraits.contains(.isPersonalVoice)
        }
        return true
    }

    /// The voice for a language ("en-AU"), or for the system's when none
    /// is named: the system's own choice for it, unless a better tier
    /// (enhanced, premium) is installed. Equal tiers keep the system's:
    /// picking among them by chance once chose a robotic one.
    ///
    /// installed: the voice list, when it is already known. Without it
    /// the system's own choice is used: listing the installed voices can
    /// take many seconds, and must never hold up the main thread.
    nonisolated static func voice(for locale: String?, installed: [AVSpeechSynthesisVoice]?) -> AVSpeechSynthesisVoice? {
        let language = locale?.replacingOccurrences(of: "_", with: "-") ?? AVSpeechSynthesisVoice.currentLanguageCode()
        let usual = AVSpeechSynthesisVoice(language: language)
        let floor = usual?.quality.rawValue ?? 0
        let better = (installed ?? [])
            .filter { $0.language == language && ordinary($0) && $0.quality.rawValue > floor }
            .max { $0.quality.rawValue < $1.quality.rawValue }
        return better ?? usual
    }

    /// The installed voices, listed once off the main thread. Asking the
    /// speech service for them can stall for many seconds on a device
    /// whose voice assets are still being indexed (a fresh simulator took
    /// minutes), so nothing on the main thread ever waits for it.
    private static var installedTask: Task<[AVSpeechSynthesisVoice], Never>?
    private(set) static var installed: [AVSpeechSynthesisVoice]?

    /// Starts listing the voices, once. Safe to call at launch.
    static func discover() {
        guard installedTask == nil else { return }
        installedTask = Task.detached(priority: .utility) {
            let all = AVSpeechSynthesisVoice.speechVoices()
            await MainActor.run { SpeechVoice.installed = all }
            return all
        }
    }

    /// How long host.voices waits for the list before answering without
    /// it. Luau asks once and shows no picker from an error, which is
    /// better than a frozen settings sheet.
    static let discoveryLimit: Duration = .seconds(3)

    nonisolated static func tier(_ quality: AVSpeechSynthesisVoiceQuality) -> String {
        switch quality {
        case .premium: return "premium"
        case .enhanced: return "enhanced"
        default: return "compact"
        }
    }

    /// host.voices(cb): the voices installed for the system's language
    /// and for English, best tier first: {voices = {{id, name, language,
    /// quality, usual?}}}. usual marks the one host.speak takes when no
    /// voice is named.
    static func voices() async -> [String: Any] {
        discover()
        guard let task = installedTask else { return ["error": "unavailable"] }
        let all: [AVSpeechSynthesisVoice]? = await withTaskGroup(of: [AVSpeechSynthesisVoice]?.self) { group in
            group.addTask { await task.value }
            group.addTask {
                try? await Task.sleep(for: discoveryLimit)
                return nil
            }
            let first = await group.next() ?? nil
            group.cancelAll()
            return first
        }
        guard let all else { return ["error": "timeout"] }
        return listing(all)
    }

    nonisolated static func listing(_ all: [AVSpeechSynthesisVoice]) -> [String: Any] {
        let system = AVSpeechSynthesisVoice.currentLanguageCode()
        let family = system.split(separator: "-").first.map(String.init) ?? system
        let usual = voice(for: nil, installed: all)?.identifier
        let listed = all
            .filter { ordinary($0) && ($0.language.hasPrefix(family + "-") || $0.language.hasPrefix("en-") || $0.language == family) }
            .sorted { ($0.quality.rawValue, $1.language, $1.name) > ($1.quality.rawValue, $0.language, $0.name) }
        return ["language": system, "voices": listed.map { v -> [String: Any] in
            var row: [String: Any] = ["id": v.identifier, "name": v.name, "language": v.language, "quality": tier(v.quality)]
            if v.identifier == usual { row["usual"] = true }
            return row
        }]
    }

    /// The utterance rate for host.speak's multiple of normal.
    static func utteranceRate(_ multiple: Double?) -> Float {
        guard let multiple, multiple > 0 else { return AVSpeechUtteranceDefaultSpeechRate }
        let bounded = min(max(multiple, rateRange.lowerBound), rateRange.upperBound)
        // Normal sits halfway up the synthesiser's scale: slower fills
        // the half below it, faster the half above.
        let normal = AVSpeechUtteranceDefaultSpeechRate
        let rate = bounded <= 1
            ? AVSpeechUtteranceMinimumSpeechRate + (normal - AVSpeechUtteranceMinimumSpeechRate) * Float((bounded - rateRange.lowerBound) / (1 - rateRange.lowerBound))
            : normal + (AVSpeechUtteranceMaximumSpeechRate - normal) * Float((bounded - 1) / (rateRange.upperBound - 1))
        return rate
    }

    /// The name and tier of the voice the current utterance uses, which
    /// its answer carries so a module can show what was heard.
    private var speaking: [String: Any] = [:]

    func speak(_ text: String, voice: String? = nil, locale: String?, rate: Double?, playback: String? = nil) async -> [String: Any] {
        stop()
        let words = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !words.isEmpty else { return ["error": "nothing to say"] }
        let utterance = AVSpeechUtterance(string: words)
        // A voice named and no longer installed falls back to the usual one.
        utterance.voice = voice.flatMap { AVSpeechSynthesisVoice(identifier: $0) } ?? Self.voice(for: locale, installed: Self.installed)
        speaking = utterance.voice.map { ["voice": $0.name, "quality": Self.tier($0.quality), "language": $0.language] } ?? [:]
        speaking["volume"] = Double(AVAudioSession.sharedInstance().outputVolume)
        utterance.rate = Self.utteranceRate(rate)
        do {
            try AVAudioSession.sharedInstance().setCategory(.playback, mode: .spokenAudio)
            try AVAudioSession.sharedInstance().setActive(true)
        } catch {
            return ["error": error.localizedDescription]
        }
        current = ObjectIdentifier(utterance)
        self.playback = playback
        return await withCheckedContinuation { c in
            spoken = c
            synthesizer.speak(utterance)
        }
    }

    /// host.stop_speaking(): the speech stops at once and its call
    /// answers {stopped = true}.
    func stop() {
        guard current != nil else { return }
        synthesizer.stopSpeaking(at: .immediate)
        finish(["stopped": true])
    }

    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didStart utterance: AVSpeechUtterance) {
        let id = ObjectIdentifier(utterance)
        Task { @MainActor in
            guard self.current == id else { return }
            BusyState.shared.speaking = true
            if let playback = self.playback { self.onStarted(playback) }
        }
    }

    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didFinish utterance: AVSpeechUtterance) {
        let id = ObjectIdentifier(utterance)
        Task { @MainActor in self.ended(id, ["finished": true]) }
    }

    nonisolated func speechSynthesizer(_ synthesizer: AVSpeechSynthesizer, didCancel utterance: AVSpeechUtterance) {
        let id = ObjectIdentifier(utterance)
        Task { @MainActor in self.ended(id, ["stopped": true]) }
    }

    private func ended(_ id: ObjectIdentifier, _ result: [String: Any]) {
        guard id == current else { return }
        finish(result)
    }

    private func finish(_ result: [String: Any]) {
        current = nil
        BusyState.shared.speaking = false
        guard let done = spoken else { return }
        spoken = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        done.resume(returning: result.merging(speaking) { answer, _ in answer })
    }
}
