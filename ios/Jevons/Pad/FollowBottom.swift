// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// When a transcript goes to its end: whenever the end has moved away (a
/// message, the keyboard, a line above the composer) and the owner was at
/// it. Being at the end is kept, not worked out from the last distance or a
/// time since the last scroll: only the owner's own scrolling leaves it, so
/// a slow frame or two changes at once cannot. One they have scrolled up in
/// to read is never moved. The same rule as Android's EndFollower. Pure, so
/// it is tested without a screen.
struct FollowBottom {
    /// How near the end counts as being at it, in points.
    static let within: CGFloat = 24

    private var atEnd = true
    /// Whether the owner is at the end, by the last measurement.
    var following: Bool { atEnd }
    private var height: CGFloat = 0
    private var room: CGFloat = 0
    private var top: CGFloat = 0

    /// The content's height, how far its end is below the viewport's bottom
    /// and the viewport's height were measured. Returns whether the view is
    /// to scroll to the end now.
    mutating func update(contentHeight: CGFloat, distanceToEnd: CGFloat, viewport: CGFloat) -> Bool {
        let away = contentHeight > height + 0.5 || viewport < room - 0.5
        // Content arriving and a shorter viewport leave the viewport's top
        // where it is in the content; shorter content and a taller viewport
        // can push it up. Anything else that takes it up is the owner.
        let pushed = contentHeight < height - 0.5 || viewport > room + 0.5
        let now = contentHeight - distanceToEnd - viewport
        if distanceToEnd < Self.within {
            atEnd = true
        } else if now < top - 0.5 && !pushed {
            atEnd = false
        }
        height = contentHeight
        room = viewport
        top = now
        return atEnd && (away || distanceToEnd >= Self.within)
    }
}

/// What a reader who has scrolled away from the end is reading, and where it
/// stays: the row at the top of their view keeps its place on screen through
/// any change to the transcript (a message arriving, rows above it growing,
/// folding or going, the keyboard). It is known by the row's id, never by an
/// offset from either end: the same rule as Android's settleTarget. Pure, so
/// it is tested without a screen.
struct ReaderAnchor {
    /// A row of the transcript: its id, and its top and height in the content.
    struct Row: Equatable {
        var id: String
        var top: CGFloat
        var height: CGFloat
    }
    /// Where to scroll: the row, and the anchor (a fraction of the row's
    /// height and of the viewport's, as ScrollViewProxy.scrollTo takes it)
    /// that puts the row back where it was.
    struct Move: Equatable {
        var id: String
        var anchor: CGFloat
    }

    /// The row being read and how far its top is below the viewport's top.
    private var id: String?
    private var offset: CGFloat = 0
    private var rows: [Row] = []
    private var height: CGFloat = 0
    private var room: CGFloat = 0
    /// Measurements a scroll asked for may still take to land.
    private var owed = 0
    static let landsWithin = 4

    /// The rows, the content's height, how far the content is scrolled and
    /// the viewport's height were measured; atEnd is whether the reader is at
    /// the end (FollowBottom), where nothing is held. Returns the scroll that
    /// puts what they were reading back, or nil when it is where it was.
    mutating func update(rows now: [Row], contentHeight: CGFloat, scrollY: CGFloat, viewport: CGFloat, atEnd: Bool) -> Move? {
        let changed = abs(contentHeight - height) > 0.5 || abs(viewport - room) > 0.5 || now != rows
        rows = now
        height = contentHeight
        room = viewport
        if atEnd {
            id = nil
            owed = 0
            return nil
        }
        if let id, changed || owed > 0, let row = now.first(where: { $0.id == id }) {
            let end = max(0, contentHeight - viewport)
            let want = max(0, min(row.top - offset, end))
            if abs(want - scrollY) <= 1 {
                owed = 0
            } else if changed || owed == 1 {
                // (Asked again when the last one has had its time and did not land.)
                owed = Self.landsWithin
                let span = viewport - row.height
                guard abs(span) >= 1 else { return nil }
                return Move(id: id, anchor: (row.top - want) / span)
            } else {
                owed -= 1
            }
            return nil
        }
        // Nothing changed, so any movement is the reader's own: the row they
        // are reading now. The first row wholly in view, else the one that
        // fills it, else the first one still showing.
        owed = 0
        let whole = now.first { $0.top >= scrollY - 0.5 && $0.top + $0.height <= scrollY + viewport + 0.5 }
        let filling = now.first { $0.top <= scrollY && $0.top + $0.height >= scrollY + viewport }
        let row = whole ?? filling ?? now.first { $0.top + $0.height > scrollY }
        id = row?.id
        offset = (row?.top ?? 0) - scrollY
        return nil
    }
}
