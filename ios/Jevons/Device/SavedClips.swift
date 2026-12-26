// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// Removes the voice clips earlier builds saved. Dictation audio now lives
/// in memory only and is dropped once its words land (the owner,
/// 2026-12-15): nothing of the owner's voice is kept on the device. Earlier
/// builds kept a WAV per hosted listen in Application Support, in
/// "voice-clips"; the first start of this build deletes that directory and
/// everything in it. Starting again finds nothing and does nothing.
enum SavedClips {
    /// Where earlier builds kept them.
    static let directoryName = "voice-clips"

    /// Deletes the old store under `root`: the files removed, or nil when
    /// there was none.
    static func purge(under root: URL) -> Int? {
        let fm = FileManager.default
        let dir = root.appendingPathComponent(directoryName, isDirectory: true)
        guard fm.fileExists(atPath: dir.path) else { return nil }
        let files = (try? fm.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil)) ?? []
        var removed = 0
        for file in files where (try? fm.removeItem(at: file)) != nil { removed += 1 }
        if (try? fm.removeItem(at: dir)) == nil {
            HostLog.w("voice", "the old voice-clips directory could not be removed")
        }
        return removed
    }

    /// The app's own purge, off the main thread, logged with a count and
    /// nothing else.
    static func purgeInBackground() {
        Task.detached(priority: .utility) {
            #if JEVONS_MAC_LAB
            let support: URL? = MacLab.directory(.applicationSupportDirectory)
            #else
            let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            #endif
            guard let root = support,
                  let removed = purge(under: root) else { return }
            HostLog.i("voice", "deleted \(removed) saved voice clips")
        }
    }
}
