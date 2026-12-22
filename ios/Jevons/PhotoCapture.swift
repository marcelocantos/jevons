// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import UIKit

/// One photo from the system camera UI. Platform plumbing only: what the
/// photo is for, and where it goes, is the pad module's.
@MainActor
final class PhotoCapture: NSObject, UIImagePickerControllerDelegate, UINavigationControllerDelegate {
    private var continuation: CheckedContinuation<UIImage?, Never>?
    /// The picker holds its delegate weakly; this keeps each capture alive until it answers.
    private static var inFlight: Set<PhotoCapture> = []

    /// The photo taken, or nil when the owner cancelled.
    static func take(from presenter: UIViewController) async -> UIImage? {
        let capture = PhotoCapture()
        inFlight.insert(capture)
        defer { inFlight.remove(capture) }
        return await withCheckedContinuation { continuation in
            capture.continuation = continuation
            let picker = UIImagePickerController()
            picker.sourceType = .camera
            picker.cameraCaptureMode = .photo
            picker.delegate = capture
            presenter.present(picker, animated: true)
        }
    }

    func imagePickerController(_ picker: UIImagePickerController,
                               didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]) {
        picker.dismiss(animated: true)
        finish(info[.originalImage] as? UIImage)
    }

    func imagePickerControllerDidCancel(_ picker: UIImagePickerController) {
        picker.dismiss(animated: true)
        finish(nil)
    }

    private func finish(_ image: UIImage?) {
        continuation?.resume(returning: image)
        continuation = nil
    }
}
