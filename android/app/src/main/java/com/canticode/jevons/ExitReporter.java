// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.ActivityManager;
import android.app.ApplicationExitInfo;
import android.content.Context;
import android.content.SharedPreferences;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.*;

/**
 * Says how this app's earlier processes ended. On every process start it reads the platform's
 * exit records (Android keeps them for us, across crashes and kills) and writes each one into the
 * device database's {@code pad_log} as a row of source {@code exit}, named by the record's own
 * identity ({@code pid@time of death}): sqlpipe carries it to the daemon, and reading the same
 * record again at the next start writes nothing. Nothing is staged on the device outside the
 * database. Nothing here is shown to the owner.
 *
 * <p>An exit record does not say which build was running, so each process puts its build into the
 * <em>process-state summary</em> the platform keeps with its record ({@code version commit}), and an
 * uncaught exception adds its head ({@code version commit | crash Class: message}, at most
 * {@link #SUMMARY_BYTES} bytes). That is how a crash in the first moments, before the device
 * database is open to take a log line, still reaches the daemon: at the next start. The build before
 * this one is the summary of the newest record.
 *
 * <p>Earlier builds kept a queue, a cursor and a list of runs in preferences. The first start of this
 * build moves what they held into {@code pad_log} and deletes the keys once the rows are committed.
 */
final class ExitReporter {
  private static final String LAST_REPORTED = "exit.lastReported", QUEUE = "exit.queue",
                              RUNS = "exit.runs";
  /** The platform keeps 16 per package and the summary at most 128 bytes. */
  private static final int HISTORY = 20, SUMMARY_BYTES = 128, TRACE_BYTES = 8192,
                           TRACE_LINES = 20, TRACE_CHARS = 2000, TEXT_RUN = 4;
  private static final String CRASH_MARK = " | crash ";
  private static ExitReporter instance;
  private final Context context;
  private final SharedPreferences legacy;
  private final String identity = BuildConfig.VERSION_NAME + " " + shortCommit(BuildConfig.GIT_COMMIT);
  private Map<String, Object> app = map();

  ExitReporter(Context context, SharedPreferences legacy) {
    this.context = context;
    this.legacy = legacy;
    app = map("app_version", BuildConfig.VERSION_NAME, "app_commit", BuildConfig.GIT_COMMIT,
        "previous_app_version", "", "previous_app_commit", "");
  }

  /** Called once per process, from the Application. Returns at once; the reading is off-thread. */
  static synchronized ExitReporter start(Context context) {
    if (instance != null)
      return instance;
    Context app = context.getApplicationContext();
    ExitReporter reporter = new ExitReporter(app,
        app.getSharedPreferences("jevons_preferences", Context.MODE_PRIVATE));
    instance = reporter;
    // The identity is read synchronously so the first report already carries it.
    reporter.recordRun();
    new Thread(() -> {
      reporter.claimRun();
      reporter.collect();
    }, "exit-reporter").start();
    return reporter;
  }

  static synchronized ExitReporter get(Context context) {
    return instance != null ? instance : start(context);
  }

  /** The build now running and the build before it: sent with the bundle report and push token. */
  synchronized Map<String, Object> app() {
    return new LinkedHashMap<>(app);
  }

  /**
   * Names this process's build in the summary the platform keeps with its record, and finds the
   * build before it in the newest record there already is.
   */
  private void recordRun() {
    String before = "";
    try {
      ActivityManager manager = context.getSystemService(ActivityManager.class);
      List<ApplicationExitInfo> newest = manager.getHistoricalProcessExitReasons(context.getPackageName(), 0, 1);
      if (!newest.isEmpty())
        before = build(newest.get(0));
    } catch (RuntimeException unavailable) {
      // No build before this one is known.
    }
    if (before.isEmpty()) {
      // The first start after an earlier build, which kept a list of its runs instead.
      List<Object> runs = legacyRuns();
      if (!runs.isEmpty())
        before = s(obj(runs.get(runs.size() - 1)), "version") + " " + shortCommit(s(obj(runs.get(runs.size() - 1)), "commit"));
    }
    String[] parts = before.trim().split(" ", 2);
    synchronized (this) {
      app = map("app_version", BuildConfig.VERSION_NAME, "app_commit", BuildConfig.GIT_COMMIT,
          "previous_app_version", parts[0], "previous_app_commit", parts.length > 1 ? parts[1] : "");
    }
  }

  /** Puts this build's name in the summary the platform keeps with this process's record. */
  private void claimRun() {
    try {
      context.getSystemService(ActivityManager.class)
          .setProcessStateSummary(identity.getBytes(StandardCharsets.US_ASCII));
    } catch (RuntimeException unavailable) {
      // Its record will not name the build.
    }
  }

  /**
   * An uncaught exception is about to end this process: the platform keeps its head with the
   * record of the death. Called by the logger's handler; never throws.
   */
  static void crashed(Throwable problem) {
    ExitReporter reporter = instance;
    if (reporter == null)
      return;
    try {
      String head = crashSummary(reporter.identity, problem);
      reporter.context.getSystemService(ActivityManager.class)
          .setProcessStateSummary(head.getBytes(StandardCharsets.US_ASCII));
    } catch (RuntimeException unavailable) {
      // The line in the log is the other record.
    }
  }

  /** {@code identity | crash Class: message}, ASCII and within the platform's 128 bytes. */
  static String crashSummary(String identity, Throwable problem) {
    StringBuilder out = new StringBuilder(identity).append(CRASH_MARK)
        .append(problem == null ? "?" : problem.getClass().getSimpleName())
        .append(problem == null || problem.getMessage() == null ? "" : ": " + problem.getMessage());
    StringBuilder ascii = new StringBuilder();
    for (int i = 0; i < out.length() && ascii.length() < SUMMARY_BYTES; i++) {
      char c = out.charAt(i);
      ascii.append(c >= 0x20 && c < 0x7f ? c : '.');
    }
    return ascii.toString();
  }

  /** The build a record's summary names ({@code version commit}), empty when it names none. */
  static String build(ApplicationExitInfo info) {
    return buildOf(info.getProcessStateSummary());
  }
  static String buildOf(byte[] summary) {
    if (summary == null)
      return "";
    String text = new String(summary, StandardCharsets.US_ASCII);
    int crash = text.indexOf(CRASH_MARK);
    return (crash < 0 ? text : text.substring(0, crash)).trim();
  }
  /** What an uncaught exception left in a record's summary, empty when none. */
  static String crashOf(byte[] summary) {
    if (summary == null)
      return "";
    String text = new String(summary, StandardCharsets.US_ASCII);
    int crash = text.indexOf(CRASH_MARK);
    return crash < 0 ? "" : text.substring(crash + CRASH_MARK.length());
  }
  private static String shortCommit(String commit) {
    return commit == null ? "" : commit.length() > 7 ? commit.substring(0, 7) : commit;
  }

  private void collect() {
    try {
      ActivityManager manager = context.getSystemService(ActivityManager.class);
      List<ApplicationExitInfo> exits = new ArrayList<>(
          manager.getHistoricalProcessExitReasons(context.getPackageName(), 0, HISTORY));
      exits.sort(Comparator.comparingLong(ApplicationExitInfo::getTimestamp));
      // Earlier builds reported up to a cursor and queued what they had not sent.
      long reported = legacy.getLong(LAST_REPORTED, 0);
      List<Object> runs = legacyRuns();
      List<PadLog.Row> rows = new ArrayList<>(legacyQueue(legacy));
      for (ApplicationExitInfo info : exits)
        if (info.getTimestamp() > reported)
          rows.add(row(describe(info, runs)));
      write(rows, legacy);
    } catch (RuntimeException problem) {
      HostLog.e("ExitReporter", "exit reasons: " + problem);
    }
  }

  /**
   * Hands the rows to the logger, and deletes the preferences keys earlier builds used once the
   * last of them is committed (at once when there are none). Rows already written are skipped by
   * their identity, so a start that dies in between does it again harmlessly.
   */
  static void write(List<PadLog.Row> rows, SharedPreferences legacy) {
    Runnable done = () -> legacy.edit().remove(QUEUE).remove(LAST_REPORTED).remove(RUNS).apply();
    if (rows.isEmpty()) {
      done.run();
      return;
    }
    for (int i = 0; i < rows.size(); i++) {
      PadLog.Row row = rows.get(i);
      HostLog.submit(i < rows.size() - 1 ? row : new PadLog.Row(row.source(), row.line(), row.at(), row.key(), done));
    }
  }

  /** A described exit as a row whose key is its identity: {@code "id":"pid@time of death"}. */
  static PadLog.Row row(Map<String, Object> exit) {
    String id = s(exit, "id");
    return new PadLog.Row(PadLog.EXIT, json(HostLog.redactValue(exit)),
        (long) n(exit, "at", System.currentTimeMillis()), "\"id\":" + org.json.JSONObject.quote(id), null);
  }

  private List<Object> legacyRuns() {
    try {
      return list(decode(legacy.getString(RUNS, "[]")));
    } catch (Exception unreadable) {
      return new ArrayList<>();
    }
  }

  /** What an earlier build had queued and not sent, as rows (written once: they have their ids). */
  static List<PadLog.Row> legacyQueue(SharedPreferences legacy) {
    List<PadLog.Row> rows = new ArrayList<>();
    try {
      for (Object item : list(decode(legacy.getString(QUEUE, "[]")))) {
        Map<String, Object> exit = obj(item);
        if (!s(exit, "id").isEmpty())
          rows.add(row(withTime(exit)));
      }
    } catch (Exception unreadable) {
      // Nothing worth keeping in a queue that does not parse.
    }
    return rows;
  }

  /** A queued exit's own time of death, from its id (pid@time) when it has no numeric one. */
  private static Map<String, Object> withTime(Map<String, Object> exit) {
    Map<String, Object> out = new LinkedHashMap<>(exit);
    String id = s(exit, "id");
    int at = id.indexOf('@');
    if (at >= 0)
      try {
        out.put("at", Long.parseLong(id.substring(at + 1)));
      } catch (NumberFormatException odd) {
        // The row is written at the time it is found.
      }
    return out;
  }

  private static Map<String, Object> describe(ApplicationExitInfo info, List<Object> runs) {
    int reason = info.getReason();
    long at = info.getTimestamp();
    String build = build(info);
    String[] parts = build.split(" ", 2);
    String version = parts[0], commit = parts.length > 1 ? parts[1] : "";
    if (build.isEmpty()) {
      // An earlier build's process: the run list it kept names the build.
      Map<String, Object> run = map();
      for (Object candidate : runs)
        if (num(obj(candidate).get("t"), Long.MAX_VALUE) <= at)
          run = obj(candidate);
      version = s(run, "version");
      commit = s(run, "commit");
    }
    String trace = "";
    if (reason == ApplicationExitInfo.REASON_CRASH || reason == ApplicationExitInfo.REASON_CRASH_NATIVE
        || reason == ApplicationExitInfo.REASON_ANR) {
      try (InputStream stream = info.getTraceInputStream()) {
        if (stream != null)
          trace = traceHead(stream.readNBytes(TRACE_BYTES));
      } catch (Exception unreadable) {
        trace = "(trace unreadable: " + unreadable + ")";
      }
    }
    return map("id", info.getPid() + "@" + at, "at", at, "reason", reasonName(reason),
        "timestamp", formatTime(at), "description", HostLog.redact(str(info.getDescription())),
        "importance", importanceName(info.getImportance()), "status", info.getStatus(),
        "pss_kb", info.getPss(), "rss_kb", info.getRss(), "process", str(info.getProcessName()),
        "app_version", version, "app_commit", commit,
        // What an uncaught exception left in the record: the only account of a crash that came
        // before the device database was open.
        "crash", HostLog.redact(crashOf(info.getProcessStateSummary())),
        // Crash and ANR text can quote a URL or a token: the logger's one pass.
        "trace", HostLog.redact(trace));
  }

  static String formatTime(long millis) {
    java.text.SimpleDateFormat format =
        new java.text.SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss.SSS'Z'", Locale.ROOT);
    format.setTimeZone(TimeZone.getTimeZone("UTC"));
    return format.format(new Date(millis));
  }

  /**
   * The head of a trace. An ANR trace and a Java crash are text: their first lines are kept. A
   * native tombstone is a binary protobuf: its runs of text (signal, abort message, build
   * fingerprint, the frames it names) are kept, joined with " | ".
   */
  static String traceHead(byte[] raw) {
    String text = new String(raw, StandardCharsets.ISO_8859_1);
    StringBuilder out = new StringBuilder();
    if (text.indexOf('\0') >= 0) {
      StringBuilder run = new StringBuilder();
      for (int i = 0; i <= text.length() && out.length() < TRACE_CHARS; i++) {
        char c = i < text.length() ? text.charAt(i) : 0;
        if (c >= 0x20 && c < 0x7f)
          run.append(c);
        else {
          if (run.length() >= TEXT_RUN)
            out.append(out.length() == 0 ? "" : " | ").append(run);
          run.setLength(0);
        }
      }
    } else {
      int lines = 0;
      for (int i = 0; i < text.length() && lines < TRACE_LINES && out.length() < TRACE_CHARS; i++) {
        char c = text.charAt(i);
        if (c == '\n')
          lines++;
        out.append(c == '\n' || c == '\t' || (c >= 0x20 && c < 0x7f) ? c : '.');
      }
    }
    return out.toString().trim();
  }

  static String reasonName(int reason) {
    switch (reason) {
      case ApplicationExitInfo.REASON_ANR: return "ANR";
      case ApplicationExitInfo.REASON_CRASH: return "CRASH";
      case ApplicationExitInfo.REASON_CRASH_NATIVE: return "CRASH_NATIVE";
      case ApplicationExitInfo.REASON_DEPENDENCY_DIED: return "DEPENDENCY_DIED";
      case ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE: return "EXCESSIVE_RESOURCE_USAGE";
      case ApplicationExitInfo.REASON_EXIT_SELF: return "EXIT_SELF";
      case ApplicationExitInfo.REASON_FREEZER: return "FREEZER";
      case ApplicationExitInfo.REASON_INITIALIZATION_FAILURE: return "INITIALIZATION_FAILURE";
      case ApplicationExitInfo.REASON_LOW_MEMORY: return "LOW_MEMORY";
      case ApplicationExitInfo.REASON_OTHER: return "OTHER";
      case ApplicationExitInfo.REASON_PACKAGE_STATE_CHANGE: return "PACKAGE_STATE_CHANGE";
      case ApplicationExitInfo.REASON_PACKAGE_UPDATED: return "PACKAGE_UPDATED";
      case ApplicationExitInfo.REASON_PERMISSION_CHANGE: return "PERMISSION_CHANGE";
      case ApplicationExitInfo.REASON_SIGNALED: return "SIGNALED";
      case ApplicationExitInfo.REASON_UNKNOWN: return "UNKNOWN";
      case ApplicationExitInfo.REASON_USER_REQUESTED: return "USER_REQUESTED";
      case ApplicationExitInfo.REASON_USER_STOPPED: return "USER_STOPPED";
      default: return "REASON_" + reason;
    }
  }

  @SuppressWarnings("deprecation")
  static String importanceName(int importance) {
    switch (importance) {
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND: return "FOREGROUND";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND_SERVICE: return "FOREGROUND_SERVICE";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_VISIBLE: return "VISIBLE";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_PERCEPTIBLE: return "PERCEPTIBLE";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_CANT_SAVE_STATE: return "CANT_SAVE_STATE";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_SERVICE: return "SERVICE";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_TOP_SLEEPING: return "TOP_SLEEPING";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_CACHED: return "CACHED";
      case ActivityManager.RunningAppProcessInfo.IMPORTANCE_GONE: return "GONE";
      default: return "IMPORTANCE_" + importance;
    }
  }
}
