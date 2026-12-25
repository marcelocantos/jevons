// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The step-up key signs nothing but a step-up challenge, and the prompt's words are read out
// of the bytes that are signed (docs/design/step-up.md): this host's parser accepts exactly
// what the service's does (internal/service/testdata/step-up-vectors.json, which the
// service's own test and Android's also read).

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let path = "../internal/service/testdata/step-up-vectors.json"
guard let data = FileManager.default.contents(atPath: path),
      let vectors = try? JSONSerialization.jsonObject(with: data) as? [[String: Any]] else {
    FileHandle.standardError.write(Data("step-up: cannot read \(path)\n".utf8))
    exit(1)
}
var valid = 0, invalid = 0
for v in vectors {
    let name = v["name"] as? String ?? "?", text = v["challenge"] as? String ?? ""
    let got = StepUpChallenge.parse(text)
    if v["valid"] as? Bool == true {
        valid += 1
        check("\(name): parses", got != nil)
        check("\(name): its action", got?.action == v["action"] as? String)
        check("\(name): the prompt's words are the summary line of what is signed", got?.summary == v["summary"] as? String)
        check("\(name): the digest of the detail is the detail line of what is signed", got?.detail == v["detail"] as? String)
        check("\(name): what is signed is the text, byte for byte", got?.bytes == Data(text.utf8))
    } else {
        invalid += 1
        check("\(name): refused", got == nil)
    }
}
check("enough vectors to hold the parser to", valid >= 3 && invalid >= 12)

let good = "jevons-step-up/1\naction=publish\nsubject=s\nsummary=Publish app\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=n1\nexpires=1800000600000\n"
check("the plain form parses", StepUpChallenge.parse(good)?.expires == 1_800_000_600_000)
// A challenge is drawn and signed only while it lives, and only when it claims no longer a life than its
// action's: a tap's (150 seconds with the clocks) for the actions a pad makes from a tap, and the service's own
// longest (fifteen minutes) for the two it makes itself. One that ends further ahead was not made as it
// should have been, and would outlive the sheet.
func challenge(_ action: String) -> StepUpChallenge? {
    StepUpChallenge.parse(good.replacingOccurrences(of: "action=publish", with: "action=\(action)"))
}
let minute: Int64 = 60_000
for tap in ["send-message", "verify-contact", "signal-approvers", "run-on-mac", "dismiss-warning"] {
    guard let c = challenge(tap) else { check("\(tap): parses", false); continue }
    check("\(tap): ninety seconds ahead, as a pad makes one", c.timely(now: c.expires - 90_000))
    check("\(tap): at the bound", c.timely(now: c.expires - 150_000))
    check("\(tap): past the bound", !c.timely(now: c.expires - 150_000 - 1))
    check("\(tap): ten minutes ahead", !c.timely(now: c.expires - 10 * minute))
    check("\(tap): a day ahead", !c.timely(now: c.expires - 86_400_000))
    check("\(tap): at its end", !c.timely(now: c.expires))
    check("\(tap): after its end", !c.timely(now: c.expires + 1))
}
// The service makes publish (up to fifteen minutes, ten by default) and enrol-key (fifteen): each must be
// taken for its whole life, or the owner cannot approve a publish or a new key.
if let c = challenge("publish") {
    check("publish, ten minutes ahead", c.timely(now: c.expires - 10 * minute))
    check("publish, fifteen minutes ahead", c.timely(now: c.expires - 15 * minute))
    check("publish, past fifteen minutes and the clocks", !c.timely(now: c.expires - 15 * minute - 30_000 - 1))
    check("publish, a day ahead", !c.timely(now: c.expires - 86_400_000))
}
if let c = challenge("enrol-key") {
    check("enrol-key, fifteen minutes ahead", c.timely(now: c.expires - 15 * minute))
    check("enrol-key, a day ahead", !c.timely(now: c.expires - 86_400_000))
    check("enrol-key, at its end", !c.timely(now: c.expires))
}
if let c = challenge("send-message") { check("send-message, ten minutes ahead", !c.timely(now: c.expires - 10 * minute)) }
// A clock more than sixty seconds slow makes a tap's own challenge look too far ahead: it is told so.
if let c = challenge("run-on-mac") {
    check("sixty seconds slow, ninety seconds made", !c.tooFarAhead(now: c.expires - 90_000 - 60_000))
    check("a minute and a bit slow", c.tooFarAhead(now: c.expires - 90_000 - 60_000 - 1_000))
    check("a day ahead is too far", c.tooFarAhead(now: c.expires - 86_400_000))
    check("in its time is not", !c.tooFarAhead(now: c.expires - 30_000))
}
// What each action may end ahead is one table, the service's own file: this host's must be it.
let livesPath = "../internal/service/testdata/step-up-lives.json"
if let lives = FileManager.default.contents(atPath: livesPath),
   let table = (try? JSONSerialization.jsonObject(with: lives) as? [String: Any])?["maxAheadMs"] as? [String: Int] {
    check("an action in the file, each", table.count == 9 && StepUpChallenge.maxAheadMs.count == 9)
    for (action, ms) in table {
        check("\(action) is an action this host knows", StepUpChallenge.heading(action) != nil)
        check("\(action): the table's life", StepUpChallenge.maxAheadMs[action] == Int64(ms))
    }
} else {
    check("the lives can be read at \(livesPath)", false)
}
check("a web request is not a challenge", StepUpChallenge.parse("POST /v1/pad/pair HTTP/1.1\n") == nil)
check("a replacement character is refused", StepUpChallenge.parse(good.replacingOccurrences(of: "Publish app", with: "Publish \u{FFFD}")) == nil)
check("a no-break space at the end is refused", StepUpChallenge.parse(good.replacingOccurrences(of: "Publish app", with: "Publish app\u{A0}")) == nil)
check("a second summary line is refused", StepUpChallenge.parse(good.replacingOccurrences(of: "summary=Publish app\n", with: "summary=Publish app\nsummary=Harmless\n")) == nil)
// What the owner is shown beside the summary is inside what is signed: by its digest.
let shown = "[{\"label\":\"README.md:3\",\"text\":\"a term\"}]"
let withLines = StepUpChallenge.parse(good.replacingOccurrences(of: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", with: "d50929a5e4cebf025b82da39b5033cf54fa12326ccbf927a3e796725c2802229"))
check("no detail is shown as no lines", StepUpChallenge.parse(good)?.lines(shown: "[]") == [])
check("other detail than was signed is not shown", StepUpChallenge.parse(good)?.lines(shown: shown) == nil)
check("the lines it was made over are shown", withLines?.lines(shown: shown) == [StepUpChallenge.Line(label: "README.md:3", text: "a term")])
check("the lines with a word changed are not shown", withLines?.lines(shown: shown.replacingOccurrences(of: "a term", with: "a typo")) == nil)
check("no lines are not what it was made over", withLines?.lines(shown: "[]") == nil)
check("a carriage return before the line feed is refused", StepUpChallenge.parse(good.replacingOccurrences(of: "\n", with: "\r\n")) == nil)
check("the heading names the kind of action", StepUpChallenge.heading("run-on-mac") == "Run this on the Mac" && StepUpChallenge.heading("deploy") == nil)
check("a pairing's chat and a forgotten key have headings of their own",
      StepUpChallenge.heading("pair-device") == "Give a device chat" && StepUpChallenge.heading("forget-key") == "Forget a fingerprint key")
check("a message and a person each have a heading", StepUpChallenge.heading("send-message") == "Send this message" && StepUpChallenge.heading("verify-contact") == "Trust this person")
for lookalike in ["deploy", "pub1ish", "publish-", "run-on-rnac", "enrol-key2", "publishh", "pair-devlce", "forget-keys"] {
    check("an action this host does not know is not a challenge: \(lookalike)",
          StepUpChallenge.parse(good.replacingOccurrences(of: "action=publish", with: "action=" + lookalike)) == nil)
}

check("who approves at the Signal sender has a heading", StepUpChallenge.heading("signal-approvers") == "Change who approves Signal messages")

// What the owner reads before the biometric is drawn by this host from the detail the
// challenge holds the digest of: a message's words, a file's text, a command, a picture. A
// detail it cannot show whole is not signed.
import CryptoKit
func over(_ detail: String) -> StepUpChallenge? {
    let sum = SHA256.hash(data: Data(detail.utf8)).map { String(format: "%02x", $0) }.joined()
    return StepUpChallenge.parse(good.replacingOccurrences(of: "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", with: sum))
}
func drawn(_ detail: String) -> [StepUpChallenge.Line]? { over(detail)?.lines(shown: detail) }
let png = Data([0x89, 0x50, 0x4E, 0x47]).base64EncodedString()
let kinds = "[{\"label\":\"To\",\"text\":\"Imogen Example\"},{\"label\":\"Message\",\"block\":\"Hello Imogen.\\nSee the file, caf\u{E9} \u{2714}\u{FE0F}\\tnow.\"},{\"label\":\"The picture\",\"image\":\"\(png)\"}]"
check("a text, a block and a picture are each drawn as they are", drawn(kinds) == [
    StepUpChallenge.Line(label: "To", text: "Imogen Example"),
    StepUpChallenge.Line(label: "Message", block: "Hello Imogen.\nSee the file, caf\u{E9} \u{2714}\u{FE0F}\tnow."),
    StepUpChallenge.Line(label: "The picture", image: Data([0x89, 0x50, 0x4E, 0x47])),
])
let refusedDetails: [(String, String)] = [
    ("not a list", "{}"), ("a number", "[1]"), ("a string", "[\"line\"]"), ("an empty line", "[{}]"), ("a label alone", "[{\"label\":\"To\"}]"),
    ("no label", "[{\"text\":\"Imogen\"}]"), ("a label that is a number", "[{\"label\":7,\"text\":\"x\"}]"), ("a text that is a number", "[{\"label\":\"To\",\"text\":7}]"),
    ("an empty text", "[{\"label\":\"To\",\"text\":\"\"}]"), ("a text over lines", "[{\"label\":\"To\",\"text\":\"a\\nb\"}]"), ("a label over lines", "[{\"label\":\"a\\nb\",\"text\":\"x\"}]"),
    ("two kinds", "[{\"label\":\"To\",\"text\":\"x\",\"block\":\"y\"}]"), ("something else beside", "[{\"label\":\"To\",\"text\":\"x\",\"more\":\"y\"}]"),
    ("an empty block", "[{\"label\":\"M\",\"block\":\"\"}]"), ("a blank block", "[{\"label\":\"M\",\"block\":\" \\n\\t \"}]"),
    ("a bidi override", "[{\"label\":\"M\",\"block\":\"Pay \u{202E}Bob\"}]"), ("a zero-width space", "[{\"label\":\"M\",\"block\":\"pass\u{200B}word\"}]"),
    ("a carriage return", "[{\"label\":\"M\",\"block\":\"a\\r\\nb\"}]"), ("a null", "[{\"label\":\"M\",\"block\":\"a\\u0000b\"}]"),
    ("a word joiner on a line", "[{\"label\":\"M\",\"text\":\"a\u{2060}b\"}]"), ("a soft hyphen on a line", "[{\"label\":\"M\",\"text\":\"a\u{AD}b\"}]"),
    ("an empty picture", "[{\"label\":\"P\",\"image\":\"\"}]"), ("a picture that is not base64", "[{\"label\":\"P\",\"image\":\"not base64!\"}]"),
    ("a long label", "[{\"label\":\"" + String(repeating: "l", count: 65) + "\",\"text\":\"x\"}]"),
    ("a long text", "[{\"label\":\"M\",\"text\":\"" + String(repeating: "x", count: 513) + "\"}]"),
    ("a block over 64 KiB", "[{\"label\":\"M\",\"block\":\"" + String(repeating: "x", count: (64 << 10) + 1) + "\"}]"),
    ("a picture over 256 KiB", "[{\"label\":\"P\",\"image\":\"" + Data(count: (256 << 10) + 1).base64EncodedString() + "\"}]"),
    ("seventeen lines", "[" + Array(repeating: "{\"label\":\"l\",\"text\":\"t\"}", count: 17).joined(separator: ",") + "]"),
]
for (name, detail) in refusedDetails {
    check("a detail this host cannot show whole is not drawn, so not signed: \(name)", over(detail) != nil && drawn(detail) == nil)
}
check("sixteen lines are drawn", drawn("[" + Array(repeating: "{\"label\":\"l\",\"text\":\"t\"}", count: 16).joined(separator: ",") + "]")?.count == 16)
check("the largest block a message may hold is drawn", drawn("[{\"label\":\"M\",\"block\":\"" + String(repeating: "x", count: 64 << 10) + "\"}]")?.count == 1)
check("the largest picture a message may hold is drawn", drawn("[{\"label\":\"P\",\"image\":\"" + Data(count: 256 << 10).base64EncodedString() + "\"}]")?.count == 1)
check("a key's name is read in groups of four", StepUpChallenge.groups("a96d5a07c8") == "a96d 5a07 c8")
check("a key's name is the SHA-256 of its DER", StepUpChallenge.keyName(der: Data("abc".utf8)) == "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")

// The characters that do not show are the same list here, in the service and in the Signal
// sender, and every detail they compose is one this host draws, to the byte: the sender's own
// vectors.
let outboundPath = "../internal/service/testdata/outbound-vectors.json"
if let raw = FileManager.default.contents(atPath: outboundPath), let v = try? JSONSerialization.jsonObject(with: raw) as? [String: Any],
   let hiddenSet = v["hidden"] as? [String: Any], let refusedPoints = hiddenSet["refused"] as? [Int], let takenPoints = hiddenSet["taken"] as? [Int] {
    check("enough characters to hold the rule to", refusedPoints.count >= 40 && takenPoints.count >= 5)
    for point in refusedPoints {
        guard let scalar = Unicode.Scalar(UInt32(point)) else { check("U+\(String(point, radix: 16)) is a character", false); continue }
        let words = "a" + String(Character(scalar)) + "b"
        check("U+\(String(point, radix: 16)) does not show", StepUpChallenge.hidden(scalar) && !StepUpChallenge.shownWhole(words) && !StepUpChallenge.value(words, limit: 64))
    }
    for point in takenPoints {
        guard let scalar = Unicode.Scalar(UInt32(point)) else { check("U+\(String(point, radix: 16)) is a character", false); continue }
        check("U+\(String(point, radix: 16)) shows", !StepUpChallenge.hidden(scalar) && StepUpChallenge.shownWhole("a" + String(Character(scalar)) + "b"))
    }
    var lines = 0
    for name in ["trust", "trust_unlisted", "trust_unnamed", "message", "plain", "pictured", "approvers"] {
        let entry = v[name] as? [String: Any] ?? [:]
        let words = entry["words"] as? [String: Any] ?? entry
        guard let detail = words["detail"] as? [[String: String]], let text = try? JSONSerialization.data(withJSONObject: detail),
              let got = drawn(String(decoding: text, as: UTF8.self)) else { check("\(name): its detail is drawn", false); continue }
        check("\(name): every line is drawn", got.count == detail.count)
        for (line, want) in zip(got, detail) {
            lines += 1
            check("\(name): \(want["label"] ?? "?") is drawn as it is", line.label == want["label"] && line.text == (want["text"] ?? "") && line.block == (want["block"] ?? "")
                && line.image == (want["image"].flatMap { Data(base64Encoded: $0) } ?? Data()))
        }
    }
    check("enough lines to hold the drawing to", lines >= 25)
} else {
    check("the sender's vectors can be read at \(outboundPath)", false)
}

// The host's sheet (Face ID shows none of the words it is asked with): its words are the
// challenge's own, and the biometric comes over them with no Confirm (StepUpGate).
let sheet = withLines?.confirmation(shown: shown)
check("the sheet says the heading, the summary and the lines that are signed",
      sheet == StepUpConfirmation(heading: "Approve publishing", summary: "Publish app",
                                  lines: [StepUpChallenge.Line(label: "README.md:3", text: "a term")], expires: 1_800_000_600_000))
check("no sheet for detail the challenge was not made over", withLines?.confirmation(shown: "[]") == nil)
check("no sheet for lines with a word changed", withLines?.confirmation(shown: shown.replacingOccurrences(of: "a term", with: "a typo")) == nil)
check("a sheet with no lines when there is no detail", StepUpChallenge.parse(good)?.confirmation(shown: "[]")?.lines == [])

// An approval button's activation, and the approval its handler asks for in it.
func tapped(_ touches: inout StepUpTouches, at: Int64) -> Int64? {
    touches.tap()
    let began = touches.begin(now: at)
    touches.tapDone()
    return began
}
// Run on Mac that fits, begun by the owner's tap: the biometric by itself after the pause, with no
// scroll and no button.
do {
    var touches = StepUpTouches()
    check("the tap begins it", tapped(&touches, at: 1_000_050) == 1_000_050)
    check("words that fit pause too", StepUpConfirmation.settle >= 1000)
    var gate = StepUpGate()
    _ = gate.layout(offset: 0, viewport: 800, content: 600)
    check("in front, whole and read: the pause is timed", gate.front(true))
    check("not in the frame the sheet appears", !gate.ask())
    gate.settle()
    check("after the pause", gate.ask())
    check("asked once", !gate.ask())
}
// The gate keeps it back: no tap, or words that do not fit and have not been scrolled.
do {
    var none = StepUpTouches()
    check("no tap: refused", none.begin(now: 1_000_000) == nil)
    var gate = StepUpGate()
    _ = gate.front(true)
    _ = gate.layout(offset: 0, viewport: 800, content: 1400)
    gate.settle()
    check("the end not seen", !gate.ask())
    check("half way", !gate.layout(offset: 300, viewport: 800, content: 1400))
    check("the end has just come on screen: the pause is timed", gate.layout(offset: 600, viewport: 800, content: 1400))
    check("not at once: the scroll is not an answer", !gate.ask())
    gate.settle()
    check("scrolled to its end: the biometric by itself", gate.ask())
}
// The pause is for the words as they are now.
do {
    var gate = StepUpGate()
    _ = gate.front(true)
    _ = gate.layout(offset: 0, viewport: 800, content: 600)
    gate.settle()
    check("a change of layout starts it again", gate.layout(offset: 0, viewport: 700, content: 600))
    check("the pause before the change counts for nothing", !gate.ask())
    check("a layout like the last is no change", !gate.layout(offset: 0, viewport: 700, content: 600))
    gate.settle()
    check("after the pause for it", gate.ask())
}
// A sheet that loses the front before the biometric is over; its own prompt does not end it.
do {
    for settled in [false, true] {
        var gate = StepUpGate()
        _ = gate.layout(offset: 0, viewport: 800, content: 600)
        _ = gate.front(true)
        if settled { gate.settle() }
        check("covered: nothing timed", !gate.front(false))
        check("covered: over", gate.broken)
        check("back in front: still over", !gate.front(true))
        gate.settle()
        check("no prompt rises after what came over it", !gate.ask())
    }
    var gate = StepUpGate()
    _ = gate.layout(offset: 0, viewport: 800, content: 600)
    check("never in front: nothing broken", !gate.front(false) && !gate.broken)
    _ = gate.front(true)
    gate.settle()
    _ = gate.ask()
    _ = gate.front(false)
    check("the biometric's own prompt breaks nothing", !gate.broken)
    var grown = StepUpGate()
    _ = grown.front(true)
    _ = grown.layout(offset: 0, viewport: 800, content: 600)
    _ = grown.layout(offset: 0, viewport: 800, content: 1400)
    grown.settle()
    check("words that grew below the sheet are not approved unseen", !grown.ask())
    var early = StepUpGate()
    _ = early.layout(offset: 0, viewport: 0, content: 0)
    _ = early.front(true)
    early.settle()
    check("not laid out is not read", !early.ask())
}
// One tap, one prompt, and the quiet after another approval.
do {
    let t: Int64 = 1_000_000
    var touches = StepUpTouches()
    touches.tap()
    _ = touches.begin(now: t + 50)
    check("the same tap begins no second approval", touches.begin(now: t + 100) == nil)
    touches.tapDone()
    touches.tap()
    touches.tapDone()
    check("asked after the activation was handled: refused", touches.begin(now: t + 200) == nil)
    _ = tapped(&touches, at: t + 250)
    touches.end(at: t + 2000)
    check("asked again by itself: refused", touches.begin(now: t + 2010) == nil)
    check("a new tap soon after waits out the quiet", tapped(&touches, at: t + 2600) == t + 2000 + StepUpTouches.quiet)
    touches.tap()
    touches.end(at: t + 9000)
    check("an approval that ends inside an activation takes it", touches.begin(now: t + 20_000) == nil)
}
check("all of it fits", StepUpConfirmation.atEnd(offset: 0, viewport: 800, content: 600))
check("it exactly fits", StepUpConfirmation.atEnd(offset: 0, viewport: 800, content: 800))
check("taller, at the top", !StepUpConfirmation.atEnd(offset: 0, viewport: 800, content: 5000))
check("taller, two points short", !StepUpConfirmation.atEnd(offset: 4198, viewport: 800, content: 5000))
check("taller, at the end", StepUpConfirmation.atEnd(offset: 4200, viewport: 800, content: 5000))
check("taller, within a point of the end", StepUpConfirmation.atEnd(offset: 4199, viewport: 800, content: 5000))
check("not laid out yet", !StepUpConfirmation.atEnd(offset: 0, viewport: 0, content: 0))
check("a viewport and nothing in it", !StepUpConfirmation.atEnd(offset: 0, viewport: 800, content: 0))

if failures.isEmpty {
    print("step-up: ok (\(valid) valid, \(invalid) refused)")
} else {
    for f in failures { FileHandle.standardError.write(Data("step-up FAILED: \(f)\n".utf8)) }
    exit(1)
}
