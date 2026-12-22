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
 * Says how this app's earlier processes ended. On every process start it reads the
 * platform's exit records, takes each one since the last reported, and queues it for the daemon as
 * a {@code pad.exit} event; {@link PadSession} sends the queue when it is connected, and a send that
 * fails leaves the queue as it was. Nothing here is shown to the owner.
 *
 * <p>An exit record does not say which build was running, so each process start writes a run
 * (time, version, commit) and an exit is given the latest run that began before it died.
 */
final class ExitReporter {
  private static final String LAST_REPORTED = "exit.lastReported", QUEUE = "exit.queue",
                              RUNS = "exit.runs";
  private static final int HISTORY = 20, MAX_QUEUE = 50, MAX_RUNS = 30, TRACE_BYTES = 8192,
                           TRACE_LINES = 20, TRACE_CHARS = 2000, TEXT_RUN = 4;
  private static final long FIRST_RUN_WINDOW_MS = 48L * 60 * 60 * 1000;
  private static ExitReporter instance;
  private final SharedPreferences preferences;
  private Map<String, Object> app = map();
  private volatile boolean pending;

  private ExitReporter(Context context) {
    this(context.getSharedPreferences("jevons_preferences", Context.MODE_PRIVATE));
  }

  /**
   * What an earlier process queued and did not get to send is pending from the start (review
   * finding 9): collect() sets it only when it finds new exits, and a start that finds none
   * would otherwise never send the queue it inherited.
   */
  ExitReporter(SharedPreferences preferences) {
    this.preferences = preferences;
    pending = !queued().isEmpty();
  }

  /** Called once per process, from the Application. Returns at once; the reading is off-thread. */
  static synchronized ExitReporter start(Context context) {
    if (instance != null)
      return instance;
    Context app = context.getApplicationContext();
    ExitReporter reporter = new ExitReporter(app);
    instance = reporter;
    // The identity is read synchronously so the first report already carries it.
    reporter.recordRun();
    new Thread(() -> reporter.collect(app), "exit-reporter").start();
    return reporter;
  }

  static synchronized ExitReporter get(Context context) {
    return instance != null ? instance : start(context);
  }

  /** The build now running and the build before it: sent with the bundle report and push token. */
  synchronized Map<String, Object> app() {
    return new LinkedHashMap<>(app);
  }

  boolean hasPending() {
    return pending;
  }

  /** The queue, oldest first: what the next send carries. */
  synchronized List<Object> queued() {
    try {
      return list(decode(preferences.getString(QUEUE, "[]")));
    } catch (Exception unreadable) {
      return new ArrayList<>();
    }
  }

  /** The first {@code count} queued exits reached the daemon; new ones may have joined since. */
  synchronized void sent(int count) {
    List<Object> queue = queued();
    queue = queue.subList(Math.min(count, queue.size()), queue.size());
    preferences.edit().putString(QUEUE, json(queue)).apply();
    pending = !queue.isEmpty();
  }

  private synchronized void recordRun() {
    List<Object> runs = runs();
    Map<String, Object> last = runs.isEmpty() ? map() : obj(runs.get(runs.size() - 1));
    long now = System.currentTimeMillis();
    long started = now - (android.os.SystemClock.elapsedRealtime() - android.os.Process.getStartElapsedRealtime());
    runs.add(map("t", started, "version", BuildConfig.VERSION_NAME, "commit", BuildConfig.GIT_COMMIT));
    if (runs.size() > MAX_RUNS)
      runs = new ArrayList<>(runs.subList(runs.size() - MAX_RUNS, runs.size()));
    preferences.edit().putString(RUNS, json(runs)).apply();
    app = map("app_version", BuildConfig.VERSION_NAME, "app_commit", BuildConfig.GIT_COMMIT,
        "previous_app_version", s(last, "version"), "previous_app_commit", s(last, "commit"));
  }

  private List<Object> runs() {
    try {
      return new ArrayList<>(list(decode(preferences.getString(RUNS, "[]"))));
    } catch (Exception unreadable) {
      return new ArrayList<>();
    }
  }

  private void collect(Context context) {
    try {
      ActivityManager manager = context.getSystemService(ActivityManager.class);
      List<ApplicationExitInfo> exits =
          manager.getHistoricalProcessExitReasons(context.getPackageName(), 0, HISTORY);
      // A first run has no last report: the platform keeps weeks of history, and only the
      // recent part says anything about the build now installed.
      long since = preferences.getLong(LAST_REPORTED, System.currentTimeMillis() - FIRST_RUN_WINDOW_MS);
      List<ApplicationExitInfo> fresh = new ArrayList<>();
      for (ApplicationExitInfo info : exits)
        if (info.getTimestamp() > since)
          fresh.add(info);
      if (fresh.isEmpty())
        return;
      fresh.sort(Comparator.comparingLong(ApplicationExitInfo::getTimestamp));
      List<Object> runs = runs();
      List<Object> added = new ArrayList<>();
      long newest = since;
      for (ApplicationExitInfo info : fresh) {
        added.add(describe(info, runs));
        newest = Math.max(newest, info.getTimestamp());
      }
      synchronized (this) {
        List<Object> queue = queued();
        queue.addAll(added);
        if (queue.size() > MAX_QUEUE)
          queue = new ArrayList<>(queue.subList(queue.size() - MAX_QUEUE, queue.size()));
        // One write: an exit is either queued and marked reported, or neither.
        preferences.edit().putString(QUEUE, json(queue)).putLong(LAST_REPORTED, newest).apply();
        pending = true;
      }
    } catch (RuntimeException problem) {
      HostLog.e("ExitReporter", "exit reasons: " + problem);
    }
  }

  private static Map<String, Object> describe(ApplicationExitInfo info, List<Object> runs) {
    int reason = info.getReason();
    long at = info.getTimestamp();
    Map<String, Object> run = map();
    for (Object candidate : runs)
      if (num(obj(candidate).get("t"), Long.MAX_VALUE) <= at)
        run = obj(candidate);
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
    return map("id", info.getPid() + "@" + at, "reason", reasonName(reason),
        "timestamp", formatTime(at), "description", HostLog.redact(str(info.getDescription())),
        "importance", importanceName(info.getImportance()), "status", info.getStatus(),
        "pss_kb", info.getPss(), "rss_kb", info.getRss(), "process", str(info.getProcessName()),
        "app_version", s(run, "version"), "app_commit", s(run, "commit"),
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
