// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation
import QuartzCore
import SwiftUI
import UIKit
import AVFoundation
import Combine

@MainActor
final class SceneModel: ObservableObject {
    /// One model per process: a background wake may launch the app with no window, and the
    /// window that opens later adopts the same replica and connection.
    static let shared = SceneModel()

    /// True once the pad has given up reaching the public service.
    @Published private(set) var connectionFailed = false
    /// Screen size and safe-area insets, for modules laying out (host.screen).
    var screen: (size: CGSize, safe: EdgeInsets) = (.zero, EdgeInsets()) {
        // app.on_screen, once per real change.
        didSet { runtime.surface.screenChanged() }
    }

    let runtime: PadRuntime
    let devices = DeviceServices()
    private(set) var client: DaemonClient
    /// The service's tables in the pad's database, and the database they had until 2026-12-25.
    private var chat: PadReplica?
    private var oldChat: URL?
    /// Refusals in a row, and the pause before the next try. A replica is a
    /// copy the service can always give again: after `rebuildAfter`
    /// refusals it is thrown away and converges from empty (the Fold
    /// refused 1,964 catch-ups in a row, 2026-12-14).
    private var chatRefusals = 0
    private var chatQuiet: Double = 1
    private static let rebuildAfter = 3
    private static let quietMax: Double = 30
    private var poll: Task<Void, Never>?
    private var chatTask: Task<Void, Never>?
    private var download: Task<Void, Never>?
    private var fetching = ""
    private var candidate: PadBundle?
    private var pairedHash = ""
    private var records = BundleRecords()
    private var cleared = ""
    private var hold = BundleHold()
    private let pairing = Pairing()
    private var pairingRequests = 0
    private var pairingSince: Int64 = 0
    #if targetEnvironment(simulator) && JEVONS_SIM_LAB
    private var labReason = ""
    private var labSince: Int64 = 0
    #endif
    private var bundleBackground: UIBackgroundTaskIdentifier = .invalid
    private var bundleCheck: Task<Void, Never>?
    private var bundleDelay = 1
    private var started = false
    private var connected = false

    static var isHostingUnitTests: Bool { ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil }
    static let padID: String = {
        let vendor = UIDevice.current.identifierForVendor?.uuidString.prefix(8) ?? "unknown"
        return "\(UIDevice.current.model)-\(vendor)".lowercased()
    }()

    /// The kind this device pairs under, unless its code was made with a name.
    static let deviceName: String = {
        #if targetEnvironment(macCatalyst)
        return "Mac"
        #else
        return UIDevice.current.model
        #endif
    }()

    init() {
        #if JEVONS_MAC_LAB
        MacLab.prepare()
        #endif
        client = DaemonClient(PadToken.load())
        ModuleLeftovers.retire(macSecrets: MacSecrets.folder) { HostLog.w("keychain", $0) }
        var capabilities = DeviceCapabilities.current()
        capabilities["chat_replica"] = true
        capabilities["device_watch"] = true
        #if targetEnvironment(macCatalyst)
        let platform = "mac" // 🎯T105: a mouse, a trackpad and a keyboard
        #else
        let platform = "ios"
        #endif
        runtime = PadRuntime(env: [
            "platform": platform,
            "device_name": Self.deviceName,
            "read_only": false,
            "pad_id": Self.padID,
            "host_version": Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "dev",

            "capabilities": capabilities,
        ])
        runtime.host = self
        runtime.surface.model = self
        BusyState.shared.changed = { [weak self] in
            // The callback can be inside a VM call. Observe the edge now, swap after it unwinds.
            self?.observeHold()
            Task { self?.followServedBundle() }
        }
        wireDevices()
    }

    func start() {
        guard !started, !Self.isHostingUnitTests else { return }
        started = true
        startDevices()
        NotificationRelay.shared.onRemoteToken = { [weak self] token in
            // The environment the build is signed for, so the service sends the token to the
            // gateway that issued it (docs/design/wake.md).
            var row: [String: Any] = ["platform": "ios", "token": token]
            if let env = ApsEnvironment.current { row["env"] = env }
            self?.runtime.deviceSync?.state("push", row)
        }
        NotificationRelay.shared.onRegistrationFailure = { [weak self] in
            self?.runtime.deviceSync?.state("push", ["platform": "ios", "error": "registration_failed"])
        }
        retryConnection()
    }

    /// Background-fetch completions of closed-app wakes still waiting for a sync.
    private var wakes: [UUID: (UIBackgroundFetchResult) -> Void] = [:]
    /// Apple allows a background fetch 30 seconds; leave room to post and suspend.
    private static let wakeSeconds = 25

    /// A closed-app wake: sync the chat replica once, let the bundle see it, then finish.
    /// With no window this connects without starting the devices (start() does that when a
    /// window opens). A wake never prompts for anything.
    func wake(_ done: @escaping (UIBackgroundFetchResult) -> Void) {
        guard client.padToken != nil, !Self.isHostingUnitTests else { done(.noData); return }
        let id = UUID()
        wakes[id] = done
        Task {
            try? await Task.sleep(for: .seconds(Self.wakeSeconds))
            if let late = wakes.removeValue(forKey: id) {
                HostLog.w("wake", "background sync did not settle in \(Self.wakeSeconds) s")
                late(.failed)
            }
        }
        if !started { client.background = true }
        // A held read may sit on a connection the radio dropped while suspended: start afresh.
        retryConnection()
    }

    /// The sync a wake waited for has reached the bundle: finish once its posts are in.
    private func settleWakes(_ changed: Bool) {
        guard !wakes.isEmpty else { return }
        let waiting = wakes
        wakes = [:]
        Task {
            await NotificationRelay.shared.idle()
            for done in waiting.values { done(changed ? .newData : .noData) }
        }
    }

    func retryConnection() {
        poll?.cancel()
        chatTask?.cancel()
        chatTask = nil
        chat?.reset()
        connected = false
        connectionFailed = false
        poll = Task { await connect() }
    }

    func chatBackground(_ background: Bool) {
        guard client.background != background else { return }
        client.background = background
        // Leaving the front ends the held read too, as ChatSync.background() does on Android:
        // a suspended app cannot read it, and while it stays open the service counts this pad
        // as watching and sends no closed-app wake.
        if started { retryConnection() }
    }

    private func connect() async {
        var delay = 1
        while !Task.isCancelled {
            do {
                // The outbox must accept writes during init and restore,
                // even before a network connection is available.
                try openStorage()
                if runtime.bundle == nil {
                    let last = try runtime.deviceSync?.runningHash() ?? ""
                    if let cached = PadBundle.cached(last), !runtime.load(cached, origin: "cached"),
                       BundleFollow.timedOut(runtime.health.failure?.message) {
                        // Leave the last good selector intact for the next connection round.
                        throw CocoaError(.executableLoad)
                    }
                    if runtime.bundle == nil {
                        let installed = try PadBundle.packaged()
                        do { try installed.cache() }
                        catch { HostLog.w("bundle", "Cannot cache packaged bundle: \(error)") }
                        guard runtime.load(installed, origin: "installed") else {
                            throw CocoaError(.executableLoad)
                        }
                    }
                }
                guard client.padToken != nil else {
                    pairingRequired()
                    return
                }
                if !connected {
                    var status = try await client.status()
                    runtime.deviceSync?.connect(client)
                    connected = true
                    // The stored token works: a code delivered meanwhile is not needed.
                    pairing.drop(.delivered)
                    if pairedHash.isEmpty { pairedHash = status["bundle_hash"] as? String ?? "" }
                    followServedBundle()
                    status["state"] = "connected"
                    runtime.setStatus(status)
                    // Only a service that says it can deliver pushes gets
                    // this device's APNs token: without its own provider
                    // credentials a token would only be a dead letter.
                    // Every connection, a fresh pairing's included, ends
                    // here. Local alerts (the Mac's) do not depend on it.
                    if status["remote_notifications"] as? Bool == true {
                        NotificationRelay.shared.registerForRemoteNotifications()
                    }
                }
                connectionFailed = false
                scheduleChat()
                await chatTask?.value
                if Task.isCancelled { return }
                delay = 1
            } catch {
                guard !Task.isCancelled else { return }
                if (error as? DaemonClient.Failure)?.status == 401 {
                    pairingRequired()
                    return
                }
                connectionFailed = true
                connected = false
                runtime.setStatus(["state": "failed"])
                delay = min(delay * 2, client.background ? 300 : 30)
            }
            try? await Task.sleep(for: .seconds(delay))
        }
    }

    private func openStorage() throws {
        #if JEVONS_MAC_LAB
        let dir = MacLab.directory(.applicationSupportDirectory)
        #else
        let dir = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                               appropriateFor: nil, create: true)
        #endif
        if runtime.deviceSync == nil {
            let device = try DeviceSync(pad: Self.padID, directory: dir)
            runtime.deviceSync = device
            chat = device.service
            oldChat = dir.appendingPathComponent("jevons-chat.db")
            // From here the host's lines go into pad_log, those that waited first.
            HostLog.attach { [weak device] lines in
                MainActor.assumeIsolated { device?.log("host", lines) }
            }
        }
    }

    private func scheduleChat() {
        guard connected, let chat else { return }
        guard chatTask == nil else { return }
        chatTask = Task {
            defer { if !Task.isCancelled { chatTask = nil } }
            if let oldChat {
                while !Task.isCancelled && chat.importOld(oldChat) { await Task.yield() }
            }
            while !Task.isCancelled {
                do {
                    let changed = try await client.pull(chat, kind: .sync, session: chat.session)
                    chatRefusals = 0
                    chatQuiet = 1
                    if changed || runtime.chatReplica == nil || !wakes.isEmpty {
                        runtime.chatReplica = chat
                        runtime.chatReplicaRefused = false
                        runtime.deliver("on_chat", [["state": chat.state.name, "seq": chat.seq]])
                    }
                    settleWakes(changed)
                    followServedBundle()
                } catch {
                    guard !Task.isCancelled else { return }
                    chat.reset()
                    // A transport outage says nothing about the local replica.
                    // Let connect() recheck status and announce recovery, even
                    // if the conversation hasn't changed.
                    let transport = error as? URLError
                    let status = (error as? DaemonClient.Failure)?.status
                    if (transport != nil && transport?.code != .cannotParseResponse)
                        || status == 410 || (status ?? 0) >= 500 {
                        connected = false
                        if status != 410 {
                            connectionFailed = true
                            runtime.setStatus(["state": "failed"])
                            try? await Task.sleep(for: .seconds(chatQuiet))
                            chatQuiet = min(client.background ? 300 : Self.quietMax, chatQuiet * 2)
                        }
                        return
                    }
                    if !(error is DaemonClient.Failure) {
                        // The replica could not take what the service sent.
                        chatRefusals += 1
                        let rebuild = chatRefusals >= Self.rebuildAfter
                        reportEvent(kind: "client.error", summary:
                                      (rebuild ? "chat replica refused again; rebuilding it: "
                                               : "chat replica refused a message; converging again: ")
                                      + String(describing: error),
                                    detail: ["state": chat.state.name, "seq": chat.seq, "refusals": chatRefusals])
                        // (The event above leaves only a mark. This is what the device's log can be read for.)
                        HostLog.w("replica", "chat replica refused a message (\(chatRefusals), \(chat.state.name)); "
                                  + (rebuild ? "rebuilding it" : "converging again"))
                        if rebuild {
                            chatRefusals = 0
                            rebuildChat(chat)
                        }
                        let quiet = chatQuiet
                        chatQuiet = min(Self.quietMax, chatQuiet * 2)
                        try? await Task.sleep(for: .seconds(quiet))
                        if rebuild { return }
                        continue
                    }
                    if let failure = error as? DaemonClient.Failure {
                        if failure.status == 403 {
                            if !runtime.chatReplicaRefused {
                                runtime.chatReplica = nil
                                runtime.chatReplicaRefused = true
                                runtime.deliver("on_chat", [["refused": true]])
                            }
                        } else if failure.status == 401 {
                            poll?.cancel()
                            connected = false
                            runtime.chatReplica = nil
                            pairingRequired()
                            return
                        }
                        try? await Task.sleep(for: .seconds(chatQuiet))
                        chatQuiet = min(client.background ? 300 : Self.quietMax, chatQuiet * 2)
                    }
                }
            }
        }
    }

    private func observeHold() {
        let offset = BundleFollow.now - BundleFollow.elapsed
        #if targetEnvironment(simulator) && JEVONS_SIM_LAB
        let lab = SimLab.stream()
        if lab != labReason {
            labReason = lab
            labSince = BundleFollow.elapsed - (lab == "expiring" ? BundleFollow.audioHoldMs - 4_000 : 0)
        }
        if !lab.isEmpty {
            hold.observe(lab == "expiring" ? "audio" : lab, began: labSince, wallOffset: offset)
            return
        }
        #endif
        let audio = BusyState.shared.streamingSince
        if pairingSince != 0 { hold.observe("pairing", began: pairingSince, wallOffset: offset) }
        else { hold.observe(audio == 0 ? "" : "audio", began: audio, wallOffset: offset) }
    }

    private func checkBundle(inMilliseconds delay: Int64) {
        bundleCheck?.cancel()
        bundleCheck = Task {
            try? await Task.sleep(for: .milliseconds(delay))
            if !Task.isCancelled { followServedBundle() }
        }
    }

    /// Each completed chat pull, operation change and download re-reads the publication.
    /// Nothing in the chat task awaits a download. The final check and VM swap are synchronous.
    func followServedBundle() {
        observeHold()
        reportRunning()
        guard connected, let chat, let device = runtime.deviceSync else { return }
        do {
            var served = pairedHash
            var at: Int64 = 0
            if chat.isLive, let row = try chat.query("SELECT hash, at FROM served_bundle WHERE pk = 1", [], readOnly: true).first {
                served = row["hash"] as? String ?? ""
                at = row["at"] as? Int64 ?? Int64(row["at"] as? Int ?? 0)
                pairedHash = ""
            }
            guard BundleFollow.valid(served) else { return }
            if fetching != served {
                download?.cancel()
                fetching = ""
                download = nil
            }
            if served != runtime.health.bundleHash { cleared = "" }
            let decision = BundleFollow.decide(served: served, at: at, running: runtime.health.bundleHash,
                fetching: fetching, candidate: candidate, hold: hold, now: BundleFollow.elapsed, written: records.written)
            let left = hold.until - BundleFollow.elapsed
            if served != runtime.health.bundleHash && left > 0 { checkBundle(inMilliseconds: left) }
            switch decision {
            case .none: break
            case .write(let fact): try write(fact, device)
            case .fetch: fetchBundle(served)
            case .load:
                guard !BusyState.shared.dictating else { return }
                if let candidate, !runtime.load(candidate, origin: "daemon"),
                   let failure = runtime.health.failure,
                   let fact = records.failure(candidate, at: at, stage: failure.handler,
                                              module: failure.module, error: failure.message) {
                    try write(fact, device)
                    if fact.kind == "refused" { runtime.reportRefusal(candidate) }
                    else { checkBundle(inMilliseconds: 1000) }
                }
            }
            if served == runtime.health.bundleHash && cleared != served {
                try device.replaceIfChanged("bundle_gap/" + served, nil)
                records.written = nil
                cleared = served
            }
        } catch {
            HostLog.w("bundle", "Cannot follow the served bundle: \(error)")
        }
    }

    private func write(_ fact: BundleFact, _ device: DeviceSync) throws {
        try records.record(fact, device.replaceIfChanged)
    }

    private func fetchBundle(_ expected: String) {
        fetching = expected
        download = Task { [client] in
            do {
                let cached = await Task.detached { PadBundle.cached(expected) }.value
                try Task.checkCancellation()
                let verified: PadBundle
                if let cached { verified = cached }
                else {
                    guard let body = try await client.bundle() else { throw URLError(.badServerResponse) }
                    verified = try await Task.detached {
                        guard let result = PadBundle(body, expected: expected) else { throw CocoaError(.fileReadCorruptFile) }
                        try result.cache()
                        return result
                    }.value
                }
                try Task.checkCancellation()
                fetching = ""
                download = nil
                bundleDelay = 1
                candidate = verified
                verified.pruneCache(keeping: runtime.health.bundleHash)
                followServedBundle()
            } catch {
                guard !Task.isCancelled else { return }
                fetching = ""
                download = nil
                HostLog.w("bundle", "No complete matching bundle for \(expected): \(error)")
                checkBundle(inMilliseconds: Int64(bundleDelay * 1000))
                bundleDelay = min(300, bundleDelay * 2)
            }
        }
    }

    func followInBackground() async {
        followServedBundle()
        await download?.value
    }

    func holdBackgroundTime() {
        guard bundleBackground == .invalid else { return }
        bundleBackground = UIApplication.shared.beginBackgroundTask(withName: "jevons-bundle") { [weak self] in
            self?.endBackgroundTime()
        }
    }

    func endBackgroundTime() {
        let id = bundleBackground
        bundleBackground = .invalid
        if id != .invalid { UIApplication.shared.endBackgroundTask(id) }
    }
}

extension SceneModel {
    /// Drops the pad's copy of the service's tables, and nothing of its own; the
    /// next sync converges it from the service.
    fileprivate func rebuildChat(_ chat: PadReplica) {
        runtime.chatReplica = nil
        do {
            try chat.rebuild()
        } catch {
            reportEvent(kind: "client.error", summary: "chat replica could not be rebuilt: \(error)", detail: [:])
        }
    }
}

extension SceneModel: PadHostServices {
    /// A pairing code from outside the app: in its launch environment, or in a jevons://pair
    /// link. It is kept here, and the module hears only that one came.
    func offerPairing(_ via: Pairing.Via, _ code: String) {
        // A paired device that the service has just answered needs no delivered code.
        if via == .delivered, connected { return }
        let held = pairing.keep(via, code)
        HostLog.secret(Pairing.tidy(code))
        if !held, via == .delivered { return }
        runtime.pairingOffered(via.rawValue, filled: held)
    }

    func pair(via name: String, stored: @escaping @MainActor (Bool) -> Void) async -> [String: Any] {
        guard let via = Pairing.Via(rawValue: name) else { return Pairing.Outcome.noCode.told }
        let code = pairing.code(via, typed: via == .field ? SecretFields.shared.pairingCode : nil)
        guard via == .tailnet || !code.isEmpty else { return Pairing.Outcome.noCode.told }
        HostLog.secret(code)
        if pairingRequests == 0 { pairingSince = BundleFollow.elapsed }
        pairingRequests += 1
        observeHold()
        defer {
            pairingRequests -= 1
            if pairingRequests == 0 { pairingSince = 0 }
            Task { followServedBundle() }
        }
        let outcome = await client.pair(code, pad: Self.padID, name: Self.deviceName)
        pairing.ended(via, code, outcome)
        if let token = outcome.token {
            // Kept whatever became of the module that asked: the code is spent.
            SecretFields.shared.clearPairing()
            setPadToken(token, stored: stored)
            pairedHash = outcome.bundleHash
        }
        return outcome.told
    }

    func unpair() { setPadToken(nil) { _ in } }

    /// Puts up an interface that can pair this device. One kept from before pairing was this
    /// host's (2026-12-25) knows no host.pair; the one in the app does.
    private func pairable() {
        guard runtime.bundle != nil, !runtime.hears("on_pairing") else { return }
        HostLog.i("bundle", "the running interface cannot pair this device; the app's own is used")
        do { _ = runtime.load(try PadBundle.packaged(), origin: "installed") }
        catch { HostLog.w("bundle", "Cannot read the packaged bundle: \(error)") }
    }

    private func pairingRequired() {
        pairable()
        runtime.setStatus(["state": "pairing_required"])
    }

    func reportEvent(kind: String, summary: String, detail: [String: Any]) {
        // Never put content, recognizer results or credentials into diagnostic rows.
        if kind == "client.error" { runtime.deviceSync?.state("fault", ["kind": kind]) }
        // What a pad's voice did and what a touch on a reaction did: the service log carries
        // these two kinds (padvoice.go), from pad_log, as Android writes them.
        guard kind == "client.voice" || kind == "client.reaction" else { return }
        let row: [String: Any] = ["kind": kind, "source": "pad", "summary": summary, "detail": detail]
        guard JSONSerialization.isValidJSONObject(row),
              let data = try? JSONSerialization.data(withJSONObject: row) else { return }
        runtime.deviceSync?.log("event", [String(decoding: data, as: UTF8.self)])
    }

    private func reportRunning() {
        guard let device = runtime.deviceSync else { return }
        do { try records.report(device.replaceIfChanged) }
        catch { HostLog.w("bundle", "Cannot record running bundle: \(error)") }
    }

    func reportBundle(hash: String, ok: Bool, module: String?, error: String?) {
        if ok {
            records.accepted(hash, now: BundleFollow.now)
            reportRunning()
        }
        runtime.deviceSync?.state("bundle", ["hash": hash, "ok": ok])
    }

    var connectionInfo: [String: Any] {
        ["url": DaemonClient.origin.absoluteString, "failed": connectionFailed, "has_pad_token": client.padToken != nil]
    }

    /// The token is in use at once; the Keychain write is on its own queue.
    private func setPadToken(_ token: String?, stored: @escaping @MainActor (Bool) -> Void) {
        PadToken.saveLater(token, done: stored)
        download?.cancel()
        download = nil
        fetching = ""
        if token == nil { pairedHash = "" }
        client = DaemonClient(token)
        runtime.deviceSync?.connect(client)
        runtime.chatReplica = nil
        runtime.chatReplicaRefused = false
        retryConnection()
    }
    /// The iPad clipboard: an image (long edge at most maxPixels, as PNG
    /// base64) or text. iOS may ask the owner to allow the paste.
    func readClipboard(maxPixels: CGFloat) async -> [String: Any] {
        let board = UIPasteboard.general
        if board.hasImages, let img = board.image {
            return await Self.imageAnswer(img, maxPixels: maxPixels, png: true)
        }
        // An image above is still given while a secret field is on screen; text is not.
        if board.hasStrings { return SecretShots.shared.clipboardText { board.string } }
        return [:]
    }

    /// The device camera, presented over the app. The photo comes back as
    /// JPEG, its long edge at most maxPixels.
    func takePhoto(maxPixels: CGFloat) async -> [String: Any] {
        guard UIImagePickerController.isSourceTypeAvailable(.camera) else { return ["error": "unavailable"] }
        if let refused = await Self.cameraPermission() { return refused }
        guard let presenter = Presenter.top else { return Self.noWindow }
        guard let photo = await PhotoCapture.take(from: presenter) else { return ["cancelled": true] }
        return await Self.imageAnswer(photo, maxPixels: maxPixels, png: false)
    }

    private static func imageAnswer(_ image: UIImage, maxPixels: CGFloat, png: Bool) async -> [String: Any] {
        await Task.detached(priority: .userInitiated) { () -> [String: Any] in
            do {
                return ["image": try Media.image(image, maxPixels: maxPixels, png: png)]
            } catch let e as MediaError {
                return e.answer
            } catch {
                return ["error": error.localizedDescription]
            }
        }.value
    }

    /// JPEG quality for photos: visually lossless at a fraction of PNG's size.
    nonisolated static let photoQuality: CGFloat = 0.85

    /// Draws the image at most maxPixels on its long edge (0: unchanged),
    /// upright, at scale 1.
    nonisolated static func scaled(_ img: UIImage, maxPixels: CGFloat) -> UIImage {
        let longest = max(img.size.width * img.scale, img.size.height * img.scale)
        let k = maxPixels > 0 && longest > maxPixels ? maxPixels / longest : 1
        let size = CGSize(width: img.size.width * img.scale * k, height: img.size.height * img.scale * k)
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        return UIGraphicsImageRenderer(size: size, format: format).image { _ in
            img.draw(in: CGRect(origin: .zero, size: size))
        }
    }

    /// Camera permission, asked on first use: nil when allowed, else the answer.
    static func cameraPermission() async -> [String: Any]? {
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .denied, .restricted:
            return Media.denied
        case .notDetermined:
            return await AVCaptureDevice.requestAccess(for: .video) ? nil : Media.denied
        default:
            return nil
        }
    }

    static let noWindow: [String: Any] = ["error": "no window to show it in"]
    var screenInfo: [String: Any] {
        ["width": screen.size.width, "height": screen.size.height,
         "safe": ["top": screen.safe.top, "leading": screen.safe.leading,
                  "bottom": screen.safe.bottom, "trailing": screen.safe.trailing]]
    }
}
