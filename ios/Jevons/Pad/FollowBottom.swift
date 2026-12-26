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
    /// SwiftUI can track the moving bottom (including keyboard insets) only
    /// when that is the position we are following.
    var adjustsToContentBottom: Bool { stand == .bottom || (stand == .end && end == bottom) }
    /// Whether the content's bottom is in view, or will be once the scroll
    /// that was asked for lands.
    var bottomShown: Bool { bottom - (asked ?? top) < Self.shownWithin }
    private var height: CGFloat = 0
    private var room: CGFloat = 0
    private var top: CGFloat = 0
    private var bottom: CGFloat = 0
    private var end: CGFloat = 0
    private var newest: String?
    /// Where the scroll that was asked for goes, until it lands; and whether
    /// it is one that eases there by itself.
    private var asked: CGFloat?
    private var easing = false
    /// How far short of the end (or past it) a reader who counts as at it
    /// stands. Until the conversation itself changes they stay short of it
    /// by as much: the view alone resizing (the keyboard, the strip of
    /// topics) does not take them down to it.
    private var short: CGFloat = 0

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
        let resized = abs(viewport - room) > 0.5
        let nextEnd = Self.end(contentHeight: contentHeight, viewport: viewport, newestTop: row?.top, gap: gap)
        let endMoved = abs(nextEnd - end) > 0.5
        let said = abs(contentHeight - height) > 0.5 || arrived || (endMoved && !resized)
        let changed = said || resized
        let was = top
        end = nextEnd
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
            } else if Self.movedAway(from: target, was: was, now: now) {
                asked = nil
                easing = false
                stand = Self.stand(at: now, end: end, bottom: bottom)
            }
        } else if abs(now - was) > 0.5 {
            stand = Self.stand(at: now, end: end, bottom: bottom)
        }
        guard following, !easing else { return nil }
        let exact = stand == .bottom ? bottom : end
        if said {
            short = 0
        } else if !changed, asked == nil {
            short = exact - now
        }
        guard changed || asked != nil else { return nil }
        let target = max(0, min(exact - short, bottom))
        guard abs(now - target) > 1 else {
            asked = nil
            return nil
        }
        asked = target
        return target
    }

    fileprivate static func movedAway(from target: CGFloat, was: CGFloat, now: CGFloat) -> Bool {
        abs(now - target) > abs(was - target) + 0.5
    }
}

/// What a reader who has scrolled away from the end is reading, and where it
/// stays: the row at the top of their view keeps its place on screen through
/// any change to the transcript (a message arriving, rows above it growing,
/// folding or going, the keyboard). A nearby row can take over if that one
/// disappears. A new conversation and the reader's own scrolling start a
/// new anchor. Pure, so it is tested without a screen.
struct ReaderAnchor {
    /// A row of the transcript: its id, and its top and height in the content.
    struct Row: Equatable {
        var id: String
        var top: CGFloat
        var height: CGFloat
    }
    /// Where to scroll: the row, and the anchor (a fraction of the row's
    /// height and of the viewport's, as ScrollViewProxy.scrollTo takes it)
    /// that puts the row back where it was. A nil id targets the end marker.
    struct Move: Equatable {
        var id: String?
        var anchor: CGFloat

        static func to(_ target: CGFloat, through row: Row, rows: [Row],
                       contentHeight: CGFloat, viewport: CGFloat) -> Move {
            let span = viewport - row.height
            if abs(span) >= 1 { return Move(id: row.id, anchor: (row.top - target) / span) }

            // An equally tall row cannot express an offset. Prefer a target
            // with a small anchor fraction so a viewport measurement error
            // moves the scroll by as little as possible.
            let marker = ReaderAnchor.endMarkerHeight
            var best = Move(id: nil, anchor: viewport > marker
                ? (contentHeight - marker - target) / (viewport - marker) : 1)
            for other in rows {
                let span = viewport - other.height
                guard abs(span) >= 1 else { continue }
                let fraction = (other.top - target) / span
                if abs(fraction) < abs(best.anchor) {
                    best = Move(id: other.id, anchor: fraction)
                }
            }
            return best
        }
    }
    static let endMarkerHeight: CGFloat = 1

    /// The row being read and its signed offset from the viewport's top.
    private var id: String?
    private var offset: CGFloat = 0
    private var rows: [Row] = []
    private var height: CGFloat = 0
    private var room: CGFloat = 0
    private var top: CGFloat = 0
    private var conversation: String?
    private var asked: CGFloat?
    /// Measurements a scroll asked for may still take to land.
    private var owed = 0
    static let landsWithin = 4

    /// How far down the screen a viewport's top edge was pushed by what is
    /// above it (the strip of topics growing a line, a notice): its top moved
    /// and its bottom did not. 0 when the whole view moved or was resized from
    /// below. The same rule as Android's PadViews.topPushed.
    static func topPushed(from oldTop: CGFloat, _ oldBottom: CGFloat, to newTop: CGFloat, _ newBottom: CGFloat) -> CGFloat {
        abs(oldBottom - newBottom) <= 0.5 ? newTop - oldTop : 0
    }

    /// The viewport's top edge was pushed down this far: the row being read
    /// keeps its place on the screen, so it is that much nearer the top.
    mutating func pushed(_ by: CGFloat) {
        if id != nil { offset -= by }
    }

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
        asked = nil
        owed = 1
    }

    /// Drop the old layout before taking a measurement or a place request
    /// for a different conversation in the same scroll view.
    mutating func useConversation(_ next: String?) {
        guard conversation != next else { return }
        self = ReaderAnchor(conversation: next)
    }

    init() {}

    private init(conversation: String?) {
        self.conversation = conversation
    }

    /// The rows, the content's height, how far the content is scrolled and
    /// the viewport's height were measured; atEnd is whether the reader is at
    /// the end (FollowBottom), where nothing is held. Returns the scroll that
    /// puts what they were reading back, or nil when it is where it was.
    mutating func update(rows now: [Row], contentHeight: CGFloat, scrollY: CGFloat, viewport: CGFloat, atEnd: Bool,
                         replaceRemovedRow: Bool = true) -> Move? {
        let changed = abs(contentHeight - height) > 0.5 || abs(viewport - room) > 0.5 || now != rows
        defer {
            rows = now
            height = contentHeight
            room = viewport
            top = scrollY
        }
        if !changed, let asked, FollowBottom.movedAway(from: asked, was: top, now: scrollY) {
            id = nil
            self.asked = nil
            owed = 0
        }
        if atEnd {
            id = nil
            asked = nil
            owed = 0
            return nil
        }
        if replaceRemovedRow, changed, let id, !now.contains(where: { $0.id == id }),
           let held = rows.first(where: { $0.id == id }) {
            // Find a survivor near the previous viewport. At the same distance
            // from the removed row prefer the next row in reading order.
            let survivors = Set(now.map(\.id))
            let near = FollowBottom.within
            let closest = rows.filter {
                $0.top + $0.height >= top - near && $0.top <= top + room + near && survivors.contains($0.id)
            }.min { a, b in
                func distance(_ row: Row) -> CGFloat {
                    max(held.top - row.top - row.height, row.top - held.top - held.height, 0)
                }
                let aDistance = distance(a), bDistance = distance(b)
                return aDistance == bDistance ? a.top > b.top : aDistance < bDistance
            }
            if let closest {
                self.id = closest.id
                offset += closest.top - held.top
            }
        }
        if let id, changed || owed > 0, let row = now.first(where: { $0.id == id }) {
            let end = max(0, contentHeight - viewport)
            let want = max(0, min(row.top - offset, end))
            if abs(want - scrollY) <= 1 {
                asked = nil
                owed = 0
            } else if changed || owed == 1 {
                asked = want
                owed = Self.landsWithin
                return Move.to(want, through: row, rows: now, contentHeight: contentHeight, viewport: viewport)
            } else {
                owed -= 1
            }
            return nil
        }
        // Adopt the first row wholly in view, else the one that fills it,
        // else the first one still showing.
        asked = nil
        owed = 0
        let whole = now.first { $0.top >= scrollY - 0.5 && $0.top + $0.height <= scrollY + viewport + 0.5 }
        let filling = now.first { $0.top <= scrollY && $0.top + $0.height >= scrollY + viewport }
        let row = whole ?? filling ?? now.first { $0.top + $0.height > scrollY }
        id = row?.id
        offset = (row?.top ?? 0) - scrollY
        return nil
    }
}
