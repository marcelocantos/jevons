// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import AVFoundation
import AudioToolbox
import Combine
import CoreLocation
import LocalAuthentication
import MediaPlayer
import Network
import Speech
import SwiftUI
import UIKit
import UIKit.UIGestureRecognizerSubclass
import UserNotifications

/// The generic host surface. The same contract as the Android host's
/// HostSurface.java.
///
/// The rule: the host carries the platform's facts and verbs to Luau under
/// the platform's own names. It chooses none of them and gives none of
/// them meaning. A NotificationCenter name is watched by its string, a URL
/// opened as given, an audio session configured with AVAudioSession's own
/// category and mode names. The test for any change here: if the next
/// feature in this family arrives, does this file need editing? If so, the
/// primitive is too narrow.
///
/// Portable names live in the bundle's system.luau.
@MainActor
final class HostSurface {
    static let names = [
        "watch", "facts", "setting", "permission", "open", "can_open", "system_ui", "field",
        "cancel_notification", "notifications", "set_badge", "notification_categories",
        "audio_session", "set_volume", "media_session",
        "file_stat", "file_read", "file_release",
        "sensor", "authenticate", "measure", "frame",
    ]
    /// What this host adds to env.capabilities. Android's list is longer:
    /// sensors, haptic patterns and scroll are not built here.
    static let capabilities = [
        "watch", "facts", "permission", "open", "intent", "system_ui", "screen_events", "field",
        "notification_actions", "audio_session", "media_session", "file_handles",
        "authenticate", "next_frame", "key_events", "hover", "measure", "pointer",
    ]
    /// The calls whose first argument may carry media as {file = handle}.
    static let takesMedia: Set<String> = ["share", "save_file", "save_image", "set_clipboard", "play_audio"]

    weak var runtime: PadRuntime?
    weak var model: SceneModel?
    /// Disk work a module asked to be answered by callback (host.file_stat, host.file_read).
    private static let diskQueue = DispatchQueue(label: "com.canticode.jevons.host-files", qos: .userInitiated)

    /// The curated sources watched now: the current state's, after reconcile.
    private var watching: Set<String> = []
    /// What one Luau state asked the host to hold: curated sources, notifications by name,
    /// window fields, the audio session, a media session and motion. Each state's are its own
    /// (StateHolds): the platform holds the current state's, and a state that goes takes its
    /// asks with it, so a failed load gives the survivor's back and a committed one keeps the
    /// new state's. (Android: StateHolds.java.)
    struct Asks {
        var sources: Set<String> = []
        var notifications: Set<String> = []
        var ui: [String: Any] = [:]
        var audio: [String: Any]?
        var media: [String: Any]?
        var motion: [String: Any]?
    }
    private(set) lazy var holds = StateHolds<Asks>(empty: { Asks() }, apply: { [weak self] from, to in
        self?.hold(from: from, to: to)
    })
    /// The audio session as it was before any module set it, put back when none asks.
    private var audioBaseline: (category: AVAudioSession.Category, mode: AVAudioSession.Mode,
                                options: AVAudioSession.CategoryOptions)?
    /// The gesture id of the finger that is down, or 0. A long press reads it
    /// while the finger is still down, so it is tracked before anyone watches.
    private var pointerCurrent = 0
    private static weak var currentSurface: HostSurface?
    private var observers: [String: NSObjectProtocol] = [:]
    private var curated: [NSObjectProtocol] = []
    private var pathMonitor: NWPathMonitor?
    private var lastPath: NWPath?
    private var keyboard: (height: CGFloat, visible: Bool) = (0, false)
    private var lastScreen = ""
    private var pendingIntents: [[String: Any]] = []
    private var remoteTargets: [Any] = []
    /// What the module asked of the window (host.system_ui).
    private var ui: [String: Any] = HostSurface.defaultUI
    private(set) var audioAllowed = UIApplication.shared.applicationState == .active
    private(set) var audioEpoch = 0

    /// A foreground interval owns its requests, including work not yet started.
    func audioForeground(_ active: Bool) {
        audioAllowed = active
        if !active {
            audioEpoch += 1
            if !remoteTargets.isEmpty {
                mediaSession(nil)
                holds.did { $0.media = nil } // ended with the foreground; the module asks again
            }
        }
    }

    static let defaultUI: [String: Any] = ["edge_to_edge": true, "keep_awake": false, "status_bar": "visible"]

    init() {
        // The keyboard's frame is part of host.screen(), watched or not.
        let center = NotificationCenter.default
        for name in [UIResponder.keyboardWillChangeFrameNotification, UIResponder.keyboardWillHideNotification] {
            curated.append(center.addObserver(forName: name, object: nil, queue: .main) { [weak self] note in
                let frame = (note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? NSValue)?.cgRectValue ?? .zero
                let hiding = note.name == UIResponder.keyboardWillHideNotification
                MainActor.assumeIsolated {
                    guard let self else { return }
                    let screenHeight = Presenter.activeScene?.screen.bounds.height ?? UIScreen.main.bounds.height
                    let height = hiding ? 0 : max(0, screenHeight - frame.minY)
                    self.keyboard = (height, height > 0)
                    self.screenChanged()
                }
            })
        }
        HostFiles.prune()
        Self.currentSurface = self
        installPointerWatches()
        curated.append(center.addObserver(forName: UIWindow.didBecomeVisibleNotification, object: nil, queue: .main) { [weak self] note in
            MainActor.assumeIsolated {
                guard let self, let window = note.object as? UIWindow else { return }
                self.installPointer(on: window)
            }
        })
    }

    /// The gesture of the finger that is down, or 0. The long-press report
    /// carries this so the module can ignore that finger's own lift.
    static func pointerGesture() -> Int {
        currentSurface?.pointerCurrent ?? 0
    }

    /// A touch on a window, observed and never consumed. Installed on the
    /// windows that already exist and on each one that appears later, because
    /// the long press fires before the module turns the watch on.
    private func installPointerWatches() {
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene else { continue }
            for window in windowScene.windows { installPointer(on: window) }
        }
    }

    private func installPointer(on window: UIWindow) {
        if window.gestureRecognizers?.contains(where: { $0 is PointerWatch }) == true { return }
        let watch = PointerWatch()
        watch.onCurrent = { [weak self] gesture in
            MainActor.assumeIsolated { self?.pointerCurrent = gesture }
        }
        watch.onPhase = { [weak self] phase, gesture, id in
            MainActor.assumeIsolated {
                guard let self, self.watching.contains("pointer") else { return }
                _ = self.system("pointer", phase, ["phase": phase, "gesture": gesture, "id": id])
            }
        }
        window.addGestureRecognizer(watch)
    }

    static func watchPresses(in region: PressRegionView) {
        guard let window = region.window else { return }
        currentSurface?.installPointer(on: window)
        let watch = window.gestureRecognizers?.first { $0 is PointerWatch } as? PointerWatch
        watch?.pressRegions.add(region)
    }

    /// Makes the platform hold what `to` asks for where it differs from `from`.
    private func hold(from: Asks, to: Asks) {
        for source in watching.subtracting(to.sources) {
            watching.remove(source)
            apply(source, false)
        }
        for source in to.sources.subtracting(watching) {
            watching.insert(source)
            apply(source, true)
        }
        for name in Set(observers.keys).subtracting(to.notifications) {
            if let o = observers.removeValue(forKey: name) { NotificationCenter.default.removeObserver(o) }
        }
        for name in to.notifications where observers[name] == nil { observe(name) }
        if !Self.same(from.ui, to.ui) {
            // A field the state no longer asks for goes back to the app's own.
            _ = applyUI(Self.defaultUI.filter { from.ui[$0.key] != nil && to.ui[$0.key] == nil })
            if from.ui["brightness"] != nil && to.ui["brightness"] == nil { ui["brightness"] = nil }
            _ = applyUI(to.ui)
        }
        if !Self.same(from.audio, to.audio) {
            if from.audio != nil, let base = audioBaseline {
                let session = AVAudioSession.sharedInstance()
                try? session.setCategory(base.category, mode: base.mode, options: base.options)
                try? session.overrideOutputAudioPort(.none)
            }
            if let wanted = to.audio { _ = audioSession(wanted) }
        }
        if !Self.same(from.media, to.media) { mediaSession(to.media) }
        if !Self.same(from.motion, to.motion) {
            runtime?.setMotion(PadValue.bool(to.motion?["on"]), interval: PadValue.num(to.motion?["interval"]))
        }
    }
    private static func same(_ a: [String: Any]?, _ b: [String: Any]?) -> Bool {
        switch (a, b) {
        case (nil, nil): return true
        case let (a?, b?): return NSDictionary(dictionary: a).isEqual(to: b)
        default: return false
        }
    }
    private static func same(_ a: [String: Any], _ b: [String: Any]) -> Bool {
        NSDictionary(dictionary: a).isEqual(to: b)
    }

    /// A load committed: launches and shares that came before any bundle are the new one's to
    /// hear. What the old bundle held went with its state (StateHolds).
    func bundleChanged() {
        let held = pendingIntents
        pendingIntents = []
        for ev in held { Task { @MainActor [weak self] in self?.deliverIntent(ev) } }
    }

    // MARK: Events: host.watch and app.on_system

    /// One event for the module: app.on_system({source, name, t, data}).
    /// Returns what the handler returned (true means "mine"). Nothing is
    /// logged here: a payload may hold personal data.
    @discardableResult
    func system(_ source: String, _ name: String, _ data: Any = [String: Any]()) -> Any? {
        guard source == "notification" || watching.contains(source), let runtime else { return nil }
        return runtime.deliverResult("on_system", [["source": source, "name": name, "t": CACurrentMediaTime(), "data": data]])
    }

    /// host.watch(source, on) or host.watch(source, name, on): false for a
    /// source unknown here.
    func watch(_ args: [Any]) -> Bool {
        guard let source = args.first as? String else { return false }
        let named = args.count > 2 || (args.count > 1 && args[1] is String)
        let name = named ? (args[1] as? String) ?? "" : ""
        let on = named ? (args.count > 2 ? PadValue.bool(args[2]) : true) : (args.count > 1 ? PadValue.bool(args[1]) : true)
        switch source {
        case "notification":
            guard !name.isEmpty else { return true }
            holds.ask { if on { $0.notifications.insert(name) } else { $0.notifications.remove(name) } }
            return true
        case "key", "window", "config", "memory", "lifecycle", "media", "audio", "network", "clipboard", "screenshot", "pointer":
            holds.ask { if on { $0.sources.insert(source) } else { $0.sources.remove(source) } }
            return true
        default:
            return false
        }
    }

    private func observe(_ name: String) {
        observers[name] = NotificationCenter.default.addObserver(forName: Notification.Name(name), object: nil, queue: .main) { [weak self] note in
            let info = Self.plain(note.userInfo ?? [:])
            MainActor.assumeIsolated { _ = self?.system("notification", name, info) }
        }
    }

    /// The system notifications behind each curated source, by their own names.
    private static let curatedNames: [String: [Notification.Name]] = [
        "memory": [UIApplication.didReceiveMemoryWarningNotification],
        "clipboard": [UIPasteboard.changedNotification],
        "screenshot": [UIApplication.userDidTakeScreenshotNotification],
        "config": [UIContentSizeCategory.didChangeNotification, NSLocale.currentLocaleDidChangeNotification,
                   .NSSystemTimeZoneDidChange],
        "audio": [AVAudioSession.routeChangeNotification, AVAudioSession.interruptionNotification,
                  AVAudioSession.silenceSecondaryAudioHintNotification, AVAudioSession.mediaServicesWereResetNotification],
    ]

    private func apply(_ source: String, _ on: Bool) {
        if let names = Self.curatedNames[source] {
            for name in names {
                let key = "curated:" + name.rawValue
                if let o = observers.removeValue(forKey: key) { NotificationCenter.default.removeObserver(o) }
                guard on else { continue }
                observers[key] = NotificationCenter.default.addObserver(forName: name, object: nil, queue: .main) { [weak self] note in
                    let info = Self.plain(note.userInfo ?? [:])
                    MainActor.assumeIsolated { _ = self?.system(source, name.rawValue, info) }
                }
            }
        }
        if source == "network" {
            pathMonitor?.cancel()
            pathMonitor = nil
            guard on else { return }
            let monitor = NWPathMonitor()
            monitor.pathUpdateHandler = { [weak self] path in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.lastPath = path
                    self.system("network", "path_update", Self.network(path))
                }
            }
            monitor.start(queue: .global(qos: .utility))
            pathMonitor = monitor
        }
    }

    /// The scene phase, and anything else of the app's life, by name.
    func lifecycle(_ name: String) {
        system("lifecycle", name)
    }

    /// A hardware key, raw, before the text path sees it
    /// (host.watch("key", true)). True when the module took it.
    func key(_ press: UIPress, phase: String) -> Bool {
        // No module is given a key while a secret field has the keyboard, whatever it watches: the
        // key may be part of what is being typed (docs/design/secret-cards.md, as Android's
        // SecretKeys.moduleMayHave).
        guard FieldCommands.shared.moduleMayHaveKey, watching.contains("key"), let key = press.key else { return false }
        let flags = key.modifierFlags
        var data: [String: Any] = [
            "code": key.keyCode.rawValue, "phase": phase, "text": key.characters,
            "text_unmodified": key.charactersIgnoringModifiers,
            "shift": flags.contains(.shift), "ctrl": flags.contains(.control), "alt": flags.contains(.alternate),
            "meta": flags.contains(.command), "caps_lock": flags.contains(.alphaShift), "meta_state": flags.rawValue,
        ]
        let name = Self.keyName(key.keyCode)
        data["key"] = name
        return PadValue.bool(system("key", name, data))
    }

    /// UIKeyboardHIDUsage.keyboardReturnOrEnter as "keyboard_return_or_enter";
    /// a usage with no name as "key_<code>".
    static func keyName(_ code: UIKeyboardHIDUsage) -> String {
        let described = String(describing: code)
        guard !described.hasPrefix("UIKeyboardHIDUsage") else { return "key_\(code.rawValue)" }
        var out = ""
        for ch in described {
            if ch.isUppercase, !out.isEmpty { out.append("_") }
            out.append(contentsOf: ch.lowercased())
        }
        return out
    }

    /// Any value a userInfo dictionary holds, as something Luau can hold.
    nonisolated static func plain(_ v: Any) -> Any {
        switch v {
        case let s as String: return s
        case let n as NSNumber: return n
        case let d as Date: return d.timeIntervalSince1970
        case let u as URL: return u.absoluteString
        case let value as NSValue:
            let type = String(cString: value.objCType)
            if type.contains("CGRect") {
                let r = value.cgRectValue
                return ["x": r.minX, "y": r.minY, "width": r.width, "height": r.height]
            }
            if type.contains("CGPoint") { return ["x": value.cgPointValue.x, "y": value.cgPointValue.y] }
            if type.contains("CGSize") { return ["width": value.cgSizeValue.width, "height": value.cgSizeValue.height] }
            return "\(value)"
        case let dict as [AnyHashable: Any]:
            var out: [String: Any] = [:]
            for (k, value) in dict { out["\(k)"] = plain(value) }
            return out
        case let list as [Any]: return list.map(plain)
        default: return "\(v)"
        }
    }

    // MARK: Screen: host.screen, app.on_screen, host.system_ui

    /// host.screen(): the kernel's {width, height, safe} with what else the
    /// platform reports: {insets, keyboard, orientation, density,
    /// refresh_hz, window, edge_to_edge}. iOS always draws edge to edge, so
    /// safe is the real insets.
    func screen(_ base: [String: Any]) -> [String: Any] {
        var s = base
        s["insets"] = base["safe"]
        s["keyboard"] = ["height": keyboard.height, "visible": keyboard.visible]
        s["edge_to_edge"] = true
        s["cutouts"] = [Any]()
        if let scene = Presenter.activeScene {
            s["orientation"] = scene.interfaceOrientation.isLandscape ? "landscape" : "portrait"
            s["density"] = scene.screen.scale
            s["refresh_hz"] = scene.screen.maximumFramesPerSecond
            let traits = scene.traitCollection
            func sizeClass(_ c: UIUserInterfaceSizeClass) -> String { c == .compact ? "compact" : "regular" }
            let bounds = scene.windows.first?.bounds.size ?? .zero
            s["window"] = [
                "width": bounds.width, "height": bounds.height,
                "width_class": sizeClass(traits.horizontalSizeClass), "height_class": sizeClass(traits.verticalSizeClass),
                "mode": bounds == scene.screen.bounds.size ? "full" : "split",
            ]
            s["display"] = ["width": scene.screen.bounds.width, "height": scene.screen.bounds.height]
        }
        return s
    }

    /// The screen may have changed: the module hears app.on_screen once per
    /// real change.
    func screenChanged() {
        guard let runtime, let model else { return }
        let now = screen(model.screenInfo)
        guard let data = try? JSONSerialization.data(withJSONObject: now, options: [.sortedKeys]) else { return }
        let encoded = String(decoding: data, as: UTF8.self)
        guard encoded != lastScreen else { return }
        lastScreen = encoded
        runtime.deliver("on_screen", [now])
        system("window", "changed", now)
    }

    /// host.system_ui(table): sets the fields given, leaves the rest, and
    /// answers the whole state. iOS has keep_awake, brightness and
    /// status_bar ("visible" | "hidden"); the rest are Android's. The fields
    /// are the current state's own: they go when it goes.
    func systemUI(_ wanted: [String: Any]?) -> [String: Any] {
        guard let wanted else { return ui }
        holds.did { $0.ui.merge(wanted) { $1 } }
        return applyUI(wanted)
    }
    private func applyUI(_ wanted: [String: Any]) -> [String: Any] {
        if let keep = wanted["keep_awake"] {
            ui["keep_awake"] = PadValue.bool(keep)
            UIApplication.shared.isIdleTimerDisabled = PadValue.bool(keep)
        }
        if wanted.keys.contains("brightness") {
            if let level = PadValue.cg(wanted["brightness"]) {
                ui["brightness"] = min(1, max(0, level))
                Presenter.activeScene?.screen.brightness = min(1, max(0, level))
            } else {
                ui["brightness"] = nil
            }
        }
        if let bar = wanted["status_bar"] as? String {
            ui["status_bar"] = bar
            runtime?.chrome.statusBarHidden = bar == "hidden"
        }
        return ui
    }

    // MARK: Facts: host.facts

    static func network(_ path: NWPath?) -> [String: Any] {
        guard let path else { return ["online": false, "transports": [Any]()] }
        var transports: [String] = []
        if path.usesInterfaceType(.wifi) { transports.append("wifi") }
        if path.usesInterfaceType(.cellular) { transports.append("cellular") }
        if path.usesInterfaceType(.wiredEthernet) { transports.append("wired_ethernet") }
        if path.usesInterfaceType(.loopback) { transports.append("loopback") }
        if path.usesInterfaceType(.other) { transports.append("other") }
        return ["online": path.status == .satisfied, "status": "\(path.status)", "transports": transports,
                "metered": path.isExpensive, "constrained": path.isConstrained,
                "ipv4": path.supportsIPv4, "ipv6": path.supportsIPv6]
    }

    private static func port(_ p: AVAudioSessionPortDescription) -> [String: Any] {
        // The port type's own string ("Speaker", "BluetoothA2DPOutput"); no name: it may be a person's.
        ["type": p.portType.rawValue, "id": p.uid]
    }

    static var audio: [String: Any] {
        let s = AVAudioSession.sharedInstance()
        return [
            "outputs": s.currentRoute.outputs.map(port), "inputs": s.currentRoute.inputs.map(port),
            "available_inputs": (s.availableInputs ?? []).map(port),
            "volume": ["output": ["level": Double(s.outputVolume)]],
            "other_playing": s.isOtherAudioPlaying, "category": s.category.rawValue, "mode": s.mode.rawValue,
            "sample_rate": s.sampleRate, "secondary_should_be_silenced": s.secondaryAudioShouldBeSilencedHint,
        ]
    }

    private static var accessibility: [String: Any] {
        ["content_size_category": UIApplication.shared.preferredContentSizeCategory.rawValue,
         "font_scale": Double(UIFontMetrics.default.scaledValue(for: 100) / 100),
         "bold_text": UIAccessibility.isBoldTextEnabled, "reduce_motion": UIAccessibility.isReduceMotionEnabled,
         "high_contrast": UIAccessibility.isDarkerSystemColorsEnabled, "screen_reader": UIAccessibility.isVoiceOverRunning,
         "reduce_transparency": UIAccessibility.isReduceTransparencyEnabled,
         "switch_control": UIAccessibility.isSwitchControlRunning]
    }

    private static var locale: [String: Any] {
        let l = Locale.current
        let format = DateFormatter.dateFormat(fromTemplate: "j", options: 0, locale: l) ?? ""
        return ["tag": l.identifier(.bcp47), "language": l.language.languageCode?.identifier ?? "",
                "region": l.region?.identifier ?? "", "time_24h": !format.contains("a"),
                "timezone": TimeZone.current.identifier, "utc_offset": TimeZone.current.secondsFromGMT(),
                "preferred": Locale.preferredLanguages]
    }

    private static var memory: [String: Any] {
        var info = task_vm_info_data_t()
        var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
        let kr = withUnsafeMutablePointer(to: &info) {
            $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), $0, &count)
            }
        }
        var m: [String: Any] = ["available": Double(os_proc_available_memory()),
                                "total": Double(ProcessInfo.processInfo.physicalMemory)]
        if kr == KERN_SUCCESS { m["used"] = Double(info.phys_footprint) }
        return m
    }

    /// The names host.permission takes here, and each one's state.
    static let permissionNames = ["microphone", "camera", "speech", "notifications", "location", "faceid"]

    private static func usageDeclared(_ key: String) -> Bool {
        Bundle.main.object(forInfoDictionaryKey: key) != nil
    }

    func permissionState(_ name: String) async -> String {
        switch name {
        case "microphone":
            guard Self.usageDeclared("NSMicrophoneUsageDescription") else { return "undeclared" }
            switch AVAudioApplication.shared.recordPermission {
            case .granted: return "granted"
            case .denied: return "blocked"
            default: return "denied"
            }
        case "camera":
            guard Self.usageDeclared("NSCameraUsageDescription") else { return "undeclared" }
            switch AVCaptureDevice.authorizationStatus(for: .video) {
            case .authorized: return "granted"
            case .notDetermined: return "denied"
            default: return "blocked"
            }
        case "speech":
            guard Self.usageDeclared("NSSpeechRecognitionUsageDescription") else { return "undeclared" }
            switch SFSpeechRecognizer.authorizationStatus() {
            case .authorized: return "granted"
            case .notDetermined: return "denied"
            default: return "blocked"
            }
        case "notifications":
            switch await UNUserNotificationCenter.current().notificationSettings().authorizationStatus {
            case .authorized, .provisional, .ephemeral: return "granted"
            case .notDetermined: return "denied"
            default: return "blocked"
            }
        case "location":
            guard Self.usageDeclared("NSLocationWhenInUseUsageDescription") else { return "undeclared" }
            switch CLLocationManager().authorizationStatus {
            case .authorizedAlways, .authorizedWhenInUse: return "granted"
            case .notDetermined: return "denied"
            default: return "blocked"
            }
        case "faceid":
            guard Self.usageDeclared("NSFaceIDUsageDescription") else { return "undeclared" }
            var error: NSError?
            return LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &error) ? "granted" : "denied"
        default:
            return "undeclared"
        }
    }

    /// host.permission(name, {request?}, cb): cb({state}). "blocked" means
    /// the system will not ask again: the owner changes it in Settings.
    func permission(_ name: String, request: Bool) async -> [String: Any] {
        var state = await permissionState(name)
        guard request, state == "denied" else { return ["state": state] }
        switch name {
        case "microphone": _ = await AVAudioApplication.requestRecordPermission()
        case "camera": _ = await AVCaptureDevice.requestAccess(for: .video)
        case "speech": _ = await withCheckedContinuation { c in SFSpeechRecognizer.requestAuthorization { c.resume(returning: $0) } }
        case "notifications": _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge])
        default: break
        }
        state = await permissionState(name)
        return ["state": state]
    }

    /// host.facts(name?): everything the host can read without a prompt.
    func facts(_ name: String?) -> Any? {
        let sections = ["screen", "system_ui", "audio", "network", "power", "accessibility", "locale",
                        "permissions", "app", "os", "device", "memory", "storage"]
        if let name { return section(name) }
        var all: [String: Any] = [:]
        for s in sections { all[s] = section(s) }
        return all
    }

    private func section(_ name: String) -> Any? {
        switch name {
        case "screen": return screen(model?.screenInfo ?? [:])
        case "system_ui": return ui
        case "audio": return Self.audio
        case "network": return Self.network(lastPath ?? pathMonitor?.currentPath ?? NWPathMonitor().currentPath)
        case "power": return DeviceFacts.power
        case "accessibility": return Self.accessibility
        case "locale": return Self.locale
        case "permissions":
            // Read without prompting; the notification and biometric states need a callback (host.permission).
            return ["names": Self.permissionNames]
        case "app":
            var a = ["version": Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""] as [String: Any]
            a["bundle"] = Bundle.main.bundleIdentifier ?? ""
            a["uptime"] = ProcessInfo.processInfo.systemUptime
            #if DEBUG
            a["debuggable"] = true
            #else
            a["debuggable"] = false
            #endif
            return a
        case "os":
            let v = ProcessInfo.processInfo.operatingSystemVersion
            return ["name": UIDevice.current.systemName.lowercased(), "version": UIDevice.current.systemVersion,
                    "major": v.majorVersion, "minor": v.minorVersion]
        case "device":
            return ["model": UIDevice.current.model, "name": UIDevice.current.name,
                    "idiom": UIDevice.current.userInterfaceIdiom.rawValue,
                    "mac": ProcessInfo.processInfo.isMacCatalystApp]
        case "memory": return Self.memory
        case "storage": return HostFiles.space
        default: return nil
        }
    }

    // MARK: Out and in: host.open, host.can_open, app.on_intent

    private static func url(_ target: Any?) -> URL? {
        if let s = target as? String { return URL(string: s) }
        guard let t = target as? [String: Any] else { return nil }
        return ((t["url"] ?? t["data"]) as? String).flatMap(URL.init(string:))
    }

    /// host.open(target, cb?): a URL string, {url, universal_only?}, or
    /// {file = handle} (shown in a preview): cb({ok = true} | {error}).
    func open(_ target: Any?) async -> [String: Any] {
        if let file = HostFiles.file((target as? [String: Any])?["file"]) {
            guard let presenter = Presenter.top, let view = presenter.view else { return ["error": "no window to show it in"] }
            let controller = UIDocumentInteractionController(url: file)
            let delegate = PreviewHost(presenter)
            controller.delegate = delegate
            objc_setAssociatedObject(controller, &PreviewHost.key, delegate, .OBJC_ASSOCIATION_RETAIN)
            if controller.presentPreview(animated: true) { return ["ok": true] }
            return controller.presentOptionsMenu(from: view.bounds, in: view, animated: true) ? ["ok": true] : ["error": "the file could not be opened"]
        }
        guard let url = Self.url(target) else { return ["error": "open needs a URL"] }
        let universal = PadValue.bool((target as? [String: Any])?["universal_only"])
        let opened = await UIApplication.shared.open(url, options: universal ? [.universalLinksOnly: true] : [:])
        return opened ? ["ok": true] : ["error": "nothing opened it"]
    }

    func canOpen(_ target: Any?) -> Bool {
        guard let url = Self.url(target) else { return false }
        return UIApplication.shared.canOpenURL(url)
    }

    /// A launch or a hand-off, as app.on_intent({kind, url?, items?}): a
    /// link, a file opened with this app, a cold start. Held until a bundle runs.
    func received(url: URL) {
        if url.isFileURL {
            let item: [String: Any] = (try? HostFiles.copy(url)) ?? ["error": "the file could not be read", "uri": url.absoluteString]
            deliverIntent(["kind": "view", "action": "open", "items": [item]])
        } else {
            deliverIntent(["kind": "url", "action": "open", "url": url.absoluteString])
        }
    }

    func launched(cold: Bool) {
        deliverIntent(["kind": "launch", "action": "launch", "cold": cold])
    }

    private func deliverIntent(_ ev: [String: Any]) {
        guard let runtime, runtime.bundle != nil else {
            pendingIntents.append(ev)
            return
        }
        runtime.deliver("on_intent", [ev])
    }

    // MARK: Audio

    private static func option(_ name: String) -> AVAudioSession.CategoryOptions? {
        switch name {
        case "mixWithOthers": return .mixWithOthers
        case "duckOthers": return .duckOthers
        case "allowBluetooth": return .allowBluetoothHFP
        case "allowBluetoothA2DP": return .allowBluetoothA2DP
        case "allowAirPlay": return .allowAirPlay
        case "defaultToSpeaker": return .defaultToSpeaker
        case "interruptSpokenAudioAndMixWithOthers": return .interruptSpokenAudioAndMixWithOthers
        default: return nil
        }
    }

    /// host.audio_session({category?, mode?, options?, active?, route?}):
    /// category and mode are AVAudioSession's own strings
    /// ("AVAudioSessionCategoryPlayAndRecord", "AVAudioSessionModeVoiceChat");
    /// options are CategoryOptions names; route "speaker" or false overrides
    /// the output port. Answers {ok} with what could not be done under `failed`.
    func audioSession(_ wanted: [String: Any]) -> [String: Any] {
        let session = AVAudioSession.sharedInstance()
        var failed: [String] = []
        if wanted["category"] != nil || wanted["mode"] != nil || wanted["options"] != nil {
            let category = (wanted["category"] as? String).map(AVAudioSession.Category.init(rawValue:)) ?? session.category
            let mode = (wanted["mode"] as? String).map(AVAudioSession.Mode.init(rawValue:)) ?? session.mode
            var options = session.categoryOptions
            if let names = wanted["options"] {
                options = []
                for raw in PadValue.list(names) {
                    if let o = (raw as? String).flatMap(Self.option) { options.insert(o) } else { failed.append("options") }
                }
            }
            do { try session.setCategory(category, mode: mode, options: options) } catch { failed.append("category") }
        }
        if wanted.keys.contains("route") {
            do { try session.overrideOutputAudioPort((wanted["route"] as? String) == "speaker" ? .speaker : .none) } catch { failed.append("route") }
        }
        if let active = wanted["active"] {
            do { try session.setActive(PadValue.bool(active), options: .notifyOthersOnDeactivation) } catch { failed.append("active") }
        }
        var answer: [String: Any] = ["ok": failed.isEmpty]
        if !failed.isEmpty { answer["failed"] = failed }
        return answer
    }

    /// host.media_session({title?, artist?, album?, actions?} | nil): remote
    /// commands (earbuds, the lock screen) reach the module as on_system
    /// {source = "media", name = "play" | "pause" | "toggle_play_pause" |
    /// "next_track" | "previous_track" | "stop"}. nil ends it.
    func mediaSession(_ wanted: Any?) {
        let center = MPRemoteCommandCenter.shared()
        let commands: [(String, MPRemoteCommand)] = [
            ("play", center.playCommand), ("pause", center.pauseCommand), ("toggle_play_pause", center.togglePlayPauseCommand),
            ("next_track", center.nextTrackCommand), ("previous_track", center.previousTrackCommand), ("stop", center.stopCommand),
        ]
        for (i, pair) in commands.enumerated() where i < remoteTargets.count { pair.1.removeTarget(remoteTargets[i]) }
        remoteTargets = []
        guard let spec = wanted as? [String: Any] else {
            MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
            return
        }
        let asked = Set(PadValue.list(spec["actions"]).compactMap { $0 as? String })
        for (name, command) in commands {
            command.isEnabled = asked.isEmpty || asked.contains(name)
            remoteTargets.append(command.addTarget { [weak self] _ in
                MainActor.assumeIsolated { _ = self?.system("media", name) }
                return .success
            })
        }
        // (album shown; art, a display list, is drawn only by the Android host so far.)
        MPNowPlayingInfoCenter.default().nowPlayingInfo = [
            MPMediaItemPropertyTitle: (spec["title"] as? String) ?? "",
            MPMediaItemPropertyArtist: (spec["artist"] as? String) ?? "",
            MPMediaItemPropertyAlbumTitle: (spec["album"] as? String) ?? "",
        ]
    }

    // MARK: Authentication

    /// host.authenticate({reason, allow_passcode?}, cb): cb({ok = true} |
    /// {cancelled = true} | {error}).
    func authenticate(_ options: [String: Any]) async -> [String: Any] {
        let context = LAContext()
        let policy: LAPolicy = PadValue.bool(options["allow_passcode"]) ? .deviceOwnerAuthentication : .deviceOwnerAuthenticationWithBiometrics
        var error: NSError?
        guard context.canEvaluatePolicy(policy, error: &error) else { return Media.unavailable }
        do {
            let ok = try await context.evaluatePolicy(policy, localizedReason: (options["reason"] as? String) ?? "Confirm it is you")
            return ok ? ["ok": true] : Media.denied
        } catch let e as LAError where e.code == .userCancel || e.code == .appCancel || e.code == .systemCancel {
            return Media.cancelled
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    // MARK: The calls

    /// A host call this surface answers. PadRuntime sends it every name it
    /// does not know. `done` answers a callback once, on the bundle that asked.
    func call(_ name: String, _ args: [Any], done: @escaping (LuauFunction?, [Any]) -> Void) throws -> Any? {
        func arg(_ i: Int) -> Any? { i < args.count && !(args[i] is NSNull) ? args[i] : nil }
        func table(_ i: Int) -> [String: Any] { (arg(i) as? [String: Any]) ?? [:] }
        func callback(_ candidates: Int...) -> LuauFunction? { candidates.lazy.compactMap { arg($0) as? LuauFunction }.first }
        switch name {
        case "watch":
            return watch(args.map { $0 is NSNull ? false as Any : $0 })
        case "facts":
            return facts(arg(0) as? String)
        case "setting":
            // iOS has no system settings a third party may read by name.
            return nil
        case "permission":
            guard let which = arg(0) as? String else { throw PadRuntime.HostError(message: "permission(name, {request?}, cb)") }
            let request = PadValue.bool(table(1)["request"])
            let cb = callback(2, 1)
            Task { @MainActor [weak self] in
                guard let self else { return }
                done(cb, [await self.permission(which, request: request)])
            }
            return nil
        case "open":
            let target = arg(0)
            let cb = callback(1)
            Task { @MainActor [weak self] in
                guard let self else { return }
                done(cb, [await self.open(target)])
            }
            return nil
        case "can_open":
            return canOpen(arg(0))
        case "system_ui":
            return systemUI(arg(0) as? [String: Any])
        case "field":
            guard let id = arg(0) as? String else { throw PadRuntime.HostError(message: "field(id, {command})") }
            return FieldCommands.shared.run(id, table(1))
        case "cancel_notification":
            if let id = arg(0) as? String { NotificationRelay.shared.cancel(id) }
            return nil
        case "notifications":
            let cb = callback(0)
            Task { @MainActor in done(cb, [await NotificationRelay.shared.showing()]) }
            return nil
        case "set_badge":
            UNUserNotificationCenter.current().setBadgeCount(Int(PadValue.num(arg(0)) ?? 0))
            return true
        case "notification_categories":
            NotificationRelay.shared.register(categories: PadValue.list(arg(0)).compactMap { $0 as? [String: Any] })
            return true
        case "audio_session":
            guard audioAllowed else { return Media.unavailable }
            let wanted = table(0)
            if audioBaseline == nil {
                let session = AVAudioSession.sharedInstance()
                audioBaseline = (session.category, session.mode, session.categoryOptions)
            }
            let answer = audioSession(wanted)
            holds.did { $0.audio = ($0.audio ?? [:]).merging(wanted) { $1 } }
            return answer
        case "set_volume":
            // iOS gives an app no way to set the system volume.
            return Media.unavailable
        case "media_session":
            if audioAllowed {
                mediaSession(arg(0))
                holds.did { $0.media = arg(0) as? [String: Any] }
            }
            return nil
        // The calls that touch the disk take a callback as their last argument: they then run on
        // their own queue and answer through it, so a slow disk never costs a handler its time
        // limit (🎯T1461). Without one they answer at once, for modules written before.
        case "file_stat":
            if let cb = arg(1) as? LuauFunction {
                let handle = arg(0)
                Self.diskQueue.async { let r = HostFiles.stat(handle); DispatchQueue.main.async { done(cb, [r as Any]) } }
                return nil
            }
            return HostFiles.stat(arg(0))
        case "file_read":
            if let cb = arg(2) as? LuauFunction {
                let handle = arg(0), options = table(1)
                Self.diskQueue.async { let r = HostFiles.read(handle, options); DispatchQueue.main.async { done(cb, [r as Any]) } }
                return nil
            }
            return HostFiles.read(arg(0), table(1))
        case "file_release":
            HostFiles.release(arg(0))
            return nil
        case "sensor":
            // Not built on iOS yet: the answer says so.
            return false
        case "authenticate":
            let options = table(0)
            let cb = callback(1, 0)
            Task { @MainActor [weak self] in
                guard let self else { return }
                done(cb, [await self.authenticate(options)])
            }
            return nil
        case "measure":
            return NodeMeasure.measure(arg(0), table(1), model: model)
        case "frame":
            // Not built on iOS yet: a module measures the tree it is about to draw.
            return nil
        default:
            throw PadRuntime.HostError(message: "unknown host function")
        }
    }
}

/// A frame observed by the window's passive pointer recognizer.
final class PressRegionView: UIView {
    var onPress: ((Bool) -> Void)?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        HostSurface.watchPresses(in: self)
    }

    func containsPress(at point: CGPoint, in window: UIWindow) -> Bool {
        guard self.window === window, bounds.contains(convert(point, from: window)) else { return false }
        var view: UIView? = self
        while let current = view {
            if current.isHidden || current.alpha < 0.01 { return false }
            if current.clipsToBounds && !current.bounds.contains(current.convert(point, from: window)) { return false }
            view = current.superview
        }
        return true
    }
}

/// Touches on a window, reported and never taken. The recognizer does not
/// cancel or delay the view's own touches, so a long press still starts
/// the system's text selection. Down, up, cancel and one scroll (after the
/// finger has moved) are reported; moves are not, because a report rebuilds
/// and a rebuild during a drag drops the selection.
private final class PointerWatch: UIGestureRecognizer, UIGestureRecognizerDelegate {
    var onCurrent: ((Int) -> Void)?
    var onPhase: ((String, Int, String) -> Void)?
    let pressRegions = NSHashTable<PressRegionView>.weakObjects()

    private var seq = 0
    private var gestureOf: [ObjectIdentifier: Int] = [:]
    private var live: [ObjectIdentifier] = []
    private var origin: [ObjectIdentifier: CGPoint] = [:]
    private var reportedScroll: Set<ObjectIdentifier> = []
    private var presses: [ObjectIdentifier: (Bool) -> Void] = [:]

    override init(target: Any?, action: Selector?) {
        super.init(target: nil, action: nil)
        cancelsTouchesInView = false
        delaysTouchesBegan = false
        delaysTouchesEnded = false
        delegate = self
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
        true
    }

    override func canPrevent(_ prevented: UIGestureRecognizer) -> Bool { false }
    override func canBePrevented(by preventing: UIGestureRecognizer) -> Bool { false }

    private func current() -> Int {
        guard let key = live.last else { return 0 }
        return gestureOf[key] ?? 0
    }

    private func hitID(_ touch: UITouch) -> String {
        guard let window = touch.window else { return "" }
        let point = touch.location(in: window)
        var view: UIView? = window.hitTest(point, with: nil)
        while let at = view {
            if let id = at.accessibilityIdentifier, !id.isEmpty { return id }
            view = at.superview
        }
        return ""
    }

    private func begin(_ touch: UITouch) {
        let key = ObjectIdentifier(touch)
        seq += 1
        gestureOf[key] = seq
        live.append(key)
        origin[key] = touch.location(in: nil)
        onCurrent?(seq)
        if let window = touch.window {
            let point = touch.location(in: window)
            let region = pressRegions.allObjects.first { $0.containsPress(at: point, in: window) }
            if let press = region?.onPress {
                presses[key] = press
                press(true)
            }
        }
        onPhase?("down", seq, hitID(touch))
    }

    private func end(_ touch: UITouch, _ phase: String) {
        let key = ObjectIdentifier(touch)
        let gesture = gestureOf[key] ?? 0
        onPhase?(phase, gesture, hitID(touch))
        if let press = presses.removeValue(forKey: key) {
            // Native tap handlers must finish before releasing a pinned row.
            DispatchQueue.main.async { press(false) }
        }
        live.removeAll { $0 == key }
        gestureOf[key] = nil
        origin[key] = nil
        reportedScroll.remove(key)
        onCurrent?(current())
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let event { super.touchesBegan(touches, with: event) }
        for touch in touches { begin(touch) }
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let event { super.touchesMoved(touches, with: event) }
        for touch in touches {
            let key = ObjectIdentifier(touch)
            guard let start = origin[key], !reportedScroll.contains(key) else { continue }
            let point = touch.location(in: nil)
            let dx = point.x - start.x
            let dy = point.y - start.y
            if dx * dx + dy * dy >= 144 {
                reportedScroll.insert(key)
                onPhase?("scroll", gestureOf[key] ?? 0, hitID(touch))
            }
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let event { super.touchesEnded(touches, with: event) }
        for touch in touches { end(touch, "up") }
        if live.isEmpty { state = .failed }
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let event { super.touchesCancelled(touches, with: event) }
        for touch in touches { end(touch, "cancel") }
        if live.isEmpty { state = .failed }
    }
}

/// Presents a document preview from whatever is on top.
private final class PreviewHost: NSObject, UIDocumentInteractionControllerDelegate {
    static var key = 0
    weak var presenter: UIViewController?

    init(_ presenter: UIViewController) {
        self.presenter = presenter
    }

    func documentInteractionControllerViewControllerForPreview(_ controller: UIDocumentInteractionController) -> UIViewController {
        presenter ?? UIViewController()
    }
}

/// What the owner has typed in a field and the module has not taken yet. A
/// handler can be cut off by its time limit before it has the words, and the
/// tree it leaves then still holds the ones from before. Until the module
/// takes them the field shows these, and they are given again before anything
/// else is (PadRuntime). As TypedText.java.
@MainActor
final class TypedText {
    static let shared = TypedText()
    private var waiting: [(field: String, text: String)] = []
    private var giving = false

    func typed(_ field: String, _ text: String) {
        waiting.removeAll { $0.field == field }
        waiting.append((field, text))
    }

    /// The field's text, when the module has yet to take it.
    func ahead(_ field: String) -> String? {
        waiting.last { $0.field == field }?.text
    }

    /// Gives the module what it has not taken. False when some is still
    /// untaken: what the owner pressed was meant for the words on screen, so
    /// it must not run against older ones.
    func settle(_ give: (String, String) -> Bool) -> Bool {
        if giving { return true }
        giving = true
        defer { giving = false }
        while let next = waiting.first {
            if !give(next.field, next.text) { return false }
            waiting.removeAll { $0.field == next.field && $0.text == next.text }
        }
        return true
    }
}
