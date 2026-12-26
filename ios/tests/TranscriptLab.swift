// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#if targetEnvironment(simulator) && JEVONS_SIM_LAB
import SwiftUI
import UIKit

/// The assistant bar's only input to this fixture is 44 points of room
/// below the transcript. Leave focus, the topic strip and the real keyboard
/// alone so the measured scroll sees just that change.
@MainActor
struct SimLabAssistantInset: ViewModifier {
    let isTranscript: Bool
    @ObservedObject private var probe = SimLabTranscript.probe

    init(isTranscript: Bool) { self.isTranscript = isTranscript }

    func body(content: Content) -> some View {
        content
            .padding(.bottom, isTranscript ? probe.assistantInset : 0)
            .animation(.easeInOut(duration: 0.25), value: probe.assistantInset)
    }
}

/// The scroll view that was actually drawn, sampled in the simulator only.
@MainActor
final class SimLabTranscript: NSObject, ObservableObject {
    static let probe = SimLabTranscript()
    private var link: CADisplayLink?
    private weak var transcript: UIScrollView?
    private var frames: FileHandle?
    private var commands: FileHandle?
    private var changes: DispatchSourceFileSystemObject?
    private var expected = ""
    private var expectation = 0
    private var shown = 0
    private var absent = false
    private var inTranscript = false
    @Published private(set) var assistantInset: CGFloat = 0

    static func start() {
        guard let commandsPath = ProcessInfo.processInfo.environment["LAB_SCROLL_COMMANDS"], probe.link == nil,
              let caches = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else { return }
        guard let commands = FileHandle(forReadingAtPath: commandsPath) else {
            HostLog.e("lab", "Could not open the transcript journey's commands")
            return
        }
        let path = caches.appendingPathComponent("transcript-frames")
        guard FileManager.default.createFile(atPath: path.path, contents: nil),
              let frames = try? FileHandle(forWritingTo: path) else {
            HostLog.e("lab", "Could not open the transcript frame sample")
            return
        }
        probe.frames = frames
        probe.commands = commands
        let changes = DispatchSource.makeFileSystemObjectSource(
            fileDescriptor: commands.fileDescriptor, eventMask: [.write, .extend], queue: .main)
        changes.setEventHandler { probe.receiveCommands() }
        probe.changes = changes
        changes.activate()
        let link = CADisplayLink(target: probe, selector: #selector(sample))
        probe.link = link
        link.add(to: .main, forMode: .common)
    }

    private struct Command: Decodable {
        let name: String
        let value: String
        let token: Int?
        let transcript: Bool?
    }

    private func receiveCommands() {
        guard let commands, let data = try? commands.readToEnd() else { return }
        for line in data.split(separator: 10) {
            guard let command = try? JSONDecoder().decode(Command.self, from: Data(line)) else {
                HostLog.e("lab", "Could not read a transcript journey command")
                continue
            }
            perform(command)
        }
    }

    /// Drive the same focus, draft and send actions as the composer.
    private func perform(_ command: Command) {
        let runtime = SceneModel.shared.runtime
        switch command.name {
        case "type":
            _ = FieldCommands.shared.run("chat.draft", ["command": "focus"])
            runtime.action("chat.draft", command.value)
        case "blur":
            _ = FieldCommands.shared.run("chat.draft", ["command": "blur"])
        case "assistant-inset":
            guard let points = Double(command.value), points.isFinite, points >= 0 else { return }
            assistantInset = CGFloat(points)
        case "send":
            runtime.action("chat.send", nil)
        case "dismiss-card":
            runtime.action("topics.card.dismiss", nil)
        case "read", "bottom":
            if let scroll = transcript {
                let y = command.name == "bottom"
                    ? scroll.contentSize.height - scroll.bounds.height + scroll.adjustedContentInset.bottom
                    : scroll.contentOffset.y + CGFloat(Double(command.value) ?? -240)
                scroll.setContentOffset(CGPoint(x: scroll.contentOffset.x, y: y), animated: false)
            }
        case "expect", "gone":
            expected = command.value
            absent = command.name == "gone"
            expectation = command.token ?? 0
            inTranscript = command.transcript == true
        default:
            break
        }
    }

    private func has(_ value: Any) -> Bool {
        if let node = value as? [String: Any] {
            for (key, child) in node {
                if (key == "text" || key == "label" || key == "id"),
                   let words = child as? String, words.contains(expected) { return true }
                if has(child) { return true }
            }
        } else if let list = value as? [Any] {
            return list.contains(where: has)
        }
        return false
    }

    private func transcriptNode(_ value: Any) -> [String: Any]? {
        if let node = value as? [String: Any] {
            if node["id"] as? String == "chatTranscript" { return node }
            return node.values.lazy.compactMap(transcriptNode).first
        }
        return (value as? [Any])?.lazy.compactMap(transcriptNode).first
    }

    private func longestScroll(in view: UIView) -> UIScrollView? {
        guard !view.isHidden, view.alpha > 0 else { return nil }
        var best = view is UITextView ? nil : view as? UIScrollView
        for child in view.subviews {
            if let scroll = longestScroll(in: child), scroll.contentSize.height > (best?.contentSize.height ?? 0) {
                best = scroll
            }
        }
        return best
    }

    @objc private func sample() {
        if transcript?.window == nil, let window = Presenter.activeScene?.windows.first(where: \.isKeyWindow) {
            transcript = longestScroll(in: window)
        }
        guard let scroll = transcript, scroll.contentSize.height > scroll.bounds.height else {
            transcript = nil
            return
        }
        // Pair the offset with the viewport from the same animation frame.
        let layer = scroll.layer.presentation() ?? scroll.layer
        let y = layer.bounds.minY
        let frame = layer.convert(layer.bounds, to: nil)
        // The root is reused across updates. Check for the expected text while
        // the runner is waiting for it, then watch the motion of the actual scroll view.
        if !expected.isEmpty {
            let root = SceneModel.shared.runtime.chrome.tree.root
            if let root, let scope = inTranscript ? transcriptNode(root.m) : root.m, has(scope) != absent {
                shown = expectation
                expected = ""
            }
        }
        let sample = "\(Date().timeIntervalSince1970) \(y) \(scroll.contentSize.height) \(frame.minY) \(frame.height) \(shown)\n"
        frames?.write(Data(sample.utf8))
    }
}
#endif
