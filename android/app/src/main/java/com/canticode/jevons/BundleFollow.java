// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.CharBuffer;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import static com.canticode.jevons.Values.*;

import java.util.Map;
import java.util.TreeMap;

/**
 * Which bundle a pad should be running, decided from the facts each time they
 * change. A download in flight is not a reason to ignore a newer publish.
 * A hold exists only while audio is streaming or a pairing request is in
 * flight, and only until that thing's own limit. A draft is not a hold.
 *
 * <p>Plain Java, so the rule is tested off the device.
 */
final class BundleFollow {
  /** The longest one dictation may run (service maxDictationSeconds). Speech of a reply is shorter. */
  static final long AUDIO_HOLD_MS = 300_000;
  /** Android's HTTP call timeout. A pairing request cannot outlive it. */
  static final long PAIR_HOLD_MS = 120_000;

  /** A VM only accepts this type. Neither an envelope nor a cache filename proves its identity. */
  static final class Verified {
    final String hash;
    final Map<String, Object> modules;
    private Verified(String hash, Map<String, Object> source) {
      this.hash = hash;
      Map<String, Object> verified = new TreeMap<>(source);
      verified.put("bundle_hash", "return " + quote(hash));
      modules = java.util.Collections.unmodifiableMap(verified);
    }
    String encoded() {
      return Values.json(map("entry", "jevons", "hash", hash, "modules", modules));
    }
  }

  static final int MAX_BYTES = 4 << 20;

  static byte[] read(InputStream in, int limit) throws IOException {
    java.io.ByteArrayOutputStream data = new java.io.ByteArrayOutputStream();
    byte[] buf = new byte[64 * 1024];
    for (int n; (n = in.read(buf)) != -1;) {
      if (data.size() + n > limit)
        throw new IOException("bundle exceeds byte limit");
      data.write(buf, 0, n);
    }
    return data.toByteArray();
  }

  static String utf8(byte[] data) throws IOException {
    return StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(data)).toString();
  }

  // The wire format contains only objects with literal ASCII keys and string
  // values. Check keys before Android's JSONTokener can collapse duplicates.
  static Map<String, Object> decodeObject(byte[] data) throws Exception {
    String raw = utf8(data);
    var keys = new java.util.ArrayDeque<java.util.Set<String>>();
    for (int i = 0; i < raw.length(); i++) {
      char c = raw.charAt(i);
      if (c == '{' && keys.size() < 2) {
        keys.push(new java.util.HashSet<>());
      } else if (c == '}' && !keys.isEmpty()) {
        keys.pop();
      } else if (c == '"') {
        int begin = ++i;
        while (i < raw.length() && raw.charAt(i) != '"') {
          if (raw.charAt(i) == '\\') i++;
          i++;
        }
        int next = i + 1;
        while (next < raw.length() && Character.isWhitespace(raw.charAt(next))) next++;
        if (next < raw.length() && raw.charAt(next) == ':') {
          String name = raw.substring(begin, i);
          if (!name.matches("[a-z0-9_]+") || keys.isEmpty() || !keys.peek().add(name))
            throw new IOException("invalid or duplicate key");
        }
      } else if (c != ':' && c != ',' && !Character.isWhitespace(c)) {
        throw new IOException("unexpected bundle structure");
      }
    }
    return obj(Values.decode(raw));
  }

  static Verified load(String hash, InputStream input) throws Exception {
    return verify(hash, decodeObject(read(input, MAX_BYTES)));
  }

  static Verified verify(String expected, Map<String, Object> body) {
    if (!validHash(expected) || !expected.equals(body.get("hash")) || !"jevons".equals(body.get("entry")))
      return null;
    Map<String, Object> sources = obj(body.get("modules"));
    if (!(sources.get("jevons") instanceof String))
      return null;
    for (Object source : sources.values())
      if (!(source instanceof String))
        return null;
    return expected.equals(digest(sources)) ? new Verified(expected, sources) : null;
  }

  static boolean validHash(String hash) {
    return hash != null && hash.matches("[0-9a-f]{64}");
  }

  /** One continuous operation has one ceiling, even across a handoff between reasons. */
  static final class Hold {
    String reason = "";
    long until, wallUntil;
    void observe(String operation, long began, long wallOffset) {
      if (!"audio".equals(operation) && !"pairing".equals(operation)) {
        reason = "";
        until = wallUntil = 0;
        return;
      }
      long end = began + ("audio".equals(operation) ? AUDIO_HOLD_MS : PAIR_HOLD_MS);
      if (until == 0 || end < until) {
        until = end;
        wallUntil = end + wallOffset;
      }
      reason = operation;
    }
  }

  record Fact(String hash, String kind, String reason, String stage, String module, String error,
              long servedAt, long until, int count) {
    String json() {
      return "{\"count\":" + count + ",\"error\":" + quote(error) + ",\"kind\":" + quote(kind) + ",\"module\":" + quote(module)
          + ",\"reason\":" + quote(reason) + ",\"stage\":" + quote(stage)
          + ",\"served_at\":" + servedAt + ",\"until\":" + until + "}";
    }
  }

  /** Remember only writes that reached SQLite, including an already identical row. */
  static final class Records {
    interface Store { boolean replace(String key, String value); }
    Fact written;
    private String running;
    private Fact previousFailure;

    // A startup limit describes an attempt. Only a reproducible failure
    // of the same publication is a verdict on the verified code.
    Fact failure(Verified candidate, long at, String stage, String message) {
      Fact prior = previousFailure;
      previousFailure = null;
      if (stage.isEmpty() || stage.equals("save") || message.isEmpty()) return null;
      if (timedOut(message)) {
        int count = prior != null && prior.kind.equals("timeout") && prior.hash.equals(candidate.hash)
            && prior.servedAt == at ? prior.count : 0;
        return previousFailure = new Fact(candidate.hash,"timeout","",stage,"","",at,0,
            count == Integer.MAX_VALUE ? count : count + 1);
      }
      String module = moduleIn(message);
      if (module.isEmpty() || module.length() > 128) module = "jevons";
      byte[] bytes = message.substring(0, Math.min(message.length(), 4096)).getBytes(StandardCharsets.UTF_8);
      int length = Math.min(bytes.length, 4096);
      while (length < bytes.length && (bytes[length] & 0xc0) == 0x80) length--;
      String excerpt = new String(bytes, 0, length, StandardCharsets.UTF_8);
      previousFailure = new Fact(candidate.hash,"refused","",stage,module,excerpt,at,0,0);
      return previousFailure.equals(prior) ? previousFailure : null;
    }

    void accepted(Verified bundle, long now) {
      previousFailure = null;
      written = null;
      running = Values.json(map("hash", bundle.hash, "loaded_at", now));
    }

    boolean reported() { return running == null; }

    void report(Store store) {
      if (running != null) {
        store.replace("running_bundle", running);
        running = null;
      }
    }

    void record(Fact fact, Store store) {
      store.replace("bundle_gap/" + fact.hash(), fact.json());
      written = fact;
    }
  }

  /**
   * How long after try number {@code count} of a start that ran out of time the next one is due:
   * a second, doubling, to five minutes. Every try compiles the whole interface on the main
   * thread, so one a second (as it was) froze a pad in use and drained one that was not, and never
   * stopped. The wait is skipped when the owner opens the pad: that try is the likeliest to pass.
   */
  static final long RETRY_FIRST_MS = 1000, RETRY_MAX_MS = 300_000;
  static long retryDelay(int count) {
    int doublings = Math.max(0, Math.min(count - 1, 30));
    return Math.min(RETRY_MAX_MS, RETRY_FIRST_MS << doublings);
  }

  static boolean timedOut(String message) {
    return message.contains("execution time limit");
  }

  enum Action { NONE, FETCH, LOAD }
  record Decision(Action action, Fact fact) {}

  static Decision decide(String served, long at, String running, String fetching, Verified candidate,
                         Hold hold, long now, Fact written) {
    if (served.isEmpty() || served.equals(running))
      return new Decision(Action.NONE, null);
    if (written != null && written.hash.equals(served) && written.servedAt == at && written.kind.equals("refused"))
      return new Decision(Action.NONE, null);
    if (hold.until > now) {
      Fact fact = new Fact(served, "held", hold.reason, "", "", "", at, hold.wallUntil, 0);
      return new Decision(Action.NONE, fact.equals(written) ? null : fact);
    }
    if (candidate != null && served.equals(candidate.hash))
      return new Decision(Action.LOAD, null);
    return new Decision(served.equals(fetching) ? Action.NONE : Action.FETCH, null);
  }

  // Shared by the writer and the SQLite behaviour test. A no-op must not dirty sqlpipe.
  static final String CLEAR_GAPS =
      "DELETE FROM pad_state WHERE pad_id=? AND key GLOB 'bundle_gap/*' AND key<>?";
  static final String REPLACE = """
      INSERT INTO pad_state (pad_id, key, value, at) VALUES (?, ?, ?, ?)
      ON CONFLICT(pad_id, key) DO UPDATE SET value = excluded.value, at = excluded.at
      WHERE pad_state.value IS NOT excluded.value
      """;

  /** SHA-256 of the module manifest, Go's encoding/json, bundle_hash excluded. */
  static String digest(Map<String, ?> modules) {
    TreeMap<String, String> clean = new TreeMap<>();
    if (modules != null) {
      for (Map.Entry<String, ?> e : modules.entrySet()) {
        if (!e.getKey().matches("[a-z0-9_]+") || !(e.getValue() instanceof String)) return "";
        if (!"bundle_hash".equals(e.getKey()))
          clean.put(e.getKey(), e.getValue().toString());
      }
    }
    try {
      MessageDigest digest = MessageDigest.getInstance("SHA-256");
      digest.update(StandardCharsets.UTF_8.newEncoder().encode(CharBuffer.wrap(canonical(clean))));
      byte[] sum = digest.digest();
      StringBuilder hex = new StringBuilder(sum.length * 2);
      for (byte b : sum)
        hex.append(String.format("%02x", b));
      return hex.toString();
    } catch (Exception e) {
      return "";
    }
  }

  static String canonical(TreeMap<String, String> modules) {
    StringBuilder out = new StringBuilder("{");
    boolean first = true;
    for (Map.Entry<String, String> e : modules.entrySet()) {
      if (!first)
        out.append(',');
      first = false;
      out.append(quote(e.getKey())).append(':').append(quote(e.getValue()));
    }
    return out.append('}').toString();
  }

  static String quote(String s) {
    StringBuilder o = new StringBuilder(s.length() + 2);
    o.append('"');
    for (int i = 0; i < s.length(); i++) {
      char c = s.charAt(i);
      switch (c) {
        case '"' -> o.append("\\\"");
        case '\\' -> o.append("\\\\");
        case '\b' -> o.append("\\b");
        case '\f' -> o.append("\\f");
        case '\n' -> o.append("\\n");
        case '\r' -> o.append("\\r");
        case '\t' -> o.append("\\t");
        case '&' -> o.append("\\u0026");
        case '<' -> o.append("\\u003c");
        case '>' -> o.append("\\u003e");
        default -> {
          if (c < 0x20 || c == 0x2028 || c == 0x2029)
            o.append(String.format("\\u%04x", (int) c));
          else
            o.append(c);
        }
      }
    }
    return o.append('"').toString();
  }

  /** A Luau error starts "module:line: …". A wrapper in front of it is not the module. */
  static String moduleIn(String message) {
    if (message == null)
      return "";
    int colon = message.indexOf(':');
    if (colon <= 0)
      return "";
    String name = message.substring(0, colon);
    for (int i = 0; i < name.length(); i++) {
      char c = name.charAt(i);
      if (!((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'))
        return "";
    }
    return name;
  }
}
