// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// Says, in Documents/spyder-busy, whether the app is listening or
/// playing, so Spyder never replaces it with an unattended install
/// mid-dictation or mid-reply (spyder T315). Spyder reads the file over
/// house_arrest (a development build's container):
///
///     state=recording|playing|idle
///     at=<unix milliseconds of the write>
///
/// iOS gives Spyder no way to see the app's process, so while busy the file
/// is rewritten every heartbeat; a claim that stops being rewritten (the
/// app suspended or killed) is not believed.
@MainActor
final class BusyState {
    static let shared = BusyState()
    static let fileName = "spyder-busy"
    static let heartbeat: TimeInterval = 10

    var dictating = false { didSet { if dictating != oldValue { update() } } }
    var listening = false { didSet { if listening != oldValue { update() } } }
    /// Hosted recognition streams the microphone to the daemon.
    var capturing = false { didSet { if capturing != oldValue { update() } } }
    var playing = false { didSet { if playing != oldValue { update() } } }
    /// The speech synthesiser is saying something.
    var speaking = false { didSet { if speaking != oldValue { update() } } }
    private(set) var streamingSince: Int64 = 0
    var changed: (() -> Void)?
    private var timer: Timer?

    private init() { update() }

    private var state: String { dictating || listening || capturing ? "recording" : playing || speaking ? "playing" : "idle" }

    private func update() {
        if state == "idle" { streamingSince = 0 }
        else if streamingSince == 0 { streamingSince = BundleFollow.elapsed }
        changed?()
        timer?.invalidate()
        timer = nil
        write()
        guard state != "idle" else { return }
        timer = Timer.scheduledTimer(withTimeInterval: Self.heartbeat, repeats: true) { _ in
            Task { @MainActor in BusyState.shared.write() }
        }
    }

    private func write() {
        #if JEVONS_MAC_LAB
        let dir = MacLab.directory(.documentDirectory)
        #else
        guard let dir = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first else { return }
        #endif
        let file = dir.appendingPathComponent(Self.fileName)
        let text = "state=\(state)\nat=\(Int64(Date().timeIntervalSince1970 * 1000))\n"
        do {
            try Data(text.utf8).write(to: file, options: .atomic)
        } catch {
            // A file that may say less than the truth is worse than none:
            // without one Spyder waits for the device to be locked.
            try? FileManager.default.removeItem(at: file)
        }
    }
}
