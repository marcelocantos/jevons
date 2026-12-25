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
        if let to = follow.update(contentHeight: content, scrollY: top, viewport: room), owed == nil { owed = (late, to) }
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
    var pulls = false
    static let gap: CGFloat = 10
    var newestTop: CGFloat { rows.last!.top - top }
    var bottom: CGFloat { max(0, content - room) }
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
        // (Asked before the scroll lands, which it does at the next measurement.)
        let goal = follow.update(contentHeight: content, scrollY: top, viewport: room,
            newest: rows.last.map { .init(id: $0.id, top: $0.top, pulls: pulls) }, gap: Self.gap)
        let move = anchor.update(rows: rows, contentHeight: content, scrollY: top, viewport: room, atEnd: follow.following)
        if let goal { top = goal }
        if let move, owed == nil {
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

// A message taller than the view (the owner, 2026-12-23): its top stops at the top of the view,
// which still counts as the end, for the next message; its bottom is out of view, and said to be.
for late in 0...2 {
    func at(_ s: Reading, _ what: String, _ want: CGFloat) {
        check("\(what) (\(late) late): at \(s.top), not \(want)", abs(s.top - want) <= 1)
    }
    var s = Reading([300, 900, 120])
    s.late = late
    s.change { $0.ids.append("tall"); $0.heights.append(2000) }
    check("a tall message stops with its top in view (\(late) late): \(s.newestTop)", abs(s.newestTop - Reading.gap) <= 1)
    check("which is following", s.follow.following)
    check("with the bottom out of view", !s.follow.bottomShown)
    s.change { $0.ids.append("mine"); $0.heights.append(90) }
    at(s, "the next message goes to the bottom", s.bottom)
    check("with the bottom in view", s.follow.bottomShown)
    s.change { $0.ids.append("live"); $0.heights.append(60) }
    for _ in 0..<40 {
        s.change { $0.heights[$0.heights.count - 1] += 45 }
        at(s, "a reply being written keeps its top in view", min(s.bottom, s.rows.last!.top - Reading.gap))
    }
    s.change { $0.room -= 250 }
    check("so does the keyboard", abs(s.newestTop - Reading.gap) <= 1)
    s.change { $0.room += 250 }
    // Part way down it, a reader keeps their place, until they speak.
    for _ in 0..<30 { s.top += 20; s.measure() }
    s.settle()
    check("part way down it is not followed (\(late) late)", !s.follow.following)
    var reading = s.top
    s.change { $0.heights[$0.heights.count - 1] += 200 }
    at(s, "it growing leaves the reader", reading)
    var other = s
    other.change { $0.ids.append("reply"); $0.heights.append(100) }
    at(other, "a reply leaves the reader", reading)
    s.pulls = true
    s.change { $0.ids.append("own"); $0.heights.append(100) }
    at(s, "their own message is followed", s.bottom)
    s.pulls = false
    // To the bottom of a tall one: kept there until the next.
    s.change { $0.ids.append("tall2"); $0.heights.append(2000) }
    s.follow.easeToBottom()
    let from = s.top
    for k in 1...10 { s.top = from + (s.bottom - from) * CGFloat(k) / 10; s.measure() }
    check("the tap reaches the bottom (\(late) late)", s.follow.stand == .bottom && s.follow.bottomShown)
    s.change { $0.heights[$0.heights.count - 1] += 100 }
    at(s, "and stays there as it grows", s.bottom)
    s.change { $0.ids.append("tall3"); $0.heights.append(3000) }
    check("until the next message (\(late) late)", abs(s.newestTop - Reading.gap) <= 1)
    s.scrollUp(400)
    reading = s.top
    check("scrolled up, away (\(late) late)", !s.follow.following)
}

// A place the module asked for (`place`, the owner's place kept through an
// update or a restart): the row's top goes where it was, the reader is away
// from the end, and it is held there as any row being read is. Each reading
// says the row and its offset, as `<id>.place` tells the module.
for late in 0...2 {
    var s = Reading([300, 900, 120, 400, 1400, 200, 350, 500])
    s.late = late
    check("a transcript opens at the end (\(late) late)", s.follow.following && s.anchor.reading == nil)
    s.follow.leave()
    s.anchor.place(id: "m3", offset: -40)
    s.settle()
    check("the row asked for is where it was asked to be (\(late) late): \(String(describing: s.onScreen("m3")))",
        abs((s.onScreen("m3") ?? 0) + 40) <= 1)
    check("and the reader is away from the end (\(late) late)", !s.follow.following)
    check("it is the row said to be read (\(late) late): \(String(describing: s.anchor.reading))",
        s.anchor.reading?.id == "m3" && abs((s.anchor.reading?.offset ?? 0) + 40) <= 1)
    s.change { $0.ids.append("new"); $0.heights.append(260) }
    check("a message arriving leaves it there (\(late) late)", abs((s.onScreen("m3") ?? 0) + 40) <= 1)
    // A row near the end goes as near as the content allows, which is the end.
    var e = Reading([300, 900, 120, 400, 1400, 200, 350, 500])
    e.late = late
    e.follow.leave()
    e.anchor.place(id: "m7", offset: 0)
    e.settle()
    check("a place past what the content allows stops at its end (\(late) late)", abs(e.top - e.bottom) <= 1)
}

for what in failures { print("FAIL", what) }
if !failures.isEmpty { exit(1) }
print("follow-bottom: ok")
