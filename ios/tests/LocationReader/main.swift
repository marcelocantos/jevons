// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

let reader = LocationReader()
let end: Int64 = 1_800_000_000_000
let now = end - 500
let phone = Process()
let output = Pipe()
phone.executableURL = URL(fileURLWithPath: "/usr/bin/java")
phone.arguments = ["-cp", CommandLine.arguments[1], "com.canticode.jevons.ReaderFixture", reader.publicKey, String(end)]
phone.standardOutput = output
try phone.run()
let bytes = output.fileHandleForReading.readDataToEndOfFile()
phone.waitUntilExit()
precondition(phone.terminationStatus == 0)
let lines = String(decoding: bytes, as: UTF8.self).split(separator: "\n").map(String.init)
precondition(lines.count == 3)
let id = lines[0], envelope = lines[1], blob = Data(base64Encoded: lines[2])!
let key = try reader.open(envelope, id: id, until: end, now: now)
let fix = try LocationReader.position(blob, key: key, id: id, until: end, now: now)
precondition(fix["acc"] as? Double == 12 && fix["seq"] as? Int64 == 1)
precondition(fix["lat"] as? Double == 10 && fix["lon"] as? Double == 20)
precondition((try? LocationReader().open(envelope, id: id, until: end, now: now)) == nil)
precondition((try? reader.open(envelope, id: id, until: end + 1, now: now)) == nil)
precondition((try? reader.open(envelope, id: id, until: end, now: end)) == nil)
precondition((try? LocationReader.position(blob, key: key, id: id, until: end, now: end)) == nil)
var damaged = blob
damaged[damaged.endIndex - 1] ^= 1
precondition((try? LocationReader.position(damaged, key: key, id: id, until: end, now: now)) == nil)
print("PASS Android publication to iPad reader, process binding, expiry and authentication")
