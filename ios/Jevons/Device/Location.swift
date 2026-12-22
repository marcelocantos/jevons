// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import CoreLocation

/// host.location({accuracy?}, cb): one fix, when-in-use permission asked
/// on the first call.
@MainActor
final class LocationFix: NSObject, CLLocationManagerDelegate {
    /// How long a fix may take (a permission prompt included) before the
    /// call answers {error = "timeout"}.
    static let timeout: TimeInterval = 30

    private let manager = CLLocationManager()
    private var continuation: CheckedContinuation<[String: Any], Never>?
    private var timer: Task<Void, Never>?
    private var waitingForPermission = false
    /// The manager holds its delegate weakly; this keeps each fix alive until it answers.
    private static var inFlight: Set<LocationFix> = []

    static func get(accuracy: String?) async -> [String: Any] {
        let fix = LocationFix()
        inFlight.insert(fix)
        defer { inFlight.remove(fix) }
        return await fix.run(accuracy)
    }

    /// "coarse" asks for reduced accuracy; anything else the best there is.
    nonisolated static func desiredAccuracy(_ accuracy: String?) -> CLLocationAccuracy {
        accuracy == "coarse" ? kCLLocationAccuracyReduced : kCLLocationAccuracyBest
    }

    /// {lat, lon, accuracy_m, altitude_m?}; altitude only when it is known.
    nonisolated static func wire(lat: Double, lon: Double, accuracy: Double, altitude: Double, verticalAccuracy: Double) -> [String: Any] {
        var m: [String: Any] = ["lat": lat, "lon": lon, "accuracy_m": accuracy]
        if verticalAccuracy > 0 { m["altitude_m"] = altitude }
        return m
    }

    private func run(_ accuracy: String?) async -> [String: Any] {
        await withCheckedContinuation { c in
            continuation = c
            timer = Task { [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(Self.timeout * 1_000_000_000))
                guard !Task.isCancelled else { return }
                self?.finish(["error": "timeout"])
            }
            manager.desiredAccuracy = Self.desiredAccuracy(accuracy)
            manager.delegate = self
            switch manager.authorizationStatus {
            case .denied, .restricted:
                finish(Media.denied)
            case .notDetermined:
                waitingForPermission = true
                manager.requestWhenInUseAuthorization()
            default:
                manager.requestLocation()
            }
        }
    }

    private func finish(_ result: [String: Any]) {
        timer?.cancel()
        timer = nil
        manager.delegate = nil
        continuation?.resume(returning: result)
        continuation = nil
    }

    nonisolated func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) {
        let status = manager.authorizationStatus
        Task { @MainActor in
            guard self.waitingForPermission else { return }
            switch status {
            case .notDetermined:
                return // the prompt is still up
            case .denied, .restricted:
                self.finish(Media.denied)
            default:
                self.waitingForPermission = false
                self.manager.requestLocation()
            }
        }
    }

    nonisolated func locationManager(_ manager: CLLocationManager, didUpdateLocations locations: [CLLocation]) {
        guard let l = locations.last else { return }
        let fix = Self.wire(lat: l.coordinate.latitude, lon: l.coordinate.longitude, accuracy: l.horizontalAccuracy,
                            altitude: l.altitude, verticalAccuracy: l.verticalAccuracy)
        Task { @MainActor in self.finish(fix) }
    }

    nonisolated func locationManager(_ manager: CLLocationManager, didFailWithError error: Error) {
        let denied = (error as? CLError)?.code == .denied
        let message = error.localizedDescription
        Task { @MainActor in self.finish(denied ? Media.denied : ["error": message]) }
    }
}
