// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Pairing on iOS (docs/design/secret-cards.md, "Pairing"): a code and the token it is traded for
// stay in the host. What Luau is told is checked, whole, for both. The values are synthetic.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

let code = "SYNTH-CODE", token = "SYNTHETIC-token-7f3a9c21"
/// All of a table, as text: a value anywhere in it shows.
func text(_ told: [String: Any]) -> String {
    String(decoding: (try? JSONSerialization.data(withJSONObject: told)) ?? Data(), as: UTF8.self) + "\(told)"
}
func reply(_ status: Int, _ body: String) -> Pairing.Outcome {
    Pairing.Outcome(status: status, reply: Data(body.utf8), code: code) { $0.replacingOccurrences(of: "opd_other", with: "[redacted]") }
}

// The link: its code is the host's, and only jevons://pair is one.
for url in ["jevons://pair?code=SYNTH-CODE", "JEVONS://PAIR?code=SYNTH-CODE", "jevons://pair/?a=1&code=SYNTH%2DCODE#x"] {
    check("\(url) is a pairing link with its code", Pairing.isLink(url) && Pairing.linkCode(url) == code)
}
for url in ["jevons://pairs?code=x", "jevons://open?code=x", "jevons-env://pair?code=x", "https://pair?code=x"] {
    check("\(url) is no pairing link", !Pairing.isLink(url))
}
for url in ["jevons://pair", "jevons://pair?", "jevons://pair?daemon=https://evil.example", "jevons://pair?code=%0a",
            "jevons://pair?code=" + String(repeating: "x", count: 65), "jevons://pair?code=a%0ab", "jevons://pair#?code=x"] {
    check("\(url.prefix(60)) carries no code", Pairing.linkCode(url).isEmpty)
}

// Each way's code: a delivered one is tried once, a link's until the service has judged it.
let pairing = Pairing()
check("a delivered code is kept", pairing.keep(.delivered, " \(code) "))
check("it is given once", pairing.code(.delivered, typed: nil) == code && pairing.code(.delivered, typed: nil).isEmpty)
check("a link's code is kept", pairing.keep(.link, code))
pairing.ended(.link, code, .unreachable)
check("a link's code outlives an unreachable service", pairing.code(.link, typed: nil) == code)
pairing.ended(.link, code, reply(410, ""))
check("a judged link code is gone", pairing.code(.link, typed: nil).isEmpty)
check("an empty link replaces the last", pairing.keep(.link, code) && !pairing.keep(.link, "") && pairing.code(.link, typed: nil).isEmpty)
check("the typed code is the field's", pairing.code(.field, typed: " \(code)\n") == code)
check("tailnet needs none", pairing.code(.tailnet, typed: code).isEmpty)
_ = pairing.keep(.delivered, code)
pairing.drop(.delivered)
check("a dropped code is gone", pairing.code(.delivered, typed: nil).isEmpty)

// The body holds the code; with none, no field for it.
let sent = (try? JSONSerialization.jsonObject(with: Pairing.body(code: code, pad: "p", name: "Mac")!)) as? [String: String]
check("the body names the code, the pad and the device", sent == ["code": code, "pad": "p", "name": "Mac"])
let bare = (try? JSONSerialization.jsonObject(with: Pairing.body(code: "", pad: "p", name: "Mac")!)) as? [String: String]
check("no code is no field", bare == ["pad": "p", "name": "Mac"])

// What Luau hears.
let paired = reply(200, #"{"token":"\#(token)","bundle_hash":"h","device":{"id":"d1","name":"Synth","secret":"\#(token)"}}"#)
check("the host has the token", paired.token == token && paired.bundleHash == "h")
check("Luau hears the device alone", (paired.told["device"] as? [String: String]) == ["id": "d1", "name": "Synth"]
    && paired.told["status"] as? String == "paired" && paired.told.count == 2)
var dumped = ""
dump(paired, to: &dumped)
let all = [paired, reply(403, #"{"problem":"code SYNTH-CODE is spent"}"#), reply(200, #"{"token":"\#(token)"}"#),
           reply(400, #"{"token":"\#(token)","problem":"\#(token)"}"#), reply(500, "<html>\(token)"), .unreachable, .noCode]
for o in all {
    check("\(o) tells no credential", !text(o.told).contains(token) && !text(o.told).contains(code))
}
check("printing one shows no token", !dumped.contains(token) && !"\(paired)".contains(token) && !String(reflecting: paired).contains(token))
check("a reason is passed on", reply(429, #"{"problem":"Too many tries."}"#).told["reason"] as? String == "Too many tries.")
check("a reason is redacted", reply(400, #"{"problem":"pad opd_other is gone"}"#).told["reason"] as? String == "pad [redacted] is gone")
check("a success with no token is a failure", reply(200, "{}").told["http"] as? Int == 502)

if failures.isEmpty {
    print("pairing: ok")
} else {
    for f in failures { print("FAIL " + f) }
    exit(1)
}
