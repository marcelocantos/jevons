// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
import Foundation

let root = URL(fileURLWithPath: CommandLine.arguments[1])
var missing = false
for name in ["jevons-chat.db", "jevons-chat.db-wal", "jevons-chat.db-shm", "jevons-device.db", "bundles"] {
    let path = root.appendingPathComponent(name)
    let excluded = try? path.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup
    if excluded != true { print("Missing backup exclusion", name); missing = true }
}
exit(missing ? 1 : 0)
