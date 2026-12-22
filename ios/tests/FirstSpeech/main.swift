// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

// A hands-free listen sends nothing until someone speaks, and then loses none
// of it. The sounds and limits are FirstSpeechTest.java's.

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let rate = 16000.0

/// Seconds of a room's hiss and rumble, with a 700 Hz voice between two times.
func sound(_ seconds: Double, hiss: Double, rumble: Double, voice: Double, from: Double, to: Double) -> Data {
    var state: UInt64 = 7
    func uniform() -> Double {
        state = state &* 6364136223846793005 &+ 1442695040888963407
        return (Double(state >> 33) + 1) / 2147483649
    }
    var out = Data(capacity: Int(seconds * rate) * 2)
    for i in 0..<Int(seconds * rate) {
        let t = Double(i) / rate
        var x = hiss == 0 ? 0 : hiss * (-2 * log(uniform())).squareRoot() * cos(2 * .pi * uniform())
        x += rumble * sin(2 * .pi * 60 * t)
        if t >= from, t < to { x += voice * 2.0.squareRoot() * sin(2 * .pi * 700 * t) }
        let v = UInt16(bitPattern: Int16(max(-32768, min(32767, x.rounded()))))
        out.append(UInt8(v & 0xff))
        out.append(UInt8(v >> 8))
    }
    return out
}

/// Where the first voice was found and what would be sent then: (end of that
/// frame, bytes to send), or nil if none was.
func first(_ audio: Data, _ ears: inout FirstSpeech, from: Int = 0) -> (at: Int, sent: Data)? {
    var at = from
    while at + FirstSpeech.frameBytes <= audio.count {
        _ = ears.take(audio.subdata(in: at..<at + FirstSpeech.frameBytes))
        at += FirstSpeech.frameBytes
        if let begun = ears.begun() { return (at, begun.reduce(Data(), +)) }
    }
    return nil
}

for (hiss, rumble) in [(0.0, 0.0), (12, 0), (60, 0), (200, 3000)] {
    var ears = FirstSpeech()
    check("a room of \(hiss) opens nothing", first(sound(180, hiss: hiss, rumble: rumble, voice: 0, from: 0, to: 0), &ears) == nil)
}

for (hiss, rumble, voice) in [(12.0, 0.0, 1500.0), (12, 0, 45), (200, 3000, 500)] {
    let audio = sound(70, hiss: hiss, rumble: rumble, voice: voice, from: 60.03, to: 63)
    var ears = FirstSpeech()
    guard let found = first(audio, &ears) else { check("a voice of \(voice) is found", false); continue }
    let began = Double(found.at - found.sent.count) / (2 * rate)
    check("a voice of \(voice) is found at once", Double(found.at) / (2 * rate) <= 60.3 && found.at > 60 * 32000)
    check("and sent from a second before (\(began))", began <= 59.1 && began >= 58.5)
    check("in one piece", audio.subdata(in: found.at - found.sent.count..<found.at) == found.sent)
}

do {
    let audio = sound(8, hiss: 12, rumble: 0, voice: 900, from: 0, to: 2)
    var ears = FirstSpeech()
    let found = first(audio, &ears)
    check("a voice from the first moment is sent from the first byte", found.map { $0.sent.count == $0.at } ?? false)
}

// A noise, then after it a voice: found again, whole.
do {
    var audio = sound(30, hiss: 12, rumble: 0, voice: 900, from: 20, to: 21)
    let knock = sound(30, hiss: 0, rumble: 0, voice: 900, from: 5, to: 5.2)
    audio.replaceSubrange(160_000..<192_000, with: knock.subdata(in: 160_000..<192_000))
    var ears = FirstSpeech()
    let noise = first(audio, &ears)
    check("the knock is taken for a voice", noise != nil)
    var at = noise?.at ?? 0
    while at < 10 * 32000 {
        _ = ears.take(audio.subdata(in: at..<at + FirstSpeech.frameBytes))
        at += FirstSpeech.frameBytes
    }
    check("and is known to be over", ears.quiet > 4.5 && ears.quiet < 5.1)
    ears.again()
    let voice = first(audio, &ears, from: at)
    check("the voice after it is found", voice.map { $0.at > 20 * 32000 && $0.at <= Int(20.3 * 32000) } ?? false)
    check("with the second before it", voice.map { abs(Double($0.at - $0.sent.count) / (2 * rate) - 19) < 0.3 } ?? false)
}

// A room with one noise is not noisy; with two it is, until a quiet minute. Words are not noise.
do {
    let room = NoiseAround()
    func quiet(_ seconds: Int) { for _ in 0..<seconds * 10 { room.frame(false, 0.1) } }
    func noise() { room.frame(true, 0.1); quiet(3); room.noise() }
    noise()
    check("one noise is not a noisy room", !room.noisy)
    quiet(61)
    noise()
    check("nor is one now and then", !room.noisy)
    quiet(20)
    noise()
    check("two within a minute are", room.noisy)
    quiet(30)
    room.frame(true, 0.1)
    room.words()
    quiet(26)
    check("until a minute of quiet", room.noisy)
    quiet(5)
    check("in which the owner may have spoken", !room.noisy)
}

if failures.isEmpty { print("pass") } else { failures.forEach { print("FAIL", $0) }; exit(1) }
