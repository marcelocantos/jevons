// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#if targetEnvironment(simulator) && JEVONS_SIM_LAB
import Foundation

/// The simulator lab talks only to its own daemon, on an ephemeral loopback
/// port. A device build cannot compile this, even with the lab flag set.
enum SimLab {
    static func stream() -> String {
        guard let dir = try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                     appropriateFor: nil, create: false) else { return "" }
        guard let value = try? String(contentsOf: dir.appendingPathComponent("lab-hold"), encoding: .utf8),
              ["audio", "pairing", "expiring"].contains(value) else { return "" }
        return value
    }

    /// The simulator's microphone: a file the journey puts in the app's
    /// support directory (16 kHz, 16-bit, mono), or silence.
    static func microphone() -> Data {
        guard let dir = try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                     appropriateFor: nil, create: false) else { return Data() }
        return (try? Data(contentsOf: dir.appendingPathComponent("lab-mic.pcm"))) ?? Data()
    }

    static let origin: URL = {
        let given = ProcessInfo.processInfo.environment["LAB_PORT"] ?? ""
        guard let port = UInt16(given), port >= 49152,
              let url = URL(string: "http://127.0.0.1:\(port)") else {
            fputs("Jevons simulator lab refused to start: LAB_PORT must be an ephemeral port, 49152 or above\n", stderr) // host-log(fputs): the lab runner reads why, before any replica exists
            exit(1)
        }
        return url
    }()
}
#endif
