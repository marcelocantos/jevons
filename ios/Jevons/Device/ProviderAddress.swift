// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// The only addresses a voice grant may send the microphone or a reply to
/// (DirectVoice). Foundation alone, so its test builds without the app.
enum ProviderAddress {
    /// The providers, by scheme and host: a service that is not what it
    /// should be still cannot aim the microphone anywhere else.
    static let providers: Set<String> = ["wss://stt-rt.soniox.com", "https://texttospeech.googleapis.com"]

    /// Whether url may be used: one of `providers`, over TLS on its usual
    /// port, with no user in it. With lab, loopback too, where the lab's own
    /// fake provider runs.
    static func allowed(_ url: String, lab: Bool) -> Bool {
        guard let u = URLComponents(string: url), URL(string: url) != nil,
              let scheme = u.scheme?.lowercased(), let host = u.host?.lowercased(), !host.isEmpty,
              u.user == nil, u.password == nil
        else { return false }
        if lab, host == "127.0.0.1", scheme == "http" || scheme == "ws" { return true }
        return u.port == nil && providers.contains("\(scheme)://\(host)")
    }
}
