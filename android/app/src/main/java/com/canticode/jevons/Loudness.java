// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;

/**
 * How loud the listen under way has just been: what a level_meter node draws (LevelMeterView).
 * The host keeps it, not the module, so a meter moves ten times a second without a call into Luau
 * or a redraw of the sheet, and one whose view is built again draws the same bars. Levels only:
 * no audio is kept here, and nothing opens a microphone for it.
 */
final class Loudness {
  /** At most this often is a level taken: the eye needs no more, and a recogniser may report faster. */
  static final long EVERY_MS = 50;
  /** With no level for this long the bars fall to rest: they never hold a sound that has ended. */
  static final long STALE_MS = 350;
  /** The most bars a meter can ask for. */
  static final int KEPT = 16;
  /** The quietest and the loudest a room's own noise is taken to be, and how fast that is unlearnt. */
  static final double FLOOR_LEAST = 0.01, FLOOR_MOST = 0.12, FLOOR_RISE = 1.01;

  interface Watcher {
    /** A level was taken, or all of them were dropped. */
    void loudnessChanged();
  }

  private final double[] levels = new double[KEPT];
  private int count;
  /** The room's own noise, as last heard: a listen that takes up from another keeps it. */
  private double floor;
  private long at;
  /** The bars going round the microphone. */
  final Orbit orbit = new Orbit();
  private final Set<Watcher> watchers = new LinkedHashSet<>();

  void watch(Watcher w) { watchers.add(w); }
  void unwatch(Watcher w) { watchers.remove(w); }

  /** The microphone's level just now, 0..1 (the square root of the RMS), while a listen reads it. */
  void heard(double level, long now) {
    // Every level counts towards the ring, however close to the last.
    if (!Double.isNaN(level))
      orbit.heard(Math.max(0, Math.min(1, level)));
    if (count > 0 && now - at < EVERY_MS)
      return;
    double v = Double.isNaN(level) ? 0 : Math.max(0, Math.min(1, level));
    floor = Math.max(FLOOR_LEAST, Math.min(FLOOR_MOST, floor == 0 ? v : Math.min(v, floor * FLOOR_RISE)));
    System.arraycopy(levels, 1, levels, 0, KEPT - 1);
    levels[KEPT - 1] = v;
    count = Math.min(KEPT, count + 1);
    at = now;
    changed();
  }

  /** The capture ended: nothing is heard, and nothing is drawn until the next one hears. */
  void ended() {
    if (count == 0)
      return;
    count = 0;
    changed();
  }

  /** The platform recogniser's loudness (onRmsChanged, in its own dB, about -2 to 10) as a level. */
  static double fromRecogniser(float db) {
    return Math.max(0, Math.min(1, (db + 2) / 12)) * 0.45;
  }

  private void changed() {
    for (Watcher w : new ArrayList<>(watchers)) w.loudnessChanged();
  }

  /** Whether a capture is under way and has been heard from: before that no bar is drawn at all. */
  boolean live() { return count > 0; }

  /** What counts as silence: over times the room's own noise. */
  double quiet(double over) { return over * Math.max(FLOOR_LEAST, floor); }

  boolean stale(long now) { return now - at >= STALE_MS; }


  /**
   * The last n levels as heights 0..1, newest last. Up to `over` times the room's own noise is
   * silence, 0; `full` and louder is 1.
   */
  float[] heights(int n, double over, double full, long now) {
    float[] out = new float[n];
    if (stale(now))
      return out;
    double quiet = over * floor;
    double span = Math.max(0.05, full - quiet);
    for (int i = 0; i < n; i++) {
      int back = n - 1 - i;
      if (back < count && back < KEPT)
        out[i] = (float) Math.max(0, Math.min(1, (levels[KEPT - 1 - back] - quiet) / span));
    }
    return out;
  }
}
