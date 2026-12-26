// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The iOS host's provider allow-list (Jevons/Device/ProviderAddress.swift)
// against the hostile forms the confirming review tried (2026-12-14). An
// address is allowed only if URLSession would reach the provider itself.

import Foundation

var failures: [String] = []

for url in ["wss://stt-rt.soniox.com/transcribe-websocket"] {
    if !ProviderAddress.allowed(url, lab: false) { failures.append("refused \(url)") }
}

let hostile = [
    "wss://stt-rt.soniox.com\\@evil.example/x",
    "wss://stt-rt.soniox.com@evil.example/x",
    "wss://evil.example#@stt-rt.soniox.com/x",
    "wss://evil.example/?@stt-rt.soniox.com",
    "wss://stt-rt.soniox.com:443@evil.example/",
    "wss://stt-rt.soniox.com%2eevil.example/",
    "wss://stt-rt%2Esoniox.com/x",
    "wss://stt-rt.soniox.com%00.evil.example/",
    "wss://stt-rt.soniox.com%40evil.example/",
    "wss://stt-rt.soniox.com\u{3002}evil.example/",
    "wss://stt-rt.soniox\u{3002}com/x",
    "wss://stt-rt.soniox.com\t.evil.example/",
    "wss://stt-rt.soniox.com\n.evil.example/",
    "wss://stt-rt.soniox.com /x",
    "wss://stt-rt.soniox.com.:443/x",
    "wss://stt-rt.soniox.com./x",
    "wss://stt-rt.soniox.com:8443/x",
    "wss://stt-rt.soniox.com:/x",
    "WSS://STT-RT.SONIOX.COM/x",
    "wss://\u{17F}tt-rt.soniox.com/x",
    "wss://stt-rt.\u{17F}oniox.com/x",
    "https://stt-rt.soniox.com/x",
    "wss://texttospeech.googleapis.com/x",
    "http://127.0.0.1:9/x",
    "ws://127.0.0.1.evil.example/x",
    "ws://127.1/x",
    "wss:stt-rt.soniox.com",
    "wss:///stt-rt.soniox.com",
    "wss://[::ffff:127.0.0.1]/x",
    "//stt-rt.soniox.com/x",
    "wss://evil.example/transcribe-websocket",
    "",
]
for url in hostile {
    // Allowed only where the URL the request is built from reaches the
    // provider itself, on its usual port, over the provider's own scheme.
    guard ProviderAddress.allowed(url, lab: false) else { continue }
    let u = URL(string: url)
    let reached = "\(u?.scheme?.lowercased() ?? "")://\(u?.host?.lowercased() ?? "")"
    if !ProviderAddress.providers.contains(reached) || u?.port != nil || u?.user != nil {
        failures.append("allowed \(String(reflecting: url)), which reaches \(reached)")
    }
}
// These name another host, port or scheme outright: never allowed.
for url in ["wss://evil.example/x", "wss://stt-rt.soniox.com:8443/x", "https://stt-rt.soniox.com/x",
            // Spoken replies come through the Mac: Google's key has no short-lived form.
            "https://texttospeech.googleapis.com/v1/text:synthesize", "wss://stt-rt.soniox.com@evil.example/x", "http://127.0.0.1:9/x"] {
    if ProviderAddress.allowed(url, lab: false) { failures.append("allowed \(url)") }
}
// The lab's loopback, and only in the lab.
if !ProviderAddress.allowed("ws://127.0.0.1:9/x", lab: true) { failures.append("the lab refused loopback") }
for url in ["ws://127.0.0.2:9/x", "ws://127.0.0.1.evil.example/x", "ws://127.1/x"] {
    if ProviderAddress.allowed(url, lab: true) { failures.append("the lab allowed \(url)") }
}

if failures.isEmpty {
    print("provider address: ok, \(hostile.count) hostile forms")
} else {
    for f in failures { print("FAIL " + f) }
    exit(1)
}
