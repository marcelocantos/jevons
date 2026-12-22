// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

/// A transcript as the host measures it: a scroll to the end lands at the
/// next measurement, or `late` measurements after that, and where the end
/// was when it was asked for.
struct Screen {
    var follow = FollowBottom()
    var content: CGFloat = 1000, room: CGFloat = 500, top: CGFloat = 500
    var late = 0
    private var owed: (left: Int, top: CGFloat)?
    init() { settle() }
    var distance: CGFloat { content - top - room }
    mutating func measure() {
        if let scroll = owed {
            owed = scroll.left > 0 ? (scroll.left - 1, scroll.top) : nil
            if scroll.left == 0 { top = scroll.top }
        }
        top = max(0, min(top, content - room))
        if follow.update(contentHeight: content, distanceToEnd: distance, viewport: room), owed == nil { owed = (late, content - room) }
    }
    mutating func settle() { for _ in 0..<(2 * late + 4) { measure() } }
    mutating func change(_ edit: (inout Screen) -> Void) { edit(&self); settle() }
}

for late in 0...3 {
    var screen = Screen()
    screen.late = late
    func end(_ what: String) { check("\(what) (\(late) late)", screen.distance == 0) }
    screen.change { $0.content += 80 }
    end("a message arriving at the end is followed")
    screen.change { $0.room -= 45 }
    end("a line above the composer leaves the end in view")
    screen.change { $0.content += 80 }
    end("a message arriving under that line is in view")
    screen.change { $0.room += 45 }
    screen.change { $0.content += 80 }
    end("and one arriving once the line has gone")
    screen.room -= 45
    screen.measure()
    screen.change { $0.content += 80 }
    end("a message arriving in the frame after the line is in view")
    screen.content += 80
    screen.measure()
    screen.change { $0.content += 80 }
    end("two messages before the first scroll has landed are in view")
    screen.change { $0.content += 18 }
    end("a line added to the newest message is in view")
    screen.change { $0.room -= 18 }
    end("so is the end when the field grows by a line")
    screen.content += 80
    screen.measure()
    screen.room += 45
    screen.top -= 45 // (the system holds the bottom edge as the line goes)
    screen.measure()
    screen.change { $0.content += 80 }
    end("a message arriving as the line goes, before a scroll has landed, is in view")
    for _ in 0..<10 { screen.room -= 30; screen.measure() }
    screen.settle()
    end("the keyboard coming up in steps leaves the end in view")
    for _ in 0..<10 { screen.room += 30; screen.measure() }
    screen.change { $0.content += 80 }
    end("a message arriving as the keyboard goes is in view")

    // The owner scrolls up, at once or a little at a time.
    for step in [200, 10] as [CGFloat] {
        screen.change { $0.top = $0.content - $0.room }
        for _ in 0..<Int(200 / step) { screen.top -= step; screen.measure() }
        let reading = screen.top
        screen.change { $0.content += 80 }
        screen.change { $0.room -= 45 }
        check("a reader who has scrolled up by \(step) at a time is not moved (\(late) late)", screen.top == reading)
        screen.change { $0.room += 45 }
        screen.change { $0.top = $0.content - $0.room }
        screen.change { $0.content += 80 }
        end("back at the end, the next message is followed")
    }
}

// A reader who has scrolled away: the row they are reading keeps its place
// through every kind of change (ReaderAnchor), as on Android
// (TranscriptAnchorTest). The model applies a scroll as SwiftUI does: the
// row's anchor point is put on the viewport's.
struct Reading {
    var anchor = ReaderAnchor()
    var follow = FollowBottom()
    var ids: [String] = []
    var heights: [CGFloat] = []
    var room: CGFloat = 600
    var top: CGFloat = 0
    var late = 0
    static let gap: CGFloat = 10
    private var owed: (left: Int, move: ReaderAnchor.Move)?

    init(_ hs: [CGFloat]) {
        for (i, h) in hs.enumerated() { ids.append("m\(i)"); heights.append(h) }
        top = content - room
        settle()
    }
    var rows: [ReaderAnchor.Row] {
        var y: CGFloat = 0
        var out: [ReaderAnchor.Row] = []
        for (i, h) in heights.enumerated() {
            out.append(.init(id: ids[i], top: y, height: h))
            y += h + Self.gap
        }
        return out
    }
    var content: CGFloat { heights.reduce(0, +) + Self.gap * CGFloat(max(0, heights.count - 1)) }
    func onScreen(_ id: String) -> CGFloat? { rows.first { $0.id == id }.map { $0.top - top } }
    mutating func measure() {
        if let scroll = owed {
            owed = scroll.left > 0 ? (scroll.left - 1, scroll.move) : nil
            if scroll.left == 0, let row = rows.first(where: { $0.id == scroll.move.id }) {
                top = row.top + scroll.move.anchor * (row.height - room)
            }
        }
        top = max(0, min(top, content - room))
        let toEnd = follow.update(contentHeight: content, distanceToEnd: content - top - room, viewport: room)
        if toEnd { top = content - room }
        if let move = anchor.update(rows: rows, contentHeight: content, scrollY: top, viewport: room, atEnd: follow.following || toEnd), owed == nil {
            owed = (late, move)
        }
    }
    mutating func settle() { for _ in 0..<(2 * late + 6) { measure() } }
    /// A change to the transcript or its room. The system keeps the view's
    /// distance from the end through it (defaultScrollAnchor(.bottom)), which
    /// is what moved what was being read.
    mutating func change(_ edit: (inout Reading) -> Void) {
        let toEnd = content - top - room
        edit(&self)
        top = content - room - toEnd
        settle()
    }
    /// The reader drags the content down by this much, a little at a time.
    mutating func scrollUp(_ by: CGFloat) {
        for _ in 0..<Int(by / 20) { top -= 20; measure() }
        settle()
    }
}

for late in 0...2 {
    // Replies taller and shorter than the view, as a conversation has.
    var screen = Reading([300, 900, 120, 400, 1400, 200, 350, 500])
    screen.late = late
    screen.scrollUp(1500)
    let reading = screen.rows.first { $0.top + $0.height > screen.top }!.id
    let place = screen.onScreen(reading)!
    func held(_ what: String) {
        let now = screen.onScreen(reading)
        check("\(what) (\(late) late): \(String(describing: now)) was \(place)", now != nil && abs(now! - place) <= 1)
    }
    screen.change { $0.ids.append("new"); $0.heights.append(260) }
    held("a message arriving at the end leaves what is being read where it was")
    screen.change { $0.heights[$0.heights.count - 1] += 400 }
    held("so does the newest reply growing")
    screen.change { $0.heights[0] += 240 }
    held("a row above growing")
    screen.change { $0.heights[1] -= 500 }
    held("a row above folding")
    screen.change { $0.ids.removeFirst(); $0.heights.removeFirst() }
    held("the oldest message going as a new one comes")
    screen.change { $0.ids.removeFirst(); $0.heights.removeFirst(); $0.ids.append("newer"); $0.heights.append(180) }
    held("both at once")
    screen.change { $0.room -= 300 }
    held("the keyboard coming up")
    screen.change { $0.room += 300 }
    held("and going")
    // A reaction on a reply: its row is as tall as it was, and nothing moves.
    let before = screen.top
    screen.change { _ in }
    check("a change that alters no row moves nothing (\(late) late)", screen.top == before)
    // The reader moves on: the new row is the one held.
    screen.scrollUp(200)
    let next = screen.rows.first { $0.top + $0.height > screen.top }!.id
    let nextPlace = screen.onScreen(next)!
    screen.change { $0.ids.append("last"); $0.heights.append(300) }
    check("after scrolling on, the row now being read is the one held (\(late) late)", abs(screen.onScreen(next)! - nextPlace) <= 1)
    // Back at the end, the end is followed again.
    screen.top = screen.content - screen.room
    screen.settle()
    screen.change { $0.ids.append("end"); $0.heights.append(220) }
    check("back at the end, the next message is followed (\(late) late)", abs(screen.content - screen.top - screen.room) < 1)
}

for what in failures { print("FAIL", what) }
if !failures.isEmpty { exit(1) }
print("follow-bottom: ok")
