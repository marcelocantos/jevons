// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import Photos
import UIKit

/// Screenshots for a module to attach: this app's own window as it
/// is now, and the newest screenshot in the photo library (taken in any
/// app). Primitives only; when and how to offer them is the module's.
///
///     host.capture_view({max_pixels}, cb)        -- cb({image = media (PNG)} | {error})
///     host.latest_screenshot({thumb_pixels}, cb) -- cb({access, screenshot = {id, taken_at,
///                                                --   age, width, height, thumb = media}?})
///     host.read_screenshot(id, {max_pixels}, cb) -- cb({image = media} | {error})
///     host.screenshot_access(cb)                 -- asks; cb({access})
///
/// access is "granted", "partial" (limited library: only settings widen
/// it), "denied" (it can be asked) or "blocked" (settings only).
@MainActor
enum Screenshots {
    static let granted = "granted", partial = "partial", denied = "denied", blocked = "blocked"
    /// A thumbnail's long edge when the module names none.
    static let thumbPixels: CGFloat = 256

    static func access(_ status: PHAuthorizationStatus) -> String {
        switch status {
        case .authorized: return granted
        case .limited: return partial
        case .notDetermined: return denied
        default: return blocked  // .denied, .restricted: iOS asks only once.
        }
    }

    static var access: String { access(PHPhotoLibrary.authorizationStatus(for: .readWrite)) }

    static func requestAccess() async -> [String: Any] {
        guard PHPhotoLibrary.authorizationStatus(for: .readWrite) == .notDetermined else {
            return ["access": access]
        }
        let status = await PHPhotoLibrary.requestAuthorization(for: .readWrite)
        return ["access": access(status)]
    }

    static func latest(thumbPixels: CGFloat) async -> [String: Any] {
        let now = access
        if !SecretShots.shared.refusing, now != granted, now != partial { return ["access": now] }
        return await SecretShots.shared.latest(access: now) { newest(thumbPixels: thumbPixels) }
    }

    /// The library's newest screenshot, nothing of it loaded yet.
    private static func newest(thumbPixels: CGFloat) -> SecretShots.Shot? {
        let options = PHFetchOptions()
        options.predicate = NSPredicate(format: "(mediaSubtypes & %d) != 0",
                                        PHAssetMediaSubtype.photoScreenshot.rawValue)
        options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: false)]
        options.fetchLimit = 1
        guard let asset = PHAsset.fetchAssets(with: .image, options: options).firstObject,
              let created = asset.creationDate
        else { return nil }
        return SecretShots.Shot(taken: created) {
            let side = max(32, thumbPixels)
            let request = PHImageRequestOptions()
            request.deliveryMode = .highQualityFormat
            request.resizeMode = .fast
            request.isNetworkAccessAllowed = true
            let thumb: UIImage? = await withCheckedContinuation { done in
                PHImageManager.default().requestImage(
                    for: asset, targetSize: CGSize(width: side, height: side), contentMode: .aspectFit,
                    options: request) { image, _ in done.resume(returning: image) }
            }
            var shot: [String: Any] = [
                "id": asset.localIdentifier,
                "taken_at": created.timeIntervalSince1970,
                "age": max(0, Date().timeIntervalSince(created)),
                "width": Double(asset.pixelWidth),
                "height": Double(asset.pixelHeight),
            ]
            if let thumb, let t = try? Media.image(thumb, maxPixels: side, filename: "thumb.jpg") {
                shot["thumb"] = t
            }
            return shot
        }
    }

    static func read(id: String, maxPixels: CGFloat) async -> [String: Any] {
        guard SecretShots.shared.refusing || access == granted || access == partial else { return Media.denied }
        return await SecretShots.shared.read {
            guard let asset = PHAsset.fetchAssets(withLocalIdentifiers: [id], options: nil).firstObject else { return nil }
            return SecretShots.Shot(taken: asset.creationDate) { await image(of: asset, maxPixels: maxPixels) }
        }
    }

    private static func image(of asset: PHAsset, maxPixels: CGFloat) async -> [String: Any] {
        let request = PHImageRequestOptions()
        request.isNetworkAccessAllowed = true
        request.version = .current
        let data: Data? = await withCheckedContinuation { done in
            PHImageManager.default().requestImageDataAndOrientation(for: asset, options: request) { data, _, _, _ in
                done.resume(returning: data)
            }
        }
        guard let data else { return ["error": "the screenshot could not be read"] }
        do {
            guard let image = try Media.decoded(data, maxPixels: maxPixels) else {
                return ["error": "the screenshot could not be read"]
            }
            // Always encoded again: what reaches the thread is the pixels alone.
            return ["image": try Media.image(image, maxPixels: maxPixels, png: true, filename: "screenshot.png")]
        } catch let e as MediaError {
            return e.answer
        } catch {
            return ["error": error.localizedDescription]
        }
    }

    /// The app's window as it is on the screen (the keyboard has its own
    /// window and is not in it).
    static func capture(maxPixels: CGFloat) -> [String: Any] {
        let scene = Presenter.activeScene
        guard let window = scene?.windows.first(where: { $0.isKeyWindow }) ?? scene?.windows.first,
              window.bounds.width > 0, window.bounds.height > 0
        else { return ["error": "no window to show it in"] }
        let format = UIGraphicsImageRendererFormat()
        format.scale = window.screen.scale
        let image = UIGraphicsImageRenderer(bounds: window.bounds, format: format).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: false)
        }
        do {
            return ["image": try Media.image(image, maxPixels: maxPixels, png: true, filename: "jevons.png")]
        } catch let e as MediaError {
            return e.answer
        } catch {
            return ["error": error.localizedDescription]
        }
    }
}
