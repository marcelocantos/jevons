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
    private(set) var readerMoves = 0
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
    mutating func measure(dragBy: CGFloat? = nil) {
        if let dragBy {
            owed = nil
            top += dragBy
        }
        if let scroll = owed {
            owed = scroll.left > 0 ? (scroll.left - 1, scroll.move) : nil
            if scroll.left == 0 {
                if let row = rows.first(where: { $0.id == scroll.move.id }) {
                    top = row.top + scroll.move.anchor * (row.height - room)
                } else if scroll.move.id == nil {
                    let marker = ReaderAnchor.endMarkerHeight
                    top = content - marker + scroll.move.anchor * (marker - room)
                }
            }
        }
        top = max(0, min(top, content - room))
        // (Asked before the scroll lands, which it does at the next measurement.)
        let goal = follow.update(contentHeight: content, scrollY: top, viewport: room,
            newest: rows.last.map { .init(id: $0.id, top: $0.top, pulls: pulls) }, gap: Self.gap)
        let move = anchor.update(rows: rows, contentHeight: content, scrollY: top, viewport: room, atEnd: follow.following)
        if let goal { top = goal }
        if let move {
            readerMoves += 1
            if dragBy == nil, owed == nil { owed = (late, move) }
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
    check("only the host anchors the top of a tall reply", !s.follow.adjustsToContentBottom)
    s.change {
        $0.heights[0] -= 100
        $0.heights[$0.heights.count - 1] += 100
    }
    check("the top follows a tall reply even when the overall height is unchanged", abs(s.newestTop - Reading.gap) <= 1)
    s.change { $0.ids.append("mine"); $0.heights.append(90) }
    at(s, "the next message goes to the bottom", s.bottom)
    check("with the bottom in view", s.follow.bottomShown)
    check("the system can track the bottom of a short reply", s.follow.adjustsToContentBottom)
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
    check("the system can also track the bottom of a tall reply", s.follow.adjustsToContentBottom)
    s.change { $0.heights[$0.heights.count - 1] += 100 }
    at(s, "and stays there as it grows", s.bottom)
    s.change { $0.ids.append("tall3"); $0.heights.append(3000) }
    check("until the next message (\(late) late)", abs(s.newestTop - Reading.gap) <= 1)
    s.scrollUp(400)
    reading = s.top
    check("scrolled up, away (\(late) late)", !s.follow.following)
}

// SwiftUI leaves the offset alone after a layout change while reading. A
// transient row and its neighbours can vanish in the same replica update.
do {
    let before: [ReaderAnchor.Row] = [
        .init(id: "card-above", top: 0, height: 300),
        .init(id: "previous", top: 310, height: 110),
        .init(id: "divider", top: 430, height: 40),
        .init(id: "card-below", top: 480, height: 310),
        .init(id: "next", top: 800, height: 110),
    ]
    let previous = ReaderAnchor.Row(id: "previous", top: 0, height: 110)
    for (remaining, survivor, offset, target): ([ReaderAnchor.Row], String, CGFloat, CGFloat) in [
        ([previous, .init(id: "next", top: 120, height: 110)], "previous", -110, 110),
        ([.init(id: "next", top: 0, height: 110)], "next", 380, 0),
        ([previous, .init(id: "card-below", top: 120, height: 310), .init(id: "next", top: 440, height: 110)],
         "card-below", 60, 60),
    ] {
        var reader = ReaderAnchor()
        _ = reader.update(rows: before, contentHeight: 1700, scrollY: 420, viewport: 500, atEnd: false)
        check("the reader is holding the transient divider", reader.reading?.id == "divider")
        let move = reader.update(rows: remaining, contentHeight: 1000, scrollY: 420, viewport: 500, atEnd: false)
        let movedRow = remaining.first { $0.id == survivor }!
        let actual = move.map { movedRow.top + $0.anchor * (movedRow.height - 500) } ?? 420
        check("after rows disappear, \(survivor) restores scroll offset \(target); got \(actual)",
              move?.id == survivor && abs(actual - target) <= 1)
        check("the surviving row carries its old screen offset \(offset)",
              reader.reading?.id == survivor && reader.reading?.offset == offset)
    }
}

do {
    var screen = Reading([300, 600, 400, 650])
    screen.follow.leave()
    screen.anchor.place(id: "m1", offset: -30)
    screen.settle()
    screen.change { $0.heights[0] += 200; $0.heights[2] -= 200 }
    check("an equally tall row keeps its offset", abs((screen.onScreen("m1") ?? 0) + 30) <= 1)
}

// Only the two pieces of shared transcript furniture survive a topic switch.
do {
    func transcript(_ topic: String, messages: Int) -> [ReaderAnchor.Row] {
        [.init(id: "vstack.0", top: 0, height: 1)] +
            (0..<messages).map { .init(id: "\(topic).\($0)", top: CGFloat($0) * 200 + 11, height: 190) } +
            [.init(id: "chat.topicline.slot", top: CGFloat(messages) * 200 + 11, height: 26)]
    }
    var reader = ReaderAnchor()
    let old = transcript("old", messages: 20), new = transcript("new", messages: 60)
    _ = reader.update(rows: old, contentHeight: 4050, scrollY: 3000, viewport: 500, atEnd: false)
    let jump = reader.update(rows: new, contentHeight: 12050, scrollY: 3000, viewport: 500, atEnd: false)
    check("a distant shared spacer or divider slot cannot move the reader after replacement", jump == nil)
    check("after replacement the visible conversation supplies the new anchor", reader.reading?.id == "new.15")

    // Even a surviving row with the same ID on screen belongs to the new
    // conversation. Only use its newly measured position.
    reader.useConversation("first")
    _ = reader.update(rows: old, contentHeight: 4050, scrollY: 3000, viewport: 500, atEnd: false)
    reader.useConversation("second")
    let relocated = old.map { ReaderAnchor.Row(id: $0.id, top: $0.top + 400, height: $0.height) }
    let reused = reader.update(rows: relocated, contentHeight: 4450, scrollY: 2750, viewport: 500, atEnd: false)
    check("a conversation change drops even a nearby shared row's old position", reused == nil)
    check("the shared row can be read afresh", reader.reading?.id == "old.12")
}

// A layout change asks for a scroll, but the reader's drag prevents it from
// landing. No retries should pull them back during the drag or momentum.
do {
    var screen = Reading([300, 900, 120, 400, 1400, 200, 350, 500])
    screen.scrollUp(1650)
    screen.heights[0] += 300
    screen.measure()
    let moves = screen.readerMoves
    check("growth above the reader first asks for a correction", moves == 1)
    for step in [-10, -5] as [CGFloat] {
        for _ in 0..<8 { screen.measure(dragBy: step) }
    }
    screen.settle()
    check("the reader's drag cancels the pending scroll without a retry", screen.readerMoves == moves)
    check("the reader's new position is recorded",
          screen.anchor.reading.map { screen.onScreen($0.id) == $0.offset } == true)
}

do {
    let row = ReaderAnchor.Row(id: "same-height", top: 1000, height: 600)
    let next = ReaderAnchor.Row(id: "next", top: 1610, height: 100)
    let goal: CGFloat = 1030
    let move = ReaderAnchor.Move.to(goal, through: row, rows: [row, next], contentHeight: 12500, viewport: 600)
    let viewportUsedByScroll: CGFloat = 601
    let actual = next.top + move.anchor * (next.height - viewportUsedByScroll)
    check("an equally tall row can use a nearby target even with a viewport mismatch",
          move.id == next.id && abs(actual - goal) <= 2)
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

// What is above the transcript grows a line and goes again (the strip of
// topics when a card opens, a notice): the row being read stays where it was
// on the screen, and a reader at the end stays at the end.
for late in 0...2 {
    var s = Reading([300, 900, 120, 400, 1400, 200, 350, 500])
    s.late = late
    s.scrollUp(900)
    var edge: CGFloat = 100
    guard let row = s.anchor.reading?.id, let was = s.onScreen(row) else { failures.append("nothing is being read"); continue }
    for by in [45, -45] as [CGFloat] {
        let to = edge + by, bottom = edge + s.room
        s.anchor.pushed(ReaderAnchor.topPushed(from: edge, bottom, to: to, bottom))
        s.change { $0.room -= by }
        edge = to
        check("the strip changing by \(by) leaves the row on the screen (\(late) late): \(edge + (s.onScreen(row) ?? 0))",
            abs(edge + (s.onScreen(row) ?? 0) - (100 + was)) <= 1)
    }
}
// A few points short of the end is at the end: the view alone resizing keeps
// them so far short of it, and a message arriving is followed to the end.
for late in 0...3 {
    var screen = Screen()
    screen.late = late
    screen.top -= 15
    screen.settle()
    check("just short of the end is following (\(late) late)", screen.follow.following)
    screen.change { $0.room -= 45 }
    check("the strip growing keeps them just short (\(late) late): \(screen.distance)", screen.distance == 15)
    screen.change { $0.room += 45 }
    check("and going (\(late) late): \(screen.distance)", screen.distance == 15)
    screen.change { $0.content += 80 }
    check("a message is followed (\(late) late): \(screen.distance)", screen.distance == 0)
}
check("the keyboard pushes nothing", ReaderAnchor.topPushed(from: 100, 700, to: 100, 400) == 0)
check("nor does a sheet sliding in", ReaderAnchor.topPushed(from: 500, 1100, to: 100, 700) == 0)

for what in failures { print("FAIL", what) }
if !failures.isEmpty { exit(1) }
print("follow-bottom: ok")
