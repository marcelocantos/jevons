// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.location.Location;
import android.location.LocationManager;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;

/**
 * host.fix_watch(seconds, every): fixes at a rate the module sets and may change, until a
 * deadline or until it asks for none. Each goes to app.on_fix_watch and nowhere else: this
 * class keeps no position, judges nothing and knows no place. Main thread only.
 */
final class FixWatch {
  /** The longest a module may watch for without asking again. */
  static final double MAX_SECONDS = 4 * 3600;
  /** Looks no closer together, and no further apart, than these. */
  static final double MIN_EVERY_S = 5, MAX_EVERY_S = 300;
  static final String EVENT = "on_fix_watch";

  private final PadSession session;
  private final Context app;
  private final Handler main = new Handler(Looper.getMainLooper());
  private final Runnable timeout = () -> finish("ended");
  private long deadline, last;
  private double every;
  private boolean serving;

  FixWatch(PadSession session) {
    this.session = session;
    app = session.context;
  }

  /** "" when fixes will come, or what the owner must put right. Zero seconds stops. */
  String watch(double seconds, double rate) {
    if (!(seconds > 0)) {
      stop();
      return "";
    }
    if (app.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) != PackageManager.PERMISSION_GRANTED)
      return "Allow precise location";
    if (!app.getSystemService(LocationManager.class).isLocationEnabled())
      return "Turn on location";
    long duration = (long) (Math.min(seconds, MAX_SECONDS) * 1000);
    double wanted = Math.max(MIN_EVERY_S, Math.min(MAX_EVERY_S, rate > 0 ? rate : MIN_EVERY_S));
    boolean running = deadline > SystemClock.elapsedRealtime();
    deadline = SystemClock.elapsedRealtime() + duration;
    main.removeCallbacks(timeout);
    main.postDelayed(timeout, duration);
    if (running) {
      // The same watch at another rate. The service and its notice stay as they are.
      if (wanted != every) {
        every = wanted;
        if (serving && !session.sampler.watch(every, this::fix))
          finish("Location unavailable");
      }
      return "";
    }
    every = wanted;
    last = 0;
    try {
      app.startForegroundService(new Intent(app, FixWatching.class));
      return "";
    } catch (RuntimeException denied) {
      main.removeCallbacks(timeout);
      deadline = 0;
      return "Android blocked sampling";
    }
  }

  /** The service is in the foreground: fixes may be asked for. */
  void ready() {
    if (deadline <= SystemClock.elapsedRealtime()) {
      finish("ended");
      return;
    }
    serving = true;
    if (!session.sampler.watch(every, this::fix))
      finish("Location unavailable");
  }

  private void fix(Location fix) {
    long now = SystemClock.elapsedRealtime();
    if (now >= deadline) {
      finish("ended");
      return;
    }
    long stamp = fix.getElapsedRealtimeMillis();
    // Another consumer may have the provider running faster than this one asked.
    if (last != 0 && stamp - last < every * 800)
      return;
    last = stamp;
    session.emit(EVENT,
        map("at", stamp / 1000.0, "age", (now - stamp) / 1000.0, "lat", fix.getLatitude(), "lon",
            fix.getLongitude(), "acc", (double) fix.getAccuracy()));
  }

  void finish(String reason) {
    boolean was = deadline != 0;
    stop();
    if (was)
      session.emit(EVENT, map("end", reason));
  }

  void stop() {
    main.removeCallbacks(timeout);
    deadline = 0;
    serving = false;
    session.sampler.watch(0, null);
    app.stopService(new Intent(app, FixWatching.class));
  }
}
