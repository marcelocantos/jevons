// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import QuartzCore
import SwiftUI

/// What the runtime needs from the rest of the app.
@MainActor
protocol PadHostServices: AnyObject {
    /// Trades a pairing code this host holds, or the device's place on the owner's tailnet, for
    /// the pad's token (Pairing). `told` is all Luau hears; `stored` is told later, false when
    /// the Keychain refused the token and it lasts this session only (🎯T1461).
    func pair(via: String, stored: @escaping @MainActor (Bool) -> Void) async -> [String: Any]
    /// Forgets this pad's token.
    func unpair()
    func reportEvent(kind: String, summary: String, detail: [String: Any])
    func reportBundle(hash: String, ok: Bool, module: String?, error: String?)
    /// {url, failed, has_pad_token}: the public service connection.
    var connectionInfo: [String: Any] { get }
    func retryConnection()
    /// {width, height, safe = {top, leading, bottom, trailing}} in points.
    var screenInfo: [String: Any] { get }
    /// {image = {data, mime, width, height}} or {text} or {}.
    func readClipboard(maxPixels: CGFloat) async -> [String: Any]
    /// Takes a photo with the device camera: {image = {data, mime, width,
    /// height}}, {cancelled = true} or {error = "unavailable" | "denied" | …}.
    func takePhoto(maxPixels: CGFloat) async -> [String: Any]

    // Device capabilities. Each
    // interactive call answers once: its result, {cancelled = true} or
    // {error = "unavailable" | "denied" | "too_large" | message}.

    /// content {text} or {image = media}: {ok = true}.
    func setClipboard(_ content: [String: Any]) async -> [String: Any]
    /// {images = {media, ...}}; limit 0 lets the owner pick any number.
    func pickPhotos(maxPixels: CGFloat, limit: Int) async -> [String: Any]
    /// {pages = {media, ...}}.
    func scanDocument(maxPixels: CGFloat) async -> [String: Any]
    /// items {media} / {text} / {url}; anchor in canvas points, nil for
    /// the canvas centre: {completed, activity?}.
    func share(items: [[String: Any]], anchor: CGPoint?) async -> [String: Any]
    /// {saved = true}.
    func saveFile(_ media: [String: Any]) async -> [String: Any]
    /// An image into the device's photos: {saved = true}.
    func saveImage(_ media: [String: Any]) async -> [String: Any]
    /// A picture the service keeps, by its path there: {image = media}.
    func fetchImage(_ path: String) async -> [String: Any]
    /// types: MIME patterns ("image/*"): {files = {media, ...}}.
    func openFile(types: [String], multiple: Bool) async -> [String: Any]
    /// Fire and forget; an unknown kind does nothing. at in canvas points.
    func haptic(_ kind: String, at: CGPoint?)
    /// Device motion on or off; samples reach the module as app.on_motion.
    func setMotion(_ on: Bool, interval: TimeInterval?)
    /// inline media: {finished = true} or {stopped = true}.
    func playAudio(_ source: [String: Any]) async -> [String: Any]
    /// Ends a playback.
    func stopAudio()
    /// Dictation; results reach the module as app.on_speech.
    /// required: only the device's own recogniser will do; without one
    /// the listen ends with an error and no audio is sent anywhere.
    /// hints: words the recogniser is told to expect.
    func listen(locale: String?, onDevice: Bool, required: Bool, hints: [String])
    func stopListening()
    /// Dictation by the daemon's hosted recognition: the microphone is streamed to the daemon, and the
    /// words reach the module as app.on_speech (engine "hosted") and the
    /// microphone's level as app.on_level. topic: the id of the topic the
    /// chat has open, which the daemon uses to brief the recogniser.
    /// direct: the microphone goes to the provider itself, with a credential
    /// only the host holds (DirectVoice); dictation is the module's id for it.
    func listenHosted(topic: String?, thread: String?, direct: Bool, dictation: String?, wait: Bool)
    /// Whether a direct dictation is likely now: the host tells the service,
    /// which keeps a key ready on the Mac (DirectAhead); no key comes to the
    /// device ahead of a tap, and Luau never sees one.
    func prepareListen(_ on: Bool)
    /// Closes a hosted listen at once and silently: the app leaving the
    /// foreground, or the module that asked being replaced.
    func interruptListening()
    /// Says text with the system voice: {finished = true} or {stopped = true}.
    /// voice: an id from voices(); nil for the usual voice. The answer
    /// also carries {voice, quality, language, volume} (volume 0..1).
    /// playback: the module's name for it, told when it is really heard (on_playback).
    func speak(_ text: String, voice: String?, locale: String?, rate: Double?, playback: String?) async -> [String: Any]
    /// {language, voices = {{id, name, language, quality, usual?}}}.
    func voices() async -> [String: Any]
    func stopSpeaking()
    /// {ok = true}.
    /// Asks the owner to allow notifications, once: {granted = true}.
    func allowNotifications() async -> [String: Any]
    /// {low_power, thermal, battery?, charging?}.
    var powerInfo: [String: Any] { get }
    /// {lat, lon, accuracy_m, altitude_m?}.
    func location(accuracy: String?) async -> [String: Any]
    /// "mirror", "canvas" or "off".
    func notify(spec: [String: Any]) async -> [String: Any]
}

/// The module chrome plus the keyboard request.
@MainActor
final class ChromeLayer: ObservableObject {
    @Published private(set) var tree = ChromeTree.empty

    func present(_ value: Any?) {
        // WindowCommands observes the chrome for the root's command list.
        let commands = tree.root?.m["commands"] as? NSArray
        let next = ChromeTree(value, reusing: tree.root)
        guard next.root !== tree.root || commands != next.root?.m["commands"] as? NSArray else { return }
        tree = next
    }

    @Published var keyboard = false
    /// host.system_ui({status_bar = "hidden"}).
    @Published var statusBarHidden = false
}

/// Which bundle runs and whether a module has failed.
@MainActor
final class ModuleHealth: ObservableObject {
    struct Failure: Equatable {
        var module: String?
        var message: String
        var handler: String
        /// True when a new bundle was rejected (the previous one runs);
        /// false for an error inside the running bundle.
        var rejected: Bool
    }

    @Published var bundleHash = ""
    @Published var origin = ""
    @Published var failure: Failure?
}

/// Runs the pad's Luau bundle. Main thread only.
@MainActor
final class PadRuntime {
    let chrome = ChromeLayer()
    lazy var nodeAction = NodeAction { [weak self] id, value in self?.action(id, value) }
    let health = ModuleHealth()
    weak var host: PadHostServices?

    private(set) var bundle: PadBundle?
    private var vm: LuauVM?
    private var env: [String: Any]
    private var lastStatus: [String: Any]?
    var deviceSync: DeviceSync?
    /// A module's watches on the device database (host.device_watch), by token: the bundle each belongs to.
    private var watching: [Int: LuauVM] = [:]
    /// The watches of a bundle that is gone end with it.
    private func unwatchAll(ownedBy owner: LuauVM) {
        for (token, vm) in watching where vm === owner {
            watching[token] = nil
            deviceSync?.unwatch(token)
        }
    }
    var chatReplica: PadReplica?
    var chatReplicaRefused = false
    private let locationReader = LocationReader()
    private var readingLocation: Task<Void, Never>?
    /// Callbacks waiting for the next displayed frame (host.next_frame).
    private var frameWaiters: [(owner: LuauVM, fn: LuauFunction)] = []
    private var frameLink: CADisplayLink?

    private var timers: [Int: (owner: LuauVM, task: Task<Void, Never>)] = [:]
    private var nextToken = 1
    private var invalidView = false
    private var reported: Set<String> = []
    private var audioAccess = AudioAccess()

    static let hostFunctions = [
        "after", "cancel", "invalidate", "event", "keyboard",
        "pref", "set_pref", "now", "log",
        "connection", "retry", "screen",
        "clipboard", "clipboard_peek", "take_photo", "measure_text",
        // Pairing: this host holds the code and the token, and the module hears what came of it.
        "pair", "unpair",
        // Device capabilities
        "set_clipboard", "pick_photo", "scan_document", "share", "save_file", "open_file",
        // A picture the service keeps, a display list as a picture, and one into the photos.
        "fetch_image", "draw_image", "save_image",
        // Screenshots to attach
        "capture_view", "latest_screenshot", "read_screenshot", "screenshot_access",
        "haptic", "motion", "play_audio", "stop_audio", "listen", "stop_listening", "prepare_listen",
        "speak", "stop_speaking", "voices", "notify", "power", "location", "allow_notifications",
        "location_reader", "location_read", "location_read_cancel",
        "chat_info", "chat_query", "pad_state", "request_id", "next_frame",
        // This device's own facts (the device database), declared by the bundle.
        "device_schema", "device_exec", "device_query", "device_watch", "device_unwatch",
        // An agent's secret prompt, answered from fields this host keeps (SecretAnswer).
        "secret_answer",
        // The owner's Touch ID or Face ID on an especially unsafe action (StepUp): this
        // device's step-up public key, and a signature made only after a biometric match.
        "step_up_key", "step_up_sign",
        // This device's own key's name, in the host's own alert (StepUp.showKey).
        "step_up_show_key",
    ]
    /// The platform by its own names: events, facts, permissions, URLs,
    /// the window.
    let surface = HostSurface()
    /// Whether the host call now running asked for file handles in place
    /// of base64 media ({handles = true}).
    private var wantsHandles = false

    init(env: [String: Any]) {
        self.env = env
        surface.runtime = self
    }

    // MARK: Bundles

    /// Loads a bundle, carrying the running bundle's state across. A
    /// bundle that fails to compile, or whose init/restore throws, is
    /// rejected and the current one keeps running.
    @discardableResult
    func load(_ b: PadBundle, origin: String) -> Bool {
        guard b.entry == "jevons" else { return false }
        let fresh = makeVM()
        var err: NSString?
        var module: NSString?
        guard fresh.loadSources(b.modules, entry: b.entry, error: &err, module: &module) else {
            reject(module: module as String?, message: (err as String?) ?? "load failed", handler: "load")
            return false
        }
        var saved: Any = NSNull()
        let previous = vm
        if let previous, previous.hasAppFunction("save") {
            let snapshot = callOn(previous, "save", [])
            if let error = snapshot.error {
                failed(error, during: "save")
                return false
            }
            saved = snapshot.result ?? NSNull()
        }
        // The new bundle is current while it initialises, so anything its
        // init schedules (timers, requests) belongs to it, not to the
        // bundle it replaces.
        vm = fresh
        // What the platform holds is the current state's: the fresh one has asked for nothing yet.
        surface.holds.makeCurrent(fresh)
        for (name, args) in [("init", [env as Any]), ("restore", [saved]), ("view", [])] {
            let r = callOn(fresh, name, args)
            // A bundle that cannot draw the screen would strand the owner
            // on a blank pad, so it is refused like one that fails to load.
            let e = r.error ?? (name == "view" && ChromeTree(r.result).root == nil
                ? "view() must return {root = node}" : nil)
            if let e {
                vm = previous
                // The fresh state's holds go with it; the survivor's are held again.
                surface.holds.makeCurrent(previous)
                surface.holds.gone(fresh)
                cancelTimers(ownedBy: fresh)
                unwatchAll(ownedBy: fresh)
                reject(module: Self.module(in: e), message: e, handler: name)
                return false
            }
        }
        if let previous {
            // What the old state held goes with it, a listen it began included, silently: the
            // microphone is never left open for a module that did not ask for it. A listen the
            // new state began in init is its own and stays.
            surface.holds.gone(previous)
            cancelTimers(ownedBy: previous)
            unwatchAll(ownedBy: previous)
            readingLocation?.cancel()
            readingLocation = nil
        }
        bundle = b
        // Callbacks of the old bundle are discarded; the new one starts
        // with its own permit to use audio.
        audioAccess = AudioAccess()
        // What the old bundle watched and asked of the window went with its state (holds.gone).
        surface.bundleChanged()
        reported.removeAll()
        health.bundleHash = b.hash
        health.origin = origin
        health.failure = nil
        lastNotified = nil
        host?.reportBundle(hash: b.hash, ok: true, module: nil, error: nil)
        if let s = lastStatus { call("on_status", [s]) }
        if let u = pendingURL {
            pendingURL = nil
            call("on_open_url", [u])
        }
        tellPairing()
        // A bundle that arrives later still hears the device's standing
        // facts (a screen already attached) and notifications opened
        // before any bundle ran.
        for (name, args) in standing.sorted(by: { $0.key < $1.key }) where fresh.hasAppFunction(name) {
            call(name, args)
        }
        let opened = pendingNotifications
        pendingNotifications = []
        for n in opened { deliver("on_notification", [n.id, n.ev]) }
        pullView()
        return true
    }

    private func cancelTimers(ownedBy owner: LuauVM) {
        for (token, t) in timers where t.owner === owner {
            t.task.cancel()
            timers[token] = nil
        }
    }

    private func reject(module: String?, message: String, handler: String) {
        health.failure = .init(module: module, message: message, handler: handler, rejected: vm != nil)
        if BundleFollow.timedOut(message) {
            HostLog.e("bundle", "Bundle startup timed out during \(handler)")
            return
        }
    }

    func reportRefusal(_ b: PadBundle) {
        guard let failure = health.failure else { return }
        host?.reportBundle(hash: b.hash, ok: false, module: failure.module, error: failure.message)
        notifyFailure(rejectedBundle: b.hash)
    }

    private var lastNotified: String?
    /// True while app.on_module_failure and the view pulled after it run:
    /// a failure there is not reported to the bundle again, so a handler
    /// or view that keeps failing cannot loop.
    private var reportingFailure = false

    /// Tells the running bundle about a failure so it can show it and
    /// recover (`app.on_module_failure`), after the current call unwinds.
    /// A handler of the running bundle that fails is told every time, a
    /// repeat of the same action included: each one may have left a
    /// draft or a pending voice request to recover. A refused update is
    /// told once per distinct message, since the daemon offers it again.
    private func notifyFailure(rejectedBundle: String? = nil) {
        guard let f = health.failure, !reportingFailure else { return }
        if f.rejected || rejectedBundle != nil {
            guard lastNotified != f.message else { return }
            lastNotified = f.message
        }
        var info: [String: Any] = ["message": f.message, "handler": f.handler, "rejected": f.rejected,
                                   "running": health.bundleHash]
        if let m = f.module { info["module"] = m }
        if let rejectedBundle { info["bundle"] = rejectedBundle }
        let owner = vm
        DispatchQueue.main.async { [weak self] in
            guard let self, self.vm === owner, !self.reportingFailure else { return }
            self.reportingFailure = true
            defer { self.reportingFailure = false }
            #if JEVONS_MAC_LAB
            self.labFailureNotices += 1
            #endif
            self.call("on_module_failure", [info])
            self.afterEvent(pull: true)
        }
    }

    #if JEVONS_MAC_LAB
    private(set) var labFailureNotices = 0
    var labAudioAllowed: Bool { audioAccess.allowed }
    /// The native half of a handler that throws: the same path a Luau
    /// error takes once the VM has unwound.
    func labFail(_ message: String) { failed(message, during: "on_action") }
    #endif

    private func makeVM() -> LuauVM {
        // The handler reaches back through `self`; the VM owns the block,
        // so capture weakly or the runtime and VM keep each other alive.
        let made = LuauVM(hostFunctions: Self.hostFunctions + HostSurface.names) { [weak self] name, args, error in
            MainActor.assumeIsolated {
                guard let self else { return nil }
                do {
                    return try self.hostCall(name, args)
                } catch let e as HostError {
                    error.pointee = e.message as NSString
                    return nil
                } catch {
                    return nil
                }
            }
        }
        return made
    }

    // MARK: Events from the kernel

    func setStatus(_ st: [String: Any]) {
        lastStatus = st
        call("on_status", [st])
        afterEvent(pull: true)
    }

    func key(_ ev: [String: Any]) {
        if PadValue.bool(ev["down"]) || ev["phase"] as? String == "down", !PadValue.bool(ev["repeat"]) {
            ownerGesture()
        }
        call("on_key", [ev])
        afterEvent(pull: true)
    }

    func action(_ id: String, _ value: Any?) {
        // Focus and blur can follow host.field as well as a finger.
        if !id.hasSuffix(".focus") && !id.hasSuffix(".blur") { ownerGesture() }
        // What the owner pressed is for the words on screen. The failure has
        // been said if the module has not taken them.
        let isText = value as? String != nil && TypedText.shared.ahead(id) == value as? String
        if settleTyped(), !isText { call("on_action", [id, value ?? NSNull()]) }
        afterEvent(pull: true)
    }

    /// A URL that opened the app (a pairing QR code scanned with the
    /// Camera). Held until a bundle runs when none does yet.
    private var pendingURL: String?

    func openURL(_ url: String) {
        guard vm != nil else {
            pendingURL = url
            return
        }
        call("on_open_url", [url])
        afterEvent(pull: true)
    }

    /// The ways a pairing code came that no bundle has been told of yet, and whether there was one.
    private var untold: [(via: String, filled: Bool)] = []

    /// A pairing code came to the host: the module hears only that (app.on_pairing).
    func pairingOffered(_ via: String, filled: Bool) {
        untold.removeAll { $0.via == via }
        untold.append((via, filled))
        tellPairing()
    }

    private func tellPairing() {
        // One that cannot hear it is replaced when this device has to pair (SceneModel.pairable).
        guard !untold.isEmpty, hears("on_pairing") else { return }
        let told = untold
        untold = []
        for t in told { call("on_pairing", [["via": t.via, "filled": t.filled]]) }
        afterEvent(pull: true)
    }

    /// Whether the running bundle has app.<name>.
    func hears(_ name: String) -> Bool { vm?.hasAppFunction(name) == true }

    /// The owner tapped, held or pressed something while the app is in
    /// front: audio a failed handler took away may start again.
    private func ownerGesture() {
        if surface.audioAllowed { audioAccess.userGesture() }
    }

    // MARK: Device events

    /// The last value of each fact a host reports as it changes, handed
    /// to every bundle that loads later (on_display, on_lifecycle).
    private var standing: [String: [Any]] = [:]
    private var pendingNotifications: [(id: String, ev: [String: Any])] = []

    /// Calls app.<name> when the running bundle defines it and returns
    /// what it returned (nil when it is not defined): for events a module
    /// may take for itself, such as a key.
    func deliverResult(_ name: String, _ args: [Any], pull: Bool = true) -> Any? {
        guard let vm, vm.hasAppFunction(name) else { return nil }
        let r = call(name, args)
        afterEvent(pull: pull)
        return r
    }

    /// Whether a bundle is running and defines app.<name>.
    func defines(_ name: String) -> Bool {
        vm?.hasAppFunction(name) ?? false
    }

    /// Calls app.<name> when the running bundle defines it. Returns
    /// whether it did. `standing` facts are also replayed to later
    /// bundles; `pull` re-reads the view afterwards (not for a stream
    /// such as on_motion, whose module invalidates when it needs to).
    @discardableResult
    func deliver(_ name: String, _ args: [Any], pull: Bool = true, standing keep: Bool = false) -> Bool {
        if name == "on_lifecycle", args.first as? String != "active" {
            readingLocation?.cancel()
            readingLocation = nil
        }
        if keep { standing[name] = args }
        guard let vm, vm.hasAppFunction(name) else { return false }
        call(name, args)
        afterEvent(pull: pull)
        return true
    }

    /// The system appearance changed: later bundles start with it
    /// (env.appearance), the running one hears app.on_appearance.
    func appearanceChanged(_ appearance: String) {
        guard env["appearance"] as? String != appearance else { return }
        env["appearance"] = appearance
        deliver("on_appearance", [appearance])
    }

    /// Facts known only once the app is on screen (env.appearance).
    func setEnv(_ key: String, _ value: Any) {
        env[key] = value
    }

    /// The owner opened a notification; held until a bundle runs.
    /// app.on_notification(id, ev): ev is {id}, with {action, text?} when a
    /// button was pressed or a reply typed. The id comes first, as it
    /// always did, so an older bundle hears what it expects.
    func notificationOpened(_ id: String, _ ev: [String: Any]? = nil) {
        let ev = ev ?? ["id": id]
        guard vm != nil else {
            pendingNotifications.append((id, ev))
            return
        }
        deliver("on_notification", [id, ev])
    }

    /// True when this host declared the capability (env.capabilities).
    func declares(_ capability: String) -> Bool {
        PadValue.bool((env["capabilities"] as? [String: Any])?[capability])
    }

    // A stop can arrive after Luau queued an interactive call but before
    // its MainActor task reaches the device. Recording is independent.
    private var speechEpoch = 0
    private var playbackEpoch = 0

    /// One interactive device call: cb hears exactly one answer, which is
    /// {error = "unavailable"} without asking the host when this host did
    /// not declare the capability.
    private func interactive(_ capability: String, _ cb: LuauFunction?,
                             _ work: @escaping @MainActor (PadHostServices) async -> [String: Any]) {
        guard let owner = vm else { return }
        let declared = declares(capability)
        let audio = capability == "audio_play" || capability == "speak"
        let epoch = surface.audioEpoch
        let speech = speechEpoch
        let playback = playbackEpoch
        let aborted = abortEpoch
        let permitted = surface.audioAllowed && audioAccess.allowed
        let handles = wantsHandles
        Task { @MainActor [weak self] in
            guard let self else { return }
            var result: [String: Any]
            let cancelled = (capability == "speak" && speech != self.speechEpoch)
                || (capability == "audio_play" && playback != self.playbackEpoch)
            if audio && (!permitted || epoch != self.surface.audioEpoch || aborted != self.abortEpoch
                         || self.vm !== owner || cancelled) {
                result = ["stopped": true]
            } else if declared {
                guard let host = self.host else { return }
                #if JEVONS_MAC_LAB
                if capability == "speak" {
                    fatalError("Unexpected sound in Jevons lab")
                }
                #endif
                result = await work(host)
            } else {
                result = ["error": "unavailable"]
            }
            // Media goes as file handles to a call that asked for them.
            if handles { result = (HostFiles.toHandles(result) as? [String: Any]) ?? result }
            if let cb { self.callback(cb, on: owner, [result]) }
        }
    }

    // MARK: Calling into Luau

    /// Where a module's preferences are read and dropped: in the Mac lab, the run's own.
    private static var preferences: UserDefaults {
        #if JEVONS_MAC_LAB
        return MacLab.defaults
        #else
        return .standard
        #endif
    }

    @discardableResult
    private func call(_ name: String, _ args: [Any]) -> Any? {
        guard let vm else { return nil }
        settleTyped()
        let r = callOn(vm, name, args)
        if let e = r.error { failed(e, during: name) }
        return r.result
    }

    /// Gives the module the owner's words it has not taken (TypedText).
    @discardableResult
    private func settleTyped() -> Bool {
        TypedText.shared.settle { field, text in
            guard let vm else { return false }
            guard let e = callOn(vm, "on_action", [field, text]).error else { return true }
            failed(e, during: "on_action")
            return false
        }
    }

    private func callOn(_ target: LuauVM, _ name: String, _ args: [Any]) -> (result: Any?, error: String?) {
        var err: NSString?
        let r = target.callApp(name, args: args, error: &err)
        return (r, err as String?)
    }

    private func callback(_ fn: LuauFunction, on owner: LuauVM, _ args: [Any]) {
        guard owner === vm else { return } // the bundle it belonged to is gone
        settleTyped()
        var err: NSString?
        audioAccess.invoking(fn) { _ = owner.callFunction(fn, args: args, error: &err) }
        if let e = err as String? { failed(e, during: "callback") }
        afterEvent(pull: true)
    }

    /// An error inside the running bundle: stop its audio, show it,
    /// report it once, carry on.
    private func failed(_ message: String, during handler: String) {
        // The handler may have asked for speech, a clip or the microphone
        // before it threw, and its recovery has not run yet. Whatever it
        // posted must never start, and what is playing stops now. Only a
        // fresh gesture from the owner lets audio start again.
        abortAudio()
        HostLog.e("module", "Jevons module failure: \(handler): \(message)")
        let module = Self.module(in: message)
        health.failure = .init(module: module, message: message, handler: handler, rejected: false)
        let key = "\(bundle?.hash ?? "")|\(message.split(separator: "\n").first ?? "")"
        if reported.insert(key).inserted, let b = bundle {
            host?.reportBundle(hash: b.hash, ok: false, module: module, error: "\(handler): \(message)")
        }
        if handler != "on_module_failure" { notifyFailure() }
    }

    /// Bumped by abortAudio: an audio request posted before it never starts.
    private var abortEpoch = 0

    private func abortAudio() {
        audioAccess.invalidate()
        abortEpoch &+= 1
        speechEpoch &+= 1
        playbackEpoch &+= 1
        guard let host else { return }
        if declares("speak") { host.stopSpeaking() }
        if declares("audio_play") { host.stopAudio() }
        if declares("speech") || declares("speech_hosted") {
            host.interruptListening()
            host.stopListening()
        }
        surface.holds.disown(Self.microphone)
    }

    static let microphone = "microphone"
    /// The listen just started belongs to the state that asked (StateHolds): it ends, silently,
    /// when that state goes, a failed load's included, and never because another became current.
    private func ownMicrophone() {
        surface.holds.own(Self.microphone) { [weak self] in
            self?.host?.interruptListening()
            self?.host?.stopListening()
        }
    }
    /// Motion on or off for the current state (HostSurface applies it as the state changes).
    func setMotion(_ on: Bool, interval: TimeInterval?) {
        host?.setMotion(on, interval: interval)
    }

    /// Luau messages start "module:line: …".
    static func module(in message: String) -> String? {
        guard let colon = message.firstIndex(of: ":") else { return nil }
        let name = message[..<colon]
        return !name.isEmpty && name.allSatisfy({ $0.isLowercase || $0.isNumber || $0 == "_" }) ? String(name) : nil
    }

    private func afterEvent(pull: Bool) {
        if pull || invalidView {
            invalidView = false
            pullView()
        }
    }

    private func pullView() {
        guard let vm else { return }
        let v = callOn(vm, "view", [])
        if let e = v.error {
            failed(e, during: "view")
        } else {
            chrome.present(v.result)
            // Secret fields that left the tree are forgotten with it.
            SecretFields.shared.sweep(v.result)
        }
    }

    /// A frame is on its way to the screen: answer everyone waiting for it.
    fileprivate func frameArrived(_ link: CADisplayLink) {
        let waiting = frameWaiters
        frameWaiters = []
        link.invalidate()
        frameLink = nil
        let info: [String: Any] = [:]
        for w in waiting { callback(w.fn, on: w.owner, [link.targetTimestamp, info]) }
    }

    // MARK: Host API

    struct HostError: Error {
        var message: String
    }

    private func hostCall(_ name: String, _ given: [Any]) throws -> Any? {
        // Media may travel as file handles either way.
        var args = given
        audioAccess.remember(args)
        if !args.isEmpty, HostSurface.takesMedia.contains(name) { args[0] = HostFiles.inflate(args[0]) }
        wantsHandles = PadValue.bool((args.first as? [String: Any])?["handles"])
        func arg(_ i: Int) -> Any? {
            i < args.count && !(args[i] is NSNull) ? args[i] : nil
        }
        switch name {
        case "pair":
            // host.pair({via}, cb, stored): cb once with what came of it, stored({stored}) once
            // the Keychain has answered. Neither ever carries a code or a token.
            let ask = arg(0) as? [String: Any]
            let cb = arg(1) as? LuauFunction, kept = arg(2) as? LuauFunction
            let owner = vm
            Task { @MainActor [weak self] in
                guard let self, let host = self.host else { return }
                let told = await host.pair(via: ask?["via"] as? String ?? "") { [weak self] stored in
                    if let self, let kept, let owner { self.callback(kept, on: owner, [["stored": stored]]) }
                }
                if let cb, let owner { self.callback(cb, on: owner, [told]) }
            }
            return nil
        case "unpair":
            host?.unpair()
            return true
        case "after":
            guard let seconds = PadValue.num(arg(0)), let fn = arg(1) as? LuauFunction else {
                throw HostError(message: "after(seconds, fn)")
            }
            guard let owner = vm else { return nil }
            let token = nextToken
            nextToken += 1
            // UInt64 of a NaN, an infinity or more than 584 years of
            // nanoseconds traps: a delay is held to [0, 7 days], as on
            // Android (Values.delayMillis).
            let delay = seconds.isNaN ? 0 : min(max(seconds, 0), 7 * 86_400)
            let task = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
                guard !Task.isCancelled, let self else { return }
                self.timers[token] = nil
                self.callback(fn, on: owner, [])
            }
            timers[token] = (owner, task)
            return token
        case "cancel":
            if let t = PadValue.num(arg(0)).map({ Int($0) }) {
                timers.removeValue(forKey: t)?.task.cancel()
            }
            return nil
        case "invalidate":
            invalidView = true
            return nil
        case "event":
            host?.reportEvent(
                kind: (arg(0) as? String) ?? "client.note",
                summary: (arg(1) as? String) ?? "",
                detail: (arg(2) as? [String: Any]) ?? [:])
            return nil
        case "keyboard":
            chrome.keyboard = PadValue.bool(arg(0))
            return nil
        case "pref":
            guard let key = arg(0) as? String else { return nil }
            return Self.preferences.object(forKey: key)
        case "set_pref":
            // Only a delete: app state is a fact on sqlpipe (docs/sqlpipe-model.md,
            // "Two kinds of state"), and a module that still writes one (an old
            // bundle) loses only the write, and is told so in the log.
            guard let key = arg(0) as? String else { return nil }
            if arg(1) == nil {
                Self.preferences.removeObject(forKey: key)
            } else {
                HostLog.e("pref", "host.set_pref(\(key)) only deletes: not stored")
            }
            return nil
        case "now":
            return CACurrentMediaTime()
        case "connection":
            return host?.connectionInfo ?? [:]
        case "retry":
            host?.retryConnection()
            return nil
        case "screen":
            return surface.screen(host?.screenInfo ?? [:])
        case "clipboard":
            // host.clipboard({max_pixels}, cb): cb({image = …} | {text} | {})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "clipboard(opts, cb)") }
            let opts = arg(0) as? [String: Any]
            let maxPixels = PadValue.cg(opts?["max_pixels"]) ?? 0
            guard let owner = vm else { return nil }
            let handles = wantsHandles
            Task { @MainActor [weak self] in
                guard let self, let host = self.host else { return }
                let content = await host.readClipboard(maxPixels: maxPixels)
                self.callback(cb, on: owner, [handles ? HostFiles.toHandles(content) : content])
            }
            return nil
        case "clipboard_peek":
            // host.clipboard_peek() -> {image, text}: what the clipboard holds,
            // from its description alone. Nothing is read, so iOS shows no
            // "allow paste" prompt.
            return ["image": UIPasteboard.general.hasImages, "text": UIPasteboard.general.hasStrings]
        case "take_photo":
            // host.take_photo({max_pixels}, cb): cb({image = …} | {cancelled = true} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "take_photo(opts, cb)") }
            let opts = arg(0) as? [String: Any]
            let maxPixels = PadValue.cg(opts?["max_pixels"]) ?? 0
            guard let owner = vm else { return nil }
            let handles = wantsHandles
            Task { @MainActor [weak self] in
                guard let self, let host = self.host else { return }
                let result = await host.takePhoto(maxPixels: maxPixels)
                self.callback(cb, on: owner, [handles ? HostFiles.toHandles(result) : result])
            }
            return nil
        case "set_clipboard":
            // host.set_clipboard({text} | {image = media}, cb?): cb({ok = true} | {error})
            let content = (arg(0) as? [String: Any]) ?? [:]
            interactive("clipboard_write", arg(1) as? LuauFunction) { await $0.setClipboard(content) }
            return nil
        case "pick_photo":
            // host.pick_photo({max_pixels, limit?}, cb): cb({images} | {cancelled} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "pick_photo(opts, cb)") }
            let opts = arg(0) as? [String: Any]
            let maxPixels = PadValue.cg(opts?["max_pixels"]) ?? 0
            let limit = PadValue.num(opts?["limit"]).map { Int($0) } ?? 1
            interactive("photo_library", cb) { await $0.pickPhotos(maxPixels: maxPixels, limit: limit) }
            return nil
        case "capture_view":
            // host.capture_view({max_pixels}, cb): cb({image = media (PNG)} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "capture_view(opts, cb)") }
            let maxPixels = PadValue.cg((arg(0) as? [String: Any])?["max_pixels"]) ?? 0
            interactive("view_capture", cb) { _ in
                // A capture would hold what is typed into a secret field.
                SecretFields.shared.onScreen ? ["error": SecretShots.refused] : Screenshots.capture(maxPixels: maxPixels)
            }
            return nil
        case "secret_answer":
            // host.secret_answer({thread_id, item_id, fields = {{name, field}}} | {thread_id, item_id,
            // decline = true}, cb): cb({status} | {problem}). The ask names fields; their values
            // stay in this host (SecretFields) on their way to the service.
            guard let ask = arg(0) as? [String: Any], let cb = arg(1) as? LuauFunction, let owner = vm else {
                throw HostError(message: "secret_answer(ask, cb)")
            }
            Task { @MainActor [weak self] in
                let result = await SecretFields.shared.answer(ask)
                self?.callback(cb, on: owner, [result])
            }
            return nil
        case "step_up_key":
            // host.step_up_key(cb): cb({public_key} | {problem, code}). The key is made in
            // the Secure Enclave on first use (StepUp). The host writes it as its own fact
            // (pad_state, which a bundle cannot write): the bundle is told only the public key,
            // and nothing it writes is taken as one.
            //
            // What the key is offered for is read here, from the service's own row in the chat
            // replica (step_up_device.enrol_challenge), never taken from the bundle. An argument
            // before the callback, as an older bundle passes, is ignored.
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction, let owner = vm else { throw HostError(message: "step_up_key(cb)") }
            let row = try? chatReplica?.query("SELECT enrol_challenge FROM step_up_device WHERE pk = 1", [], readOnly: true).first
            let asked = row?["enrol_challenge"] as? String ?? ""
            Task { @MainActor [weak self] in
                var result = await Task.detached { StepUp.key(asked: asked) }.value
                if let key = result["public_key"] as? String {
                    if self?.deviceSync?.state("step_up_key", result) == true {
                        result = ["public_key": key]
                    } else {
                        result = ["problem": "This device could not tell the Mac of its key.", "code": "unavailable"]
                    }
                }
                self?.callback(cb, on: owner, [result])
            }
            return nil
        case "step_up_sign":
            // host.step_up_sign(challenge, detail, cb): cb({signature} | {cancelled = true} | {problem, code}).
            // The words are the challenge's own; detail is the text of the lines the challenge
            // holds the digest of, which the host draws itself; the key signs only after a match.
            guard let cb = arg(2) as? LuauFunction, let owner = vm else { throw HostError(message: "step_up_sign(challenge, detail, cb)") }
            let challenge = arg(0) as? String ?? "", shown = arg(1) as? String ?? ""
            // Now, inside the activation that asked: the owner's tap is that one and no later.
            let tap = StepUp.claim()
            Task { @MainActor [weak self] in
                let result = await StepUp.sign(challenge, shown: shown, notBefore: tap)
                self?.callback(cb, on: owner, [result])
            }
            return nil
        case "step_up_show_key":
            // host.step_up_show_key(): nothing is taken from the bundle and nothing is told it.
            Task { @MainActor in StepUp.showKey() }
            return nil
        case "latest_screenshot":
            // host.latest_screenshot({thumb_pixels}, cb): cb({access, screenshot?})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "latest_screenshot(opts, cb)") }
            let thumb = PadValue.cg((arg(0) as? [String: Any])?["thumb_pixels"]) ?? Screenshots.thumbPixels
            interactive("recent_screenshot", cb) { _ in await Screenshots.latest(thumbPixels: thumb) }
            return nil
        case "read_screenshot":
            // host.read_screenshot(id, {max_pixels}, cb): cb({image = media} | {error})
            guard let id = arg(0) as? String, let cb = (arg(2) ?? arg(1)) as? LuauFunction else {
                throw HostError(message: "read_screenshot(id, opts, cb)")
            }
            let maxPixels = PadValue.cg((arg(1) as? [String: Any])?["max_pixels"]) ?? 0
            interactive("recent_screenshot", cb) { _ in await Screenshots.read(id: id, maxPixels: maxPixels) }
            return nil
        case "screenshot_access":
            // host.screenshot_access(cb): asks for the photo library; cb({access})
            interactive("recent_screenshot", arg(0) as? LuauFunction) { _ in await Screenshots.requestAccess() }
            return nil
        case "scan_document":
            // host.scan_document({max_pixels}, cb): cb({pages} | {cancelled} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "scan_document(opts, cb)") }
            let maxPixels = PadValue.cg((arg(0) as? [String: Any])?["max_pixels"]) ?? 0
            interactive("document_scan", cb) { await $0.scanDocument(maxPixels: maxPixels) }
            return nil
        case "share":
            // host.share({items, anchor?}, cb): cb({completed, activity?} | {cancelled} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "share({items, anchor?}, cb)") }
            let opts = arg(0) as? [String: Any]
            let items = PadValue.list(opts?["items"]).compactMap { $0 as? [String: Any] }
            let a = opts?["anchor"] as? [String: Any]
            let anchor = PadValue.cg(a?["sx"]).flatMap { x in PadValue.cg(a?["sy"]).map { CGPoint(x: x, y: $0) } }
            interactive("share", cb) { await $0.share(items: items, anchor: anchor) }
            return nil
        case "save_file":
            // host.save_file(media, cb): cb({saved = true} | {cancelled} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "save_file(media, cb)") }
            let media = (arg(0) as? [String: Any]) ?? [:]
            interactive("save_file", cb) { await $0.saveFile(media) }
            return nil
        case "save_image":
            // host.save_image(media, cb): cb({saved = true} | {error}). iOS asks once, the
            // first time, to let the app add to the photos.
            guard let cb = arg(1) as? LuauFunction else { throw HostError(message: "save_image(media, cb)") }
            let media = (arg(0) as? [String: Any]) ?? [:]
            interactive("save_image", cb) { await $0.saveImage(media) }
            return nil
        case "fetch_image":
            // host.fetch_image(path, cb): cb({image = media} | {error})
            guard let path = arg(0) as? String, let cb = arg(1) as? LuauFunction else { throw HostError(message: "fetch_image(path, cb)") }
            interactive("fetch_image", cb) { await $0.fetchImage(path) }
            return nil
        case "draw_image":
            // host.draw_image({width, height, ops, scale?, background?, filename?}, cb): a
            // display list as a PNG, scale pixels to a point (2): cb({image = media} | {error})
            guard let spec = arg(0) as? [String: Any], let cb = arg(1) as? LuauFunction else { throw HostError(message: "draw_image(spec, cb)") }
            interactive("draw_image", cb) { _ in await DrawnImage.make(spec) }
            return nil
        case "open_file":
            // host.open_file({types, multiple?}, cb): cb({files} | {cancelled} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "open_file({types, multiple?}, cb)") }
            let opts = arg(0) as? [String: Any]
            let types = PadValue.list(opts?["types"]).compactMap { $0 as? String }
            let multiple = PadValue.bool(opts?["multiple"])
            interactive("open_file", cb) { await $0.openFile(types: types, multiple: multiple) }
            return nil
        case "haptic":
            // host.haptic(kind, at?): nothing; an unknown kind does nothing.
            guard declares("haptics"), let kind = arg(0) as? String else { return nil }
            let at = arg(1) as? [String: Any]
            let point = PadValue.cg(at?["sx"]).flatMap { x in PadValue.cg(at?["sy"]).map { CGPoint(x: x, y: $0) } }
            host?.haptic(kind, at: point)
            return nil
        case "motion":
            // host.motion(on, {interval?}): samples arrive as app.on_motion.
            guard declares("motion") else { return nil }
            let on = PadValue.bool(arg(0)), interval = PadValue.num((arg(1) as? [String: Any])?["interval"])
            setMotion(on, interval: interval)
            surface.holds.did {
                var motion: [String: Any] = ["on": true]
                if let interval { motion["interval"] = interval }
                $0.motion = on ? motion : nil
            }
            return nil
        case "play_audio":
            // host.play_audio(media, cb): cb({finished} | {stopped} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "play_audio(inline media, cb)") }
            let source = (arg(0) as? [String: Any]) ?? [:]
            interactive("audio_play", cb) { await $0.playAudio(source) }
            return nil
        case "stop_audio":
            playbackEpoch &+= 1
            if declares("audio_play") { host?.stopAudio() }
            return nil
        case "listen":
            guard surface.audioAllowed, audioAccess.allowed else { return nil }
            // host.listen({locale?, on_device?, require_on_device?}): app.on_speech({text, final} | {error})
            let opts = arg(0) as? [String: Any]
            if PadValue.bool(opts?["hosted"]) {
                // host.listen({hosted = true, topic?, thread?}): the daemon's hosted
                // recognition; never the platform's recogniser as a fallback.
                guard declares("speech_hosted") else {
                    Task { @MainActor [weak self] in self?.deliver("on_speech", [["error": "unavailable"]]) }
                    return nil
                }
                // direct = true, session = id: the direct link (DirectVoice), when declared.
                let direct = PadValue.bool(opts?["direct"]) && declares("speech_direct")
                host?.listenHosted(topic: opts?["topic"] as? String, thread: opts?["thread"] as? String,
                                   direct: direct, dictation: opts?["session"] as? String,
                                   wait: PadValue.bool(opts?["wait"]))
                ownMicrophone()
                return nil
            }
            guard declares("speech") else {
                Task { @MainActor [weak self] in self?.deliver("on_speech", [["error": "unavailable"]]) }
                return nil
            }
            // On the device, as a rule, unless the module says the owner
            // chose the network recogniser (network = true). Leaving out
            // require_on_device does not open it.
            let required = !PadValue.bool(opts?["network"])
            let hints = PadValue.list(opts?["hints"]).compactMap { $0 as? String }
            host?.listen(locale: opts?["locale"] as? String, onDevice: required, required: required, hints: hints)
            ownMicrophone()
            return nil
        case "stop_listening":
            if declares("speech") || declares("speech_hosted") {
                if PadValue.bool((arg(0) as? [String: Any])?["now"]) { host?.interruptListening() }
                else { host?.stopListening() }
            }
            surface.holds.disown(Self.microphone)
            return nil
        case "prepare_listen":
            // host.prepare_listen(on): a direct dictation is likely now (or no longer).
            if declares("speech_direct") { host?.prepareListen(PadValue.bool(arg(0))) }
            return nil
        case "speak":
            // host.speak({text, locale?, rate?}, cb?): cb({finished} | {stopped} | {error})
            let opts = arg(0) as? [String: Any]
            let text = (opts?["text"] as? String) ?? ""
            let locale = opts?["locale"] as? String
            let rate = PadValue.num(opts?["rate"])
            let voice = opts?["voice"] as? String
            let playback = opts?["playback"] as? String
            interactive("speak", arg(1) as? LuauFunction) { await $0.speak(text, voice: voice, locale: locale, rate: rate, playback: playback) }
            return nil
        case "voices":
            // host.voices(cb): cb({language, voices = {{id, name, language, quality, usual?}}})
            interactive("voices", arg(0) as? LuauFunction) { await $0.voices() }
            return nil
        case "stop_speaking":
            speechEpoch &+= 1
            if declares("speak") { host?.stopSpeaking() }
            return nil
        case "notify":
            // host.notify({id, title, body}, cb?): cb({ok = true} | {error})
            let opts = arg(0) as? [String: Any]
            guard let id = opts?["id"] as? String, !id.isEmpty else { throw HostError(message: "notify({id, title, body, ...}, cb?)") }
            // The whole spec, as given: actions, category, thread, level, badge, schedule, image.
            let spec = (HostFiles.inflate(opts ?? [:]) as? [String: Any]) ?? ["id": id]
            interactive("notifications", arg(1) as? LuauFunction) { await $0.notify(spec: spec) }
            return nil
        case "allow_notifications":
            // host.allow_notifications(cb?): cb({granted = true} | {error})
            interactive("remote_notifications", arg(0) as? LuauFunction) { await $0.allowNotifications() }
            return nil
        case "power":
            // host.power() -> {low_power, thermal, battery?, charging?}
            return declares("power") ? host?.powerInfo : nil
        case "location":
            // host.location({accuracy?}, cb): cb({lat, lon, accuracy_m, altitude_m?} | {error})
            guard let cb = (arg(1) ?? arg(0)) as? LuauFunction else { throw HostError(message: "location(opts, cb)") }
            let accuracy = (arg(0) as? [String: Any])?["accuracy"] as? String
            interactive("location", cb) { await $0.location(accuracy: accuracy) }
            return nil
        case "request_id":
            return UUID().uuidString.lowercased()
        case "pad_state":
            guard let key = arg(0) as? String, !key.isEmpty, let deviceSync else { return false }
            let value = arg(1) as? [String: Any]
            guard arg(1) == nil || value != nil else { return false }
            if key == "dictating" { BusyState.shared.dictating = value != nil }
            else if !(key == "permission" || key == "visibility" || key.hasPrefix("request/")) { return false }
            return deviceSync.state(key, value)
        case "device_schema":
            guard let deviceSync else { throw HostError(message: "device_schema: no device database") }
            let statements = PadValue.list(arg(0)).compactMap { $0 as? String }
            do { return try deviceSync.schema(statements) }
            catch { throw HostError(message: "device_schema: \(error)") }
        case "device_exec":
            guard let deviceSync, let sql = arg(0) as? String else {
                throw HostError(message: "device_exec(sql, args?): no statement or device database")
            }
            do { return try deviceSync.exec(sql, PadValue.list(arg(1))) }
            catch { throw HostError(message: "device_exec: \(error)") }
        case "device_query":
            guard let deviceSync, let sql = arg(0) as? String else {
                throw HostError(message: "device_query(sql, args?): no query or device database")
            }
            do { return try deviceSync.query(sql, PadValue.list(arg(1))) }
            catch { throw HostError(message: "device_query: \(error)") }
        case "device_watch":
            // host.device_watch(sql, fn) -> token: fn(rows) soon, and at every change to them;
            // fn(nil, why) once if the query cannot be watched.
            guard let deviceSync, let sql = arg(0) as? String, let cb = arg(1) as? LuauFunction, let owner = vm else {
                throw HostError(message: "device_watch(sql, fn): no query, function or device database")
            }
            var token = 0
            token = deviceSync.watch(sql) { [weak self] rows, why in
                guard let self, self.watching[token] === owner else { return }
                if rows == nil { self.watching[token] = nil }
                self.callback(cb, on: owner, [rows ?? NSNull(), why ?? NSNull()])
            }
            watching[token] = owner
            return token
        case "device_unwatch":
            guard let n = PadValue.num(arg(0)), let token = Int(exactly: n) else { return false }
            watching[token] = nil
            deviceSync?.unwatch(token)
            return true
        case "location_reader":
            #if targetEnvironment(macCatalyst)
            return nil
            #else
            return locationReader.publicKey
            #endif
        case "location_read_cancel":
            readingLocation?.cancel()
            readingLocation = nil
            return nil
        case "location_read":
            guard let id = arg(0) as? String, let end = PadValue.num(arg(1)), let until = Int64(exactly: end),
                  let envelope = arg(2) as? String, let cb = arg(3) as? LuauFunction, let owner = vm else { return nil }
            readingLocation?.cancel()
            readingLocation = Task { @MainActor [weak self, locationReader] in
                let value = try? await locationReader.read(id: id, until: until, envelope: envelope)
                if !Task.isCancelled { self?.callback(cb, on: owner, [value ?? ["error": true]]) }
            }
            return nil
        case "chat_info":
            if chatReplicaRefused { return ["state": "init", "seq": 0, "refused": true] }
            if let chatReplica { return ["state": chatReplica.state.name, "seq": chatReplica.seq] }
            return nil
        case "chat_query":
            guard let chatReplica, let sql = arg(0) as? String else {
                throw HostError(message: "chat_query(sql, args?): no query or chat replica")
            }
            do { return try chatReplica.query(sql, PadValue.list(arg(1)), readOnly: true) }
            catch { throw HostError(message: "\(error)") }
        case "next_frame":
            // host.next_frame(cb): cb(t, {scene_ms}), t the host.now() time at
            // which the next frame reaches the screen, scene_ms what adopting
            // the last replica scene cost.
            guard let cb = arg(0) as? LuauFunction, let owner = vm else { throw HostError(message: "next_frame(cb)") }
            frameWaiters.append((owner, cb))
            if frameLink == nil {
                let link = CADisplayLink(target: FrameTarget(self), selector: #selector(FrameTarget.tick(_:)))
                link.add(to: .main, forMode: .common)
                frameLink = link
            }
            return nil
        case "measure_text":
            // host.measure_text(text, {size, font, weight, width?}) -> {width, height}
            // host.measure_text(text, style, max_width?): {width, height, lines,
            // baseline}. As a text op draws it; with style.node = true, as a
            // `text` node of that style is laid out (host.measure).
            let text = (arg(0) as? String) ?? ""
            var style = arg(1) as? [String: Any] ?? [:]
            if let room = PadValue.num(arg(2)) { style["width"] = room }
            if PadValue.bool(style["node"]) {
                var node = style
                node["type"] = "text"
                node["text"] = text
                node["width"] = nil
                let room = PadValue.num(style["width"])
                return NodeMeasure.measure(node, room.map { ["max_width": $0] } ?? [:], model: surface.model)
            }
            return DisplayList.measureText(text, style)
        case "log":
            HostLog.module(args)
            return nil
        default:
            // Everything else is the generic surface's (HostSurface).
            let owner = vm
            return try surface.call(name, args) { [weak self] cb, results in
                guard let self, let cb, let owner else { return }
                self.callback(cb, on: owner, results)
            }
        }
    }
}

/// CADisplayLink retains its target; this one holds the runtime weakly.
private final class FrameTarget: NSObject {
    weak var runtime: PadRuntime?

    init(_ runtime: PadRuntime) {
        self.runtime = runtime
    }

    @objc func tick(_ link: CADisplayLink) {
        MainActor.assumeIsolated {
            guard let runtime else {
                link.invalidate()
                return
            }
            runtime.frameArrived(link)
        }
    }
}

/// Whether the running bundle may start audio. A handler that fails takes
/// the permit away until the owner's next gesture, and a callback keeps
/// the permit that was current when it was handed over: a timer or reply
/// from a failed turn can still update the screen, but never reopens the
/// speaker or microphone, even after a later gesture restored the permit.
@MainActor
final class AudioAccess {
    private final class Permit {}
    private var permit: Permit? = Permit()
    private var invoking: LuauFunction?
    private let given = NSMapTable<LuauFunction, Permit>(keyOptions: .weakMemory, valueOptions: .strongMemory)

    func invalidate() {
        permit = nil
    }

    func userGesture() {
        if permit == nil { permit = Permit() }
    }

    var allowed: Bool {
        guard let permit else { return false }
        guard let invoking else { return true }
        return given.object(forKey: invoking) === permit
    }

    /// Functions handed to the host carry the caller's permit, or none.
    func remember(_ args: [Any]) {
        let current = allowed ? permit : nil
        for case let fn as LuauFunction in args {
            if let current { given.setObject(current, forKey: fn) } else { given.removeObject(forKey: fn) }
        }
    }

    func invoking(_ fn: LuauFunction, _ work: () -> Void) {
        let previous = invoking
        invoking = fn
        defer { invoking = previous }
        work()
    }
}
