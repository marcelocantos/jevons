// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.TreeMap;

/**
 * Where the pad's main thread spends its time, for the log (a report of lag is diagnosed from
 * the log alone). Every call into the bundle is timed by its handler ("luau.view",
 * "luau.on_action"), every host call it makes by name ("host.measure_text"), and the host's
 * own stages by theirs ("apply.compare", "apply.root", "apply.sheet_build", "frame.total").
 * Nothing but names and durations is kept.
 *
 * <p>An update is the work of one event: the handler, view() and the
 * tree's application (PadSession.update). One that takes longer than SLOW_UPDATE_MS is logged
 * at once with its breakdown, at most once per SLOW_GAP_MS (the rest are counted). Every
 * REPORT_EVERY_MS with any update, a summary line gives each stage's count, median, 90th
 * percentile and maximum over that time.
 */
final class UiTiming {
  static final double SLOW_UPDATE_MS = 50;
  static final long SLOW_GAP_MS = 2_000;
  static final long REPORT_EVERY_MS = 60_000;
  /**
   * Timed work that began this long after the last ended, with no update ended between, is a
   * new update: what came before was work that applied no tree (a timer that changed nothing).
   */
  static final double IDLE_GAP_MS = 100;
  /** Samples kept per stage between summaries, for its percentiles. */
  static final int KEPT = 256;
  static final double NANOS_PER_MS = 1e6;

  interface Sink {
    void log(String level, String message, Map<String, Object> fields);
  }
  interface Clock {
    long nanos();
  }

  private static final class Stage {
    final double[] kept = new double[KEPT];
    int n;
    double max, total;
    void add(double ms) {
      kept[n % KEPT] = ms;
      n++;
      total += ms;
      max = Math.max(max, ms);
    }
    Map<String, Object> summary() {
      int m = Math.min(n, KEPT);
      double[] sorted = Arrays.copyOf(kept, m);
      Arrays.sort(sorted);
      Map<String, Object> out = new LinkedHashMap<>();
      out.put("n", n);
      out.put("p50", round(sorted[m / 2]));
      out.put("p90", round(sorted[Math.min(m - 1, (int) (m * 0.9))]));
      out.put("max", round(max));
      out.put("total", round(total));
      return out;
    }
  }

  private final Sink sink;
  private final Clock clock;
  private final Map<String, Stage> stages = new TreeMap<>();
  // The update under way: when its first timed call began, and what each stage took in it.
  private long updateStart = -1;
  private final Map<String, Double> current = new TreeMap<>();
  private String cause = "";
  private int depth;
  private long lastEnd;
  private long lastReport, lastSlow = Long.MIN_VALUE / 2;
  private int slowSuppressed, slowTotal, updates;

  UiTiming(Sink sink, Clock clock) {
    this.sink = sink;
    this.clock = clock;
    lastReport = clock.nanos();
  }

  static UiTiming forHost() {
    return new UiTiming((level, message, fields) -> HostLog.log(level, "UiTiming", message, fields),
        System::nanoTime);
  }

  long now() {
    return clock.nanos();
  }

  /** Marks the start of a timed piece of work; returns its start for {@link #end}. */
  synchronized long begin(String stage) {
    long t = clock.nanos();
    if (depth == 0 && updateStart >= 0 && (t - lastEnd) / NANOS_PER_MS >= IDLE_GAP_MS) {
      updateStart = -1;
      current.clear();
      cause = "";
    }
    if (updateStart < 0)
      updateStart = t;
    if (depth++ == 0 && cause.isEmpty())
      cause = stage;
    return t;
  }

  /** Ends a piece of work begun at start. */
  synchronized void end(String stage, long start) {
    depth = Math.max(0, depth - 1);
    lastEnd = clock.nanos();
    add(stage, (lastEnd - start) / NANOS_PER_MS);
  }

  /** A duration measured inside the update under way (a host call's). */
  synchronized void add(String stage, double ms) {
    stages.computeIfAbsent(stage, k -> new Stage()).add(ms);
    if (updateStart >= 0)
      current.merge(stage, ms, Double::sum);
  }

  /** Main-thread work outside any update (a poll that found nothing new), in ms. */
  synchronized void poll(String stage, double ms) {
    stages.computeIfAbsent(stage, k -> new Stage()).add(ms);
  }

  /**
   * A frame the platform drew, from its FrameMetrics, in ms: not part of any update, which it
   * follows on another thread.
   */
  synchronized void frame(double layoutMs, double drawMs, double totalMs) {
    stages.computeIfAbsent("frame.layout", k -> new Stage()).add(layoutMs);
    stages.computeIfAbsent("frame.draw", k -> new Stage()).add(drawMs);
    stages.computeIfAbsent("frame.total", k -> new Stage()).add(totalMs);
  }

  /** The update under way is over (its tree has been applied). */
  synchronized void endUpdate() {
    long t = clock.nanos();
    if (updateStart >= 0) {
      double total = (t - updateStart) / NANOS_PER_MS;
      add("update", total);
      updates++;
      if (total >= SLOW_UPDATE_MS) {
        slowTotal++;
        long ms = t / 1_000_000;
        if (ms - lastSlow >= SLOW_GAP_MS) {
          Map<String, Object> fields = new LinkedHashMap<>();
          fields.put("total_ms", round(total));
          fields.put("cause", cause);
          if (slowSuppressed > 0)
            fields.put("slow_not_logged", slowSuppressed);
          Map<String, Object> parts = new LinkedHashMap<>();
          for (Map.Entry<String, Double> e : current.entrySet())
            if (!e.getKey().equals("update"))
              parts.put(e.getKey(), round(e.getValue()));
          fields.put("stages_ms", parts);
          sink.log("warn", String.format(java.util.Locale.ROOT, "slow update: %.0f ms after %s",
              total, cause), fields);
          lastSlow = ms;
          slowSuppressed = 0;
        } else {
          slowSuppressed++;
        }
      }
    }
    updateStart = -1;
    current.clear();
    cause = "";
    depth = 0;
    maybeReport(t);
  }

  void maybeReport(long t) {
    if (t - lastReport < REPORT_EVERY_MS * 1_000_000L)
      return;
    lastReport = t;
    if (updates == 0) {
      stages.clear();
      return;
    }
    Map<String, Object> fields = new LinkedHashMap<>();
    fields.put("updates", updates);
    fields.put("slow", slowTotal);
    Map<String, Object> all = new LinkedHashMap<>();
    for (Map.Entry<String, Stage> e : stages.entrySet()) all.put(e.getKey(), e.getValue().summary());
    fields.put("stages", all);
    Stage update = stages.get("update");
    String headline = update == null ? "" : String.format(java.util.Locale.ROOT,
        "ui timing: %d updates, p50 %.1f ms, p90 %.1f ms, max %.0f ms, %d slow", updates,
        (double) update.summary().get("p50"), (double) update.summary().get("p90"), update.max,
        slowTotal);
    sink.log(slowTotal > 0 ? "warn" : "info", headline, fields);
    stages.clear();
    updates = 0;
    slowTotal = 0;
  }

  static double round(double ms) {
    return Math.round(ms * 10) / 10.0;
  }
}
