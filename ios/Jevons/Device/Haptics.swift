// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreHaptics
import UIKit

/// host.haptic(kind, at?). An iPad has no haptic engine of its own; from
/// iOS 17.5 an Apple Pencil Pro plays feedback that is attached to a view
/// at the point the module names, and an iPhone plays it itself.
@MainActor
enum Haptics {
    enum Kind: String, CaseIterable {
        case selection, light, medium, heavy, success, warning, error, alignment
        case pathComplete = "path_complete"
    }

    /// True when something on this device can play feedback.
    static var isAvailable: Bool {
        if CHHapticEngine.capabilitiesForHardware().supportsHaptics { return true }
        if #available(iOS 17.5, *) { return true } // Apple Pencil Pro
        return false
    }

    /// Generators are released once they play; the last one is kept so
    /// it lives long enough to.
    private static var playing: UIFeedbackGenerator?

    /// Plays kind at a point in view (its centre without one). An unknown
    /// kind does nothing.
    static func play(_ name: String, at point: CGPoint?, in view: UIView?) {
        guard let kind = Kind(rawValue: name) else { return }
        if #available(iOS 17.5, *), let view {
            let at = point ?? CGPoint(x: view.bounds.midX, y: view.bounds.midY)
            switch kind {
            case .selection:
                let g = UISelectionFeedbackGenerator(view: view)
                g.selectionChanged(at: at)
                playing = g
            case .light, .medium, .heavy:
                let g = UIImpactFeedbackGenerator(style: impactStyle(kind), view: view)
                g.impactOccurred(at: at)
                playing = g
            case .success, .warning, .error:
                let g = UINotificationFeedbackGenerator(view: view)
                g.notificationOccurred(notificationType(kind), at: at)
                playing = g
            case .alignment:
                let g = UICanvasFeedbackGenerator(view: view)
                g.alignmentOccurred(at: at)
                playing = g
            case .pathComplete:
                let g = UICanvasFeedbackGenerator(view: view)
                g.pathCompleted(at: at)
                playing = g
            }
            return
        }
        playUnplaced(kind)
    }

    /// Before iOS 17.5: no location, and no canvas feedback (a light impact instead).
    private static func playUnplaced(_ kind: Kind) {
        switch kind {
        case .selection:
            let g = UISelectionFeedbackGenerator()
            g.selectionChanged()
            playing = g
        case .light, .medium, .heavy, .alignment, .pathComplete:
            let g = UIImpactFeedbackGenerator(style: impactStyle(kind))
            g.impactOccurred()
            playing = g
        case .success, .warning, .error:
            let g = UINotificationFeedbackGenerator()
            g.notificationOccurred(notificationType(kind))
            playing = g
        }
    }

    static func impactStyle(_ kind: Kind) -> UIImpactFeedbackGenerator.FeedbackStyle {
        switch kind {
        case .medium: return .medium
        case .heavy: return .heavy
        default: return .light
        }
    }

    static func notificationType(_ kind: Kind) -> UINotificationFeedbackGenerator.FeedbackType {
        switch kind {
        case .warning: return .warning
        case .error: return .error
        default: return .success
        }
    }
}
