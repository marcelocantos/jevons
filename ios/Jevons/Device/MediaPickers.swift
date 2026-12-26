// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import PhotosUI
import UIKit
import UniformTypeIdentifiers
import VisionKit

/// System UI presented for one device call, which answers exactly once
///. Platform plumbing only:
/// what the result is for is the pad module's.
@MainActor
class PresentedFlow: NSObject {
    private var continuation: CheckedContinuation<[String: Any], Never>?
    /// Pickers hold their delegates weakly; this keeps each flow alive until it answers.
    private static var inFlight: Set<PresentedFlow> = []

    func run(_ present: () -> Void) async -> [String: Any] {
        PresentedFlow.inFlight.insert(self)
        defer { PresentedFlow.inFlight.remove(self) }
        return await withCheckedContinuation { c in
            continuation = c
            present()
        }
    }

    /// The answer; later calls are ignored.
    func finish(_ result: [String: Any]) {
        continuation?.resume(returning: result)
        continuation = nil
    }

    /// Encodes off the main thread, then answers.
    func finish(encoding work: @escaping @Sendable () throws -> [String: Any]) {
        Task {
            let result = await Task.detached(priority: .userInitiated) {
                do { return try work() } catch let e as MediaError { return e.answer } catch { return ["error": error.localizedDescription] }
            }.value
            finish(result)
        }
    }
}

// MARK: - Photo library (photo_library)

/// The system photo picker. It runs out of process and needs no photo
/// library permission.
final class PhotoLibraryPicker: PresentedFlow, PHPickerViewControllerDelegate {
    private var maxPixels: CGFloat = 0

    /// limit 0 lets the owner pick any number.
    static func pick(from presenter: UIViewController, maxPixels: CGFloat, limit: Int) async -> [String: Any] {
        let flow = PhotoLibraryPicker()
        flow.maxPixels = maxPixels
        return await flow.run {
            var config = PHPickerConfiguration()
            config.filter = .images
            config.selectionLimit = max(0, limit)
            let picker = PHPickerViewController(configuration: config)
            picker.delegate = flow
            presenter.present(picker, animated: true)
        }
    }

    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        picker.dismiss(animated: true)
        guard !results.isEmpty else { return finish(Media.cancelled) }
        let providers = results.map(\.itemProvider)
        let maxPixels = maxPixels
        Task {
            var images: [[String: Any]] = []
            var failure: String?
            for p in providers {
                guard let loaded = await Media.loadImage(from: p) else {
                    failure = failure ?? "the photo could not be read"
                    continue
                }
                let name = p.suggestedName
                let encoded: [String: Any] = await Task.detached(priority: .userInitiated) {
                    do {
                        return try Media.imageTable(data: loaded.data, type: loaded.type,
                                                    maxPixels: maxPixels, filename: name)
                    } catch let e as MediaError { return e.answer } catch { return ["error": error.localizedDescription] }
                }.value
                if let why = encoded["error"] as? String {
                    failure = failure ?? why
                } else {
                    images.append(encoded)
                }
            }
            finish(ContentReceiver.received(images, selected: providers.count, failure: failure))
        }
    }
}

// MARK: - Document scanner (document_scan)

/// VisionKit's scanner: finds, straightens and cleans up pages.
final class DocumentScanner: PresentedFlow, VNDocumentCameraViewControllerDelegate {
    private var maxPixels: CGFloat = 0

    static var isSupported: Bool { VNDocumentCameraViewController.isSupported }

    static func scan(from presenter: UIViewController, maxPixels: CGFloat) async -> [String: Any] {
        let flow = DocumentScanner()
        flow.maxPixels = maxPixels
        return await flow.run {
            let scanner = VNDocumentCameraViewController()
            scanner.delegate = flow
            presenter.present(scanner, animated: true)
        }
    }

    func documentCameraViewController(_ controller: VNDocumentCameraViewController, didFinishWith scan: VNDocumentCameraScan) {
        controller.dismiss(animated: true)
        let pages = (0..<scan.pageCount).map { scan.imageOfPage(at: $0) }
        let maxPixels = maxPixels
        finish(encoding: {
            let tables = try pages.enumerated().map { i, page in
                try Media.image(page, maxPixels: maxPixels, filename: "page-\(i + 1).jpg")
            }
            return ["pages": tables]
        })
    }

    func documentCameraViewControllerDidCancel(_ controller: VNDocumentCameraViewController) {
        controller.dismiss(animated: true)
        finish(Media.cancelled)
    }

    func documentCameraViewController(_ controller: VNDocumentCameraViewController, didFailWithError error: Error) {
        controller.dismiss(animated: true)
        finish(["error": error.localizedDescription])
    }
}

// MARK: - Files (save_file, open_file)

/// Exports one file to a place the owner picks in Files.
final class FileExporter: PresentedFlow, UIDocumentPickerDelegate {
    private var file: URL?

    static func save(_ data: Data, named name: String, from presenter: UIViewController) async -> [String: Any] {
        let flow = FileExporter()
        let file: URL
        do { file = try Media.temporaryFile(data, named: name) } catch { return ["error": error.localizedDescription] }
        flow.file = file
        defer { Media.discard(file) }
        return await flow.run {
            let picker = UIDocumentPickerViewController(forExporting: [file], asCopy: true)
            picker.delegate = flow
            presenter.present(picker, animated: true)
        }
    }

    func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
        finish(["saved": true])
    }

    func documentPickerWasCancelled(_ controller: UIDocumentPickerViewController) {
        finish(Media.cancelled)
    }
}

/// Opens files the owner picks in Files, as copies.
final class FileOpener: PresentedFlow, UIDocumentPickerDelegate {
    static func open(types: [UTType], multiple: Bool, from presenter: UIViewController) async -> [String: Any] {
        let flow = FileOpener()
        return await flow.run {
            let picker = UIDocumentPickerViewController(forOpeningContentTypes: types, asCopy: true)
            picker.allowsMultipleSelection = multiple
            picker.delegate = flow
            presenter.present(picker, animated: true)
        }
    }

    func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
        finish(encoding: {
            defer { urls.forEach { try? FileManager.default.removeItem(at: $0) } }
            return ["files": try urls.map(Self.read)]
        })
    }

    func documentPickerWasCancelled(_ controller: UIDocumentPickerViewController) {
        finish(Media.cancelled)
    }

    /// One picked file, refused before it is read when it is too large.
    nonisolated static func read(_ url: URL) throws -> [String: Any] {
        let size = (try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
        guard size <= Media.maxBytes else { throw MediaError.tooLarge }
        let data = try Data(contentsOf: url)
        let mime = Media.mime(forFile: url)
        let pixels = mime.hasPrefix("image/") ? Media.pixelSize(of: data) : nil
        return try Media.table(data, mime: mime, filename: url.lastPathComponent, pixels: pixels)
    }
}

// MARK: - Share sheet (share)

/// The system share sheet. On iPad it is a popover from `anchor`.
final class ShareSheet: PresentedFlow {
    /// The share items for the sheet: images as images (so "Save Image"
    /// is offered), other media as named files, text and URLs as such.
    static func activityItems(_ items: [[String: Any]]) throws -> (items: [Any], files: [URL]) {
        var out: [Any] = []
        var files: [URL] = []
        for item in items {
            if let text = item["text"] as? String {
                out.append(text)
            } else if let s = item["url"] as? String, let url = URL(string: s) {
                out.append(url)
            } else {
                let m = try Media.decode(item)
                if m.mime.hasPrefix("image/"), let image = UIImage(data: m.data) {
                    out.append(image)
                } else {
                    let file = try Media.temporaryFile(m.data, named: Media.filename(m.filename, mime: m.mime))
                    files.append(file)
                    out.append(file)
                }
            }
        }
        return (out, files)
    }

    static func share(_ items: [[String: Any]], anchor: CGPoint, in view: UIView, from presenter: UIViewController) async -> [String: Any] {
        let prepared: (items: [Any], files: [URL])
        do { prepared = try activityItems(items) } catch let e as MediaError { return e.answer } catch { return ["error": error.localizedDescription] }
        guard !prepared.items.isEmpty else { return ["error": "nothing to share"] }
        defer { prepared.files.forEach(Media.discard) }
        let flow = ShareSheet()
        return await flow.run {
            let sheet = UIActivityViewController(activityItems: prepared.items, applicationActivities: nil)
            sheet.completionWithItemsHandler = { [weak flow] activity, completed, _, error in
                if let error {
                    flow?.finish(["error": error.localizedDescription])
                } else if activity == nil, !completed {
                    flow?.finish(Media.cancelled) // dismissed without choosing
                } else {
                    var r: [String: Any] = ["completed": completed]
                    if let activity { r["activity"] = activity.rawValue }
                    flow?.finish(r)
                }
            }
            if let popover = sheet.popoverPresentationController {
                popover.sourceView = view
                popover.sourceRect = CGRect(origin: anchor, size: CGSize(width: 1, height: 1))
            }
            presenter.present(sheet, animated: true)
        }
    }
}
