// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.List;
import java.util.Map;

/**
 * What the usage widget says, decided from the replica alone. Pure.
 *
 * <p>The service holds the last reading in the replica and records only a problem beside it when
 * the meter cannot give a fresh one: a meter that is replaying its history after a restart
 * (starting) never overwrites the reading, and neither does one that cannot start (replay_error).
 * The widget therefore keeps showing that reading, dimmed, and says so in its header with the
 * reading's age.
 */
final class UsageView {
  private UsageView() {}

  /** usage_limit_source's one row. */
  record Source(String revision, boolean pending, String problem) {}

  /** The usage tables as the replica holds them. */
  record Replica(Source source, List<Map<String, Object>> backends, List<Map<String, Object>> windows) {}

  record WidgetView(String header, List<UsageRows.Row> rows) {}

  static final String TITLE = "Jevons usage";
  /** Nothing synced yet (or the replica does not exist): the app has to run to fetch it. */
  static final String NO_DATA = "Open Jevons to sync usage";

  /**
   * The problems the service writes beside a kept reading (internal/service/planusage.go,
   * planProblem*). Anything else is a feed that is simply unavailable.
   */
  static final String PROBLEM_STARTING = "Usage meter starting";
  static final String PROBLEM_CANNOT_START = "Usage meter cannot start";

  /** " · last reading 23m old", or " · last reading just now"; empty with no reading. */
  static String lastReadingSuffix(Replica replica, long nowMs) {
    long newest = 0;
    for (Map<String, Object> be : replica.backends()) newest = Math.max(newest, UsageRows.number(be, "as_of"));
    if (newest <= 0) return "";
    String age = UsageRows.relativeAge(newest, nowMs);
    return age.equals("now") ? " · last reading just now" : " · last reading " + age + " old";
  }

  /** The note the header carries when the meter has no fresh reading, or null when it has one. */
  static String note(Source source) {
    if (source.problem().startsWith(PROBLEM_CANNOT_START)) return "meter cannot start";
    if (source.problem().startsWith(PROBLEM_STARTING) || source.pending()) return "meter starting";
    if (!source.problem().isEmpty()) return "feed unavailable";
    return null;
  }

  /** [replica] is null when there is none to read yet. */
  static WidgetView compose(Replica replica, long nowMs) {
    if (replica == null || replica.source() == null) return new WidgetView(NO_DATA, List.of());
    String note = note(replica.source());
    boolean lost = note != null;
    var rows = UsageRows.fromRows(replica.backends(), replica.windows(), nowMs, lost);
    if (lost) return new WidgetView(TITLE + " · " + note + lastReadingSuffix(replica, nowMs), rows);
    return new WidgetView(rows.isEmpty() ? TITLE + " · none published yet" : TITLE, rows);
  }
}
