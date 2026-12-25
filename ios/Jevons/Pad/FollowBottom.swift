// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// Where a transcript goes when anything changes, and where its reader
/// stands: the same rule as Android's EndFollower (PadViews.settleTarget).
///
/// The end, for following, is where the newest message is at the bottom of
/// the view, or where that message's top is at the top of the view when it is
/// taller than the view: its top never goes off the top. Whoever is at the
/// end stays there, whatever changes. Being there is kept, not worked out
/// from the last distance or a time since the last scroll: only the owner's
/// own scrolling leaves it, so a slow frame or two changes at once cannot.
/// Movement is the owner's when nothing changed size and it does not go
/// towards a scroll that was asked for and has yet to land. One they have
/// scrolled away in to read is never moved. Pure, so it is tested without a
/// screen.
struct FollowBottom {
    /// How near the end counts as being at it, in points.
    static let within: CGFloat = 24
    /// How much of the content may be below the view with its bottom still
    /// counted as in view: no more than the blank room after the last row.
    static let shownWithin: CGFloat = 10

    enum Stand {
        /// At the end: what comes next is followed.
        case end
        /// At the bottom of a newest message taller than the view, read past
        /// its top: followed too.
        case bottom
        /// Part way down that message, reading it.
        case within
        /// Scrolled up, above the end.
        case away
    }
    /// The newest message: its row's id and its top in the content, and
    /// whether it is followed even from part way down the one before it (the
    /// owner's own is).
    struct Newest: Equatable {
        var id: String
        var top: CGFloat
        var pulls = false
    }

    private(set) var stand = Stand.end
    /// Whether what comes next is followed, by the last measurement.
    var following: Bool { stand == .end || stand == .bottom }
    /// Whether the content's bottom is in view, or will be once the scroll
    /// that was asked for lands.
    var bottomShown: Bool { bottom - (asked ?? top) < Self.shownWithin }
    private var height: CGFloat = 0
    private var room: CGFloat = 0
    private var top: CGFloat = 0
    private var bottom: CGFloat = 0
    private var newest: String?
    /// Where the scroll that was asked for goes, until it lands; and whether
    /// it is one that eases there by itself.
    private var asked: CGFloat?
    private var easing = false

    /// The end, as an offset. gap is the blank room kept above the newest message.
    static func end(contentHeight: CGFloat, viewport: CGFloat, newestTop: CGFloat?, gap: CGFloat) -> CGFloat {
        let bottom = max(0, contentHeight - viewport)
        guard let newestTop else { return bottom }
        return max(0, min(bottom, newestTop - gap))
    }

    static func stand(at y: CGFloat, end: CGFloat, bottom: CGFloat) -> Stand {
        let toEnd = abs(y - end), toBottom = max(0, bottom - y)
        if min(toEnd, toBottom) < within { return end == bottom || toEnd <= toBottom ? .end : .bottom }
        return y > end ? .within : .away
    }

    /// The module put the reader at a place of its choosing (`place`): they
    /// are away from the end, as if they had scrolled there, until their own
    /// scrolling or a measurement says otherwise.
    mutating func leave() {
        stand = .away
        asked = nil
        easing = false
    }

    /// The owner asked for the bottom of the content, and the host eases there.
    mutating func easeToBottom() {
        stand = .bottom
        asked = bottom
        easing = true
    }

    /// The content's height, how far it is scrolled, the viewport's height
    /// and the newest message were measured. Returns the offset to scroll to
    /// now, or nil to leave it.
    mutating func update(contentHeight: CGFloat, scrollY now: CGFloat, viewport: CGFloat, newest row: Newest? = nil, gap: CGFloat = 0) -> CGFloat? {
        let arrived = row?.id != newest
        let changed = abs(contentHeight - height) > 0.5 || abs(viewport - room) > 0.5 || arrived
        let end = Self.end(contentHeight: contentHeight, viewport: viewport, newestTop: row?.top, gap: gap)
        let was = top
        bottom = max(0, contentHeight - viewport)
        height = contentHeight
        room = viewport
        top = now
        newest = row?.id
        if changed {
            if arrived, stand == .bottom || (stand == .within && row?.pulls == true) { stand = .end }
            // (A message that has come to fit has one end.)
            if stand == .bottom, end == bottom { stand = .end }
            easing = false
            asked = nil
        } else if let target = asked {
            if abs(now - target) <= 1 {
                asked = nil
                easing = false
            } else if abs(now - was) > 0.5, abs(now - target) > abs(was - target) + 0.5 {
                asked = nil
                easing = false
                stand = Self.stand(at: now, end: end, bottom: bottom)
            }
        } else if abs(now - was) > 0.5 {
            stand = Self.stand(at: now, end: end, bottom: bottom)
        }
        guard following, changed || asked != nil, !easing else { return nil }
        let target = stand == .bottom ? bottom : end
        guard abs(now - target) > 1 else {
            asked = nil
            return nil
        }
        asked = target
        return target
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

    /// The row being read and how far its top is below the viewport's top,
    /// or nil at the end (or before anything was measured).
    var reading: (id: String, offset: CGFloat)? { id.map { ($0, offset) } }

    /// Puts the reader at a row of the module's choosing (`place`): its top
    /// `offset` below the viewport's top (negative: part way down it). The
    /// next update returns the scroll that puts it there, and holds it as it
    /// holds any row being read. Only for a reader away from the end
    /// (FollowBottom.leave).
    mutating func place(id row: String, offset below: CGFloat) {
        id = row
        offset = below
        owed = 1
    }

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
