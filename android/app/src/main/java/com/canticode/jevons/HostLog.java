// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.util.Log;
import java.io.File;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * The one logger. Every line the app chooses to emit, native or from a module's
 * host.log, goes through here and nowhere else: it is written to logcat and into the device
 * database's {@code pad_log} (PadLog), where sqlpipe carries it to the daemon with the pad's other
 * facts. Nothing is staged on the device outside that database: there is no journal and no queue.
 * The gate refuses a direct android.util.Log, System.out or printStackTrace anywhere else in the app.
 *
 * <p>The database is opened by DeviceSync, a little after the process starts. Until it attaches,
 * lines wait here in memory (bounded: the oldest go first, and the count is written as a line when
 * the database opens), as on iOS. A process that dies in that window loses the waiting lines, and
 * the platform's own record of the death (ExitReporter) is what says how it ended; a Java crash
 * also leaves its exception head in the process-state summary the platform keeps with that record.
 *
 * <p>An error is committed before the call returns when it can be (off the main thread, within
 * {@link #ERROR_WAIT_MS}), and the last line of a process that is about to die is committed
 * within {@link #FATAL_WAIT_MS}; other lines go to the database's writer at once and are committed
 * in the next batch, a few milliseconds behind.
 *
 * <p>Nothing here may log about itself through itself: a line the database could not take is
 * counted, and the count is written as the next line.
 */
final class HostLog {
  static final String DEBUG = "debug", INFO = "info", WARN = "warn", ERROR = "error",
                      FATAL = "fatal";
  static final String LOGCAT_TAG = "Jevons", REDACTED = "[redacted]";
  /** A value shorter than this is not treated as a secret: it would blank ordinary words. */
  static final int MIN_SECRET = 8;
  static final int MAX_STACK = 6000;
  /** Lines held while no database is attached: the oldest go first. */
  static final int WAITING = 2000;
  static final long ERROR_WAIT_MS = 200, FATAL_WAIT_MS = 2000;

  /** Where rows go once the device database is open: DeviceSync's queue for its writer. */
  interface Sink {
    /**
     * Takes the row for the database's writer and waits up to {@code waitMs} for it to be committed.
     * False when it cannot take it (closed): the row waits here for the next sink.
     */
    boolean accept(PadLog.Row row, long waitMs);
    /** Waits up to {@code waitMs} for everything accepted so far to be committed. */
    void flush(long waitMs);
  }

  private static final Object gate = new Object();
  private static final ArrayDeque<PadLog.Row> waiting = new ArrayDeque<>();
  private static Sink sink;
  private static int turnedAway;
  private static final Set<String> secrets = ConcurrentHashMap.newKeySet();
  /** Secrets blanked only while somebody holds them, with how many do. */
  private static final Map<String, Integer> held = new ConcurrentHashMap<>();
  private static boolean started;

  private HostLog() {}

  /** Once per process, before anything else logs (JevonsApp). */
  static synchronized void start(Context context) {
    if (started)
      return;
    started = true;
    LegacyJournal.migrate(new File(context.getFilesDir(), LegacyJournal.FOLDER));
    Thread.UncaughtExceptionHandler previous = Thread.getDefaultUncaughtExceptionHandler();
    Thread.setDefaultUncaughtExceptionHandler((thread, problem) -> {
      // The platform keeps the head of the exception with its record of this process's death,
      // which is all there is when the database is not open yet.
      try {
        ExitReporter.crashed(problem);
        // The last line of a process that is about to die: committed before it goes.
        write(FATAL, "crash", "uncaught on " + thread.getName() + ": " + stack(problem), null);
      } finally {
        if (previous != null)
          previous.uncaughtException(thread, problem);
      }
    });
  }

  /** The device database is open: rows that waited go first, in order. Replaces an earlier sink. */
  static void attach(Sink to) {
    synchronized (gate) {
      sink = to;
      if (turnedAway > 0) {
        to.accept(row(WARN, "HostLog", turnedAway + " lines were dropped before the device database opened", null), 0);
        turnedAway = 0;
      }
      for (PadLog.Row row; (row = waiting.poll()) != null;)
        to.accept(row, 0);
    }
  }
  /** This sink is closing: lines wait for the next. */
  static void detach(Sink from) {
    synchronized (gate) {
      if (sink == from)
        sink = null;
    }
  }
  /** For tests: no sink, nothing waiting. */
  static void reset() {
    synchronized (gate) {
      sink = null;
      waiting.clear();
      turnedAway = 0;
    }
  }
  /** Rows nobody has taken yet (for tests and the lab). */
  static int waitingRows() {
    synchronized (gate) {
      return waiting.size();
    }
  }

  /** A row for the database that has not been through the redaction pass (a module's, a migrated line). */
  static void submit(PadLog.Row row) {
    Sink to;
    synchronized (gate) {
      to = sink;
      if (to == null) {
        hold(row);
        return;
      }
    }
    if (!to.accept(row, 0))
      synchronized (gate) {
        hold(row);
      }
  }
  private static void hold(PadLog.Row row) {
    waiting.add(row);
    if (waiting.size() > WAITING) {
      waiting.poll();
      turnedAway++;
    }
  }

  static void d(String tag, String message) {
    // Per-sample detail: logcat only, so drawing is not taxed by a file write. Redacted all the
    // same: logcat is readable by anything with adb.
    Log.d(LOGCAT_TAG, redact(str(tag) + ": " + str(message)));
  }
  static void i(String tag, String message) {
    write(INFO, tag, message, null);
  }
  static void w(String tag, String message) {
    write(WARN, tag, message, null);
  }
  static void w(String tag, String message, Throwable problem) {
    write(WARN, tag, message + ": " + stack(problem), null);
  }
  static void e(String tag, String message) {
    write(ERROR, tag, message, null);
  }
  static void e(String tag, String message, Throwable problem) {
    write(ERROR, tag, message + ": " + stack(problem), null);
  }
  static void log(String level, String tag, String message, Map<String, Object> fields) {
    write(level, tag, message, fields);
  }

  /** host.log(...): a module's line, at level info with tag "module". */
  static void module(Object[] args) {
    StringBuilder text = new StringBuilder();
    for (Object a : args) {
      if (text.length() > 0)
        text.append(' ');
      text.append(a instanceof Map || a instanceof Collection ? json(redactValue(a)) : str(a));
    }
    write(INFO, "module", text.toString(), null);
  }

  /**
   * A value that must never leave the device in a log line: the pad and daemon tokens and what a
   * module keeps in the keychain. Lines are searched for each before they are written.
   */
  static void secret(String value) {
    if (value != null && value.length() >= MIN_SECRET)
      secrets.add(value);
  }
  /** A secret this process has for a while: blanked until the matching release. */
  static void hold(String value) {
    if (value != null && value.length() >= MIN_SECRET)
      held.merge(value, 1, Integer::sum);
  }
  static void release(String value) {
    if (value != null)
      held.computeIfPresent(value, (kept, times) -> times > 1 ? times - 1 : null);
  }
  /**
   * A private path segment, from the daemon URL the pad was given: registered as a
   * secret, so it is blanked even where it appears outside a URL.
   */
  static void secretURL(String url) {
    if (url == null)
      return;
    Matcher m = URL_SEGMENT.matcher(url);
    if (m.find() && !PUBLIC_SEGMENTS.contains(m.group(2)))
      secret(m.group(2));
  }

  /** A pad device token wherever it is written (padauth.TokenPrefix). */
  private static final Pattern PAD_TOKEN = Pattern.compile("opd_[A-Za-z0-9_-]{16,}");
  /** An Authorization bearer credential written into text: the scheme stays. */
  private static final Pattern BEARER =
      Pattern.compile("(?i)\\b(bearer)\\s+[A-Za-z0-9._~+/=-]{8,}");
  /** An absolute URL's first path segment: may contain a secret. */
  private static final Pattern URL_SEGMENT =
      Pattern.compile("([A-Za-z][A-Za-z0-9+.-]*://[^/\\s\"'<>]+/+)([^/?#\\s\"'<>]+)");
  /** First path segments that are the daemon's own routes, not a secret. */
  static final Set<String> PUBLIC_SEGMENTS =
      new HashSet<>(Arrays.asList("v1", "pad", "pair", "mcp", "healthz", "debug"));
  /** Field names whose text value is a credential, whatever it looks like. */
  static final Set<String> SECRET_FIELDS = new HashSet<>(Arrays.asList("token", "pad_token",
      "daemon_token", "authorization", "password", "secret", "pairing_code"));

  /**
   * The one redaction pass: registered secrets, pad tokens, bearer credentials and the
   * secret path segment of any URL. Every line, tag, field and crash text goes through it before
   * it is written anywhere, logcat included.
   */
  static String redact(String text) {
    if (text == null || text.isEmpty())
      return text == null ? "" : text;
    for (String secret : secrets)
      if (text.contains(secret))
        text = text.replace(secret, REDACTED);
    for (String secret : held.keySet())
      if (text.contains(secret))
        text = text.replace(secret, REDACTED);
    if (text.contains("opd_"))
      text = PAD_TOKEN.matcher(text).replaceAll("opd_" + REDACTED);
    text = BEARER.matcher(text).replaceAll("$1 " + REDACTED);
    if (text.contains("://")) {
      Matcher m = URL_SEGMENT.matcher(text);
      StringBuffer out = new StringBuffer();
      while (m.find()) {
        String keep = PUBLIC_SEGMENTS.contains(m.group(2)) || m.group(2).equals(REDACTED)
            ? m.group(0)
            : m.group(1) + REDACTED;
        m.appendReplacement(out, Matcher.quoteReplacement(keep));
      }
      m.appendTail(out);
      text = out.toString();
    }
    return text;
  }

  /** redact over a value: strings redacted, credential fields blanked, maps and lists walked. */
  static Object redactValue(Object value) {
    if (value instanceof String)
      return redact((String) value);
    if (value instanceof Map) {
      Map<String, Object> out = new LinkedHashMap<>();
      for (Map.Entry<?, ?> e : ((Map<?, ?>) value).entrySet()) {
        String key = redact(String.valueOf(e.getKey()));
        Object v = e.getValue();
        out.put(key,
            v instanceof String && SECRET_FIELDS.contains(key.toLowerCase(Locale.ROOT))
                    && !((String) v).isEmpty()
                ? REDACTED
                : redactValue(v));
      }
      return out;
    }
    if (value instanceof Collection) {
      List<Object> out = new ArrayList<>();
      for (Object v : (Collection<?>) value)
        out.add(redactValue(v));
      return out;
    }
    if (value instanceof Object[])
      return redactValue(Arrays.asList((Object[]) value));
    return value;
  }

  static String stack(Throwable problem) {
    if (problem == null)
      return "";
    StringWriter text = new StringWriter();
    problem.printStackTrace(new PrintWriter(text)); // host-log: into a string, not a stream
    String s = text.toString().trim();
    return s.length() > MAX_STACK ? s.substring(0, MAX_STACK) : s;
  }

  private static PadLog.Row row(String level, String tag, String message, Map<String, Object> fields) {
    long at = System.currentTimeMillis();
    return new PadLog.Row(PadLog.HOST, PadLog.hostLine(at, level, tag, message,
        fields == null || fields.isEmpty() ? null : json(redactValue(fields))), at);
  }

  private static void write(String level, String tag, String message, Map<String, Object> fields) {
    String text = redact(str(message));
    tag = redact(str(tag));
    switch (level) {
      case WARN:
        Log.w(LOGCAT_TAG, tag + ": " + text);
        break;
      case ERROR:
      case FATAL:
        Log.e(LOGCAT_TAG, tag + ": " + text);
        break;
      default:
        Log.i(LOGCAT_TAG, tag + ": " + text);
    }
    PadLog.Row row = row(level, tag, text, fields);
    Sink to;
    synchronized (gate) {
      to = sink;
      if (to == null) {
        hold(row);
        return;
      }
    }
    long wait = level.equals(FATAL) ? FATAL_WAIT_MS : level.equals(ERROR) && !onMainThread() ? ERROR_WAIT_MS : 0;
    if (!to.accept(row, wait))
      synchronized (gate) {
        hold(row);
      }
  }

  private static boolean onMainThread() {
    android.os.Looper main = android.os.Looper.getMainLooper();
    return main != null && main.getThread() == Thread.currentThread();
  }

  /** Waits up to {@code waitMs} for what has been logged to be committed (the app is going to the background). */
  static void flush(long waitMs) {
    Sink to;
    synchronized (gate) {
      to = sink;
    }
    if (to != null)
      to.flush(waitMs);
  }
}
