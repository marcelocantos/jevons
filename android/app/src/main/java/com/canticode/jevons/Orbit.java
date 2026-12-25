// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;

/**
 * The bars going round the microphone (LevelMeterView). Each enters at 12 o'clock and leaves when it
 * has been once round, which takes the pause that ends a turn. While a pause is counted no silent bar
 * enters, so the ring empties as the pause runs out. A sound still enters: words lag the voice.
 * Kept by the host's session, so a view built again shows the same ring.
 */
final class Orbit {
  /** How late, at most, the module says that a pause has begun to be counted: its beat. */
  static final long TOLD_MS = 250;

  static final class Bar {
    final long born;
    /** 0 for a silent dot, else how loud, up to 1. */
    final float height;
    Bar(long born, float height) {
      this.born = born;
      this.height = height;
    }
  }

  private final ArrayDeque<Bar> bars = new ArrayDeque<>();
  private long next;
  /** The loudest level since the last bar entered. */
  private double peak;
  private boolean counted;

  void heard(double level) { peak = Math.max(peak, level); }

  /**
   * The ring at now, oldest first, for a turn of period ms and count places. Up to quiet is silence,
   * full and louder a full bar.
   */
  Collection<Bar> at(long now, long period, int count, boolean counting, double quiet, double full) {
    long slot = Math.max(1, period / Math.max(1, count));
    // New, or not looked at for a whole turn: a full ring of silent dots, unless one is being emptied.
    if (now - next > period || (bars.isEmpty() && !counting)) {
      bars.clear();
      if (!counting)
        for (int i = count - 1; i > 0; i--)
          bars.add(new Bar(now - i * slot, 0));
      next = now;
    }
    // The pause began before this was told of it: the dots that entered since do not belong.
    if (counting && !counted)
      bars.removeIf(b -> b.height == 0 && b.born > now - TOLD_MS);
    counted = counting;
    while (next <= now) {
      float h = (float) Math.max(0, Math.min(1, (peak - quiet) / Math.max(0.05, full - quiet)));
      peak = 0;
      if (h > 0 || !counting)
        bars.add(new Bar(next, h));
      next += slot;
    }
    while (!bars.isEmpty() && now - bars.peekFirst().born >= period)
      bars.removeFirst();
    return bars;
  }
}
