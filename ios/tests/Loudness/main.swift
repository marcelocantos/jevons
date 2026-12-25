// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What a level_meter draws (Device/Loudness.swift), as Android's LoudnessTest holds it.
import Foundation

@MainActor func run() {
    func check(_ ok: Bool, _ what: String) {
        guard ok else { print("FAIL: \(what)"); exit(1) }
    }
    let l = Loudness()
    func bars(_ now: TimeInterval) -> [Double] { l.heights(7, over: 1.5, full: 0.45, now: now) }
    check(bars(0).isEmpty, "no bar before the microphone has been heard from")
    var now = 1.0
    for _ in 0..<20 { l.heard(0.04, now: now); now += 0.1 }
    check(bars(now) == Array(repeating: 0, count: 7), "a quiet room is still")
    l.heard(0.3, now: now)
    var b = bars(now)
    check(b[6] > 0.5 && b[5] == 0, "a sound moves the newest bar")
    l.heard(0.9, now: now + 0.02)
    check(bars(now) == b, "a level sooner than the eye needs is dropped")
    now += 0.1
    l.heard(0.04, now: now)
    b = bars(now)
    check(b[6] == 0 && b[5] > 0.5, "the bars move along")
    check(bars(now + 0.4) == Array(repeating: 0, count: 7), "the bars fall when the levels stop")
    l.ended()
    check(bars(now).isEmpty, "nothing is drawn once the capture has ended")
    print("loudness: ok")
}
MainActor.assumeIsolated { run() }
