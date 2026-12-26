// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import ImageIO
import UIKit
import UniformTypeIdentifiers

/// Why a device call produced no media: answered to the module as
/// `{error = code}`.
struct MediaError: Error {
    var code: String

    static let tooLarge = MediaError(code: "too_large")
    static let denied = MediaError(code: "denied")
    static let unavailable = MediaError(code: "unavailable")

    var answer: [String: Any] { ["error": code] }
}

/// The one shape every file-carrying result uses:
/// `{data (base64), mime, filename?, width?, height?, duration?}`.
enum Media {
    /// The daemon's `jevons_push_image` limit. Anything larger is
    /// refused with `too_large` rather than sent and refused there.
    static let maxBytes = 32 * 1024 * 1024
    /// T3 accepts an image up to this. A larger photo is scaled down, or refused.
    static let sendImageBytes = 10 * 1024 * 1024
    /// JPEG quality for photos and scans, as for the camera.
    static let jpegQuality: CGFloat = SceneModel.photoQuality
    static let fallbackMIME = "application/octet-stream"

    static let cancelled: [String: Any] = ["cancelled": true]
    static let denied: [String: Any] = MediaError.denied.answer
    static let unavailable: [String: Any] = MediaError.unavailable.answer

    /// The most pixels of one picture ever decoded here (64 MB as RGBA). A
    /// file's size says nothing about this: 100 KB of PNG can claim 64
    /// million pixels.
    static let maxDecodedPixels: CGFloat = 16_000_000
    /// A picture whose header claims more than this is not decoded at all.
    /// JPEG and HEIC are read small; the rest (PNG, WebP, …) are decoded
    /// whole on the way down (360 MB at the peak for 64 million pixels, on an
    /// iPad simulator), so they are refused sooner.
    static let maxSourcePixels: CGFloat = 268_000_000
    static let maxWholePixels: CGFloat = 100_000_000

    /// A picture's pixels, upright, at most maxPixels on the long edge (0:
    /// no limit of its own) and never more than maxDecodedPixels in all, read
    /// at that size rather than decoded whole and scaled. Throws too_large for
    /// a header past maxSourcePixels; nil for what is not an image.
    static func decoded(_ data: Data, maxPixels: CGFloat) throws -> UIImage? {
        guard let size = pixelSize(of: data), size.width >= 1, size.height >= 1,
              let src = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary)
        else { return nil }
        let area = size.width * size.height
        let type = (CGImageSourceGetType(src) as String?).flatMap { UTType($0) }
        let small = [UTType.jpeg, .heic, .heif].contains { type?.conforms(to: $0) == true }
        guard area <= (small ? maxSourcePixels : maxWholePixels) else { throw MediaError.tooLarge }
        var longest = max(size.width, size.height)
        if area > maxDecodedPixels { longest = (longest * (maxDecodedPixels / area).squareRoot()).rounded(.down) }
        if maxPixels > 0 { longest = min(longest, maxPixels) }
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceThumbnailMaxPixelSize: Int(longest),
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(src, 0, options as CFDictionary) else { return nil }
        return UIImage(cgImage: image)
    }

    /// A picture to save or copy, as the bytes it came in when they are a
    /// kind Photos and the pasteboard take (no pixel is decoded, whatever its
    /// size); anything else through imageTable.
    static func original(_ data: Data) throws -> [String: Any] {
        guard let src = CGImageSourceCreateWithData(data as CFData, nil),
              let ident = CGImageSourceGetType(src) as String?, let type = UTType(ident),
              let pixels = pixelSize(of: data)
        else { throw MediaError(code: "the image could not be read") }
        if data.count <= sendImageBytes, [UTType.jpeg, .png, .gif, .webP].contains(type) {
            return try table(data, mime: mime(for: type), pixels: pixels)
        }
        return try imageTable(data: data, type: type, maxPixels: 0, filename: nil)
    }

    /// One media table, or too_large.
    static func table(_ data: Data, mime: String, filename: String? = nil,
                      pixels: CGSize? = nil, duration: Double? = nil) throws -> [String: Any] {
        guard data.count <= maxBytes else { throw MediaError.tooLarge }
        var m: [String: Any] = ["data": data.base64EncodedString(), "mime": mime]
        if let filename { m["filename"] = filename }
        if let pixels {
            m["width"] = pixels.width
            m["height"] = pixels.height
        }
        if let duration { m["duration"] = duration }
        return m
    }

    /// An image at most maxPixels on its long edge (0: as taken), as PNG
    /// when it may carry transparency, else JPEG.
    static func image(_ img: UIImage, maxPixels: CGFloat, png: Bool = false, filename: String? = nil) throws -> [String: Any] {
        let scaled = SceneModel.scaled(img, maxPixels: maxPixels)
        let data = png ? scaled.pngData() : scaled.jpegData(compressionQuality: jpegQuality)
        guard let data else { throw MediaError(code: "the image could not be encoded") }
        if data.count > sendImageBytes {
            if maxPixels > 0, maxPixels <= 512 { throw MediaError.tooLarge }
            let next: CGFloat = maxPixels > 0 ? max(512, maxPixels / 2) : 1024
            return try image(img, maxPixels: next, png: false, filename: filename)
        }
        let pixels = CGSize(width: scaled.size.width * scaled.scale, height: scaled.size.height * scaled.scale)
        return try table(data, mime: png ? "image/png" : "image/jpeg", filename: filename, pixels: pixels)
    }

    /// The bytes, type and name of a media table a module handed over.
    static func decode(_ media: [String: Any]?) throws -> (data: Data, mime: String, filename: String?) {
        guard let media, let b64 = media["data"] as? String,
              let data = Data(base64Encoded: b64, options: .ignoreUnknownCharacters)
        else { throw MediaError(code: "media needs data (base64) and mime") }
        guard data.count <= maxBytes else { throw MediaError.tooLarge }
        return (data, (media["mime"] as? String) ?? fallbackMIME, media["filename"] as? String)
    }

    /// Pixel size of encoded image data, read from its header.
    static func pixelSize(of data: Data) -> CGSize? {
        guard let src = CGImageSourceCreateWithData(data as CFData, nil),
              let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any],
              let w = props[kCGImagePropertyPixelWidth] as? Double,
              let h = props[kCGImagePropertyPixelHeight] as? Double
        else { return nil }
        // EXIF orientations 5–8 are quarter turns: the image shows rotated.
        let turned = ((props[kCGImagePropertyOrientation] as? Int) ?? 1) >= quarterTurnOrientations
        return turned ? CGSize(width: h, height: w) : CGSize(width: w, height: h)
    }

    /// The first EXIF orientation (of 1–8) that turns the image a quarter turn.
    private static let quarterTurnOrientations = 5

    static func mime(forFile url: URL) -> String {
        UTType(filenameExtension: url.pathExtension)?.preferredMIMEType ?? fallbackMIME
    }

    static func mime(for type: UTType) -> String {
        type.preferredMIMEType ?? fallbackMIME
    }

    /// A name for a file that came without one: "Jevons.png".
    static func filename(_ given: String?, mime: String) -> String {
        if let given, !given.isEmpty { return given }
        let ext = UTType(mimeType: mime)?.preferredFilenameExtension
        return ext.map { "Jevons.\($0)" } ?? "Jevons"
    }

    /// The file types a document picker offers for MIME patterns such as
    /// "image/*" or "application/pdf". None, or only unknown ones, offer
    /// any file.
    static func contentTypes(forMIMEPatterns patterns: [String]) -> [UTType] {
        var out: [UTType] = []
        for p in patterns {
            let pattern = p.trimmingCharacters(in: .whitespaces).lowercased()
            let type: UTType?
            switch pattern {
            case "*/*", "*": type = .item
            case "image/*": type = .image
            case "audio/*": type = .audio
            case "video/*": type = .movie
            case "text/*": type = .text
            case "font/*": type = .font
            case "application/*": type = .data
            // A MIME type the system does not know makes a dynamic type
            // no file has; leave it out.
            default: type = UTType(mimeType: pattern).flatMap { $0.isDynamic ? nil : $0 }
            }
            if let type, !out.contains(type) { out.append(type) }
        }
        return out.isEmpty ? [.item] : out
    }

    /// Writes data to a fresh temporary folder under its own name, so a
    /// share or an export carries the name, and returns the file.
    static func temporaryFile(_ data: Data, named name: String) throws -> URL {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        // A module-supplied name must not climb out of the folder.
        let safe = name.replacingOccurrences(of: "/", with: "_")
        let url = dir.appendingPathComponent(safe.hasPrefix(".") ? "_" + safe : safe)
        try data.write(to: url, options: .atomic)
        return url
    }

    /// Removes a file written by temporaryFile, folder included.
    static func discard(_ url: URL) {
        try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
    }

    /// Loads an image an item provider offers (a drop, a photo pick) as
    /// its original bytes, and whether it may carry transparency.
    static func loadImage(from provider: NSItemProvider) async -> (data: Data, type: UTType)? {
        let ident = provider.registeredTypeIdentifiers.first { UTType($0)?.conforms(to: .image) == true }
        guard let ident, let type = UTType(ident) else { return nil }
        let data: Data? = await withCheckedContinuation { c in
            _ = provider.loadDataRepresentation(forTypeIdentifier: ident) { data, _ in c.resume(returning: data) }
        }
        guard let data, pixelSize(of: data) != nil else { return nil }
        return (data, type)
    }

    /// Image bytes as a media table: PNG and JPEG as they are, other
    /// formats (HEIC, TIFF, …) re-encoded so the daemon can draw them.
    static func imageTable(data: Data, type: UTType, maxPixels: CGFloat, filename: String?) throws -> [String: Any] {
        guard let size = pixelSize(of: data) else { throw MediaError(code: "the image could not be read") }
        let fits = maxPixels <= 0 || max(size.width, size.height) <= maxPixels
        if fits, type.conforms(to: .png) || type.conforms(to: .jpeg), data.count <= sendImageBytes {
            return try table(data, mime: mime(for: type), filename: filename, pixels: size)
        }
        guard let image = try decoded(data, maxPixels: maxPixels) else {
            throw MediaError(code: "the image could not be read")
        }
        let png = !type.conforms(to: .jpeg) && !type.conforms(to: .heic) && !type.conforms(to: .heif)
        return try self.image(image, maxPixels: maxPixels, png: png, filename: filename)
    }
}

/// Where system UI (pickers, sheets) is presented from.
@MainActor
enum Presenter {
    static var activeScene: UIWindowScene? {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
            .filter { $0.session.role == .windowApplication }
        return scenes.first { $0.activationState == .foregroundActive } ?? scenes.first
    }

    /// The root of the app's main window.
    static var root: UIViewController? {
        let scene = activeScene
        return (scene?.windows.first { $0.isKeyWindow } ?? scene?.windows.first)?.rootViewController
    }

    /// The view controller a presentation the bundle asked for goes up from: the topmost
    /// presented one of the main window. nil with no window, and nil while an
    /// `ExclusivePresentation` is up: nothing the bundle asks for (a photo picker, a share
    /// sheet, a file dialog, a scanner, a menu) is put over the host's confirmation of what a
    /// fingerprint is about to approve, where it could hide or stand in for those words. The
    /// caller answers as it does with no window to show in.
    static var top: UIViewController? {
        var top = root
        while let presented = top?.presentedViewController {
            if presented is ExclusivePresentation { return nil }
            top = presented
        }
        return top
    }
}

/// A presentation nothing else goes up over while it is on screen (`Presenter.top`): the
/// host's own confirmation sheet for a step-up (StepUpSheet).
protocol ExclusivePresentation: AnyObject {}
