// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What modules kept in the Keychain goes, and nothing else does. The folder is this test's own.

import Foundation
import Security

var failures: [String] = []
func check(_ what: String, _ holds: Bool) { if !holds { failures.append(what) } }

// (FileManager's temporary folder is the system's whatever TMPDIR says, and the test sandbox gives a TMPDIR.)
let scratch = URL(fileURLWithPath: ProcessInfo.processInfo.environment["TMPDIR"] ?? NSTemporaryDirectory(), isDirectory: true)
let folder = scratch.appendingPathComponent("module-leftovers-" + UUID().uuidString, isDirectory: true)
try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
let kept = ["com.canticode.jevons.pad-token.daemon", "com.canticode.jevons.modules.x", "notes"]
for name in kept + ["com.canticode.jevons.module.cars", "com.canticode.jevons.module.car.override"] {
    try Data("synthetic".utf8).write(to: folder.appendingPathComponent(name))
}
func names() -> Set<String> { Set((try? FileManager.default.contentsOfDirectory(atPath: folder.path)) ?? []) }
check("it says all are gone", ModuleLeftovers.retire(in: folder))
check("the modules' entries go and the token stays: \(names().sorted())", names() == Set(kept))
check("a second start has nothing to do", ModuleLeftovers.retire(in: folder) && names() == Set(kept))
check("a folder never made is no fault", ModuleLeftovers.retire(in: folder.appendingPathComponent("none")))
check("the Keychain query names that service, and no wider", ModuleLeftovers.query.count == 2
    && ModuleLeftovers.query[kSecAttrService as String] as? String == "com.canticode.jevons.module"
    && ModuleLeftovers.query[kSecClass as String] as? String == kSecClassGenericPassword as String)
try? FileManager.default.removeItem(at: folder)

if failures.isEmpty {
    print("module leftovers: ok")
} else {
    for f in failures { print("FAIL " + f) }
    exit(1)
}
