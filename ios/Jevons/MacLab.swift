// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#if JEVONS_MAC_LAB
import Combine
import SwiftUI
import UIKit

enum MacLab {
    @MainActor static var frames: [String: CGRect] = [:]
    static let origin: URL = {
        guard Bundle.main.bundleIdentifier == "com.canticode.jevons.maclab" else {
            refuse("this is not the Mac lab build (bundle \(Bundle.main.bundleIdentifier ?? "none"))")
        }
        let given = ProcessInfo.processInfo.environment["LAB_PORT"] ?? ""
        guard let port = UInt16(given), port >= 49152 else {
            refuse("LAB_PORT must be an ephemeral port, 49152 or above (given \(given.isEmpty ? "none" : given)); "
                + "the lab talks only to its own lab daemon")
        }
        return URL(string: "http://127.0.0.1:\(port)")!
    }()

    /// A lab started without what it needs says why and exits: a run that
    /// cannot start is a failed journey with a reason, never a crash report
    /// that looks like the product's.
    static func refuse(_ why: String) -> Never {
        output("failed to start: " + why)
        FileHandle.standardError.write(Data(("Jevons Mac lab refused to start: " + why + "\n").utf8)) // host-log(FileHandle.standardError): the lab runner reads why, before any replica exists
        exit(1)
    }

    static let code = readLine() ?? ""

    /// Everything this run keeps (preferences, pairing, bundle cache, databases) lives under
    /// names of its own, taken from LAB_RUN: a run never clears, reads or replaces what another
    /// run, or an older build, left in the lab's container. The two launches of one journey share
    /// a LAB_RUN and so share what they keep.
    static let runName: String = {
        let given = ProcessInfo.processInfo.environment["LAB_RUN"] ?? ""
        guard given.count >= 16, given.allSatisfy(\.isHexDigit) else {
            refuse("LAB_RUN must name this run (16 or more hex digits)")
        }
        return given
    }()

    /// The run's own folder, in the container's temporary directory (the system clears it).
    static let data: URL = {
        let root = FileManager.default.temporaryDirectory
        guard root.pathComponents.contains("com.canticode.jevons.maclab") else {
            refuse("expected a dedicated Jevons lab container")
        }
        return root.appendingPathComponent("lab-run-" + runName, isDirectory: true)
    }()

    /// This run's stand-in for one of the app's own directories.
    static func directory(_ kind: FileManager.SearchPathDirectory) -> URL {
        let name = kind == .cachesDirectory ? "caches" : kind == .documentDirectory ? "documents" : "support"
        let url = data.appendingPathComponent(name, isDirectory: true)
        do { try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true) }
        catch { refuse("could not make the run's folder: \(error.localizedDescription)") }
        return url
    }

    static let defaults: UserDefaults = {
        guard let own = UserDefaults(suiteName: "com.canticode.jevons.maclab.run-" + runName) else {
            refuse("could not make the run's preferences")
        }
        return own
    }()

    static func prepare() {
        _ = origin
        // A missing or malformed LAB_RUN stops the lab here, before it pairs.
        _ = directory(.applicationSupportDirectory)
    }

    static func output(_ line: String) {
        FileHandle.standardOutput.write(Data(("LAB " + line + "\n").utf8)) // host-log(FileHandle.standardOutput): the lab protocol, not a log line
    }

    @MainActor static func run(_ model: SceneModel) async {
        let runtime = model.runtime
        func fail(_ reason: String) -> Never {
            PadToken.save(nil)
            output("failed " + reason)
            exit(1)
        }

        // The renderer must not wake a scrolling hierarchy for a fresh
        // copy of the same tree. A nested action change still has to land.
        do {
            let chrome = ChromeLayer()
            var publications = 0
            let token = chrome.objectWillChange.sink { publications += 1 }
            func show(_ action: String) {
                chrome.present(["root": ["type": "scroll", "children": [
                    ["type": "button", "title": "Choose", "id": action]
                ]]] as NSDictionary)
            }
            show("first")
            guard let scroll = chrome.tree.root else { fail("missing scroll") }
            var changes = 0
            let observer = scroll.objectWillChange.sink { changes += 1 }
            show("first")
            guard publications == 1, changes == 0 else { fail("identical scroll republished") }
            show("second")
            guard publications == 1, changes == 1, chrome.tree.root?.children.first?.id == "second" else {
                fail("changed scroll action missed")
            }
            observer.cancel()
            token.cancel()

            // Both the bridge and the SwiftUI boundary matter. A different
            // action route is a different view even for identical pixels.
            func screen(_ names: [String], title: String) -> ViewNode {
                let rows = names.map { ["type": "button", "id": $0, "title": $0 == "b" ? title : $0] }
                let toolbar = [["type": "button", "id": "settings", "title": "Settings"]]
                let sheet: [String: Any] = ["type": "navigation", "trailing": toolbar, "children": rows]
                chrome.present(["root": ["type": "vstack", "sheet": ["id": "panel", "node": sheet]]] as NSDictionary)
                guard let node = chrome.tree.root?.content.node("sheet") else { fail("missing sheet") }
                return node
            }
            let before = screen(["a", "b"], title: "Old")
            guard before.children.count == 2 else { fail("missing initial rows") }
            var updates: [String] = []
            let watching = [before] + before.children
            let observers = watching.map { node in
                node.objectWillChange.sink { updates.append(node.id) }
            }
            let changed = screen(["a", "b"], title: "Changed")
            guard changed === before, updates == ["b"] else { fail("label change woke its siblings or parent") }
            for observer in observers { observer.cancel() }
            let original = changed.content
            let oldLabel = original.children[1].content
            let after = screen(["b", "c", "a"], title: "New")
            guard after.children.count == 3,
                  original.children[0] === after.children[2],
                  original.children[1] === after.children[0], oldLabel != after.children[0].content,
                  after.children[0].content.string("title") == "New",
                  after.children[0].content.actionID == "b",
                  let settings = original.toolbar("trailing").first,
                  settings === after.content.toolbar("trailing").first else {
                fail("reorder, changed label or toolbar reuse failed")
            }
            let route = NodeAction { _, _ in }
            let first = NodeView(node: original.children[0], onAction: route)
            guard first == NodeView(node: after.children[2], onAction: route),
                  first != NodeView(node: after.children[2], onAction: { _, _ in }) else {
                fail("changed action route was ignored or unchanged sibling invalidated")
            }
            chrome.present(nil)
            guard chrome.tree.root == nil else { fail("removed screen retained") }
        }

        // The AppKit driver is built only into the test product. A failed
        // load or unhandled key must never fall back to calling Luau.
        guard let path = Bundle.main.privateFrameworksURL?.appendingPathComponent("MacInput.dylib").path,
              let driver = dlopen(path, RTLD_NOW | RTLD_LOCAL),
              let keyEvent = dlsym(driver, "labKey"), let clickEvent = dlsym(driver, "labClick") else {
            fail("could not load the signed Mac input test driver")
        }
        let key = unsafeBitCast(keyEvent, to: (@convention(c) (UInt16) -> Bool).self)
        let click = unsafeBitCast(clickEvent, to: (@convention(c) (Double, Double, Int) -> Bool).self)
        func press(_ character: Character, _ name: String) {
            guard let code = character.utf16.first, key(code) else { fail("unhandled " + name) }
            output("menu handled " + name)
        }
        func screenshot(_ name: String) async {
            try? await Task.sleep(for: .milliseconds(700))
            guard let window = UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).first?.windows.first,
                  !window.bounds.isEmpty else { fail("missing window for render") }
            let format = UIGraphicsImageRendererFormat()
            format.scale = 1
            let data = UIGraphicsImageRenderer(bounds: window.bounds, format: format).pngData { _ in
                window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
            }
            output("image " + name + " " + data.base64EncodedString())
        }
        func editor(_ view: UIView) -> UITextView? {
            if let text = view as? UITextView, text.isFirstResponder { return text }
            return view.subviews.compactMap { editor($0) }.first
        }
        func find(_ raw: Any?, _ id: String) -> [String: Any]? {
            if let obj = raw as? [String: Any] {
                if let key = obj["id"] as? String, key == id || (id.hasSuffix(".") && key.hasPrefix(id)) { return obj }
                for v in obj.values { if let found = find(v, id) { return found } }
            } else if let a = raw as? [Any] {
                for v in a { if let found = find(v, id) { return found } }
            }
            return nil
        }
        func wait(_ id: String) async {
            for _ in 0..<120 {
                if let n = find(runtime.chrome.tree.root?.m, id), !PadValue.bool(n["disabled"]) { return }
                try? await Task.sleep(for: .milliseconds(100))
            }
            if find(runtime.chrome.tree.root?.m, "pairing.code") == nil { await screenshot("failure") }
            fail("timeout " + id)
        }
        func speaker(_ icon: String, hold: Bool? = nil) async {
            await wait("voice.speaker")
            try? await Task.sleep(for: .milliseconds(200))
            if let hold {
                guard let button = frames["voice.speaker"], click(button.midX, button.midY, hold ? 0 : 1)
                else { fail("speaker pointer event failed") }
                try? await Task.sleep(for: .milliseconds(hold ? 1100 : 300))
            }
            let node = find(runtime.chrome.tree.root?.m, "voice.speaker")
            let drawing = node?["icon"] as? [String: Any]
            let actual = drawing?["artwork"] as? String
            guard actual?.hasPrefix(icon + "/") == true, let label = node?["label"] as? String,
                  label.contains(icon == "speaker_muted" ? "Hold to restore sound" : "Hold to mute Jevons") else {
                fail("expected " + icon + ", got " + (actual ?? "no icon"))
            }
            output((hold.map { $0 ? "hold and release" : "tap" } ?? "launch") + " showed " + icon)
        }
        // A live journey against a real Jevons service and one designated
        // scratch conversation (LAB_LIVE carries the run's tag). The
        // harness that starts it holds the service's sign-in and revokes it
        // afterwards; this side only pairs, sends, edits and checks.
        let tag = ProcessInfo.processInfo.environment["LAB_LIVE"] ?? ""
        if !tag.isEmpty {
            guard tag.count <= 24, tag.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") }) else {
                fail("invalid live tag")
            }
            let sent = "Jevons Mac live check " + tag
            let edited = "Jevons Mac live check, edited " + tag
            // The Edit control of the bubble that shows `text` (and only
            // that bubble: the scratch conversation holds older ones).
            func editControl(_ raw: Any?, _ text: String) -> (id: String?, text: Bool, edits: [String]) {
                var hasText = false
                var edits: [String] = []
                if let obj = raw as? [String: Any] {
                    if obj.values.contains(where: { ($0 as? String) == text }) { hasText = true }
                    if let id = obj["id"] as? String, id.hasPrefix("chat.bubble."), id.hasSuffix(".long_press") { edits.append(id) }
                    for v in obj.values {
                        let r = editControl(v, text)
                        if r.id != nil { return r }
                        hasText = hasText || r.text
                        edits += r.edits
                    }
                } else if let a = raw as? [Any] {
                    for v in a {
                        let r = editControl(v, text)
                        if r.id != nil { return r }
                        hasText = hasText || r.text
                        edits += r.edits
                    }
                }
                return (hasText && edits.count == 1 ? edits[0] : nil, hasText, edits)
            }
            func waitFrame(_ key: String, seconds: Int) async {
                for _ in 0..<(seconds * 10) {
                    if frames[key] != nil { return }
                    try? await Task.sleep(for: .milliseconds(100))
                }
                let root = runtime.chrome.tree.root?.m
                let draft = find(root, "chat.draft")?["value"] as? String ?? "none"
                let send = find(root, "chat.send").map { PadValue.bool($0["disabled"]) ? "disabled" : "enabled" } ?? "absent"
                let retry = find(root, "chat.retry.")?["id"] as? String ?? "none"
                output("state draft=\(draft.count) chars send=\(send) retry=\(retry) failed=\(model.connectionFailed)")
                await screenshot("live-failure")
                fail("timeout waiting for " + key)
            }
            if !code.isEmpty {
                await wait("pairing.code")
                await screenshot("live-pairing")
                SecretFields.shared.labType(code)
                runtime.action("pairing.code", true)
                runtime.action("pairing.submit", nil)
                await wait("chat.draft")
                if let scene = Presenter.activeScene {
                    scene.requestGeometryUpdate(.Mac(systemFrame: CGRect(x: 100, y: 100, width: 1100, height: 750)))
                }
                await screenshot("live-conversation")
                press("l", "Command-L")
                try? await Task.sleep(for: .milliseconds(350))
                guard let window = Presenter.activeScene?.windows.first, let field = editor(window) else {
                    fail("no focused editor")
                }
                field.insertText(sent)
                await wait("chat.send")
                // A person's pause between typing and the shortcut: the
                // menu's Send follows the view a moment later.
                try? await Task.sleep(for: .milliseconds(300))
                press("\r", "Command-Return")
                await waitFrame(sent, seconds: 30)
                // The reply's progress line comes and goes and moves the
                // bubble: click Edit once it has stayed put for a second.
                var edit: String?
                var still = 0
                var seen: CGRect?
                for _ in 0..<600 {
                    edit = editControl(runtime.chrome.tree.root?.m, sent).id
                    let now = edit.flatMap { frames[$0] }
                    still = now != nil && now == seen ? still + 1 : 0
                    seen = now
                    if still >= 10 { break }
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard let edit, frames[edit] != nil else { fail("the sent message offered no Edit") }
                await screenshot("live-sent")
                output("live message delivered and shown")
                var opened = false
                for _ in 0..<3 where !opened {
                    guard let button = frames[edit], click(button.midX, button.midY, 1) else { fail("could not click Edit") }
                    for _ in 0..<30 {
                        if find(runtime.chrome.tree.root?.m, "chatEditing") != nil { opened = true; break }
                        try? await Task.sleep(for: .milliseconds(100))
                    }
                }
                guard opened else { fail("Edit did not open after three clicks") }
                await wait("chatEditing")
                await screenshot("live-editing")
                guard let editing = editor(window), editing.text == sent else {
                    let shown = editor(window)?.text ?? "no focused editor"
                    fail("Edit did not open the sent text: \(shown.count) chars, prefix \(shown.prefix(12))")
                }
                editing.selectAll(nil)
                editing.insertText(edited)
                await wait("chat.send")
                try? await Task.sleep(for: .milliseconds(300))
                press("\r", "Command-Return")
                await waitFrame(edited, seconds: 30)
                await screenshot("live-edit")
                output("live edit delivered and shown")
                // A fast typist: ⌘Return 50 ms after the words land, with no
                // pause for the menu's Send to catch up. The message must go
                // and leave the composer empty.
                let fast = "Jevons Mac live fast send " + tag
                func count(_ raw: Any?) -> Int {
                    if let obj = raw as? [String: Any] {
                        return obj.values.reduce(obj.values.contains(where: { ($0 as? String) == fast }) ? 1 : 0) { $0 + count($1) }
                    }
                    if let a = raw as? [Any] { return a.reduce(0) { $0 + count($1) } }
                    return 0
                }
                press("l", "Command-L")
                try? await Task.sleep(for: .milliseconds(350))
                guard let composer = editor(window) else { fail("no focused editor for the fast send") }
                composer.insertText(fast)
                try? await Task.sleep(for: .milliseconds(50))
                press("\r", "Command-Return")
                await waitFrame(fast, seconds: 30)
                try? await Task.sleep(for: .seconds(5))
                let shown = count(runtime.chrome.tree.root?.m)
                let left = (find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String) ?? ""
                // How many times T3 received it is read from the conversation
                // by the harness; on screen it must be there, with the draft cleared.
                guard shown >= 1, left.isEmpty else {
                    await screenshot("live-fast-failure")
                    fail("fast send not shown (\(shown)) or \(left.count) chars left in the draft")
                }
                await screenshot("live-fast")
                output("live fast send shown, draft cleared (\(shown) nodes carry it)")
            } else {
                await wait("chat.draft")
                await waitFrame(edited, seconds: 30)
                await screenshot("live-restart")
                output("edited message recovered from the conversation after restart")
                guard PadToken.save(nil), PadToken.load() == nil else { fail("lab pairing remained") }
                output("disposable pairing removed")
            }
            output("finished")
            exit(0)
        }
        if !code.isEmpty {
            // A fresh install has no pairing and loads its built-in pad, which asks for one
            // without trying the service: reachable or not, pairing is the first screen.
            await wait("pairing.code")
            await screenshot("pairing")
            SecretFields.shared.labType(code)
            runtime.action("pairing.code", true)
            runtime.action("pairing.submit", nil)
            await wait("chat.draft")
            // The reader's pass (ios/lab_reader.py), at an iPad's width on a
            // long conversation: a reaction sits on its reply's corner and
            // moves nothing, and a reader who has scrolled up keeps the
            // message they are reading where it is as replies arrive below.
            if ProcessInfo.processInfo.environment["LAB_READER"] == "1" {
                func ids(_ raw: Any?, _ prefix: String, _ found: inout [String]) {
                    if let obj = raw as? [String: Any] {
                        if let id = obj["id"] as? String, id.hasPrefix(prefix) { found.append(id) }
                        for key in obj.keys.sorted() { ids(obj[key], prefix, &found) }
                    } else if let a = raw as? [Any] {
                        for v in a { ids(v, prefix, &found) }
                    }
                }
                func texts(_ raw: Any?, _ prefix: String) -> Bool {
                    if let obj = raw as? [String: Any] {
                        if let text = obj["text"] as? String, text.hasPrefix(prefix) { return true }
                        return obj.values.contains { texts($0, prefix) }
                    }
                    return (raw as? [Any])?.contains { texts($0, prefix) } ?? false
                }
                func transcript(_ view: UIView) -> UIScrollView? {
                    var best = (view as? UIScrollView).flatMap { $0 is UITextView ? nil : $0 }
                    for sub in view.subviews {
                        if let found = transcript(sub), found.contentSize.height > (best?.contentSize.height ?? 0) { best = found }
                    }
                    return best
                }
                Presenter.activeScene?.requestGeometryUpdate(.Mac(systemFrame: CGRect(x: 100, y: 100, width: 1100, height: 750)))
                try? await Task.sleep(for: .seconds(2))
                guard let window = Presenter.activeScene?.windows.first else { fail("no window") }
                if ProcessInfo.processInfo.environment["LAB_TICKER"] == "1" {
                    let badge = "topics.pick.context:applet/beeper"
                    await wait(badge)
                    runtime.action(badge, nil)
                    await wait("applet.do.beeper.reset")
                    window.overrideUserInterfaceStyle = .light
                    await screenshot("ticker-ipad-light")
                    window.overrideUserInterfaceStyle = .dark
                    await screenshot("ticker-ipad-dark")
                    runtime.action("applet.do.beeper.stop", nil)
                    for _ in 0..<100 where find(runtime.chrome.tree.root?.m, badge) != nil {
                        try? await Task.sleep(for: .milliseconds(100))
                    }
                    if find(runtime.chrome.tree.root?.m, badge) != nil { fail("ticker survived Stop") }
                    output("ticker paused")
                    output("finished")
                    exit(0)
                }
                let answer = "Both routes finish by the river. The shaded path is shorter."
                guard let was = frames[answer] else { fail("the last answer is not on screen") }
                var presses: [String] = []
                ids(runtime.chrome.tree.root?.m, "chat.react.press/i1/", &presses)
                guard let held = presses.first else { fail("the last answer takes no long press") }
                runtime.action(held + ".long_press", nil)
                var rail: [String] = []
                for _ in 0..<50 where rail.isEmpty {
                    try? await Task.sleep(for: .milliseconds(100))
                    ids(runtime.chrome.tree.root?.m, "chat.react.use/", &rail)
                }
                guard let use = rail.first else { fail("a long press on the answer showed no reactions") }
                runtime.action(use, nil)
                try? await Task.sleep(for: .seconds(1))
                rail = []
                ids(runtime.chrome.tree.root?.m, "chat.react.use/", &rail)
                guard rail.isEmpty else { fail("the reactions stayed up after one was chosen") }
                guard let now = frames[answer], abs(now.minY - was.minY) <= 1 else {
                    fail("the reaction moved its answer: \(was) then \(String(describing: frames[answer]))")
                }
                output("a reaction moved nothing: the answer stayed at \(Int(was.minY))")

                press("l", "Command-L")
                try? await Task.sleep(for: .milliseconds(350))
                guard let field = editor(window) else { fail("no focused editor") }
                field.insertText("Answer three times later")
                await wait("chat.send")
                try? await Task.sleep(for: .milliseconds(300))
                press("\r", "Command-Return")
                try? await Task.sleep(for: .milliseconds(1500))
                await screenshot("reaction")
                guard let scroll = transcript(window), scroll.contentSize.height > scroll.bounds.height * 2 else {
                    fail("the conversation is not long enough to scroll")
                }
                scroll.setContentOffset(CGPoint(x: 0, y: max(0, scroll.contentOffset.y - 700)), animated: false)
                try? await Task.sleep(for: .seconds(1))
                let reading = frames.filter {
                    $0.key.hasPrefix("Earlier answer") && $0.value.minY > 80 && $0.value.maxY < window.bounds.height - 150
                }.min { $0.value.minY < $1.value.minY }
                guard let reading else { fail("no earlier answer in view after scrolling up") }
                for _ in 0..<200 where !texts(runtime.chrome.tree.root?.m, "Reply 3 of 3") {
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard texts(runtime.chrome.tree.root?.m, "Reply 3 of 3") else { fail("the later replies did not arrive") }
                try? await Task.sleep(for: .milliseconds(1500))
                let end = scroll.contentSize.height - scroll.bounds.height
                guard scroll.contentOffset.y < end - 300 else { fail("the reader was taken to the end: \(scroll.contentOffset.y) of \(end)") }
                guard let after = frames[reading.key], abs(after.minY - reading.value.minY) <= 1 else {
                    fail("the message being read moved: \(reading.value.minY) then \(String(describing: frames[reading.key]?.minY))")
                }
                output("three replies arrived below; the message being read stayed at \(Int(after.minY))")
                await screenshot("reader")

                // A reply taller than the view stops with its top in view, which is still the end:
                // the next message scrolls on. The button goes by the bottom being in view, and
                // its tap goes there.
                func atBottom() -> Bool { scroll.contentSize.height - scroll.bounds.height - scroll.contentOffset.y < 12 }
                func buttonShown() -> Bool { find(runtime.chrome.tree.root?.m, "chat.toend") != nil }
                func say(_ words: String) async {
                    field.insertText(words)
                    await wait("chat.send")
                    try? await Task.sleep(for: .milliseconds(300))
                    press("\r", "Command-Return")
                }
                guard buttonShown(), let place = frames["chat.toend"] else { fail("scrolled up, no scroll-to-bottom button") }
                // The count sits on the circle's top-right corner, clear of the chevron in its middle.
                guard let count = frames["chat.toend.count"], count.midX > place.midX + 8, count.midY < place.midY - 8 else {
                    fail("the count is not on the button's top-right corner: \(String(describing: frames["chat.toend.count"])) on \(place)")
                }
                // In the transcript's bottom right corner, and the only thing there that takes a touch.
                let view = scroll.convert(scroll.bounds, to: nil)
                guard place.maxY <= view.maxY, place.maxY > view.maxY - 40, abs(place.maxX - view.maxX) < 20 else {
                    fail("the button is not in the transcript's bottom right corner: \(place) in \(view)")
                }
                guard let under = window.hitTest(CGPoint(x: view.midX, y: view.midY), with: nil), under.isDescendant(of: scroll) else {
                    fail("a touch on the transcript does not reach it")
                }
                guard click(place.midX, place.midY, 1) else { fail("the button takes no click") }
                try? await Task.sleep(for: .milliseconds(1200))
                guard atBottom(), !buttonShown() else { fail("the button did not go to the bottom: \(scroll.contentOffset.y) of \(scroll.contentSize.height - scroll.bounds.height), button \(buttonShown())") }
                let start = "The long answer starts here."
                let top = scroll.convert(CGPoint(x: 0, y: scroll.contentOffset.y), to: nil).y
                await say("Answer at length")
                var tops: [Int] = []
                for _ in 0..<240 {
                    try? await Task.sleep(for: .milliseconds(50))
                    if let line = frames[start] { tops.append(Int(line.minY - top)) }
                }
                await screenshot("tall-reply")
                output("the tall reply's first line was at \(tops.reduce(into: [Int]()) { if $0.last != $1 { $0.append($1) } }) below the transcript's top as it grew")
                guard let last = tops.last, last >= 0, last < 40, (tops.min() ?? -1) >= 0 else { fail("the tall reply's top left the view: \(tops.min() ?? -1), then \(tops.last ?? -1)") }
                guard !atBottom(), buttonShown() else { fail("the tall reply's bottom is out of view and there is no button (at the bottom: \(atBottom()))") }
                await say("After the tall reply")
                try? await Task.sleep(for: .seconds(3))
                guard atBottom(), !buttonShown() else { fail("the next message was not scrolled to: \(scroll.contentOffset.y) of \(scroll.contentSize.height - scroll.bounds.height), button \(buttonShown())") }
                await say("Answer at length")
                try? await Task.sleep(for: .seconds(11))
                guard !atBottom(), buttonShown() else { fail("the second tall reply is not at its top") }
                runtime.action("chat.toend", nil)
                try? await Task.sleep(for: .milliseconds(1200))
                guard atBottom(), !buttonShown() else { fail("the button did not go to the tall reply's bottom") }
                await screenshot("tall-reply-bottom")
                output("a tall reply kept its top in view, the next message was followed, and the button went to the bottom")
                output("finished")
                exit(0)
            }
            // The direct voice pass (ios/lab_voice.py), against a lab with the
            // real providers. The lab build never opens the microphone (one
            // silent frame stands in) or plays a clip (it is decoded only).
            /// Waits, at most ten seconds, for the service to take the note
            /// that dictation is likely, so it keeps a key warm on the Mac.
            func aheadReady() async {
                for _ in 0..<100 where model.devices.ahead.noted == nil {
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard model.devices.ahead.noted != nil else { fail("the service did not take the note that dictation is likely") }
            }
            let voiceLab = ProcessInfo.processInfo.environment["LAB_VOICE"]
            if voiceLab == "refused" || voiceLab == "access_refused" {
                // The lab's provider refuses this dictation. The host
                // releases the grant and can relay a rejected start.
                let tenth: [String: Any] = ["type": "audio", "data": Data(count: 3200).base64EncodedString()]
                guard DirectSpeechPipe.backlogSeconds(Array(repeating: tenth, count: 11)) == 2,
                      // The largest backlog holds a whole sealed recording.
                      DirectSpeechPipe.backlogSeconds(Array(repeating: tenth, count: DirectSpeechPipe.maxWaiting + DirectSpeechPipe.maxReplay))
                        == (DirectSpeechPipe.maxWaiting + DirectSpeechPipe.maxReplay + 9) / 10,
                      DirectSpeechPipe.maxWaiting >= RecoveringStream.sealFrames
                else { fail("the relay's backlog is not the seconds kept") }
                // Audio past what the link can keep ends the listen with
                // words, never silently, and nothing more is taken.
                var behindEnd: [String: Any]?
                let behind = DirectSpeechPipe(client: model.client, ahead: nil, dictation: "lab-behind", makeRelay: { nil })
                behind.receive = { behindEnd = $0 }
                for _ in 0...DirectSpeechPipe.maxWaiting { behind.send(tenth) }
                guard behindEnd?["type"] as? String == "end",
                      (behindEnd?["message"] as? String)?.contains("fell behind") == true
                else { fail("a link that fell behind did not end with words: \(String(describing: behindEnd))") }
                behindEnd = nil
                behind.send(tenth)
                guard behindEnd == nil else { fail("a link that fell behind took more audio") }
                behind.close(cancel: true)
                runtime.action("voice.settings", nil)
                await wait("voice.recognise.hosted")
                runtime.action("voice.recognise.hosted", nil)
                await wait("voice.source.hosted")
                runtime.action("voice.source.hosted", nil)
                runtime.action("jevons.settings.done", nil)
                try? await Task.sleep(for: .seconds(2))
                runtime.action("voice.talk", nil)
                if voiceLab == "access_refused" {
                    let why = "Soniox refused the dictation credential (403)"
                    for _ in 0..<120 {
                        let status = find(runtime.chrome.tree.root?.m, "voiceStatus")?["text"] as? String
                        if status?.contains(why) == true {
                            output("credential refusal visible")
                            // The host tells the service the grant went unused after the pad
                            // says why; leave it time to, as an app that stays open would.
                            try? await Task.sleep(for: .seconds(5))
                            output("finished")
                            exit(0)
                        }
                        try? await Task.sleep(for: .milliseconds(100))
                    }
                    fail("credential refusal did not appear in the voice status")
                }
                try? await Task.sleep(for: .seconds(3))
                runtime.action("voice.talk", nil)
                try? await Task.sleep(for: .seconds(8))
                output("refused dictation stopped by the owner")
                await screenshot("voice-refused")
                output("finished")
                exit(0)
            }
            if ProcessInfo.processInfo.environment["LAB_VOICE"] == "direct" {
                runtime.action("voice.settings", nil)
                await wait("voice.recognise.hosted")
                runtime.action("voice.recognise.hosted", nil)
                await wait("voice.source.hosted")
                runtime.action("voice.source.hosted", nil)
                runtime.action("voice.voices", nil)
                await wait("voice.htest.1")
                runtime.action("voice.htest.1", nil)
                for _ in 0..<150 {
                    if model.devices.audio.labClips == 1 { break }
                    try? await Task.sleep(for: .milliseconds(100))
                }
                guard model.devices.audio.labClips == 1 else { fail("the voice sample did not decode") }
                output("voice sample fetched and decoded, not played")
                runtime.action("voice.voices.back", nil)
                runtime.action("jevons.settings.done", nil)
                // The key kept warm for the tap, by the state that says the
                // service took the note, not by a guess at how long it takes.
                await aheadReady()
                runtime.action("voice.talk", nil)
                try? await Task.sleep(for: .seconds(3))
                runtime.action("voice.talk", nil)
                try? await Task.sleep(for: .seconds(6))
                output("dictation stopped by the owner")
                // Back to back: the tap took the key kept warm and the next
                // was asked for at once (DirectAhead), so this dictation
                // starts on one too, as soon as the service has it.
                await aheadReady()
                // The app leaves the foreground mid-dictation and comes back.
                runtime.action("voice.talk", nil)
                try? await Task.sleep(for: .seconds(3))
                model.lifecycleChanged(.background)
                try? await Task.sleep(for: .seconds(3))
                model.lifecycleChanged(.active)
                try? await Task.sleep(for: .seconds(4))
                output("dictation ended by leaving the foreground")
                await screenshot("voice-direct")
                output("finished")
                exit(0)
            }
            await wait("topics.pick.picnic")
            await wait("topics.pick.walk")
            if find(runtime.chrome.tree.root?.m, "topics.option.walk#1") == nil {
                runtime.action("topics.pick.walk", nil)
            }
            await wait("topics.option.walk#1")
            if let scene = UIApplication.shared.connectedScenes.first as? UIWindowScene {
                scene.requestGeometryUpdate(.Mac(systemFrame: CGRect(x: 100, y: 100, width: 1100, height: 750)))
            }
            try? await Task.sleep(for: .seconds(2))
            await screenshot("conversation")
            if let scene = UIApplication.shared.connectedScenes.first as? UIWindowScene {
                scene.requestGeometryUpdate(.Mac(systemFrame: CGRect(x: 100, y: 100, width: 510, height: 625)))
                await screenshot("narrow")
            }
            guard let choice = frames["topics.option.walk#1"], click(choice.midX, choice.midY, 1) else {
                fail("could not click the first long choice")
            }
            for _ in 0..<40 {
                if find(runtime.chrome.tree.root?.m, "topics.option.walk#1") == nil { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard find(runtime.chrome.tree.root?.m, "topics.option.walk#1") == nil else {
                await screenshot("failure")
                fail("the choice at \(choice) did not dismiss")
            }
            output("mouse click selected the first wrapped choice")
            press("l", "Command-L")
            try? await Task.sleep(for: .milliseconds(350))
            guard FieldCommands.shared.focused == "chat.draft" else { fail("focus failed") }
            guard let window = Presenter.activeScene?.windows.first, let field = editor(window) else {
                fail("no focused editor")
            }
            let placeholder = "Select this text"
            field.insertText(placeholder)
            try? await Task.sleep(for: .milliseconds(250))
            guard field.text == placeholder else { fail("typing did not reach the composer") }
            field.selectAll(nil)
            try? await Task.sleep(for: .milliseconds(200))
            guard field.selectedRange == NSRange(location: 0, length: placeholder.utf16.count) else {
                fail("Select All did not select the composer text")
            }
            field.insertText("Please keep this in the notes.")
            try? await Task.sleep(for: .milliseconds(250))
            field.selectedRange = (field.text as NSString).range(of: "this")
            guard let part = field.selectedTextRange, field.text(in: part) == "this" else {
                fail("could not select a word")
            }
            // Paste an isolated provider into the first responder. Do not
            // use Command-V, which would read the user's general pasteboard.
            field.paste(itemProviders: [NSItemProvider(object: "both routes" as NSString)])
            await screenshot("paste")
            let expected = "Please keep both routes in the notes."
            guard field.text == expected,
                  find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == expected else {
                fail("paste did not replace the selected word in the draft")
            }
            output("native paste replaced the selection and updated the draft")
            await wait("chat.send")
            press("\r", "Command-Return")
            // The backend does not answer the first time. The message is the owner's fact by then: the
            // box is empty, and nothing asks them to send it again.
            for _ in 0..<50 {
                if find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == "" { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == "" else {
                fail("the composer kept words that were sent")
            }
            try? await Task.sleep(for: .seconds(2))
            guard find(runtime.chrome.tree.root?.m, "chat.retry.") == nil else {
                fail("a written message was offered as not sent")
            }
            await screenshot("sent")
            // The only input is one frame of silence. The fixture accepts the
            // same sqlpipe batches as a provider, including the stop marker.
            runtime.action("voice.settings", nil)
            await wait("voice.recognise.hosted")
            runtime.action("voice.recognise.hosted", nil)
            await wait("voice.source.hosted")
            runtime.action("voice.source.hosted", nil)
            runtime.action("voice.voices", nil)
            await wait("voice.htest.1")
            runtime.action("voice.htest.1", nil)
            for _ in 0..<60 {
                if model.devices.audio.labClips == 1 { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard model.devices.audio.labClips == 1 else { fail("hosted sample did not decode") }
            runtime.action("voice.voices.back", nil)
            runtime.action("jevons.settings.done", nil)
            await speaker("speaker")
            await speaker("speaker_on", hold: false)
            guard model.devices.audio.labPending else { fail("clip was not pending before the hold") }
            // A handler that fails after posting audio: the clip stops at
            // once, nothing posted starts, Luau hears about it after the
            // call unwinds, and so does a repeat of the same failure.
            let injected = "lab_fixture:1: handler failed after posting audio"
            runtime.labFail(injected)
            guard !model.devices.audio.labPending, !runtime.labAudioAllowed else {
                fail("a failed handler left audio queued or permitted")
            }
            let clips = model.devices.audio.labClips
            for _ in 0..<20 {
                if runtime.labFailureNotices == 1 { break }
                try? await Task.sleep(for: .milliseconds(50))
            }
            runtime.labFail(injected)
            for _ in 0..<20 {
                if runtime.labFailureNotices == 2 { break }
                try? await Task.sleep(for: .milliseconds(50))
            }
            guard runtime.labFailureNotices == 2 else {
                fail("expected two failure notices, got \(runtime.labFailureNotices)")
            }
            await screenshot("handler-failure")
            guard model.devices.audio.labClips == clips, !model.devices.audio.labPending else {
                fail("audio started after a handler failure")
            }
            output("handler failure stopped the pending clip, refused audio until a gesture, and was reported twice")
            // The owner's next tap brings sound back: the clip that was
            // pending when the handler failed is gone, and a fresh one may
            // start.
            guard let speakerButton = frames["voice.speaker"],
                  click(speakerButton.midX, speakerButton.midY, 1) else { fail("speaker pointer event failed") }
            for _ in 0..<40 {
                if model.devices.audio.labPending { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            let icon = ((find(runtime.chrome.tree.root?.m, "voice.speaker")?["icon"] as? [String: Any])?["artwork"] as? String) ?? "none"
            guard runtime.labAudioAllowed else { fail("a gesture did not restore audio") }
            output("a fresh tap restored audio (speaker \(icon), clip pending \(model.devices.audio.labPending), clips \(model.devices.audio.labClips - clips) new)")
            await speaker("speaker_muted", hold: true)
            await speaker("speaker_muted", hold: false)
            await screenshot("muted")
            guard !model.devices.audio.labPending else { fail("hold left a clip queued") }
            runtime.action("voice.talk", nil)
            for _ in 0..<80 {
                if find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == "Hello" { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == "Hello" else {
                fail("missing partial transcript")
            }
            runtime.action("voice.talk", nil)
            for _ in 0..<80 {
                if frames["Hello Jevons."] != nil { break }
                try? await Task.sleep(for: .milliseconds(100))
            }
            guard frames["Hello Jevons."] != nil else { fail("missing sent transcript") }
            try? await Task.sleep(for: .seconds(2))
            guard model.devices.audio.labClips == 1, !model.devices.audio.labPending else {
                fail("muted dictation emitted audio")
            }
            output("silent MP3 decoded, hold cleared pending playback, muted mic and words replicas delivered final transcript")
            runtime.action("chat.draft", "Draft to keep")
            try? await Task.sleep(for: .seconds(1))
        } else {
            await wait("chat.draft")
            await screenshot("restart")
            await speaker("speaker_muted")
            await speaker("speaker_on", hold: true)
            guard model.devices.audio.labClips == 0 else { fail("unmute replayed a stale clip") }
            await speaker("speaker", hold: false)
            if let scene = Presenter.activeScene {
                scene.requestGeometryUpdate(.Mac(systemFrame: CGRect(x: 100, y: 100, width: 1100, height: 750)))
                try? await Task.sleep(for: .seconds(1))
            }
            let question = "Which walks can we do before lunch?"
            guard let rect = frames[question], click(rect.midX, rect.midY, 2) else {
                fail("could not double-click the transcript")
            }
            await screenshot("selection")
            func selectedText(_ view: UIView) -> String? {
                if let field = view as? UITextInput, let range = field.selectedTextRange, !range.isEmpty {
                    return field.text(in: range)
                }
                for child in view.subviews {
                    if let selected = selectedText(child) { return selected }
                }
                return nil
            }
            guard let window = Presenter.activeScene?.windows.first, let selected = selectedText(window),
                  !selected.isEmpty, question.contains(selected) else { fail("transcript selection missing") }
            output("double-click selected a word in the sent message")
            if find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String != "Draft to keep" {
                fail("draft missing")
            }
            // Opening Edit inserts a row above the composer. Check the
            // focused native field after layout, when an outgoing field
            // could already have written its old draft back into the edit.
            guard let edit = find(runtime.chrome.tree.root?.m, "chat.bubble.")?["id"] as? String,
                  let button = frames[edit], click(button.midX, button.midY, 1) else {
                fail("missing edit control")
            }
            await wait("chatEditing")
            await screenshot("editing")
            guard let field = editor(window), field.text == question,
                  find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == question else {
                fail("Edit did not load the original message into the focused field")
            }
            let revised = "Which routes finish before lunch?"
            field.selectAll(nil)
            field.insertText(revised)
            await wait("chat.send")
            guard find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == revised else {
                fail("native edit did not reach the composer")
            }
            press("\r", "Command-Return")
            await screenshot("edit")
            guard find(runtime.chrome.tree.root?.m, "chat.draft")?["value"] as? String == "Draft to keep",
                  field.text == "Draft to keep" else { fail("saving the edit lost the draft") }
            output("Edit opened the sent text and restored the separate draft after saving")
            runtime.action("voice.settings", nil)
            await wait("voiceSettings")
            await screenshot("voice")
            runtime.action("jevons.settings.done", nil)
            press(",", "Command-comma")
            await wait("jevons.settings.done")
            await screenshot("settings")
            press("\u{1b}", "Escape")
            await wait("chat.draft")
            let before = runtime.surface.audioEpoch
            window.isHidden = true
            try? await Task.sleep(for: .milliseconds(300))
            guard !runtime.surface.audioAllowed, runtime.surface.audioEpoch > before else {
                fail("hidden window kept audio")
            }
            window.isHidden = false
            try? await Task.sleep(for: .milliseconds(300))
            guard runtime.surface.audioEpoch > before else {
                fail("showing the window restored old audio requests")
            }
            output("hiding the window revoked foreground audio")
            guard let voices = SpeechVoice.installed else { fail("installed voices were never listed") }
            output("voice list ready off the main thread (\(voices.count) voices)")
            guard PadToken.save(nil), PadToken.load() == nil else { fail("lab pairing remained") }
            output("disposable pairing removed")
        }
        output("finished")
        exit(0)
    }
}

/// Real keys on the Mac lab, with a secret card above the message box: whatever key moves focus,
/// what is typed next goes to a secret field or nowhere, never to the message box
/// (docs/design/secret-cards.md). No service, no clipboard, no sound: the keys go to this
/// process's own window (MacInput.labRawKey). Prints "ok ..." and "fail ..." lines, then "pass".
@MainActor
struct SecretKeysFixture: View {
    @State private var draft = ""
    static let ids = ["secrets.field.fixture/i.1", "secrets.field.fixture/i.2"]
    private static func node(_ id: String) -> ViewNode {
        // The second shows what is typed (secret = false), as a card's user name does.
        ViewNode(type: "secret_field", m: ["type": "secret_field", "id": id, "secret": NSNumber(value: id == ids[0])],
                 children: [], index: 0)
    }
    private var chatNode: ViewNode {
        ViewNode(type: "text_field", m: ["id": "chat.draft", "type": "text_field", "placeholder": "Message",
                                         "value": draft, "multiline": true, "lines": NSNumber(value: 6)],
                 children: [], index: 0)
    }

    var body: some View {
        VStack(spacing: 16) {
            ForEach(Self.ids, id: \.self) { NodeView(node: Self.node($0)) { _, _ in } }
            NodeView(node: chatNode) { id, text in
                if id == "chat.draft", let text = text as? String { draft = text }
            }
        }
        .padding()
        .onAppear { Task { @MainActor in await run() } }
    }

    private func finish(_ result: String, _ code: Int32) -> Never {
        print(result) // host-log(print): the test scene answers its runner on stdout
        fflush(stdout)
        exit(code)
    }
    private func pause(_ ms: Int = 400) async { try? await Task.sleep(for: .milliseconds(ms)) }

    private func views(_ view: UIView, _ out: inout [UIView]) {
        out.append(view)
        for sub in view.subviews { views(sub, &out) }
    }
    private func all() -> [UIView] {
        var out: [UIView] = []
        for window in Presenter.activeScene?.windows ?? [] { views(window, &out) }
        return out
    }
    /// The secret fields' editors, in the card's order: the views the app itself marks as a card's
    /// (so this also fails if the marker does not reach UIKit).
    private var secrets: [UITextField] {
        all().compactMap { $0 as? UITextField }
            .filter { SecretKeyboard.shared.isSecret($0) }
            .sorted { $0.convert($0.bounds, to: nil).minY < $1.convert($1.bounds, to: nil).minY }
    }
    private var holder: UIView? { all().first { $0.isFirstResponder } }
    /// The message box's editor, whoever has the keyboard.
    private var editor: UITextView? { all().compactMap { $0 as? UITextView }.first }
    /// What the message box actually holds, read from its UITextView and not from the state it feeds.
    private var typed: String { editor?.text ?? "<no message box>" }
    private var where_: String {
        guard let holder else { return "nothing" }
        if let field = secrets.firstIndex(where: { $0 === holder }) { return "secret field \(field + 1)" }
        return "a \(type(of: holder)) (not a secret field)"
    }

    private func run() async {
        setvbuf(stdout, nil, _IOLBF, 0)
        // Not napped: the app is opened behind everything else (open -g), where timers are held back.
        let awake = ProcessInfo.processInfo.beginActivity(options: .userInitiated, reason: "secret keys fixture")
        defer { ProcessInfo.processInfo.endActivity(awake) }
        guard let path = Bundle.main.privateFrameworksURL?.appendingPathComponent("MacInput.dylib").path,
              let driver = dlopen(path, RTLD_NOW | RTLD_LOCAL), let raw = dlsym(driver, "labRawKey") else {
            finish("fail could not load the signed Mac input test driver", EXIT_FAILURE)
        }
        let send = unsafeBitCast(raw, to: (@convention(c) (UInt16, UnsafePointer<CChar>, Bool) -> Bool).self)
        func key(_ code: UInt16, _ chars: String, shift: Bool = false) {
            if !send(code, chars, shift) { finish("fail a key was not sent", EXIT_FAILURE) }
        }
        SecretFields.shared.sweep(["children": Self.ids.map { ["type": "secret_field", "id": $0] }])
        await pause(1500)
        guard secrets.count == 2 else { finish("fail the card's two fields are not on screen (\(secrets.count))", EXIT_FAILURE) }
        // A first control: a plain key reaches the field that has the keyboard, so the checks below
        // show where keys go and not that none arrives.
        _ = secrets[0].becomeFirstResponder()
        await pause()
        key(7, "x")
        await pause()
        print("control: after x, \(where_) holds the keyboard; draft=\(draft.count) chars; first secret field holds \(secrets[0].text?.count ?? -1) chars") // host-log(print): the test scene answers its runner on stdout
        if secrets[0].text != "x" { finish("fail a key typed into the secret field did not arrive: \(secrets[0].text ?? "nil")", EXIT_FAILURE) }
        print("ok a typed key reaches the secret field with the keyboard") // host-log(print): the test scene answers its runner on stdout

        // `ends`: Return ends editing by design (docs/design/secret-cards.md), so nothing holds the
        // keyboard after it; every other key leaves a card's field holding it. Either way the message
        // box must stay empty, and "nothing" is a pass only where it is the design.
        struct Press { var name: String; var code: UInt16; var chars: String; var shift = false; var ends = false }
        let presses = [
            Press(name: "Tab", code: 48, chars: "\t"),
            Press(name: "Tab", code: 48, chars: "\t"),
            Press(name: "Tab", code: 48, chars: "\t"),
            Press(name: "Shift+Tab", code: 48, chars: "\u{19}", shift: true),
            Press(name: "Shift+Tab", code: 48, chars: "\u{19}", shift: true),
            Press(name: "Shift+Tab", code: 48, chars: "\u{19}", shift: true),
            Press(name: "Return", code: 36, chars: "\r", ends: true),
            Press(name: "Return", code: 36, chars: "\r", ends: true),
            Press(name: "Down", code: 125, chars: "\u{F701}"),
            Press(name: "Down", code: 125, chars: "\u{F701}"),
            Press(name: "Down", code: 125, chars: "\u{F701}"),
            Press(name: "Up", code: 126, chars: "\u{F700}"),
            Press(name: "Up", code: 126, chars: "\u{F700}"),
            Press(name: "Up", code: 126, chars: "\u{F700}"),
        ]
        var failed = false
        for press in presses {
            if holder == nil || !secrets.contains(where: { $0 === holder }) { _ = secrets[0].becomeFirstResponder(); await pause(200) }
            key(press.code, press.chars, shift: press.shift)
            await pause(300)
            let landed = where_
            key(7, "y")
            await pause(200)
            let leaked = typed
            let held = press.ends ? holder == nil : secrets.contains { $0 === holder }
            let ok = held && leaked.isEmpty
            print("\(ok ? "ok" : "fail") after \(press.name): \(landed) holds the keyboard; message box has \(leaked.count) chars") // host-log(print): the test scene answers its runner on stdout
            if !ok { failed = true; draft = ""; editor?.text = "" }
        }

        // Whatever moves the first responder, as the system's focus engine does when a key it
        // handles moves focus: the message box cannot take it while a secret field has it.
        for field in 0..<2 {
            _ = secrets[field].becomeFirstResponder()
            await pause(200)
            _ = editor?.becomeFirstResponder()
            await pause(200)
            key(7, "y")
            await pause(200)
            let ok = typed.isEmpty && secrets.contains { $0 === holder }
            print("\(ok ? "ok" : "fail") the message box cannot take the keyboard from secret field \(field + 1): \(where_), \(typed.count) chars in it") // host-log(print): the test scene answers its runner on stdout
            if !ok { failed = true; draft = ""; editor?.text = "" }
        }

        // The card's own fields are one place: a touch on another secret field is the owner's too.
        _ = secrets[0].becomeFirstResponder()
        await pause(200)
        let other = secrets[1].convert(secrets[1].bounds, to: nil)
        _ = unsafeBitCast(dlsym(driver, "labClick"), to: (@convention(c) (Double, Double, Int) -> Bool).self)(other.midX, other.midY, 1)
        await pause(600)
        let moved = holder === secrets[1] && typed.isEmpty
        print("\(moved ? "ok" : "fail") a touch on the card's other secret field moves the keyboard there: \(where_)") // host-log(print): the test scene answers its runner on stdout
        if !moved { failed = true }

        // A touch on it is the owner's to make: the message box takes the keyboard, and what is typed
        // next goes there.
        _ = secrets[0].becomeFirstResponder()
        await pause(200)
        guard let box = editor, let click = dlsym(driver, "labClick") else { finish("fail the message box is not on screen", EXIT_FAILURE) }
        let tap = unsafeBitCast(click, to: (@convention(c) (Double, Double, Int) -> Bool).self)
        let frame = box.convert(box.bounds, to: nil)
        _ = tap(frame.midX, frame.midY, 1)
        await pause(600)
        key(7, "z")
        await pause(300)
        let taken = typed == "z" && holder === editor
        print("\(taken ? "ok" : "fail") a touch on the message box moves the keyboard there: \(where_), \(typed.count) chars in it") // host-log(print): the test scene answers its runner on stdout
        if !taken { failed = true }
        finish(failed ? "FAIL" : "pass", failed ? EXIT_FAILURE : EXIT_SUCCESS)
    }
}
#endif
