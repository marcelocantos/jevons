// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
import UIKit

@main
struct JevonsApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    // The same model a background wake uses when no window is open (AppDelegate).
    @StateObject private var model = SceneModel.shared
    @Environment(\.scenePhase) private var scenePhase
    @MainActor private static var launchCodeUsed = false
    /// A simulator proof of composer focus. It never starts the daemon.
    private static var focusFixture: Bool {
        ProcessInfo.processInfo.arguments.contains("--focus-fixture")
    }

    /// The Mac lab's real-keyboard proof for a secret card (SecretKeysFixture).
    private static var secretKeysFixture: Bool {
        ProcessInfo.processInfo.arguments.contains("--secret-keys-fixture")
    }
    @ViewBuilder private var secretKeysFixture: some View {
        #if JEVONS_MAC_LAB
        SecretKeysFixture()
        #else
        EmptyView()
        #endif
    }

    var body: some Scene {
        WindowGroup {
            if Self.focusFixture {
                FocusFixture(model: model)
            } else if Self.secretKeysFixture {
                secretKeysFixture
            } else {
            ContentView()
                .environmentObject(model)
                .onAppear {
                    // Unit tests host this app. Starting here would
                    // open the owner's daemon. UI tests launch a fresh
                    // process that is not the test host, and do connect.
                    if !SceneModel.isHostingUnitTests {
                        #if JEVONS_MAC_LAB
                        Task { await MacLab.run(model) }
                        #endif
                        #if targetEnvironment(simulator) && JEVONS_SIM_LAB
                        SimLabTranscript.start()
                        #endif
                        // Dictation audio is never kept on the device: the
                        // clips earlier builds saved go now.
                        SavedClips.purgeInBackground()
                        model.start()
                        model.runtime.surface.launched(cold: true)
                        model.lifecycleChanged(scenePhase)
                        // A pairing code in the launch environment, as a
                        // device tool (Spyder) delivers it, pairs at once
                        // with nothing for the owner to do. The module hears only
                        // that one came (Pairing).
                        // Used once per process: a second window or appearance
                        // does not send a spent code again.
                        if !Self.launchCodeUsed,
                           let code = ProcessInfo.processInfo.environment["JEVONS_PAIRING_CODE"]?
                            .trimmingCharacters(in: .whitespacesAndNewlines), !code.isEmpty {
                            Self.launchCodeUsed = true
                            unsetenv("JEVONS_PAIRING_CODE")
                            model.offerPairing(.delivered, code)
                        }
                    }
                }
                // The module decides what a link means; a pairing link's code
                // (from a QR code) is the host's.
                .onOpenURL { url in
                    // Every hand-off, whole, for app.on_intent; a link still
                    // reaches app.on_open_url, as an older bundle expects.
                    // Only the registered jevons scheme comes from outside: on
                    // a Mac any scheme can be sent.
                    guard url.isFileURL || url.scheme?.lowercased() == "jevons" else { return }
                    // A pairing link's code stays in the host: what goes on is that one was opened.
                    if Pairing.isLink(url.absoluteString) {
                        if let opened = URL(string: "jevons://pair") { model.runtime.surface.received(url: opened) }
                        model.offerPairing(.link, Pairing.linkCode(url.absoluteString))
                        return
                    }
                    model.runtime.surface.received(url: url)
                    if !url.isFileURL { model.runtime.openURL(url.absoluteString) }
                }
                #if targetEnvironment(macCatalyst)
                // Hiding the app or minimizing the window can take the key
                // window away before SwiftUI changes the app's scene phase.
                .onReceive(NotificationCenter.default.publisher(for: UIWindow.didBecomeHiddenNotification)) { note in
                    guard let window = note.object as? UIWindow,
                          window.windowLevel == .normal else { return }
                    model.lifecycleChanged(.inactive)
                }
                .onReceive(NotificationCenter.default.publisher(for: UIWindow.didResignKeyNotification)) { note in
                    guard let window = note.object as? UIWindow,
                          window.windowLevel == .normal, scenePhase == .active else { return }
                    model.lifecycleChanged(.inactive)
                }
                .onReceive(NotificationCenter.default.publisher(for: UIWindow.didBecomeKeyNotification)) { note in
                    guard let window = note.object as? UIWindow,
                          window.windowLevel == .normal, scenePhase == .active else { return }
                    model.lifecycleChanged(.active)
                }
                #endif
                // app.on_lifecycle.
                .onChange(of: scenePhase) { _, phase in
                    model.lifecycleChanged(phase)
                }
            }
        }
        #if targetEnvironment(macCatalyst)
        .commands { WindowCommands(chrome: model.runtime.chrome, runtime: model.runtime) }
        #endif
    }
}

/// The host's half of the composer, driven without a service or a bundle:
/// which field takes the focus Luau asks for, and whose words a field shows
/// while the module has not taken them. And that no module moves the keyboard off a secret
/// field or reads the clipboard's text while one shows. It prints its result and ends.
private struct FocusFixture: View {
    let model: SceneModel
    /// Set: a secret card's field is on screen above the message box.
    @State private var secret = false
    private static let secretID = "secrets.field.fixture/i.1"
    private static var secretNode: [String: Any] { ["type": "secret_field", "id": secretID] }
    @State private var generation = 0
    @State private var disabled = false
    @State private var value = ""
    /// Off: the module's handler was cut off, and its tree stays as it was.
    @State private var takes = true
    /// Set: the field is shown in a chat whose bar holds a widget with this reading.
    @State private var reading: Int?

    var body: some View {
        VStack(spacing: 16) {
            if secret {
                NodeView(node: ViewNode(type: "secret_field", m: Self.secretNode, children: [], index: 1)) { _, _ in }
            }
            if let reading {
                NodeView(node: chat(reading)) { _, _ in }
            } else {
                NodeView(node: field) { id, text in
                    if id == "chat.draft", let text = text as? String, takes { take(id, text) }
                }
                .frame(height: 44)
                .id(generation)
            }
        }
        .padding()
        .onAppear { Task { @MainActor in await run() } }
    }

    private var field: ViewNode {
        ViewNode(type: "text_field", m: [
            "id": "chat.draft",
            "type": "text_field",
            "placeholder": "Message",
            "value": value,
            "multiline": true,
            "lines": NSNumber(value: 6),
            "disabled": NSNumber(value: disabled),
        ], children: [], index: 0)
    }

    /// The chat as the module gives it: the field under a bar that holds
    /// the Mac's widget, whose label, bars and width follow its reading.
    private func chat(_ reading: Int) -> ViewNode {
        let widget: [String: Any] = [
            "id": "machine.open", "type": "drawing", "on_tap": true,
            "label": "Mac: CPU \(reading * 7)%",
            "width": NSNumber(value: 40 + reading * 4), "height": NSNumber(value: 34),
            "ops": [["op": "rect", "x": NSNumber(value: 2), "y": NSNumber(value: 2), "w": NSNumber(value: 8),
                     "h": NSNumber(value: reading * 5), "fill": "#2563eb"] as [String: Any]],
        ]
        return ViewNode(type: "navigation", m: ["type": "navigation", "title": "Jevons", "trailing": [widget]],
                        children: [field], index: 0)
    }

    private func take(_ id: String, _ text: String) {
        _ = TypedText.shared.settle { _, typed in value = typed; return true }
    }

    private var focused: Bool { FieldCommands.shared.focused == "chat.draft" && editor != nil }

    /// The text view that has the keyboard.
    private var editor: UITextView? {
        func first(_ view: UIView) -> UITextView? {
            if let text = view as? UITextView, text.isFirstResponder { return text }
            return view.subviews.lazy.compactMap(first).first
        }
        return Presenter.activeScene?.windows.lazy.compactMap(first).first
    }

    private func ask(_ command: String) { _ = FieldCommands.shared.run("chat.draft", ["command": command]) }
    private func pause() async { try? await Task.sleep(for: .milliseconds(500)) }

    private func expect(_ wanted: Bool, _ what: String) async {
        for _ in 0..<30 where focused != wanted { try? await Task.sleep(for: .milliseconds(100)) }
        // Held there, not passing through.
        await pause()
        if focused != wanted { finish("fail \(what)", EXIT_FAILURE) }
        print("ok \(what)") // host-log(print): the test scene answers its runner on stdout
    }

    private func blur() async {
        ask("blur")
        await expect(false, "a field asked to give up the keyboard does")
    }

    private func run() async {
        await pause()
        ask("focus")
        await expect(true, "a field that already takes input is focused when asked")
        await blur()

        disabled = true
        await pause()
        ask("focus")
        await expect(false, "a disabled field is not focused")
        disabled = false
        await expect(true, "it is focused once it is enabled where it stands")
        await blur()

        generation += 1
        await expect(false, "a field built again is not focused by an old request")
        if FieldCommands.shared.request != nil { finish("fail a request outlived the focus it asked for", EXIT_FAILURE) }

        disabled = true
        await pause()
        ask("focus")
        await pause()
        disabled = false
        generation += 1
        await expect(true, "a field that replaces the disabled one is focused")
        await blur()

        ask("focus")
        generation += 1
        await expect(true, "a field replaced just as it was asked passes the focus on")

        editor?.insertText("taken")
        await pause()
        if value != "taken" { finish("fail typing did not reach the module: \(value)", EXIT_FAILURE) }
        takes = false
        editor?.insertText(" not taken")
        // Built again: a new field has only what it is given.
        generation += 1
        await pause()
        ask("focus")
        await expect(true, "a field built again while words are untaken takes the focus")
        if editor?.text != "taken not taken" { finish("fail the older words were put back: \(editor?.text ?? "nil")", EXIT_FAILURE) }
        take("chat.draft", "")
        value = ""
        await pause()
        if editor?.text != "" { finish("fail the module no longer sets the field: \(editor?.text ?? "nil")", EXIT_FAILURE) }
        print("ok words the module has not taken stay in the field, and only those") // host-log(print): the test scene answers its runner on stdout
        await blur()

        // The owner, 2026-12-19: the keyboard went away whenever the widgets
        // in the bar took a new reading. A change in the bar is the bar's.
        reading = 1
        await pause()
        ask("focus")
        await expect(true, "the field of a chat with a widget in its bar takes the focus")
        let held = editor
        for next in 2...5 {
            reading = next
            await expect(true, "the keyboard stays as the bar's widget takes reading \(next)")
            if editor !== held { finish("fail the field was built again at reading \(next)", EXIT_FAILURE) }
        }
        await secretFieldKeepsTheKeyboard()
        finish("pass", EXIT_SUCCESS)
    }

    /// The secret card's input, which is the first responder once the owner takes it up.
    private var secure: UITextField? {
        func first(_ view: UIView) -> UITextField? {
            if let text = view as? UITextField, text.isSecureTextEntry { return text }
            return view.subviews.lazy.compactMap(first).first
        }
        return Presenter.activeScene?.windows.lazy.compactMap(first).first
    }

    private func held(_ what: String) async {
        await pause()
        if secure?.isFirstResponder != true || FieldCommands.shared.secretFocused != Self.secretID {
            finish("fail \(what)", EXIT_FAILURE)
        }
        print("ok \(what)") // host-log(print): the test scene answers its runner on stdout
    }

    private func secretFieldKeepsTheKeyboard() async {
        reading = nil
        generation += 1
        await blur()
        // A request still waiting when the owner takes the secret field up is over.
        disabled = true
        await pause()
        ask("focus")
        UIPasteboard.general.string = "SYNTHETIC-clip-5d1e"
        secret = true
        // As PadRuntime does with the tree it draws.
        SecretFields.shared.sweep(Self.secretNode)
        await pause()
        // As a tap does.
        _ = secure?.becomeFirstResponder()
        await held("the secret field has the keyboard when tapped")
        disabled = false
        await held("a waiting request does not move the keyboard when its field is enabled")
        ask("focus")
        await held("a module cannot focus the message box away from it")
        ask("blur")
        await held("a module cannot blur the message box to drop the keyboard")
        _ = FieldCommands.shared.run(Self.secretID, ["command": "blur"])
        await held("a module cannot blur the secret field")

        let text = await model.readClipboard(maxPixels: 0)
        if text["text"] != nil || text["error"] as? String != SecretShots.refused {
            finish("fail the clipboard's text was given while a secret field showed", EXIT_FAILURE)
        }
        UIPasteboard.general.image = UIGraphicsImageRenderer(size: CGSize(width: 4, height: 4)).image {
            UIColor.blue.setFill()
            $0.fill(CGRect(x: 0, y: 0, width: 4, height: 4))
        }
        if await model.readClipboard(maxPixels: 0)["image"] == nil {
            finish("fail a clipboard image was not given while a secret field showed", EXIT_FAILURE)
        }
        print("ok the clipboard gives an image and no text while a secret field shows") // host-log(print): the test scene answers its runner on stdout

        secret = false
        SecretFields.shared.sweep(nil)
        await pause()
        UIPasteboard.general.string = "SYNTHETIC-clip-5d1e"
        if await model.readClipboard(maxPixels: 0)["text"] as? String != "SYNTHETIC-clip-5d1e" {
            finish("fail the clipboard's text was not given once the field had gone", EXIT_FAILURE)
        }
        ask("focus")
        await expect(true, "the message box is the module's to focus once the field has gone")
    }

    private func finish(_ result: String, _ code: Int32) -> Never {
        print(result) // host-log(print): the test scene answers its runner on stdout
        fflush(stdout)
        exit(code)
    }
}

#if targetEnvironment(macCatalyst)
/// Modules declare the active window's commands alongside its buttons.
/// The system routes their key equivalents even with a text field focused.
private struct WindowCommands: Commands {
    @ObservedObject var chrome: ChromeLayer
    let runtime: PadRuntime

    var body: some Commands {
        CommandGroup(after: .pasteboard) {
            let actions = PadValue.list(chrome.tree.root?.m["commands"])
            ForEach(Array(actions.enumerated()), id: \.offset) { _, value in
                if let entry = value as? [String: Any], let id = entry["id"] as? String,
                   let title = entry["title"] as? String, let key = entry["key"] as? String,
                   let first = key.first {
                    Button(title) { runtime.action(id, nil) }
                        .disabled(PadValue.bool(entry["disabled"]))
                        .keyboardShortcut(key == "return" ? .return : key == "escape" ? .escape : KeyEquivalent(first),
                                          modifiers: key == "escape" ? [] : .command)
                }
            }
        }
    }
}
#endif

/// Things that must be in place before launch finishes. A responder, so
/// that it is the last link of the responder chain: that is where an
/// image pasted into a text field that takes images is caught
/// (ContentReceiver).
final class AppDelegate: UIResponder, UIApplicationDelegate {
    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        // A notification that launches the app reaches its delegate
        // during launch; installing it later would lose it.
        NotificationRelay.shared.install()
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
        Task { @MainActor in
            NotificationRelay.shared.receivedRemoteToken(hex)
        }
    }

    /// A closed-app wake (docs/design/wake.md): {"aps":{"content-available":1}} and nothing
    /// else, so no words pass through Apple. The app syncs its chat replica and the bundle
    /// raises or takes down its own notifications from the rows, as it does in front.
    func application(_ application: UIApplication, didReceiveRemoteNotification userInfo: [AnyHashable: Any],
                     fetchCompletionHandler completionHandler: @escaping (UIBackgroundFetchResult) -> Void) {
        guard WakeHint.isSync(userInfo) else {
            completionHandler(.noData)
            return
        }
        Task { @MainActor in
            HostLog.i("wake", "background sync requested")
            SceneModel.shared.wake { result in
                HostLog.i("wake", "background sync ended: \(result == .failed ? "failed" : result == .newData ? "new data" : "no data")")
                completionHandler(result)
            }
        }
    }

    override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
        if action == #selector(UIResponderStandardEditActions.paste(_:)) {
            return ContentReceiver.shared.canPasteImages
        }
        return super.canPerformAction(action, withSender: sender)
    }

    override func paste(_ sender: Any?) {
        ContentReceiver.shared.pasteImages()
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        NotificationRelay.shared.registrationFailed()
    }
}
