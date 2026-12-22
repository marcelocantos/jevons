// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.HashMap;
import java.util.Map;

/**
 * Ids for pointer gestures. A long press has to name the gesture that is already down, because
 * the module starts watching only after the press fires. The next finger is a new id. While any
 * finger is down, {@link #current()} is one of those live ids; once none are, it is 0.
 */
final class PointerGesture {
  private int seq;
  private int current;
  private final Map<Integer, Integer> byPointer = new HashMap<>();

  /** A finger went down. Returns the new gesture id, which is also {@link #current()}. */
  int down(int pointerId) {
    seq++;
    byPointer.put(pointerId, seq);
    current = seq;
    return seq;
  }

  /** The gesture of a finger that is down, or 0 if this finger is not. */
  int id(int pointerId) {
    Integer known = byPointer.get(pointerId);
    return known == null ? 0 : known;
  }

  /** A finger lifted. A gesture that is still down stays current; otherwise current is 0. */
  void up(int pointerId) {
    Integer was = byPointer.remove(pointerId);
    if (was == null || was != current)
      return;
    current = 0;
    for (int live : byPointer.values())
      current = live;
  }

  /** Every finger cancelled. The next down is a new gesture. */
  void clear() {
    byPointer.clear();
    current = 0;
  }

  int current() {
    return current;
  }
}
