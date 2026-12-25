// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

func check(_ condition: Bool, line: Int = #line) {
    if !condition { fputs("APNs environment failed at line \(line)\n", stderr); exit(1) }
}

func profile(_ entitlements: [String: Any]) -> Data {
    let plist = try! PropertyListSerialization.data(fromPropertyList: ["Name": "test", "Entitlements": entitlements],
                                                    format: .xml, options: 0)
    // As on disk: a signed envelope with binary around the property list.
    return Data([0x30, 0x82, 0x3c, 0x3f]) + plist + Data([0x00, 0xa0, 0x82])
}

check(ApsEnvironment.read(profile: profile(["aps-environment": "development"]), simulator: false) == "development")
check(ApsEnvironment.read(profile: profile(["aps-environment": "production"]), simulator: false) == "production")
// A profile without push grants none: the service is told nothing.
check(ApsEnvironment.read(profile: profile(["get-task-allow": true]), simulator: false) == nil)
check(ApsEnvironment.read(profile: profile(["aps-environment": "staging"]), simulator: false) == nil)
check(ApsEnvironment.read(profile: Data("garbage".utf8), simulator: false) == nil)
// No profile: App Store or TestFlight.
check(ApsEnvironment.read(profile: nil, simulator: false) == "production")
check(ApsEnvironment.read(profile: nil, simulator: true) == "development")
// The real profile the iPad's build is signed with, when this Mac has it.
let real = FileManager.default.homeDirectoryForCurrentUser
    .appendingPathComponent("Library/Developer/Xcode/UserData/Provisioning Profiles")
if let names = try? FileManager.default.contentsOfDirectory(atPath: real.path) {
    for name in names where name.hasSuffix(".mobileprovision") {
        let data = try! Data(contentsOf: real.appendingPathComponent(name))
        if data.range(of: Data("match Development com.canticode.jevons<".utf8)) != nil {
            check(ApsEnvironment.read(profile: data, simulator: false) == "development")
        }
    }
}
print("aps environment ok")
