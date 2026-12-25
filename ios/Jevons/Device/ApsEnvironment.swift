// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// The APNs environment this build is signed for, read from its own
/// aps-environment entitlement, so the service sends a token to the gateway
/// that issued it (docs/design/wake.md): a token from one environment is
/// refused by the other. Foundation only, so a test can run it without the
/// app.
enum ApsEnvironment {
    /// A build with a provisioning profile (development or ad hoc) says it in
    /// the profile's entitlements. One without (App Store, TestFlight) is
    /// production. A simulator registers with the sandbox. nil when the
    /// profile is there and grants no push at all.
    static func read(profile: Data?, simulator: Bool) -> String? {
        if simulator { return "development" }
        guard let profile else { return "production" }
        // The profile is a signed envelope around a property list.
        guard let start = profile.range(of: Data("<?xml".utf8)),
              let end = profile.range(of: Data("</plist>".utf8), in: start.lowerBound..<profile.endIndex),
              let plist = try? PropertyListSerialization.propertyList(from: profile[start.lowerBound..<end.upperBound], format: nil) as? [String: Any],
              let entitlements = plist["Entitlements"] as? [String: Any],
              let env = entitlements["aps-environment"] as? String,
              env == "development" || env == "production"
        else { return nil }
        return env
    }

    static let current: String? = {
        #if targetEnvironment(simulator)
        let simulator = true
        #else
        let simulator = false
        #endif
        let profile = Bundle.main.url(forResource: "embedded", withExtension: "mobileprovision").flatMap { try? Data(contentsOf: $0) }
        return read(profile: profile, simulator: simulator)
    }()
}
