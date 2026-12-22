// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.function.LongSupplier;

/**
 * The home network's passphrase while this host holds it: in memory, for as long as the service
 * said, and blanked from every log line for exactly that long (HostLog.hold).
 */
final class HomeKey {
  /** Never longer than this, whatever the service says. */
  static final long MAX_TTL_MS = 10 * 60 * 1000;

  record Held(String ssid, String key, long expires, long until) {
    @Override
    public String toString() {
      return "Held[" + ssid + "]";
    }
  }

  private final LongSupplier elapsed, wall;
  private Held held;
  private long generation;

  /** elapsed counts while the device sleeps; wall is the service's kind of time. */
  HomeKey(LongSupplier elapsed, LongSupplier wall) {
    this.elapsed = elapsed;
    this.wall = wall;
  }

  /** Changes at every forget, so an answer asked for before one is not kept after it. */
  synchronized long generation() {
    return generation;
  }

  /** Keeps it for ttlMs and no later than untilMs, unless forgotten since `asked` was read. */
  synchronized boolean take(long asked, String ssid, String key, long ttlMs, long untilMs) {
    if (asked != generation || ttlMs <= 0 || untilMs <= wall.getAsLong())
      return false;
    drop();
    HostLog.hold(key);
    held = new Held(ssid, key, elapsed.getAsLong() + Math.min(ttlMs, MAX_TTL_MS), untilMs);
    return true;
  }

  /** What is held, or null. Past its time it is dropped here. */
  synchronized Held get() {
    if (held != null && (elapsed.getAsLong() >= held.expires() || wall.getAsLong() >= held.until()))
      drop();
    return held;
  }

  synchronized void forget() {
    generation++;
    drop();
  }

  private void drop() {
    if (held != null)
      HostLog.release(held.key());
    held = null;
  }
}
