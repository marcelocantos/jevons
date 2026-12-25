// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Which link, if any, is under a point of a text the module drew as
// Markdown. SwiftUI's Text has no long press on one of its links, so the
// words are laid out again (same words, fonts and width) and the point is
// matched against where each link's glyphs fall. AppKit here is only for the
// host's own unit test of the same code (tests/LinkHit).
import Foundation
#if canImport(UIKit)
import UIKit
typealias LinkFont = UIFont
#else
import AppKit
typealias LinkFont = NSFont
#endif

enum LinkHit {
    private static let key = NSAttributedString.Key("jevonsLink")
    /// A finger is not a pixel: how far outside a link's words still counts.
    static let slop: CGFloat = 8

    static func url(in styled: AttributedString, font: LinkFont, width: CGFloat, at point: CGPoint) -> URL? {
        let words = NSMutableAttributedString()
        for run in styled.runs {
            var attributes: [NSAttributedString.Key: Any] = [.font: face(font, run.inlinePresentationIntent)]
            if let link = run.link { attributes[key] = link }
            words.append(NSAttributedString(string: String(styled[run.range].characters), attributes: attributes))
        }
        guard words.length > 0, width > 0 else { return nil }
        let storage = NSTextStorage(attributedString: words)
        let layout = NSLayoutManager()
        let container = NSTextContainer(size: CGSize(width: width, height: .greatestFiniteMagnitude))
        container.lineFragmentPadding = 0
        layout.addTextContainer(container)
        storage.addLayoutManager(layout)
        layout.ensureLayout(for: container)
        var best: (url: URL, away: CGFloat)?
        words.enumerateAttribute(key, in: NSRange(location: 0, length: words.length)) { value, range, _ in
            guard let url = value as? URL else { return }
            let glyphs = layout.glyphRange(forCharacterRange: range, actualCharacterRange: nil)
            layout.enumerateEnclosingRects(forGlyphRange: glyphs, withinSelectedGlyphRange: NSRange(location: NSNotFound, length: 0),
                                           in: container) { rect, _ in
                let dx = max(rect.minX - point.x, 0, point.x - rect.maxX)
                let dy = max(rect.minY - point.y, 0, point.y - rect.maxY)
                let away = max(dx, dy)
                if away <= slop, away < (best?.away ?? .greatestFiniteMagnitude) { best = (url, away) }
            }
        }
        return best?.url
    }

    private static func face(_ base: LinkFont, _ intent: InlinePresentationIntent?) -> LinkFont {
        guard let intent else { return base }
        if intent.contains(.code) {
            return LinkFont.monospacedSystemFont(ofSize: base.pointSize, weight: .regular)
        }
        if intent.contains(.stronglyEmphasized) {
            return LinkFont.systemFont(ofSize: base.pointSize, weight: .bold)
        }
        return base
    }
}
