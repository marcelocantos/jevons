// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreMotion
import UIKit

/// env.capabilities: what this iPad can try, decided at
/// launch without asking for any permission. The owner may still refuse a
/// permission later; every call then answers {error = "denied"}.
@MainActor
enum DeviceCapabilities {
    static func current() -> [String: Any] {
        var can: [String: Bool] = [
            "clipboard": true,
            "clipboard_write": true,
            // host.clipboard_peek(): what the clipboard holds, without reading it.
            "clipboard_peek": true,
            // A text field with `accepts` takes an image pasted from the edit menu.
            "receive_content": true,
            "camera": UIImagePickerController.isSourceTypeAvailable(.camera),
            "photo_library": true,
            // host.capture_view and the newest screenshot in Photos.
            "view_capture": true,
            "recent_screenshot": true,
            "document_scan": DocumentScanner.isSupported,
            "share": true,
            "save_file": true,
            "open_file": true,
            // A drawing of the tree repaints when an image op's picture loads
            // (DrawingNode observes ImageCache).
            "drawing_images": true,
            // on_pointer nodes take multi_touch.
            "multi_touch": true,
            "haptics": Haptics.isAvailable,
            "motion": CMMotionManager().isDeviceMotionAvailable,
            // A Mac is not shaken.
            "shake": !ProcessInfo.processInfo.isMacCatalystApp,
            "audio_play": true,
            "speech": SpeechListener.isAvailable,
            // host.listen({require_on_device = true}) is a rule here, not a
            // preference: without on-device recognition the listen fails.
            "speech_on_device": SpeechListener.isAvailable,
            // host.listen({network = true}): the owner's choice of Apple's
            // network recogniser; each on_speech event says which was used.
            "speech_network": SpeechListener.isAvailable,
            // Every final says whether the recogniser confirmed it.
            "speech_confirmed": SpeechListener.isAvailable || Microphone.isAvailable,
            // host.listen({hosted = true}): the microphone streamed to the
            // daemon, which has it transcribed by the service the owner chose.
            "speech_hosted": Microphone.isAvailable,
            // The hosted finals may carry doubts: the words the recogniser was unsure of.
            "speech_doubts": Microphone.isAvailable,
            // host.listen({hosted = true, direct = true, session = id}) streams to
            // the provider itself and host.play_audio({speech = ...}) fetches a
            // spoken reply itself, each with a credential only this host holds
            // (DirectVoice). Finals say engine = "direct", or carry relayed = why
            // when the relay through the Mac stood in.
            "speech_direct": Microphone.isAvailable,
            "speak": true,
            "voices": true,
            "notifications": true,
            // The Mac build does not register with APNs.
            "remote_notifications": !ProcessInfo.processInfo.isMacCatalystApp,
            "lifecycle": true,
            "power": true,
            "appearance": true,
            "location": true,
        ]
        for name in HostSurface.capabilities { can[name] = true }
        #if JEVONS_MAC_LAB
        can["speech_hosted"] = true
        can["speech_doubts"] = true
        can["speech_direct"] = true
        for feature in ["notifications", "haptics", "clipboard", "clipboard_write", "clipboard_peek", "receive_content"] {
            can[feature] = false
        }
        #endif
        can = can.filter(\.value)
        return can.mapValues { $0 as Any }
    }
}
