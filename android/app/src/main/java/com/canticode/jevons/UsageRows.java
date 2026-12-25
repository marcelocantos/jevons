// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.time.Instant;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONException;

/**
 * The home-screen usage widget's projection of the pad's usage replica (usage_limit_backend and
 * usage_limit, written by the service from the usage meter). Pure: rows in, bars out.
 *
 * <p>Every name, vendor, state and band is the meter's, served and replicated (usage-states.md).
 * The pace marker is the point on the served pace line at this device's clock, the same reading
 * the chat's meter takes (usage.luau pace_at): the service serves the line, not the point. The
 * one rule held here is the stale rule: the served stale flag, the served stale_at deadline
 * reached by this clock, or a lost feed.
 */
final class UsageRows {
  private UsageRows() {}

  // The cockpit's dark palette (ui/src/cockpit.css :root), the widget's dark ground.
  static final int OK = 0xff4ade80; // --green
  static final int ELEVATED = 0xfffbbf24; // --amber: "ahead" of pace
  static final int CRITICAL = 0xffef4444; // --red: "hot" and "exhausted"
  /** Spare capacity: used below the meter's expected share (--plan-under). */
  static final int UNDER = 0xff60a5fa;
  /** Far under pace (--plan-x-under). */
  static final int LOCKED = 0xffc084fc;
  static final int NO_COLOUR = 0x00000000;
  /** A stale bar's colour is drawn at half strength (usage-states.md). */
  static final float STALE_ALPHA = 0.5f;

  static final String STATE_EXHAUSTED = "exhausted";
  static final String STATE_NORMAL = "normal";
  static final String STATE_MISSING = "missing";

  /** A reading always draws at least this much fill, so 0% is not mistaken for no data. */
  static final float MIN_FILL_DP = 3f;

  /**
   * [label] is the one character under the bar, [group] its served family. [fillPercent] is null
   * for a window with no number: never a fabricated 0%. [pacePercent] is where the chevron sits,
   * on a stale bar too (pace follows the clock, not the reading); null when the window has no
   * reading or no pace line. [dimmed] is a stale reading: its band colour at half strength, its
   * marker kept, no outline.
   */
  record Bar(String label, Integer fillPercent, int colour, String reset, boolean exhausted,
      Integer pacePercent, String state, boolean dimmed, String group) {}

  /** One caption under a run of bars. An empty label is a gap the width of [slots] bars. */
  record BarGroup(String label, int slots) {}

  /** One provider's column: [stale] is the line under it, [failure] the meter's reason. */
  record Row(String provider, List<Bar> bars, String stale, String failure, String label, String mark) {}

  /** Height of the fill in a track: nothing for an exhausted or missing bar, else never under MIN_FILL_DP. */
  static float fillDp(Bar bar, float trackDp) {
    if (bar.fillPercent() == null || !STATE_NORMAL.equals(bar.state())) return 0f;
    return Math.max(MIN_FILL_DP, trackDp * bar.fillPercent() / 100f);
  }

  /** The fill's colour: the band's, at half strength when the reading is stale. */
  static int fillColour(Bar bar) {
    if (!bar.dimmed() || bar.colour() == NO_COLOUR) return bar.colour();
    int alpha = Math.round((bar.colour() >>> 24) * STALE_ALPHA);
    return (alpha << 24) | (bar.colour() & 0x00ffffff);
  }

  /** Runs of the same family, with a one-bar gap wherever a bar has none. Empty when nothing is grouped. */
  static List<BarGroup> barGroups(List<Bar> bars) {
    List<BarGroup> out = new ArrayList<>();
    if (bars.stream().allMatch(b -> b.group() == null)) return out;
    int i = 0;
    while (i < bars.size()) {
      String family = bars.get(i).group();
      if (family == null) {
        out.add(new BarGroup("", 1));
        i++;
        continue;
      }
      int slots = 1;
      while (i + slots < bars.size() && family.equals(bars.get(i + slots).group())) slots++;
      out.add(new BarGroup(family, slots));
      i += slots;
    }
    return out;
  }

  /** ui/src/relTime.ts: minutes, hours, days, then local calendar labels. */
  static String relativeAge(long thenMs, long nowMs) {
    long seconds = Math.max(0, nowMs / 1000 - thenMs / 1000);
    if (seconds < 60) return "now";
    long minutes = seconds / 60;
    if (minutes < 60) return minutes + "m";
    long hours = minutes / 60;
    if (hours < 24) return hours + "h";
    long days = hours / 24;
    if (days < 7) return days + "d";
    var local = Instant.ofEpochMilli(thenMs).atZone(ZoneId.systemDefault());
    int year = Instant.ofEpochMilli(nowMs).atZone(ZoneId.systemDefault()).getYear();
    String pattern = local.getYear() != year ? "M/d/yy" : days < 14 ? "EE HH:mm" : "MMM d";
    return local.format(DateTimeFormatter.ofPattern(pattern, Locale.ENGLISH));
  }

  /**
   * Where the served pace line stands at [nowMs], as a percentage of the limit: the line's value
   * before its first point and after its last, linear between (usage.luau pace_at). [line] is the
   * replica's pace_line, [[at_ms, used_percent], ...]. Null when it holds no point.
   */
  static Double paceAt(String line, long nowMs) {
    JSONArray points;
    try {
      points = new JSONArray(line);
    } catch (JSONException | NullPointerException broken) {
      return null;
    }
    Double fromAt = null, fromUsed = null;
    for (int i = 0; i < points.length(); i++) {
      JSONArray point = points.optJSONArray(i);
      if (point == null) continue;
      double at = point.optDouble(0, Double.NaN), used = point.optDouble(1, Double.NaN);
      if (Double.isNaN(at) || Double.isNaN(used) || at <= 0) continue;
      if (nowMs <= at) {
        if (fromAt == null) return used;
        double along = Math.min(1, Math.max(0, (nowMs - fromAt) / Math.max(at - fromAt, 1e-9)));
        return fromUsed + (used - fromUsed) * along;
      }
      fromAt = at;
      fromUsed = used;
    }
    return fromUsed;
  }

  /**
   * One column per active provider, in the order served. [forceStale] is set when the feed is
   * lost (the meter is starting, cannot start, or is unreachable): the retained reading keeps its
   * measured colour, dimmed, and the widget's header says why, rather than each column.
   */
  static List<Row> fromRows(List<Map<String, Object>> backends, List<Map<String, Object>> windows,
      long nowMs, boolean forceStale) {
    List<Row> rows = new ArrayList<>();
    for (Map<String, Object> be : backends) {
      String provider = text(be, "provider");
      if (provider.isBlank()) continue;
      long asOf = number(be, "as_of"), deadline = number(be, "stale_after");
      boolean stale = forceStale || number(be, "stale") != 0 || (deadline > 0 && nowMs >= deadline);
      List<Bar> bars = new ArrayList<>();
      for (Map<String, Object> w : windows) {
        if (provider.equals(text(w, "provider"))) bars.add(bar(w, nowMs, stale));
      }
      String label = text(be, "label").trim();
      String line;
      if ("unavailable".equals(text(be, "status")) && bars.isEmpty()) {
        // A backend that publishes nothing has no age to report.
        line = "unavailable";
      } else if (stale && !forceStale && asOf > 0) {
        line = "last known · " + relativeAge(asOf, nowMs) + " old";
      } else if (stale && !forceStale) {
        line = "stale · age unknown";
      } else if (bars.isEmpty() || bars.stream().allMatch(b -> b.fillPercent() == null)) {
        line = "no published window";
      } else {
        line = null;
      }
      String reason = text(be, "reason").isBlank() ? text(be, "stale_reason") : text(be, "reason");
      rows.add(new Row(provider, bars, line, stale && !reason.isBlank() ? reason : null,
          label.isEmpty() ? provider : label, text(be, "company").trim()));
    }
    return rows;
  }

  private static Bar bar(Map<String, Object> w, long nowMs, boolean stale) {
    String state = text(w, "state").isEmpty() ? STATE_MISSING : text(w, "state");
    Double used = real(w, "used_percent");
    // Spent is an EMPTY critical bar, not a full one. A window with no number has no fill at
    // all, never a fabricated 0%.
    Integer fill = STATE_EXHAUSTED.equals(state) ? Integer.valueOf(0)
        : used == null ? null : Integer.valueOf((int) Math.min(100, Math.max(0, used)));
    int colour = NO_COLOUR;
    if (fill != null) {
      switch (text(w, "band")) {
        case "hot", "exhausted" -> colour = CRITICAL;
        case "ahead" -> colour = ELEVATED;
        case "under" -> colour = UNDER;
        case "x-under", "locked" -> colour = LOCKED;
        case "ok" -> colour = OK;
        default -> colour = NO_COLOUR;
      }
    }
    Double pace = STATE_MISSING.equals(state) ? null : paceAt(text(w, "pace_line"), nowMs);
    long resets = number(w, "resets_at");
    return new Bar(text(w, "short_label").isEmpty() ? "?" : text(w, "short_label"), fill, colour,
        resets > 0 ? "resets in " + span(resets - nowMs) : "reset unknown",
        !stale && STATE_EXHAUSTED.equals(state),
        pace == null ? null : Integer.valueOf((int) Math.round(Math.min(100, Math.max(0, pace)))),
        state, stale, text(w, "family").isEmpty() ? null : text(w, "family"));
  }

  /** How long until a window rolls over, as the chat's meter says it: "45m", "7h", "5d". */
  static String span(long leftMs) {
    long left = leftMs / 1000;
    if (left <= 0) return "0m";
    if (left < 5400) return Math.max(1, Math.round(left / 60f)) + "m";
    if (left < 259200) return Math.round(left / 3600f) + "h";
    return Math.round(left / 86400f) + "d";
  }

  static String text(Map<String, Object> row, String key) {
    return row.get(key) instanceof String s ? s : "";
  }

  static long number(Map<String, Object> row, String key) {
    return row.get(key) instanceof Number n ? n.longValue() : 0;
  }

  static Double real(Map<String, Object> row, String key) {
    return row.get(key) instanceof Number n && Double.isFinite(n.doubleValue()) ? n.doubleValue() : null;
  }
}
