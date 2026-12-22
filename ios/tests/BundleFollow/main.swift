// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

func check(_ condition: Bool, line: Int = #line) {
    if !condition { fputs("Bundle follow failed at line \(line)\n", stderr); exit(1) }
}

let A = String(repeating: "a", count: 64)
let B = String(repeating: "b", count: 64)
let C = String(repeating: "c", count: 64)

let sources = ["jevons": "return {}", "bundle_hash": "error('wrong')"]
let digest = BundleFollow.digest(sources)
let body = PadBundle.Envelope(hash: digest, entry: "jevons", modules: sources)
guard let verified = PadBundle(body, expected: digest) else { fputs("valid bundle refused\n", stderr); exit(1) }
check(verified.modules["bundle_hash"] == "return \"\(digest)\"")
check(PadBundle(body, expected: B) == nil)
let stale = PadBundle.Envelope(hash: A, entry: "jevons", modules: sources)
check(PadBundle(stale, expected: digest) == nil)
check(PadBundle(stale, expected: A) == nil)

var hold = BundleHold()
func decide(_ now: Int64, _ written: BundleFact? = nil, served: String = digest,
            fetching: String = "", candidate: PadBundle? = verified) -> BundleFollow.Decision {
    BundleFollow.decide(served: served, at: 5, running: A, fetching: fetching,
                        candidate: candidate, hold: hold, now: now, written: written)
}
check(decide(0, served: C, fetching: B) == .fetch)
check(decide(0, served: C, fetching: C) == .none)
check(decide(0, candidate: nil) == .fetch)
hold.observe("composer", began: 1, wallOffset: 0)
check(decide(1) == .load)
hold.observe("pairing", began: 2, wallOffset: 0)
guard case .write(let first) = decide(3) else { fputs("no hold\n", stderr); exit(1) }
check(first.until == 2 + BundleFollow.pairHoldMs)
check(decide(4, first) == .none)
check(decide(4) == .write(first))
hold.observe("audio", began: 5, wallOffset: 0)
check(decide(first.until, first) == .load)
hold.observe("", began: 0, wallOffset: 0)
hold.observe("audio", began: 10, wallOffset: 0)
check(hold.until == 10 + BundleFollow.audioHoldMs)
hold.observe("", began: 0, wallOffset: 0)
// The bridge reports the wall limit with a module and duration.
var attempts = BundleRecords()
check(attempts.failure(verified, at: 5, stage: "init", module: "topics",
                             error: "topics:1258: time limit exceeded (250 ms)")?.kind == "timeout")
check(attempts.failure(verified, at: 5, stage: "load", module: "topics", error: "syntax error") == nil)
let refusal = attempts.failure(verified, at: 5, stage: "load", module: "topics", error: "syntax error")
check(refusal?.module == "topics" && refusal?.stage == "load")
check(decide(6, refusal) == .none)
check(decide(6, refusal, served: C) == .fetch)

var records = BundleRecords()
let failed: BundleRecords.Store = { _, _ in throw CocoaError(.fileWriteUnknown) }
records.accepted(digest, now: 42)
do { try records.report(failed); check(false) } catch {}
check(!records.reported)
try records.report { key, value in
    check(key == "running_bundle" && value?.contains(digest) == true)
    return false
}
check(records.reported)
if let refusal {
    do { try records.record(refusal, failed); check(false) } catch {}
    check(records.written == nil)
    try records.record(refusal) { _, _ in false }
    check(records.written == refusal)
}

// Execute the actual device statement, including its change guard.
let db = Process(), output = Pipe()
db.executableURL = URL(fileURLWithPath: "/usr/bin/sqlite3")
var sql = "CREATE TABLE pad_state(pad_id,key,value,at,UNIQUE(pad_id,key));"
for at in [1, 2] {
    sql += BundleFollow.replace.replacingOccurrences(of: "?,?,?,?", with: "'p','gap','audio',\(at)")
    sql += "; SELECT changes(),at FROM pad_state;"
}
db.arguments = [":memory:", sql]
db.standardOutput = output
try db.run()
db.waitUntilExit()
check(db.terminationStatus == 0)
check(String(decoding: output.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self) == "1|1\n0|1\n")

let hash = BundleFollow.digest(["a": "x&y<z>", "jevons": "return \"hi\"\n", "bundle_hash": "return \"no\""])
check(hash == "720d8d2c914229086f7beb16f971284b3ac479df871c210f4e81271896eb950a")
print("bundle follow: ok")

let padded = try JSONEncoder().encode(body) + Data(repeating: 32, count: 4 << 20)
let oversized = URL(fileURLWithPath: "../build/apple/oversized-bundle.json")
try padded.write(to: oversized)
let disk = try? PadBundle.decode(PadBundle.Envelope.self, from: PadBundle.read(oversized))
try FileManager.default.removeItem(at: oversized)
if disk != nil { print("Oversized cache accepted") }
let deep = Data(("{\"ignored\":" + String(repeating: "[",count: 40) + "1" + String(repeating: "]",count: 40)
    + "," + String(decoding: try JSONEncoder().encode(body).dropFirst(), as: UTF8.self)).utf8)
check((try? PadBundle.decode(PadBundle.Envelope.self, from: deep)) == nil)
check((try? PadBundle.decode(PadBundle.Envelope.self, from: padded)) == nil)
check(disk == nil)

struct Vector: Decodable { let name, manifest, expected: String }
let vectors = try JSONDecoder().decode([Vector].self, from: Data(contentsOf: URL(fileURLWithPath: "../internal/padmod/vectors.json")))
var failures: [String] = []
for vector in vectors {
    let bytes = Data(vector.manifest.utf8)
    let modules = try? PadBundle.decode([String: String].self, from: bytes)
    if (modules.map(BundleFollow.digest) ?? "") != vector.expected { failures.append(vector.name) }
}
if !failures.isEmpty { print("Manifest disagreement", failures); exit(1) }

var observed = BundleRecords()
var faults: [String] = []
let wall: Int64 = 4_000_000, boot: Int64 = 100
hold.observe("audio", began: boot, wallOffset: wall - boot)
hold.observe("audio", began: boot, wallOffset: wall - boot - 3_600_000)
check(hold.wallUntil == wall + BundleFollow.audioHoldMs)
if decide(boot + BundleFollow.audioHoldMs) != .load { faults.append("clock rollback renewed hold") }
hold.observe("", began: 0, wallOffset: 0)
if observed.failure(verified, at: 5, stage: "init", module: "topics", error: "database busy") != nil {
    faults.append("single error refused")
}
for i in 1...2 {
    let fact = observed.failure(verified, at: 5, stage: "view", module: nil, error: "time limit exceeded (250 ms)")
    if fact?.kind != "timeout" || (try? fact?.json().contains("\"count\":\(i)")) != true || decide(0, fact) != .load {
        faults.append("missing timeout count \(i)")
    }
}
let gaps = Process(), results = Pipe()
gaps.executableURL = db.executableURL
let clear = BundleFollow.clearGaps.replacingOccurrences(of: "pad_id=?", with: "pad_id='p'")
let keep = clear.replacingOccurrences(of: "key<>?", with: "key<>'bundle_gap/b'")
let remove = clear.replacingOccurrences(of: "key<>?", with: "key<>''")
gaps.arguments = [":memory:", """
CREATE TABLE pad_state(pad_id,key,value,at,UNIQUE(pad_id,key));
INSERT INTO pad_state VALUES('p','bundle_gap/a','old',1),('p','bundle_gap/b','new',2),
('other','bundle_gap/a','other',1),('p','visibility','front',1);
\(keep); SELECT group_concat(value) FROM pad_state;
\(remove); SELECT group_concat(value) FROM pad_state;
"""]
gaps.standardOutput = results
try gaps.run()
gaps.waitUntilExit()
if String(decoding: results.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self) != "new,other,front\nother,front\n" {
    faults.append("obsolete gap survived")
}
if !faults.isEmpty { print(faults); exit(1) }
