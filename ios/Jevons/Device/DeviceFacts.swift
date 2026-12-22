// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import SwiftUI
import UIKit

/// The facts a host reports without being asked twice: lifecycle, power
/// and appearance, in the contract's words.
enum DeviceFacts {
    static func lifecycle(_ phase: ScenePhase) -> String {
        switch phase {
        case .active: return "active"
        case .background: return "background"
        default: return "inactive"
        }
    }

    /// The system setting, not the diagram's paper.
    static func appearance(_ style: UIUserInterfaceStyle) -> String {
        style == .dark ? "dark" : "light"
    }

    static func appearance(_ scheme: ColorScheme) -> String {
        scheme == .dark ? "dark" : "light"
    }

    static func thermal(_ state: ProcessInfo.ThermalState) -> String {
        switch state {
        case .nominal: return "nominal"
        case .fair: return "fair"
        case .serious: return "serious"
        case .critical: return "critical"
        @unknown default: return "nominal"
        }
    }

    /// {low_power, thermal, battery?, charging?, battery_state?}. A battery
    /// level of -1 (unknown, as on the simulator) and an unknown state are
    /// left out. battery_state is UIDevice.BatteryState's own name. iOS does
    /// not say what the device is plugged into (Android's `plugged`): a
    /// wireless charger and a cable are both `charging`.
    static func power(lowPower: Bool, thermal state: ProcessInfo.ThermalState,
                      batteryLevel: Float, batteryState: UIDevice.BatteryState) -> [String: Any] {
        var m: [String: Any] = ["low_power": lowPower, "thermal": thermal(state)]
        if batteryLevel >= 0 { m["battery"] = Double(batteryLevel) }
        switch batteryState {
        case .charging: m["charging"] = true; m["battery_state"] = "charging"
        case .full: m["charging"] = true; m["battery_state"] = "full"
        case .unplugged: m["charging"] = false; m["battery_state"] = "unplugged"
        default: break
        }
        return m
    }

    /// host.power(), now.
    @MainActor
    static var power: [String: Any] {
        let device = UIDevice.current
        if !device.isBatteryMonitoringEnabled { device.isBatteryMonitoringEnabled = true }
        return power(lowPower: ProcessInfo.processInfo.isLowPowerModeEnabled,
                     thermal: ProcessInfo.processInfo.thermalState,
                     batteryLevel: device.batteryLevel, batteryState: device.batteryState)
    }
}

/// Calls back when anything host.power() reports changes.
@MainActor
final class PowerWatcher {
    private var observers: [NSObjectProtocol] = []
    private var last: NSDictionary?

    func start(_ onChange: @escaping ([String: Any]) -> Void) {
        guard observers.isEmpty else { return }
        last = DeviceFacts.power as NSDictionary
        let names: [Notification.Name] = [
            .NSProcessInfoPowerStateDidChange, ProcessInfo.thermalStateDidChangeNotification,
            UIDevice.batteryLevelDidChangeNotification, UIDevice.batteryStateDidChangeNotification,
        ]
        for name in names {
            observers.append(NotificationCenter.default.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self else { return }
                    let now = DeviceFacts.power
                    guard now as NSDictionary != self.last else { return }
                    self.last = now as NSDictionary
                    onChange(now)
                }
            })
        }
    }
}
