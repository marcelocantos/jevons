// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreGraphics

/// What a drag on an `on_pan` scroll is, sample by sample, and what the host owes the module for
/// it. Pure, so the same decisions are tested without a screen (Android's PanScrollView.decide
/// makes the same ones).
struct PanTracker {
    enum Phase { case undecided, sideways, vertical }
    enum Report: Equatable { case began, moved, ended }

    /// A drag this far across for each point up or down is sideways.
    static let sidewaysRatio: CGFloat = 2
    /// A leftward drag further up or down than this many slops is the scroll's.
    static let verticalSlops: CGFloat = 3

    private(set) var phase = Phase.undecided
    /// A leftward drag that has passed the slop and may yet become sideways.
    private(set) var leaning = false
    /// How far left of where it went down the finger is, in points.
    private(set) var left: CGFloat = 0
    let slop: CGFloat

    init(slop: CGFloat) { self.slop = slop }

    /// Whether the scroll must not scroll: only once the drag is decided as the module's. A touch
    /// is never taken from the scroll before the decision, because on iOS it cannot be given back:
    /// a scroll view disabled mid-drag drops that drag, and enabling it again does not restart it
    /// for a finger already down. The cost is a few points of vertical drift before a sideways
    /// claim, bounded by verticalSlops.
    var holdsScroll: Bool { phase == .sideways }

    /// This sample of a drag (translation from where it went down). What to tell the module, if anything.
    mutating func drag(across: CGFloat, along: CGFloat) -> Report? {
        left = -across
        switch phase {
        case .sideways: return .moved
        case .vertical: return nil
        case .undecided: break
        }
        let ax = abs(across), ay = abs(along)
        if ax <= slop && ay <= slop { return nil }
        if across < 0 && ax > slop {
            if ax > Self.sidewaysRatio * ay {
                phase = .sideways
                return .began
            }
            if ay <= Self.verticalSlops * slop {
                leaning = true  // a finger rarely starts straight: wait for the next sample
                return nil
            }
        }
        phase = .vertical
        leaning = false
        return nil
    }

    /// The finger lifted, the touch was cancelled, or the view went away. `.ended` if the module was told it began.
    mutating func end() -> Report? {
        defer { phase = .undecided; leaning = false; left = 0 }
        return phase == .sideways ? .ended : nil
    }
}
