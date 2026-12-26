// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import AVFoundation
import Photos
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// The stateful half of the device capabilities, owned by SceneModel.
@MainActor
final class DeviceServices {
    let motion = MotionSource()
    let audio = AudioDesk()
    let speech = SpeechListener()
    let hosted = HostedListener()
    let ahead = DirectAhead()
    let voice = SpeechVoice()
    let power = PowerWatcher()
    fileprivate var shake: NSObjectProtocol?
    fileprivate var started = false
}

/// How SceneModel meets the device half of PadHostServices
///, and the events it
/// passes on to the module.
extension SceneModel {
    /// Event plumbing that needs no permission and no platform session;
    /// safe under the unit-test host.
    func wireDevices() {
        devices.motion.onSample = { [weak self] in self?.runtime.deliver("on_motion", [$0], pull: false) }
        devices.speech.onEvent = { [weak self] in self?.runtime.deliver("on_speech", [$0]) }
        devices.hosted.onEvent = { [weak self] in self?.runtime.deliver("on_speech", [$0]) }
        devices.hosted.onLevel = { [weak self] in
            Loudness.shared.heard($0)
            self?.runtime.deliver("on_level", [["level": $0]], pull: false)
        }
        let started: (String) -> Void = { [weak self] in self?.runtime.deliver("on_playback", [["id": $0, "state": "started"]]) }
        devices.audio.onStarted = started
        devices.voice.onStarted = started
        devices.hosted.makePipe = { [weak self] in
            guard let client = self?.client, client.padToken != nil else { return nil }
            return try? SpeechPipe(client: client)
        }
        devices.hosted.makeDirect = { [weak self] dictation in
            guard let self, self.client.padToken != nil else { return nil }
            let client = self.client
            let relay = self.devices.hosted.makePipe
            return DirectSpeechPipe(client: client, ahead: self.devices.ahead, dictation: dictation, makeRelay: relay)
        }
        devices.ahead.client = { [weak self] in
            guard let client = self?.client, client.padToken != nil else { return nil }
            return client
        }
        NotificationRelay.shared.onOpen = { [weak self] in self?.runtime.notificationOpened($0, $1) }
    }

    /// Observers that need the app on screen (SceneModel.start).
    func startDevices() {
        guard !devices.started else { return }
        devices.started = true
        let style = Presenter.activeScene?.traitCollection.userInterfaceStyle ?? .unspecified
        runtime.setEnv("appearance", DeviceFacts.appearance(style))
        devices.power.start { [weak self] in self?.runtime.deliver("on_power", [$0]) }
        devices.shake = NotificationCenter.default.addObserver(forName: .jevonsShake, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { _ = self?.runtime.deliver("on_shake", []) }
        }
    }

    /// The scene phase changed (JevonsApp). Motion stops while the
    /// app is in the background and resumes when it returns.
    func lifecycleChanged(_ phase: ScenePhase) {
        runtime.surface.audioForeground(phase == .active)
        if phase == .active { devices.ahead.resume() }
        if phase != .active {
            devices.ahead.pause()
            devices.speech.interrupt()
            devices.hosted.interrupt()
            devices.voice.stop()
            devices.audio.stop()
            do {
                try AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            } catch {
                runtime.deliver("on_system", [["source": "audio", "name": "release_failed"]])
            }
        }
        switch phase {
        case .background:
            chatBackground(true)
            devices.motion.pause()
        case .active:
            chatBackground(false)
            devices.motion.resume()
        default: break
        }
        runtime.deliver("on_lifecycle", [DeviceFacts.lifecycle(phase)], standing: true)
        runtime.surface.lifecycle(DeviceFacts.lifecycle(phase))
        if phase != .active {
            holdBackgroundTime()
            Task {
                defer { endBackgroundTime() }
                await followInBackground()
            }
        } else {
            endBackgroundTime()
            followServedBundle()
        }
    }

    /// The system appearance changed (ContentView).
    func appearanceChanged(_ scheme: ColorScheme) {
        runtime.appearanceChanged(DeviceFacts.appearance(scheme))
    }

    // MARK: PadHostServices: device calls

    func setClipboard(_ content: [String: Any]) async -> [String: Any] {
        if let text = content["text"] as? String {
            UIPasteboard.general.string = text
            return ["ok": true]
        }
        guard let image = content["image"] as? [String: Any] else {
            return ["error": "set_clipboard needs {text} or {image = media}"]
        }
        do {
            let m = try Media.decode(image)
            let type = UTType(mimeType: m.mime) ?? .png
            UIPasteboard.general.setData(m.data, forPasteboardType: type.identifier)
            return ["ok": true]
        } catch let e as MediaError {
            return e.answer
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    func pickPhotos(maxPixels: CGFloat, limit: Int) async -> [String: Any] {
        guard let presenter = Presenter.top else { return Self.noWindow }
        return await PhotoLibraryPicker.pick(from: presenter, maxPixels: maxPixels, limit: limit)
    }

    func scanDocument(maxPixels: CGFloat) async -> [String: Any] {
        guard DocumentScanner.isSupported else { return Media.unavailable }
        if let refused = await Self.cameraPermission() { return refused }
        guard let presenter = Presenter.top else { return Self.noWindow }
        return await DocumentScanner.scan(from: presenter, maxPixels: maxPixels)
    }

    func share(items: [[String: Any]], anchor: CGPoint?) async -> [String: Any] {
        guard let presenter = Presenter.top, let view = presenter.view else { return Self.noWindow }
        let at = anchor ?? CGPoint(x: view.bounds.midX, y: view.bounds.midY)
        return await ShareSheet.share(items, anchor: at, in: view, from: presenter)
    }

    func saveFile(_ media: [String: Any]) async -> [String: Any] {
        let m: (data: Data, mime: String, filename: String?)
        do { m = try Media.decode(media) } catch let e as MediaError { return e.answer } catch { return ["error": error.localizedDescription] }
        guard let presenter = Presenter.top else { return Self.noWindow }
        return await FileExporter.save(m.data, named: Media.filename(m.filename, mime: m.mime), from: presenter)
    }

    func saveImage(_ media: [String: Any]) async -> [String: Any] {
        let data: Data
        do { data = try Media.decode(media).data } catch let e as MediaError { return e.answer } catch { return ["error": error.localizedDescription] }
        // Adding is all that is asked for: what is in the library stays the owner's.
        let status = await PHPhotoLibrary.requestAuthorization(for: .addOnly)
        guard status == .authorized || status == .limited else { return Media.denied }
        do {
            // Photos runs this on a queue of its own, so it belongs to no actor.
            try await PHPhotoLibrary.shared().performChanges { @Sendable in
                PHAssetCreationRequest.forAsset().addResource(with: .photo, data: data, options: nil)
            }
            return ["saved": true]
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    func fetchImage(_ path: String) async -> [String: Any] {
        guard let data = try? await client.image(path) else {
            return ["error": "the image could not be fetched"]
        }
        do {
            return ["image": try Media.original(data)]
        } catch let e as MediaError {
            return e.answer
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    func openFile(types: [String], multiple: Bool) async -> [String: Any] {
        guard let presenter = Presenter.top else { return Self.noWindow }
        return await FileOpener.open(types: Media.contentTypes(forMIMEPatterns: types), multiple: multiple, from: presenter)
    }

    func haptic(_ kind: String, at: CGPoint?) {
        Haptics.play(kind, at: at, in: Presenter.top?.view)
    }

    func setMotion(_ on: Bool, interval: TimeInterval?) {
        devices.motion.set(on, interval: interval)
    }

    func playAudio(_ source: [String: Any]) async -> [String: Any] {
        await devices.audio.play(source)
    }

    func stopAudio() {
        devices.audio.stop()
    }

    func listen(locale: String?, onDevice: Bool, required: Bool, hints: [String]) {
        devices.hosted.interrupt()
        #if JEVONS_MAC_LAB
        fatalError("Unexpected platform listen in lab")
        #else
        devices.speech.listen(locale: locale, onDevice: onDevice, required: required, hints: hints)
        #endif
    }

    func speak(_ text: String, voice: String?, locale: String?, rate: Double?, playback: String?) async -> [String: Any] {
        #if JEVONS_MAC_LAB
        // The lab runs on the owner's Mac: nothing it does may reach the
        // speakers. Clips and listening are fenced the same way.
        fatalError("Unexpected platform speech in lab")
        #else
        await devices.voice.speak(text, voice: voice, locale: locale, rate: rate, playback: playback)
        #endif
    }

    func voices() async -> [String: Any] {
        await SpeechVoice.voices()
    }

    func stopSpeaking() {
        devices.voice.stop()
    }

    func stopListening() {
        devices.speech.stop()
        devices.hosted.stop()
    }

    func prepareListen(_ on: Bool) {
        devices.ahead.want(on)
    }

    func listenHosted(topic: String?, thread: String?, direct: Bool, dictation: String?, wait: Bool) {
        devices.speech.stop()
        devices.hosted.listen(topic: topic, thread: thread, direct: direct, dictation: dictation, wait: wait)
    }

    func interruptListening() {
        devices.hosted.interrupt()
    }

    func notify(spec: [String: Any]) async -> [String: Any] {
        await NotificationRelay.shared.post(spec)
    }

    func allowNotifications() async -> [String: Any] {
        await NotificationRelay.shared.allow()
    }

    var powerInfo: [String: Any] { DeviceFacts.power }

    func location(accuracy: String?) async -> [String: Any] {
        await LocationFix.get(accuracy: accuracy)
    }

}
