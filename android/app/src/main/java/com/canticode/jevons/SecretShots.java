// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.concurrent.Callable;
import java.util.function.DoubleSupplier;

/**
 * When a secret_field was on screen, and the one way a screenshot gets from the library to a
 * module (docs/design/secret-cards.md). A screenshot taken while one was on screen may show
 * what was typed, so it is never offered back and never read.
 *
 * <p>The intervals are held for the life of the process and nowhere else. They are never
 * pruned: each is two numbers, and a card adds one or two.
 */
final class SecretShots {
  /** What capture_view, latest_screenshot and read_screenshot answer while a field is on screen. */
  static final String REFUSED = "a private request is on screen";
  /**
   * Seconds around an interval that count as inside it. A screenshot's time is set as it is
   * saved, a moment after the screen it shows, and the library may keep whole seconds.
   */
  static final double BEFORE = 2, AFTER = 5;
  /** How far back the attach row offers a screenshot (chat.luau RECENT_SHOT_MAX_SECONDS). */
  static final double RECENT = 3600;

  static final SecretShots SHARED = new SecretShots(() -> System.currentTimeMillis() / 1000.0);

  /** A screenshot the library holds: when it was made, and its content, not loaded yet. */
  static final class Shot {
    final double[] taken;
    final Callable<Map<String, Object>> load;
    Shot(Callable<Map<String, Object>> load, double... taken) {
      this.load = load;
      this.taken = taken;
    }
  }

  private final DoubleSupplier clock;
  private final double launched;
  /** [from, to] in seconds since 1970; to is infinite while the interval is open. */
  private final List<double[]> intervals = new ArrayList<>();
  private boolean fields, visible = true;

  SecretShots(DoubleSupplier clock) {
    this.clock = clock;
    this.launched = clock.getAsDouble();
  }

  /** Whether the tree now drawn holds a secret field. */
  synchronized void fields(boolean present) {
    fields = present;
    mark();
  }

  /**
   * Whether the app's window can be seen. A stopped window is in no screenshot, and
   * FLAG_SECURE keeps it out of the recents thumbnail, so its field is not on screen.
   */
  synchronized void visible(boolean now) {
    visible = now;
    mark();
  }

  private void mark() {
    double[] last = intervals.isEmpty() ? null : intervals.get(intervals.size() - 1);
    boolean open = last != null && last[1] == Double.POSITIVE_INFINITY;
    boolean on = fields && visible;
    if (on == open)
      return;
    if (!on) {
      last[1] = clock.getAsDouble();
      return;
    }
    // The first field this process shows may be a card that was already waiting when the app
    // restarted, and what an earlier process showed is not remembered.
    if (intervals.isEmpty())
      intervals.add(new double[] {launched - RECENT, launched});
    intervals.add(new double[] {clock.getAsDouble(), Double.POSITIVE_INFINITY});
  }

  synchronized boolean refusing() {
    return fields;
  }

  /** Whether any of a screenshot's times falls while a field was on screen. No time: it might. */
  synchronized boolean covers(double... taken) {
    for (double[] i : intervals) {
      if (taken.length == 0)
        return true;
      for (double t : taken)
        if (t >= i[0] - BEFORE && t <= i[1] + AFTER)
          return true;
    }
    return false;
  }

  /** latest_screenshot's answer. newest finds the library's newest and loads nothing. */
  Map<String, Object> latest(String access, Callable<Shot> newest) throws Exception {
    if (refusing())
      return map("error", REFUSED);
    Shot shot = newest.call();
    Map<String, Object> loaded = shot == null || covers(shot.taken) ? null : shot.load.call();
    // Asked again: a field may have come on screen while the library was read.
    if (refusing())
      return map("error", REFUSED);
    Map<String, Object> result = map("access", access);
    // Covered again too: a field may have come and gone meanwhile.
    if (loaded != null && !covers(shot.taken))
      result.put("screenshot", loaded);
    return result;
  }

  /** read_screenshot's answer: {image}, or {error} and no bytes. find loads nothing. */
  Map<String, Object> read(Callable<Shot> find) throws Exception {
    if (refusing())
      return map("error", REFUSED);
    Shot shot = find.call();
    if (shot == null)
      return map("error", "no such screenshot");
    if (covers(shot.taken))
      return map("error", REFUSED);
    Map<String, Object> loaded = shot.load.call();
    return refusing() || covers(shot.taken) ? map("error", REFUSED) : loaded;
  }
}
