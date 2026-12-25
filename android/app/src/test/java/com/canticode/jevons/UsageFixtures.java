// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.time.Instant;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Rows as the replica holds them (usage_limit_backend, usage_limit): what the widget is given. */
final class UsageFixtures {
  private UsageFixtures() {}

  static final long NOW = Instant.parse("2026-10-28T00:00:00Z").toEpochMilli();
  static final long MINUTE = 60_000L;
  static final long HOUR = 60 * MINUTE;
  static final long FRESH = NOW - MINUTE;

  /** A pace line from the window's start to its reset: 0 to 100, straight. */
  static final String WEEK_LINE = "[[" + (NOW - 3 * 24 * HOUR) + ",0],[" + (NOW + 4 * 24 * HOUR) + ",100]]";

  static Map<String, Object> row(Object... pairs) {
    Map<String, Object> row = new LinkedHashMap<>();
    for (int i = 0; i < pairs.length; i += 2) row.put((String) pairs[i], pairs[i + 1]);
    return row;
  }

  /** One window; [used] null is a window with no reading. */
  static Map<String, Object> win(String provider, String shortLabel, Integer used, String band, String state,
      String family, String paceLine) {
    Map<String, Object> w = row("provider", provider, "short_label", shortLabel, "state", state, "band", band,
        "family", family, "resets_at", NOW + 2 * 24 * HOUR, "pace_line", paceLine);
    if (used != null) w.put("used_percent", used.doubleValue());
    return w;
  }

  static Map<String, Object> win(String provider, String shortLabel, Integer used, String band) {
    return win(provider, shortLabel, used, band, used == null ? "missing" : "normal", "", WEEK_LINE);
  }

  /** One backend: [staleAfter] 0 is none served. */
  static Map<String, Object> backend(String provider, String label, String company, long asOf, long staleAfter,
      boolean stale, String status, String reason) {
    return row("provider", provider, "label", label, "company", company, "status", status, "reason", reason,
        "stale", stale ? 1L : 0L, "stale_reason", "", "as_of", asOf, "stale_after", staleAfter);
  }

  static Map<String, Object> backend(String provider, String label, String company) {
    return backend(provider, label, company, FRESH, NOW + 6 * HOUR, false, "available", "");
  }

  @SafeVarargs
  static List<Map<String, Object>> list(Map<String, Object>... rows) {
    return new ArrayList<>(List.of(rows));
  }

  static UsageView.Replica replica(String problem, boolean pending, List<Map<String, Object>> backends,
      List<Map<String, Object>> windows) {
    return new UsageView.Replica(new UsageView.Source("rev", pending, problem), backends, windows);
  }

  static UsageView.Replica replica(List<Map<String, Object>> backends, List<Map<String, Object>> windows) {
    return replica("", false, backends, windows);
  }
}
