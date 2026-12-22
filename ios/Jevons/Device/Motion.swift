// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreMotion
import UIKit

/// host.motion(on, {interval?}) and app.on_motion: device motion while
/// the module asks for it and the app is in front.
@MainActor
final class MotionSource {
    static let defaultInterval: TimeInterval = 1.0 / 30
    /// Faster than this is more than a module can use; slower is barely motion.
    static let minInterval: TimeInterval = 1.0 / 100
    static let maxInterval: TimeInterval = 1

    private let manager = CMMotionManager()
    /// The module wants samples (whether or not the app is in front).
    private(set) var requested = false
    private var interval = defaultInterval
    var onSample: ([String: Any]) -> Void = { _ in }

    var isAvailable: Bool { manager.isDeviceMotionAvailable }

    static func clamped(_ interval: TimeInterval?) -> TimeInterval {
        guard let interval, interval > 0 else { return defaultInterval }
        return min(maxInterval, max(minInterval, interval))
    }

    func set(_ on: Bool, interval: TimeInterval?) {
        requested = on
        self.interval = Self.clamped(interval)
        if on {
            resume()
        } else {
            pause()
        }
    }

    /// The app went to the background: no samples until it returns.
    func pause() {
        manager.stopDeviceMotionUpdates()
    }

    func resume() {
        guard requested, manager.isDeviceMotionAvailable else { return }
        manager.stopDeviceMotionUpdates()
        manager.deviceMotionUpdateInterval = interval
        manager.startDeviceMotionUpdates(to: .main) { [weak self] motion, _ in
            guard let motion else { return }
            let ev = Self.wire(motion)
            MainActor.assumeIsolated { self?.onSample(ev) }
        }
    }

    /// {t, attitude = {roll, pitch, yaw}, rotation_rate, gravity, acceleration}:
    /// radians, radians per second, g. t is on the host.now() clock.
    nonisolated static func wire(_ m: CMDeviceMotion) -> [String: Any] {
        func xyz(_ x: Double, _ y: Double, _ z: Double) -> [String: Any] { ["x": x, "y": y, "z": z] }
        return [
            "t": m.timestamp,
            "attitude": ["roll": m.attitude.roll, "pitch": m.attitude.pitch, "yaw": m.attitude.yaw],
            "rotation_rate": xyz(m.rotationRate.x, m.rotationRate.y, m.rotationRate.z),
            "gravity": xyz(m.gravity.x, m.gravity.y, m.gravity.z),
            "acceleration": xyz(m.userAcceleration.x, m.userAcceleration.y, m.userAcceleration.z),
        ]
    }
}

extension Notification.Name {
    /// The owner shook the device (app.on_shake).
    static let jevonsShake = Notification.Name("JevonsShake")
}

/// Shake arrives as a motion event that climbs the responder chain to the
/// window whatever has focus (the key capture, a text field, nothing).
extension UIWindow {
    override open func motionEnded(_ motion: UIEvent.EventSubtype, with event: UIEvent?) {
        if motion == .motionShake {
            NotificationCenter.default.post(name: .jevonsShake, object: self)
        }
        super.motionEnded(motion, with: event)
    }
}
