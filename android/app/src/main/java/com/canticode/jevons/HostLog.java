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
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.json.JSONObject;

/**
 * The one logger. Every line the app chooses to emit, native or from a module's
 * host.log, goes through here and nowhere else: it is written to logcat, and to the journal on
 * the device, before the call returns, and sent to the daemon whenever the pad is connected. The
 * gate refuses a direct android.util.Log, System.out or printStackTrace anywhere else in the app.
 *
 * <p>Nothing here may log about itself through itself: a send that fails is counted, and the count
 * travels with the next batch that gets through.
 */
final class HostLog {
  static final String DEBUG = "debug", INFO = "info", WARN = "warn", ERROR = "error",
                      FATAL = "fatal";
  static final String LOGCAT_TAG = "Jevons", REDACTED = "[redacted]";
  /** A value shorter than this is not treated as a secret: it would blank ordinary words. */
  static final int MIN_SECRET = 8;
  static final int BATCH_LINES = 400, MAX_STACK = 6000;
  static final long BATCH_BYTES = 512L * 1024;
  /** How a batch reaches the daemon: PadSession's request, with the pad token. */
  interface Sender {
    /** Commits to the local device pipe and returns the last imported sequence, or -1. */
    long send(Map<String, Object> body);
  }

  private static volatile LogJournal journal;
  private static final Set<String> secrets = ConcurrentHashMap.newKeySet();
  /** Secrets blanked only while somebody holds them, with how many do. */
  private static final Map<String, Integer> held = new ConcurrentHashMap<>();
  private static final ExecutorService shipper = Executors.newSingleThreadExecutor(r -> {
    Thread t = new Thread(r, "host-log");
    t.setDaemon(true);
    return t;
  });
  private static final AtomicBoolean shipping = new AtomicBoolean();
  private static volatile long failedSends;

  private HostLog() {}

  /** Once per process, before anything else logs (JevonsApp). */
  static synchronized void start(Context context) {
    if (journal != null)
      return;
    journal = new LogJournal(new File(context.getFilesDir(), "jevons-log"));
    Thread.UncaughtExceptionHandler previous = Thread.getDefaultUncaughtExceptionHandler();
    Thread.setDefaultUncaughtExceptionHandler((thread, problem) -> {
      // The last line of a process that is about to die: forced to storage.
      write(FATAL, "crash", "uncaught on " + thread.getName() + ": " + stack(problem), null, true);
      if (previous != null)
        previous.uncaughtException(thread, problem);
    });
  }
  /** For tests: a journal in a folder of their own. */
  static synchronized void use(LogJournal replacement) {
    journal = replacement;
  }

  static void d(String tag, String message) {
    // Per-sample detail: logcat only, so drawing is not taxed by a file write. Redacted all the
    // same: logcat is readable by anything with adb.
    Log.d(LOGCAT_TAG, redact(str(tag) + ": " + str(message)));
  }
  static void i(String tag, String message) {
    write(INFO, tag, message, null, false);
  }
  static void w(String tag, String message) {
    write(WARN, tag, message, null, false);
  }
  static void w(String tag, String message, Throwable problem) {
    write(WARN, tag, message + ": " + stack(problem), null, false);
  }
  static void e(String tag, String message) {
    write(ERROR, tag, message, null, false);
  }
  static void e(String tag, String message, Throwable problem) {
    write(ERROR, tag, message + ": " + stack(problem), null, false);
  }
  static void log(String level, String tag, String message, Map<String, Object> fields) {
    write(level, tag, message, fields, false);
  }

  /** host.log(...): a module's line, at level info with tag "module". */
  static void module(Object[] args) {
    StringBuilder text = new StringBuilder();
    for (Object a : args) {
      if (text.length() > 0)
        text.append(' ');
      text.append(a instanceof Map || a instanceof Collection ? json(redactValue(a)) : str(a));
    }
    write(INFO, "module", text.toString(), null, false);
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

  private static void write(
      String level, String tag, String message, Map<String, Object> fields, boolean sync) {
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
    LogJournal j = journal;
    if (j == null)
      return;
    StringBuilder body = new StringBuilder(text.length() + 96);
    body.append("\"t\":").append(System.currentTimeMillis())
        .append(",\"level\":").append(JSONObject.quote(level))
        .append(",\"tag\":").append(JSONObject.quote(tag))
        .append(",\"message\":").append(JSONObject.quote(text));
    if (fields != null && !fields.isEmpty())
      body.append(",\"fields\":").append(json(redactValue(fields)));
    j.append(body.toString(), sync || level.equals(ERROR));
  }

  static boolean shipping() {
    return shipping.get();
  }
  /** Whether there are lines the daemon has not taken. */
  static boolean pending() {
    LogJournal j = journal;
    return j != null && j.pending();
  }

  /**
   * Sends what the daemon has not taken, oldest first, a batch at a time, until there is none
   * left or a batch fails. Called whenever the pad finds itself connected; returns at once.
   */
  static void ship(String platform, Map<String, Object> app, Sender sender) {
    LogJournal j = journal;
    if (j == null || !j.pending() || !shipping.compareAndSet(false, true))
      return;
    shipper.execute(() -> {
      try {
        while (true) {
          List<String> lines = j.read(j.shipped(), BATCH_LINES, BATCH_BYTES);
          if (lines.isEmpty())
            return;
          List<Object> decoded = new ArrayList<>(lines.size());
          long lastSent = -1;
          for (String line : lines)
            try {
              decoded.add(decode(line));
              lastSent = LogJournal.seq(line);
            } catch (Exception malformed) {
              // A line that does not parse cannot be sent; the rest still are.
            }
          Map<String, Object> body = map("platform", platform, "journal", j.id(), "current", app,
              "dropped", j.dropped(), "dropped_before", j.droppedBefore(), "failed_sends",
              failedSends, "lines", decoded);
          long through = sender.send(body);
          if (through < 0) {
            failedSends++;
            return;
          }
          failedSends = 0;
          long before = j.shipped();
          long next = advance(before, through, lastSent, LogJournal.seq(lines.get(lines.size() - 1)));
          if (next <= before)
            return; // the daemon confirmed nothing new: try again on the next connection
          j.acked(next);
        }
      } catch (RuntimeException problem) {
        failedSends++;
        Log.e(LOGCAT_TAG, redact("host-log: " + problem));
      } finally {
        shipping.set(false);
      }
    });
  }

  /**
   * How far the journal may count as shipped after a batch: through what the daemon confirmed
   * (`through`), and never back. Lines the batch could not send because they do not parse are
   * passed over only once the daemon has confirmed every line of the batch that could be sent
   * (`lastSent`, -1 when none could); never past what the daemon has not confirmed.
   */
  static long advance(long shipped, long through, long lastSent, long batchLast) {
    long next = Math.max(shipped, through);
    if (through >= lastSent)
      next = Math.max(next, batchLast);
    return next;
  }

  /** host.logs({since?, limit?}): the journal's own lines, oldest first, for a module to read. */
  static List<Object> read(long after, int limit) {
    List<Object> result = new ArrayList<>();
    LogJournal j = journal;
    if (j == null)
      return result;
    for (String line : j.read(after, limit, Long.MAX_VALUE))
      try {
        result.add(decode(line));
      } catch (Exception malformed) {
        // Left out.
      }
    return result;
  }
}
