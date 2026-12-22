// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreGraphics
import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let slop: CGFloat = 10

// A swipe left that goes straight: began, then moved, then ended; the scroll waits from the start.
do {
    var t = PanTracker(slop: slop)
    check("a straight swipe begins", t.drag(across: -30, along: 2) == .began)
    check("and the scroll is held", t.holdsScroll)
    check("it moves", t.drag(across: -50, along: 4) == .moved)
    check("how far left", t.left == 50)
    check("it ends", t.end() == .ended)
    check("and the scroll is free again", !t.holdsScroll)
}

// A swipe that wobbles up on its first sample is not lost to the scroll.
do {
    var t = PanTracker(slop: slop)
    check("a first sample both left and up decides nothing", t.drag(across: -12, along: 12) == nil)
    check("the scroll keeps the touch while it is decided: taking it now could not be undone", !t.holdsScroll)
    check("straightening out begins the pan", t.drag(across: -45, along: 14) == .began)
    check("which ends", t.end() == .ended)
}

// A vertical start is the scroll's at once, and nothing is held.
do {
    var t = PanTracker(slop: slop)
    check("a vertical start is not reported", t.drag(across: -2, along: 14) == nil)
    check("the scroll is not held", !t.holdsScroll)
    check("a later sideways drift does not begin a pan in that touch", t.drag(across: -60, along: 15) == nil)
    check("nothing was begun, so nothing ends", t.end() == nil)
}

// A rightward drag is the scroll's.
do {
    var t = PanTracker(slop: slop)
    check("rightward is not a pan", t.drag(across: 30, along: 2) == nil)
    check("the scroll is not held", !t.holdsScroll)
}

// A leftward drag that goes on up is the scroll's in the end.
do {
    var t = PanTracker(slop: slop)
    check("undecided at first, and the scroll keeps the touch", t.drag(across: -20, along: 25) == nil && !t.holdsScroll)
    check("then the scroll's", t.drag(across: -22, along: 45) == nil && !t.holdsScroll)
}

// The view going away in the middle of a drag (the transcript rebuilt) still ends it, and the
// next touch starts clean.
do {
    var t = PanTracker(slop: slop)
    _ = t.drag(across: -30, along: 0)
    check("the module is told it ended", t.end() == .ended)
    check("the next touch begins afresh", t.drag(across: -30, along: 0) == .began)
    _ = t.end()
    check("ending twice tells the module once", t.end() == nil)
}

// The review's case: a vertical scroll that starts a little to the left. The scroll is never
// taken from it at any sample, so it is never left with a dead drag it cannot restart.
do {
    var t = PanTracker(slop: slop)
    var everHeld = false
    for (across, along) in [(-12.0, 20.0), (-14.0, 26.0), (-15.0, 34.0), (-16.0, 60.0)] {
        _ = t.drag(across: CGFloat(across), along: CGFloat(along))
        everHeld = everHeld || t.holdsScroll
    }
    check("a vertical scroll that starts leftward is never taken from the scroll", !everHeld)
    check("and it ends as the scroll's", t.phase == .vertical && t.end() == nil)
}

// Only a decided sideways drag holds the scroll.
do {
    var t = PanTracker(slop: slop)
    _ = t.drag(across: -12, along: 12)
    check("undecided: not held", !t.holdsScroll)
    _ = t.drag(across: -45, along: 14)
    check("decided sideways: held", t.holdsScroll)
}

if failures.isEmpty {
    print("pan tracker: ok")
} else {
    for f in failures { print("FAIL: \(f)") }
    exit(1)
}
