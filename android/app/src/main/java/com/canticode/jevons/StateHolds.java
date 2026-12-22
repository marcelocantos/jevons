// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;

/**
 * What each Luau state has asked the host to hold, kept per state.
 *
 * <p>The rule (🎯T1483): a host resource a bundle asks for belongs to the Luau state that asked.
 * The platform holds only what the current state asked for, worked out from these records, never
 * from a history of acquire and release calls. So when a state goes, whether a reload committed
 * and closed the old one or failed and closed the new one, what it held goes with it and the
 * survivor's asks are what the platform holds again. No path can leak a hold or drop one.
 */
final class StateHolds<S> {
  /**
   * One state's asks: curated watch sources, broadcast actions, system_ui fields, a wake lock,
   * the audio session's settings (focus, mode, route, mic_muted), a media session and the
   * hardware keys it captures.
   */
  static final class Asks {
    final Set<String> sources = new LinkedHashSet<>();
    final Set<String> broadcasts = new LinkedHashSet<>();
    final Map<String, Object> ui = new LinkedHashMap<>();
    boolean wakeLock;
    final Map<String, Object> audio = new LinkedHashMap<>();
    Map<String, Object> media;
    final List<String> keys = new ArrayList<>();
  }

  private final Map<S, Asks> asks = new IdentityHashMap<>();

  /** Whether this state is tracked (it has been current, or has asked for something). */
  boolean known(S state) {
    return asks.containsKey(state);
  }
  /** The state's own record, made on first use. */
  Asks of(S state) {
    return asks.computeIfAbsent(state, key -> new Asks());
  }
  /** What the platform should hold while this state is current: its asks, or nothing at all. */
  Asks wanted(S current) {
    Asks a = current == null ? null : asks.get(current);
    return a == null ? new Asks() : a;
  }
  /** The state is gone: its asks go with it. */
  void forget(S state) {
    asks.remove(state);
  }
}
