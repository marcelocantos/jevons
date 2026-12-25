// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CryptoKit
import Foundation

/// What a step-up challenge says, read out of the bytes that are signed
/// (docs/design/step-up.md). The device's step-up key signs nothing else: `parse` accepts the
/// one form the service accepts (internal/service/stepup.go, ParseStepUp) and refuses the
/// rest, and the fingerprint prompt's words are this summary, so what the owner is shown is
/// what they approve, whatever the bundle that asked says. Both parsers are held to
/// internal/service/testdata/step-up-vectors.json.
///
/// Foundation alone, for the unit test.
struct StepUpChallenge {
    static let magic = "jevons-step-up/1"
    static let maxBytes = 2048
    static let maxSubject = 512, maxSummary = 200
    /// The longest, in milliseconds, a challenge for `action` may still have to live when it is
    /// drawn or signed: the longest the service makes one for, and thirty seconds for the two
    /// clocks. A tap on this device makes one that lives ninety seconds, and the service and the
    /// Signal sender take none that claims more than two minutes, so the actions a pad makes
    /// from a tap (run-on-mac, dismiss-warning, send-message, verify-contact, signal-approvers)
    /// are held to 150 seconds: one that ends further ahead was not made by a tap here, and
    /// would outlive the sheet it was read on. The ones the service makes itself, publish,
    /// enrol-key, pair-device and forget-key, live up to fifteen minutes (stepUpMaxTTL), so they are held to that and the
    /// allowance. An action not in the table has none, and nothing is drawn or signed for it.
    /// The table is internal/service/testdata/step-up-lives.json, which the service's test
    /// holds to its own and this host's test holds this to.
    static let maxAheadMs: [String: Int64] = [
        "publish": 930_000, "enrol-key": 930_000, "pair-device": 930_000, "forget-key": 930_000,
        "run-on-mac": 150_000, "dismiss-warning": 150_000,
        "send-message": 150_000, "verify-contact": 150_000, "signal-approvers": 150_000,
    ]

    let action: String, subject: String, summary: String
    /// The SHA-256 (lowercase hex) of the detail the owner is shown beside the summary.
    let detail: String
    let nonce: String
    /// Unix milliseconds.
    let expires: Int64
    /// Exactly what is signed.
    let bytes: Data

    /// The challenge, or nil for anything that is not exactly its form: the magic line, then
    /// action, subject, summary, detail, nonce and expires, in that order, each on a line ended by a
    /// line feed, and nothing else.
    static func parse(_ text: String) -> StepUpChallenge? {
        let bytes = Data(text.utf8)
        guard bytes.count <= maxBytes else { return nil }
        // By scalar, not by Character: "\r\n" is one Character, and must not pass as a line end.
        let lines = text.unicodeScalars.split(separator: "\n", omittingEmptySubsequences: false).map { String(String.UnicodeScalarView($0)) }
        let fields = ["action", "subject", "summary", "detail", "nonce", "expires"]
        guard lines.count == fields.count + 2, lines[0] == magic, lines[lines.count - 1].isEmpty else { return nil }
        var values: [String] = []
        for (i, field) in fields.enumerated() {
            let line = lines[i + 1].unicodeScalars, prefix = (field + "=").unicodeScalars
            guard line.count >= prefix.count, line.prefix(prefix.count).elementsEqual(prefix) else { return nil }
            values.append(String(String.UnicodeScalarView(line.dropFirst(prefix.count))))
        }
        guard slug(values[0]), heading(values[0]) != nil, value(values[1], limit: maxSubject), value(values[2], limit: maxSummary), digest(values[3]),
              nonce(values[4]), let expires = number(values[5]) else { return nil }
        return StepUpChallenge(action: values[0], subject: values[1], summary: values[2], detail: values[3], nonce: values[4],
                               expires: expires, bytes: bytes)
    }

    /// Whether, at `now` (Unix milliseconds), this challenge still lives and ends no further
    /// ahead than its action's `maxAheadMs`.
    func timely(now: Int64) -> Bool {
        expires > now && !tooFarAhead(now: now)
    }

    /// Whether, at `now`, this challenge ends further ahead than its action's life allows. A
    /// tap's lives ninety seconds and is taken up to 150 ahead, so a clock more than sixty
    /// seconds slow makes this of what this device made itself: the owner is told to check
    /// the clock.
    func tooFarAhead(now: Int64) -> Bool {
        expires - now > Self.maxAheadMs[action, default: 0]
    }

    /// One line of the detail: a label over exactly one of a text (one line), a block (words
    /// that run over lines: a message, a file's text, a command) and a picture's bytes. The
    /// other two are empty.
    struct Line: Equatable {
        let label: String, text: String, block: String, image: Data
        init(label: String, text: String = "", block: String = "", image: Data = Data()) {
            self.label = label
            self.text = text
            self.block = block
            self.image = image
        }
    }

    static let maxLines = 16, maxLabel = 64, maxText = 512, maxBlock = 64 << 10, maxImage = 256 << 10

    /// The detail lines out of `shown`, the text the service wrote them as (the row's detail
    /// column), or nil when that text is not what this challenge was made over, or holds a
    /// line this host cannot show whole: the challenge holds its SHA-256, so the lines the
    /// owner reads are inside what is signed, and what cannot be read is not signed. Nothing
    /// is tidied for the screen.
    func lines(shown: String) -> [Line]? {
        let sum = SHA256.hash(data: Data(shown.utf8)).map { String(format: "%02x", $0) }.joined()
        guard sum == detail, let rows = try? JSONSerialization.jsonObject(with: Data(shown.utf8)) as? [[String: Any]], rows.count <= Self.maxLines else { return nil }
        var out: [Line] = []
        for row in rows {
            guard let label = row["label"] as? String, Self.value(label, limit: Self.maxLabel), row.count == 2 else { return nil }
            if let text = row["text"] as? String {
                guard Self.value(text, limit: Self.maxText) else { return nil }
                out.append(Line(label: label, text: text))
            } else if let block = row["block"] as? String {
                guard block.utf8.count <= Self.maxBlock, Self.shownWhole(block), !block.unicodeScalars.allSatisfy({ $0.properties.isWhitespace }) else { return nil }
                out.append(Line(label: label, block: block))
            } else if let encoded = row["image"] as? String {
                guard let image = Data(base64Encoded: encoded), !image.isEmpty, image.count <= Self.maxImage else { return nil }
                out.append(Line(label: label, image: image))
            } else {
                return nil
            }
        }
        return out
    }

    /// Whether a character does not show, or changes how what is beside it reads: a control
    /// character other than tab and line feed, soft hyphen, a zero-width or joining
    /// character, a bidirectional mark or override, an invisible operator, a filler, a
    /// variation selector other than the text and emoji ones, a tag character, a private-use
    /// or replacement character. By code point, not by a Unicode table that differs from one
    /// system to the next: the service (stepup.go, stepUpHidden), the Signal sender and the
    /// Android host hold the same list (internal/service/testdata/outbound-vectors.json).
    static func hidden(_ s: Unicode.Scalar) -> Bool {
        switch s.value {
        case 0x00...0x08, 0x0B...0x1F, 0x7F...0x9F, 0xAD, 0x34F, 0x600...0x605, 0x61C, 0x6DD, 0x70F, 0x890...0x891, 0x8E2,
             0x115F...0x1160, 0x17B4...0x17B5, 0x180B...0x180F, 0x200B...0x200F, 0x2028...0x202E, 0x2060...0x206F, 0x3164,
             0xE000...0xF8FF, 0xFE00...0xFE0D, 0xFEFF, 0xFFA0, 0xFFF0...0xFFFF, 0x110BD, 0x110CD, 0x13430...0x1343F,
             0x1BCA0...0x1BCA3, 0x1D173...0x1D17A, 0xE0000...0x10FFFF:
            return true
        default:
            return false
        }
    }

    /// Whether every character of the words shows. Tabs and line feeds are the words' own.
    static func shownWhole(_ words: String) -> Bool {
        !words.unicodeScalars.contains(where: hidden)
    }

    /// A key's name: the SHA-256 of its DER SubjectPublicKeyInfo, lowercase hex.
    static func keyName(der: Data) -> String {
        SHA256.hash(data: der).map { String(format: "%02x", $0) }.joined()
    }

    /// A key's name in groups of four, as the Mac shows it.
    static func groups(_ name: String) -> String {
        let u = Array(name.unicodeScalars)
        return stride(from: 0, to: u.count, by: 4).map { String(String.UnicodeScalarView(u[$0..<min($0 + 4, u.count)])) }.joined(separator: " ")
    }

    /// 64 lowercase hex digits.
    private static func digest(_ s: String) -> Bool {
        let u = Array(s.unicodeScalars)
        return u.count == 64 && u.allSatisfy { ("0"..."9").contains($0) || ("a"..."f").contains($0) }
    }

    /// A lowercase slug: a letter, then up to 31 letters, digits or hyphens.
    private static func slug(_ s: String) -> Bool {
        let u = Array(s.unicodeScalars)
        guard (1...32).contains(u.count), ("a"..."z").contains(u[0]) else { return false }
        return u.allSatisfy { ("a"..."z").contains($0) || ("0"..."9").contains($0) || $0 == "-" }
    }

    private static func nonce(_ s: String) -> Bool {
        let u = Array(s.unicodeScalars)
        guard (1...64).contains(u.count) else { return false }
        return u.allSatisfy { ("a"..."z").contains($0) || ("A"..."Z").contains($0) || ("0"..."9").contains($0) || $0 == "-" || $0 == "_" }
    }

    /// A positive whole number of milliseconds in its one spelling: no sign, no leading zero.
    private static func number(_ s: String) -> Int64? {
        let u = Array(s.unicodeScalars)
        guard (1...19).contains(u.count), ("1"..."9").contains(u[0]), u.allSatisfy({ ("0"..."9").contains($0) }) else { return nil }
        return Int64(s)
    }

    /// Whether a value can stand on one line of a challenge: not empty, within its limit in
    /// UTF-8 bytes, no control or format character (a bidirectional override would change what
    /// the owner reads at the prompt), no line or paragraph separator, no replacement
    /// character, and no white space at either end.
    static func value(_ v: String, limit: Int) -> Bool {
        let u = Array(v.unicodeScalars)
        guard let first = u.first, let last = u.last, v.utf8.count <= limit, !space(first), !space(last) else { return false }
        return u.allSatisfy {
            let category = $0.properties.generalCategory
            return category != .control && category != .format && $0.value != 0x2028 && $0.value != 0x2029 && $0.value != 0xFFFD && !hidden($0)
        }
    }

    /// Unicode White_Space, as the service's trim reads it.
    private static func space(_ s: Unicode.Scalar) -> Bool {
        switch s.value {
        case 0x09...0x0D, 0x20, 0x85, 0xA0, 0x1680, 0x2000...0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000: return true
        default: return false
        }
    }

    /// What the prompt says before the challenge's own summary, by its action, or nil for an
    /// action this host does not know. Only these are challenges: a slug made to look like one
    /// (pub1ish) has no heading of its own to pass under, and is never signed.
    static func heading(_ action: String) -> String? {
        switch action {
        case "publish": return "Approve publishing"
        case "run-on-mac": return "Run this on the Mac"
        case "enrol-key": return "Trust a new fingerprint key"
        case "dismiss-warning": return "Dismiss a fingerprint warning"
        case "pair-device": return "Give a device chat"
        case "forget-key": return "Forget a fingerprint key"
        case "send-message": return "Send this message"
        case "verify-contact": return "Trust this person"
        case "signal-approvers": return "Change who approves Signal messages"
        default: return nil
        }
    }
}

/// What the host's own sheet says while the biometric is asked for (docs/design/step-up.md,
/// "What the owner sees"): the words about to be signed, in the host's own drawing. One step
/// (owner, 2026-12-24): there is never a Confirm before the biometric, for any action. It comes
/// by itself over these words, after a pause that is not a step (StepUpGate): once they are in
/// front, their end seen, and have been for `settle`. Nothing in it is the bundle's. The lines
/// hold whatever the action is of, whole: a message's words and its file, a command, a picture.
struct StepUpConfirmation: Equatable {
    /// The kind of action, by the host's own words for it.
    let heading: String
    /// The challenge's summary line.
    let summary: String
    /// The detail the challenge holds the digest of.
    let lines: [StepUpChallenge.Line]
    /// When the challenge lapses, Unix milliseconds.
    let expires: Int64

    /// How long the words are in view, their end seen, before the biometric, in milliseconds:
    /// every action, whether they fit or were scrolled. Without it a face, or a finger resting on
    /// a sensor, signs in the frame the sheet appears, and a slip on the card's button cannot be
    /// stopped. Android's host pauses the same (StepUpConfirm.SETTLE_MS).
    static let settle: Int64 = 1000

    /// Whether the end of what is drawn counts as seen, after a layout or a scroll. It counts
    /// only for the layout it was seen in: when what is drawn grows, or its room shrinks
    /// (`changed`), it is asked again from where the sheet is now (`end`). Android's host does
    /// the same (StepUpConfirm.Gate.laid).
    static func read(was: Bool, changed: Bool, end: Bool) -> Bool {
        changed ? end : was || end
    }

    /// Whether a scrolled column `content` points tall, in a viewport `viewport` points tall
    /// scrolled to `offset`, shows its end: all of it fits, or it is scrolled to within a point
    /// of the bottom. A column not laid out yet (no viewport, or no content) has not been seen.
    static func atEnd(offset: Double, viewport: Double, content: Double) -> Bool {
        viewport > 0 && content > 0 && (content <= viewport || offset + viewport >= content - 1)
    }
}

/// One tap, one prompt (docs/design/step-up.md), as Android's host holds it (StepUp.Touches).
/// An approval is shown only when the owner's tap on an approval button began it: the activation
/// of a pad button the module marked as one that asks for the biometric, and the
/// host.step_up_sign made while that activation is being handled. A module can neither make one
/// nor spend it later, nor spend one of another button's. One that starts within `quiet` of
/// another's end has its biometric wait out the quiet. Times are uptime milliseconds.
struct StepUpTouches {
    static let quiet: Int64 = 3000
    private var armed = false
    private var ended: Int64?

    /// An approval button was activated: what it runs may begin an approval, until `tapDone`.
    mutating func tap() { armed = true }
    /// The activation has been handled: what was not begun in it is not begun by it.
    mutating func tapDone() { armed = false }
    /// An approval ended at `at`, however it ended.
    mutating func end(at: Int64) { ended = at; armed = false }

    /// An approval begins at `now`: the earliest time its biometric may come, or nil when no
    /// approval button's activation is being handled. The activation is spent either way.
    mutating func begin(now: Int64) -> Int64? {
        let tap = armed
        armed = false
        guard tap else { return nil }
        return ended.map { max(now, $0 + Self.quiet) } ?? now
    }
}

/// The one gate every biometric prompt passes, as Android's (StepUpConfirm.Gate), and the one
/// place the sheet's rule is held: the biometric is asked for only once the words are visible
/// (the sheet in front, and the end of them on screen as they are laid out now) and have been so,
/// unchanged, for `StepUpConfirmation.settle`. Words that fit and words that had to be scrolled
/// go through the same tests. A sheet that was in front and then was not, before the prompt, is
/// over: no prompt rises after whatever came over the words, and no button raises one. Each
/// change answers whether to time the wait from now.
struct StepUpGate {
    private(set) var inFront = false, broken = false, settled = false, read = false, tall = false, asked = false
    private var laid = (viewport: -1.0, content: -1.0)

    var visible: Bool { !asked && !broken && inFront && read }
    var ready: Bool { visible && settled }

    /// Whether the biometric is to be asked for now. True once at most.
    mutating func ask() -> Bool {
        guard ready else { return false }
        asked = true
        return true
    }

    private mutating func changed(was: Bool, moved: Bool) -> Bool {
        if asked { return false }
        if !visible {
            settled = false
            return false
        }
        if was && !moved { return false }
        settled = false
        return true
    }

    /// The sheet's scene came to the front or left it.
    mutating func front(_ has: Bool) -> Bool {
        let was = visible
        if !has && inFront && !asked { broken = true }
        inFront = has
        return changed(was: was, moved: false)
    }

    /// The wait's time has passed: it counts only for words that are visible still.
    mutating func settle() {
        if visible { settled = true }
    }

    /// The column was laid out or scrolled.
    mutating func layout(offset: Double, viewport: Double, content: Double) -> Bool {
        let was = visible
        if viewport > 0 && content > viewport { tall = true }
        let end = StepUpConfirmation.atEnd(offset: offset, viewport: viewport, content: content)
        let moved = laid != (viewport, content)
        read = StepUpConfirmation.read(was: read, changed: moved, end: end)
        laid = (viewport, content)
        return changed(was: was, moved: moved)
    }
}

extension StepUpChallenge {
    /// The sheet for this challenge with the detail text `shown`, or nil when that text is not
    /// what the challenge was made over, or the action has no heading: nothing is then shown
    /// and nothing signed.
    func confirmation(shown: String) -> StepUpConfirmation? {
        guard let heading = Self.heading(action), let lines = lines(shown: shown) else { return nil }
        return StepUpConfirmation(heading: heading, summary: summary, lines: lines, expires: expires)
    }
}
