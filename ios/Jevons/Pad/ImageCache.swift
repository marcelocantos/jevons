// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
import UIKit

/// Where a module's image comes from.
enum ImageSource: Hashable {
    /// Base64-encoded image bytes.
    case data(String)
    /// A path on this service (`/v1/thread/attachment?...`), the staged picture.
    case service(String)
    /// An SF Symbol, optionally tinted.
    case symbol(String, tint: String?)

    /// Reads `url`, `data` or `symbol` (+ `color`) from an op or node.
    init?(_ m: [String: Any]) {
        if let s = m["symbol"] as? String {
            self = .symbol(s, tint: m["color"] as? String)
        } else if let d = m["data"] as? String, !d.isEmpty {
            self = .data(d)
        } else if let url = m["url"] as? String, url.hasPrefix("/v1/thread/attachment?") {
            self = .service(url)
        } else {
            return nil
        }
    }

    var key: String {
        switch self {
        case .data(let d): return "d:\(d.count):" + String(d.prefix(64)) + String(d.suffix(64))
        case .service(let path): return "u:" + path
        case .symbol(let s, let t): return "s:" + s + ":" + (t ?? "")
        }
    }
}

final class ImageCache: ObservableObject, @unchecked Sendable {
    static let shared = ImageCache()

    @Published private(set) var generation = 0

    private let lock = NSLock()
    private var images: [String: UIImage] = [:]
    /// What `images` holds, least lately drawn first, and its size: past
    /// `most` bytes the oldest go, and are fetched again if drawn again.
    private var order: [String] = []
    private var held = 0
    private static let most = 192 << 20
    private static func bytes(_ img: UIImage) -> Int {
        Int(img.size.width * img.scale * img.size.height * img.scale) * 4
    }
    private var started: Set<String> = []
    private var retryAt: [String: Date] = [:]
    private var retryWait: [String: TimeInterval] = [:]
    func image(_ src: ImageSource) -> UIImage? {
        let key = src.key
        lock.lock()
        if let hit = images[key] {
            if order.last != key, let at = order.firstIndex(of: key) {
                order.append(order.remove(at: at))
            }
            lock.unlock()
            return hit
        }
        if let until = retryAt[key], until > Date() {
            lock.unlock()
            return nil
        }
        let first = started.insert(key).inserted
        lock.unlock()
        guard first else { return nil }

        switch src {
        case .symbol(let name, let tint):
            var img = UIImage(systemName: name, withConfiguration: UIImage.SymbolConfiguration(pointSize: 128))
            if let tint, let c = PadValue.color(tint) {
                img = img?.withTintColor(UIColor(c), renderingMode: .alwaysOriginal)
            }
            return store(key, img)
        case .data(let b64):
            return store(key, Data(base64Encoded: b64, options: .ignoreUnknownCharacters).flatMap(Self.drawn))
        case .service(let path):
            Task.detached(priority: .userInitiated) {
                let data = try? await DaemonClient(PadToken.load()).image(path)
                let image = data.flatMap(Self.drawn)
                await MainActor.run { self.store(key, image) }
            }
            return nil
        }
    }

    /// A picture to draw, no larger than a screen can show (as on Android):
    /// the viewer is never handed a file's own millions of pixels.
    private static let longestDrawn: CGFloat = 4096
    private static func drawn(_ data: Data) -> UIImage? {
        try? Media.decoded(data, maxPixels: longestDrawn)
    }

    @discardableResult
    private func store(_ key: String, _ img: UIImage?) -> UIImage? {
        lock.lock()
        defer { lock.unlock() }
        started.remove(key)
        guard let img else {
            let wait = min((retryWait[key] ?? 1) * 2, 30)
            retryWait[key] = wait
            retryAt[key] = Date().addingTimeInterval(wait)
            return nil
        }
        retryAt[key] = nil
        retryWait[key] = nil
        images[key] = img
        order.removeAll { $0 == key }
        order.append(key)
        held = images.values.reduce(0) { $0 + Self.bytes($1) }
        while held > Self.most, order.count > 1 {
            let oldest = order.removeFirst()
            held -= images.removeValue(forKey: oldest).map(Self.bytes) ?? 0
        }
        DispatchQueue.main.async { self.generation += 1 }
        return img
    }

    /// Where an image of natural size `natural` lands in `box`.
    static func placement(_ natural: CGSize, in box: CGRect, fit: String) -> CGRect {
        guard fit != "stretch", natural.width > 0, natural.height > 0 else { return box }
        let sx = box.width / natural.width, sy = box.height / natural.height
        let s = fit == "fill" ? max(sx, sy) : min(sx, sy)
        let w = natural.width * s, h = natural.height * s
        return CGRect(x: box.midX - w / 2, y: box.midY - h / 2, width: w, height: h)
    }
}
