// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.*;
import android.os.BatteryManager;
import android.os.PowerManager;
import java.util.Map;

/**
 * host.power() and app.on_power: battery saver, thermal state, battery level, charging, and what
 * it is plugged into (BatteryManager's BATTERY_PLUGGED_* names: ac, usb, wireless, dock; none).
 */
final class Power {
  static final String NOMINAL = "nominal", FAIR = "fair", SERIOUS = "serious",
                      CRITICAL = "critical";

  final PadSession session;
  final PowerManager manager;
  private final BroadcastReceiver receiver = new BroadcastReceiver() {
    @Override
    public void onReceive(Context context, Intent intent) {
      session.powerChanged();
    }
  };
  private final PowerManager.OnThermalStatusChangedListener thermal = this::thermalChanged;
  private boolean listening;

  Power(PadSession session) {
    this.session = session;
    manager = session.context.getSystemService(PowerManager.class);
  }

  /**
   * Android's thermal status in the iPad's four states. Light and moderate throttling leave
   * the experience intact (fair); severe throttling is visible (serious); beyond that the
   * device is about to shut work down (critical).
   */
  static String thermal(int status) {
    switch (status) {
      case PowerManager.THERMAL_STATUS_NONE:
        return NOMINAL;
      case PowerManager.THERMAL_STATUS_LIGHT:
      case PowerManager.THERMAL_STATUS_MODERATE:
        return FAIR;
      case PowerManager.THERMAL_STATUS_SEVERE:
        return SERIOUS;
      default:
        return status > PowerManager.THERMAL_STATUS_SEVERE ? CRITICAL : NOMINAL;
    }
  }
  /** The documented shape; battery is absent when the device reports no level. */
  static final String UNPLUGGED = "none";
  /** BatteryManager.EXTRA_PLUGGED by its constant's name; an unknown kind by its number. */
  static String plugged(int plugged) {
    switch (plugged) {
      case 0:
        return UNPLUGGED;
      case BatteryManager.BATTERY_PLUGGED_AC:
        return "ac";
      case BatteryManager.BATTERY_PLUGGED_USB:
        return "usb";
      case BatteryManager.BATTERY_PLUGGED_WIRELESS:
        return "wireless";
      case BatteryManager.BATTERY_PLUGGED_DOCK:
        return "dock";
      default:
        return String.valueOf(plugged);
    }
  }
  static Map<String, Object> state(boolean lowPower, int thermalStatus, int level, int scale,
      int batteryStatus, int plugged) {
    Map<String, Object> m = map("low_power", lowPower, "thermal", thermal(thermalStatus));
    if (plugged >= 0)
      m.put("plugged", plugged(plugged));
    if (level >= 0 && scale > 0) {
      m.put("battery", Math.min(1.0, (double) level / scale));
      m.put("charging", batteryStatus == BatteryManager.BATTERY_STATUS_CHARGING
              || batteryStatus == BatteryManager.BATTERY_STATUS_FULL);
    }
    return m;
  }
  Map<String, Object> snapshot() {
    return snapshot(session.context);
  }
  static Map<String, Object> snapshot(Context context) {
    PowerManager manager = context.getSystemService(PowerManager.class);
    // The battery broadcast is sticky: registering no receiver returns the last one.
    Intent battery = context.registerReceiver(
        null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED), Context.RECEIVER_NOT_EXPORTED);
    int level = battery == null ? -1 : battery.getIntExtra(BatteryManager.EXTRA_LEVEL, -1),
        scale = battery == null ? -1 : battery.getIntExtra(BatteryManager.EXTRA_SCALE, -1),
        status = battery == null ? BatteryManager.BATTERY_STATUS_UNKNOWN
                                 : battery.getIntExtra(BatteryManager.EXTRA_STATUS,
                                     BatteryManager.BATTERY_STATUS_UNKNOWN),
        plugged = battery == null ? -1 : battery.getIntExtra(BatteryManager.EXTRA_PLUGGED, -1);
    return state(manager.isPowerSaveMode(), manager.getCurrentThermalStatus(), level, scale,
        status, plugged);
  }
  private void thermalChanged(int status) {
    session.powerChanged();
  }
  void start() {
    if (listening)
      return;
    listening = true;
    IntentFilter filter = new IntentFilter(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED);
    filter.addAction(Intent.ACTION_BATTERY_CHANGED);
    session.context.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED);
    manager.addThermalStatusListener(session.context.getMainExecutor(), thermal);
  }
  void stop() {
    if (!listening)
      return;
    listening = false;
    session.context.unregisterReceiver(receiver);
    manager.removeThermalStatusListener(thermal);
  }
}
