// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// HostLog on iOS (🎯T1483): lines are redacted as Android redacts them, wait while no replica is
// open, reach it in order once it is, and a line the bound turned away is counted, not lost
// silently.

import Foundation

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }
func object(_ line: String) -> [String: Any] {
    (try? JSONSerialization.jsonObject(with: Data(line.utf8))) as? [String: Any] ?? [:]
}
/// Lets the main queue deliver what was dispatched to it.
func drain() { RunLoop.main.run(until: Date().addingTimeInterval(0.05)) }

// Redaction: a registered secret, a pad token, a bearer credential and a private URL segment.
HostLog.secret("keychain-value-123")
HostLog.secret("short")
HostLog.secretURL(URL(string: "https://jevons.example/privatepath123/")!)
let red = HostLog.redact("""
    a keychain-value-123 b opd_ABCDEFGHIJKLMNOPQRSTUV c Bearer abcdefghijk \
    https://host.example/s3cr3tsegment/x https://host.example/v1/pad privatepath123 short
    """)
check("a registered secret is blanked", !red.contains("keychain-value-123"))
check("a pad token is blanked, its prefix kept", red.contains("opd_[redacted]") && !red.contains("ABCDEFGHIJ"))
check("a bearer credential is blanked, the scheme kept", red.contains("Bearer [redacted]"))
check("a URL's private segment is blanked", red.contains("https://host.example/[redacted]/x"))
check("the service's own routes stay", red.contains("https://host.example/v1/pad"))
check("the service address's private segment is a secret everywhere", !red.contains("privatepath123"))
check("a value too short to be a secret stays", red.contains("short"))
let fields = HostLog.redactValue(["token": "anything", "note": "Bearer abcdefghijk", "list": ["opd_ABCDEFGHIJKLMNOPQRSTUV"]]) as! [String: Any]
check("a credential field is blanked whatever it holds", fields["token"] as? String == "[redacted]")
check("tables and lists are walked", (fields["list"] as? [String])?.first == "opd_[redacted]")

// Before a replica is open, lines wait; past the bound the oldest go, and are counted.
for n in 0..<(HostLog.waitingLimit + 5) { HostLog.i("test", "line \(n)") }
HostLog.module(["module", ["k": "v"], NSNull()])
var got: [String] = []
HostLog.attach { lines in got.append(contentsOf: lines) }
drain()
check("what waited is delivered, within the bound, after the count", got.count == HostLog.waitingLimit + 1)
check("the count of lines the bound turned away leads", (object(got.first ?? "")["message"] as? String) == "6 earlier lines could not be kept")
check("the oldest went first", got.count > 1 && (object(got[1])["message"] as? String) == "line 6")
check("a module's line keeps its values as JSON", (object(got.last ?? "")["message"] as? String) == "module {\"k\":\"v\"} nil")
check("a module's line is tagged module", (object(got.last ?? "")["tag"] as? String) == "module")

// Once attached, a line is delivered as it is written.
got.removeAll()
HostLog.w("test", "after attach", ["pad_token": "x-x-x-x-x"])
drain()
check("an attached line is delivered alone", got.count == 1)
let after = object(got.last ?? "")
check("a line has its level, tag and redacted fields", after["level"] as? String == "warn"
      && after["tag"] as? String == "test" && (after["fields"] as? [String: Any])?["pad_token"] as? String == "[redacted]")
check("a line has its time", (after["t"] as? Int64 ?? 0) > 0 || (after["t"] as? Double ?? 0) > 0)

// A replica that could not keep lines: the count travels with the next line.
got.removeAll()
HostLog.unwritten(3)
HostLog.e("test", "next")
drain()
check("lines the replica lost are counted in the next write", got.count == 2
      && (object(got[0])["message"] as? String) == "3 earlier lines could not be kept")

if failures.isEmpty {
    print("ok HostLog: redacted, held until the replica opens, delivered in order, losses counted")
} else {
    for f in failures { print("FAIL " + f) }
    exit(1)
}
