// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.map;

import android.content.*;
import android.net.*;
import android.os.BatteryManager;
import android.os.PowerManager;
import android.os.SystemClock;
import java.util.concurrent.TimeUnit;

/** Process counters. Sample on existing exchanges only, never wake a sleeping phone. */
final class PowerMeter implements AutoCloseable {
  private static final long INTERVAL = TimeUnit.MINUTES.toMillis(15);
  private static long requests, empty;
  static synchronized void sent(byte[] body) {
    requests++;
    if (body == null || body.length == 0) empty++;
  }

  static final class Runtime {
    private long since = -1, total;
    synchronized void start() {
      if (since < 0) since = SystemClock.elapsedRealtime();
    }
    synchronized void stop() {
      total = millis();
      since = -1;
    }
    synchronized long millis() {
      return total + (since < 0 ? 0 : SystemClock.elapsedRealtime() - since);
    }
  }
  static final Runtime microphone = new Runtime(), recogniser = new Runtime();

  // Two samples bound one lab capture. uptime excludes deep sleep, elapsed
  // includes it. Bytes include the entire pad (including replica traffic).
  // An injected source exercises the loop but cannot measure a physical mic.
  record Capture(long elapsed, long awake, long tx, long rx, boolean physical) {
    static Capture start(boolean physical) {
      int uid = android.os.Process.myUid();
      return new Capture(SystemClock.elapsedRealtime(), SystemClock.uptimeMillis(),
          TrafficStats.getUidTxBytes(uid), TrafficStats.getUidRxBytes(uid), physical);
    }
    void finish() {
      Capture end = start(physical);
      HostLog.i("Power", "lab capture elapsed_ms=" + (end.elapsed - elapsed)
          + " awake_ms=" + (end.awake - awake) + " physical_mic=" + physical
          + " tx_bytes=" + delta(tx, end.tx) + " rx_bytes=" + delta(rx, end.rx));
    }
    private static long delta(long from, long to) {
      return from < 0 || to < from ? TrafficStats.UNSUPPORTED : to - from;
    }
  }

  private final PadSession pad;
  private final ConnectivityManager networks;
  private final PowerManager power;
  private final BatteryManager battery;
  private long next, last, screenOff;
  private boolean interactive;
  private Network route;
  private final ConnectivityManager.NetworkCallback paths = new ConnectivityManager.NetworkCallback() {
    @Override public void onAvailable(Network network) {
      if (!network.equals(route)) {
        route = network;
        pad.reconnect();
      }
    }
    @Override public void onBlockedStatusChanged(Network network, boolean blocked) {
      if (!pad.backgroundAudio() || !network.equals(route)) return;
      if (blocked) {
        pad.connected = false;
        pad.state("failed");
      } else if (!pad.connected) {
        pad.reconnect();
      }
    }
    @Override public void onLost(Network network) {
      if (network.equals(route)) {
        route = null;
        if (pad.active) {
          pad.connected = false;
          pad.state("failed");
        }
      }
    }
  };
  private final BroadcastReceiver events = new BroadcastReceiver() {
    @Override public void onReceive(Context context, Intent event) {
      screen(SystemClock.elapsedRealtime());
      if (PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED.equals(event.getAction())
          && !power.isDeviceIdleMode()) pad.reconnect();
    }
  };

  PowerMeter(PadSession pad) {
    this.pad = pad;
    Context context = pad.context;
    power = context.getSystemService(PowerManager.class);
    battery = context.getSystemService(BatteryManager.class);
    networks = context.getSystemService(ConnectivityManager.class);
    route = networks.getActiveNetwork();
    last = SystemClock.elapsedRealtime();
    interactive = power.isInteractive();
    IntentFilter filter = new IntentFilter(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED);
    filter.addAction(Intent.ACTION_SCREEN_ON);
    filter.addAction(Intent.ACTION_SCREEN_OFF);
    context.registerReceiver(events, filter, Context.RECEIVER_NOT_EXPORTED);
    networks.registerDefaultNetworkCallback(paths, pad.main);
  }

  private void screen(long now) {
    if (!interactive) screenOff += now - last;
    last = now;
    interactive = power.isInteractive();
  }

  void sample() {
    long now = SystemClock.elapsedRealtime();
    if (now < next) return;
    next = now + INTERVAL;
    screen(now);
    NetworkCapabilities caps = networks.getNetworkCapabilities(networks.getActiveNetwork());
    String transport = caps == null ? "none" :
        caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ? "wifi" :
        caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) ? "cellular" :
        caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) ? "ethernet" : "other";
    long sent, blank;
    synchronized (PowerMeter.class) { sent = requests; blank = empty; }
    pad.device.state("power_sample", map("elapsed", now, "started", android.os.Process.getStartElapsedRealtime(),
        "charge", battery.getIntProperty(BatteryManager.BATTERY_PROPERTY_CHARGE_COUNTER),
        "charging", battery.isCharging(), "screen", interactive, "off", screenOff,
        "transport", transport, "requests", sent, "empty", blank,
        "mic", microphone.millis(), "recogniser", recogniser.millis()));
  }

  @Override public void close() {
    networks.unregisterNetworkCallback(paths);
    pad.context.unregisterReceiver(events);
  }
}
