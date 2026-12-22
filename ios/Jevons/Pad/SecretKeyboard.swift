// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
import UIKit

/// The keyboard stays in a card's secret fields (docs/design/secret-cards.md), whatever moves it:
/// Tab, Shift+Tab, Return, the arrows, the system's focus engine on a Mac or an iPad with a
/// hardware keyboard. Android's rule is the same (PadViews.SecretEditText.focusSearch).
///
/// It is kept where the keyboard moves, not at the keys: a text field that takes the keyboard in
/// the same turn as a secret field gives it up, without the owner touching it, gives it back at
/// once. Only a touch the host saw (FieldCommands.ownerTouched) lets it go. A key the system
/// handles before any view sees it (Shift+Tab on a Mac) ends here as well, since it too must
/// end in a text field beginning to edit.
@MainActor
final class SecretKeyboard {
    static let shared = SecretKeyboard()
    private var started = false
    /// The secret field that gave up the keyboard in this turn of the run loop, if one did.
    private weak var departed: UIView?

    /// Idempotent; begins listening once a secret field is first on screen.
    func start() {
        guard !started else { return }
        started = true
        let center = NotificationCenter.default
        for (began, ended) in [(UITextField.textDidBeginEditingNotification, UITextField.textDidEndEditingNotification),
                               (UITextView.textDidBeginEditingNotification, UITextView.textDidEndEditingNotification)] {
            center.addObserver(forName: began, object: nil, queue: .main) { note in
                guard let view = note.object as? UIView else { return }
                MainActor.assumeIsolated { SecretKeyboard.shared.began(view) }
            }
            center.addObserver(forName: ended, object: nil, queue: .main) { note in
                guard let view = note.object as? UIView else { return }
                MainActor.assumeIsolated { SecretKeyboard.shared.ended(view) }
            }
        }
    }

    /// What a card's field says about itself to UIKit: its `tag`. SwiftUI does not reliably carry an
    /// accessibility identifier onto the UITextField it makes (the Mac lab found none), so
    /// `CardFieldMarker`, placed behind the field in ViewTree.secretField, sets this on the field it
    /// sits behind. The one place that sets it and the one that reads it (here), so an ordinary field
    /// that merely asks for no autofill is not taken for a card's.
    nonisolated static let marker = 0x5EC12E7

    /// A card's field, by its explicit marker; its id does not reach the UIKit view.
    func isSecret(_ view: UIView) -> Bool {
        (view as? UITextField)?.tag == Self.marker
    }

    private func ended(_ view: UIView) {
        guard isSecret(view) else { return }
        departed = view
        // Only for the turn in which another field may be taking the keyboard from it.
        DispatchQueue.main.async { [weak self, weak view] in
            if self?.departed === view { self?.departed = nil }
        }
    }

    private func began(_ view: UIView) {
        guard let secret = departed, !isSecret(view) else { return }
        departed = nil
        if FieldCommands.shared.consumeOwnerTouch() { return }
        view.resignFirstResponder()
        secret.becomeFirstResponder()
    }
}

/// Marks the UIKit text field a card's SwiftUI field makes (SecretKeyboard.marker). A background of
/// the field has the field's own frame, so the text field whose frame is this view's frame is that
/// field. A field is stamped only when its frame matches (a neighbour or an overlapping field under
/// this view's centre is not it), and the stamp is taken off again when this view goes, so a field
/// that outlives its card does not stay a secret one.
struct CardFieldMarker: UIViewRepresentable {
    func makeUIView(context: Context) -> Marker { Marker() }
    func updateUIView(_ view: Marker, context: Context) { view.mark() }
    static func dismantleUIView(_ view: Marker, coordinator: ()) { view.unmark() }

    final class Marker: UIView {
        /// How far, in points, a field's frame may differ from this view's and still be its own.
        private static let slack: CGFloat = 2
        private weak var marked: UITextField?

        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            isAccessibilityElement = false
        }
        required init?(coder: NSCoder) { fatalError("not from a nib") }
        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window == nil { unmark() } else { mark() }
        }
        override func layoutSubviews() { super.layoutSubviews(); mark() }

        func mark() {
            markNow()
            // SwiftUI may lay the field out after this view; look again once it has.
            DispatchQueue.main.async { [weak self] in self?.markNow() }
        }

        func unmark() {
            if let field = marked, field.tag == SecretKeyboard.marker { field.tag = 0 }
            marked = nil
        }

        private func markNow() {
            guard let window else { return unmark() }
            let mine = convert(bounds, to: window)
            var best: (field: UITextField, off: CGFloat)?
            func find(_ view: UIView) {
                if let field = view as? UITextField {
                    let frame = field.convert(field.bounds, to: window)
                    let off = max(abs(frame.minX - mine.minX), abs(frame.minY - mine.minY),
                                  abs(frame.maxX - mine.maxX), abs(frame.maxY - mine.maxY))
                    if off <= Self.slack, off < (best?.off ?? .infinity) { best = (field, off) }
                }
                for sub in view.subviews { find(sub) }
            }
            find(window)
            guard best?.field !== marked else { return }
            unmark()
            best?.field.tag = SecretKeyboard.marker
            marked = best?.field
        }
    }
}
