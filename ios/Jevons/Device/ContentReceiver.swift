// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import UIKit
import UniformTypeIdentifiers

/// Images pasted into a text field that takes them (a `text_field` node
/// with `accepts`, docs/pad-modules.md). SwiftUI's text field offers no
/// Paste when the clipboard holds only an image, and gives an app no hook
/// to add one. UIKit builds the edit menu by asking the responder chain
/// who can perform `paste:`, and the app delegate is its last link: when
/// the field in front takes images and the clipboard holds one, the
/// delegate answers, so the system's own Paste appears and lands here.
/// A paste the owner chose from that menu shows no "allow paste" prompt.
@MainActor
final class ContentReceiver {
    static let shared = ContentReceiver()

    /// The fields on screen that take images, by node id.
    private var fields: [String: Field] = [:]
    private struct Field {
        var maxPixels: CGFloat
        /// The field's `content_tag`: the module's name for what the field is for now (a conversation).
        var tag: String?
        var report: (String, Any?) -> Void
    }

    /// A text field that takes images is on screen.
    func register(_ id: String, maxPixels: CGFloat, tag: String?, report: @escaping (String, Any?) -> Void) {
        fields[id] = Field(maxPixels: maxPixels, tag: tag, report: report)
    }

    /// What a paste is reported as: the images (or why none), with the tag the field had when
    /// the paste was made. Encoding takes time, and it is the tag from before it that says
    /// where the images belong.
    nonisolated static func tagged(_ result: [String: Any], _ tag: String?) -> [String: Any] {
        guard let tag else { return result }
        var out = result
        out["tag"] = tag
        return out
    }

    nonisolated static func received(_ images: [[String: Any]], selected: Int, failure: String?) -> [String: Any] {
        let omitted = selected - images.count
        if omitted == 0 { return ["images": images] }
        let reason = failure ?? "the image could not be read"
        if images.isEmpty { return ["error": reason, "omitted": omitted] }
        return ["images": images, "failure": reason, "omitted": omitted]
    }

    func unregister(_ id: String) {
        fields[id] = nil
    }

    /// Whether Paste should be offered for an image: a field takes them
    /// and the clipboard holds one. Asking does not read the clipboard.
    var canPasteImages: Bool {
        !fields.isEmpty && UIPasteboard.general.hasImages
    }

    /// The clipboard's images go to the field as `"<id>.content"`,
    /// `{images = {media, ...}}`: a screenshot as PNG, anything else as
    /// JPEG, encoded again from pixels, so nothing else the file held
    /// (where a photo was taken) comes along.
    func pasteImages() {
        guard let (id, field) = fields.first.map({ ($0.key, $0.value) }) else { return }
        let board = UIPasteboard.general
        guard let images = board.images, !images.isEmpty else { return }
        let png = board.contains(pasteboardTypes: [UTType.png.identifier])
        let maxPixels = field.maxPixels
        let tag = field.tag
        Task { @MainActor in
            let result: [String: Any] = await Task.detached(priority: .userInitiated) {
                var media: [[String: Any]] = []
                var failure: String?
                for image in images {
                    do {
                        media.append(try Media.image(image, maxPixels: maxPixels, png: png, filename: png ? "pasted.png" : "pasted.jpg"))
                    } catch let e as MediaError {
                        failure = failure ?? e.code
                    } catch {
                        failure = failure ?? error.localizedDescription
                    }
                }
                return Self.received(media, selected: images.count, failure: failure)
            }.value
            field.report(id + ".content", Self.tagged(result, tag))
        }
    }
}
