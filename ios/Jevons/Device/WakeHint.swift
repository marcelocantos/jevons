// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Foundation

/// A closed-app wake carries {"aps":{"content-available":1}} and nothing else
/// (docs/design/wake.md). Anything more is not ours and is ignored. Foundation
/// only, so a test can run it without the app, and shared with the
/// notification extension.
enum WakeHint {
    static func isSync(_ userInfo: [AnyHashable: Any]) -> Bool {
        guard userInfo.count == 1, let aps = userInfo["aps"] as? [String: Any], aps.count == 1 else { return false }
        return (aps["content-available"] as? NSNumber)?.intValue == 1
    }

    /// An alert wake's opaque ref: 32 lower-case hex digits beside the aps
    /// dictionary, and nothing else. It names an alert only to the service.
    static func alertRef(_ userInfo: [AnyHashable: Any]) -> String? {
        guard userInfo.count == 2, userInfo["aps"] is [String: Any], let ref = userInfo["ref"] as? String,
              ref.utf8.count == 32, ref.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) })
        else { return nil }
        return ref
    }
}
