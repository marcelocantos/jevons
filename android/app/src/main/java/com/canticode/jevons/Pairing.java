// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package com.canticode.jevons;

import static com.canticode.jevons.Values.map;
import static com.canticode.jevons.Values.obj;
import static com.canticode.jevons.Values.s;

import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.Map;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Pairing, kept from the pad's Luau (docs/design/secret-cards.md, "Pairing"). A pairing code and the
 * token it is traded for are this host's alone. Luau says when to pair and by which way
 * (host.pair({via}, cb, stored)) and hears only what came of it: {status = "paired", device} or
 * {status = "failed", http, reason}. It never holds, sees or passes a code or a token.
 *
 * <p>A code comes three ways, and each stays here: typed into the one secret_field this host reads
 * for it ({@link #FIELD}, a name the module cannot change), put in the app's launch by a device
 * tool on the owner's Mac, or carried by a jevons://pair link. Of the last two Luau is told only
 * that one came (app.on_pairing({via, filled = true})).
 *
 * <p>The parts that touch no view or socket are here, so the JVM tests can hold them to that.
 */
final class Pairing {
  /** The secret_field a typed code is read from, and no other. */
  static final String FIELD = "pairing.code";
  static final String CODE_PATH = "/v1/pad/pair", TAILNET_PATH = "/v1/pad/pair/tailnet";
  static final long CALL_MS = 30_000;
  static final int MAX_REPLY_BYTES = 16 << 10;
  private static final int MAX_CODE = 64, MAX_REASON = 200;

  /** How a code came, or that none is needed. */
  static final String TYPED = "field", DELIVERED = "delivered", LINK = "link", TAILNET = "tailnet";

  private String delivered = "", linked = "";

  /** Keeps a code that came by via; false, keeping nothing, when it is not one. */
  synchronized boolean keep(String via, String code) {
    code = tidy(code);
    drop(via);
    if (code.isEmpty())
      return false;
    HostLog.hold(code);
    if (via.equals(LINK))
      linked = code;
    else
      delivered = code;
    return true;
  }

  /** Forgets the code that came by via. */
  synchronized void drop(String via) {
    String old = via.equals(LINK) ? linked : delivered;
    if (!old.isEmpty())
      HostLog.release(old);
    if (via.equals(LINK))
      linked = "";
    else
      delivered = "";
  }

  /**
   * The code to redeem for via, or "" when there is none. A delivered code is taken: it is tried
   * once, and the tool delivers another. A link's stays for another tap until it is spent.
   */
  synchronized String code(String via, CharSequence typed) {
    switch (via) {
      case TYPED:
        return tidy(typed == null ? "" : typed.toString());
      case LINK:
        return linked;
      case DELIVERED: {
        String code = delivered;
        // Still blanked from the log while it is redeemed: released with the outcome (spent).
        delivered = "";
        return code;
      }
      default:
        return "";
    }
  }

  /** A redeeming of code has ended: a link's code is dropped once the service has judged it. */
  synchronized void ended(String via, String code, Outcome outcome) {
    if (via.equals(LINK) && linked.equals(code) && (outcome.paired() || outcome.http == 403 || outcome.http == 410))
      drop(LINK);
    if (via.equals(DELIVERED) && !code.isEmpty())
      HostLog.release(code);
  }

  /** A code without the spaces round it; "" when it is not a line of plain characters. */
  static String tidy(String code) {
    if (code == null)
      return "";
    code = code.strip();
    if (code.length() > MAX_CODE)
      return "";
    for (int i = 0; i < code.length(); i++)
      if (code.charAt(i) < ' ' || code.charAt(i) > '~')
        return "";
    return code;
  }

  /** Whether url is a pairing link: jevons://pair, whatever follows. */
  static boolean link(String url) {
    if (url == null)
      return false;
    String head = "jevons://pair";
    if (!url.toLowerCase(Locale.ROOT).startsWith(head))
      return false;
    return url.length() == head.length() || "/?#".indexOf(url.charAt(head.length())) >= 0;
  }

  /** The code a pairing link carries, or "". Its other fields are ignored: a link cannot say which service to pair with. */
  static String linkCode(String url) {
    int end = url.indexOf('#');
    if (end >= 0)
      url = url.substring(0, end);
    int query = url.indexOf('?');
    if (query < 0)
      return "";
    String found = "";
    for (String field : url.substring(query + 1).split("&")) {
      int eq = field.indexOf('=');
      if (eq > 0 && field.substring(0, eq).equals("code"))
        try {
          found = URLDecoder.decode(field.substring(eq + 1), StandardCharsets.UTF_8);
        } catch (IllegalArgumentException malformed) {
          found = "";
        }
    }
    return tidy(found);
  }

  /** The body to post. With no code (tailnet) the service knows the device by its node. */
  static byte[] body(String code, String pad, String name) {
    JSONObject out = new JSONObject();
    try {
      if (!code.isEmpty())
        out.put("code", code);
      out.put("pad", pad).put("name", name);
    } catch (JSONException impossible) {
      throw new IllegalStateException("pairing body");
    }
    return out.toString().getBytes(StandardCharsets.UTF_8);
  }

  /** What the service answered. The token leaves this object only for the Keystore. */
  static final class Outcome {
    final int http;
    final String token, bundleHash;
    private final String id, name, reason;

    private Outcome(int http, String token, String bundleHash, String id, String name, String reason) {
      this.http = http;
      this.token = token;
      this.bundleHash = bundleHash;
      this.id = id;
      this.name = name;
      this.reason = reason;
    }

    boolean paired() {
      return !token.isEmpty();
    }

    /** What Luau hears. */
    Map<String, Object> told() {
      return paired() ? map("status", "paired", "device", map("id", id, "name", name))
          : map("status", "failed", "http", http, "reason", reason);
    }

    /** Never the token. */
    @Override public String toString() {
      return "Pairing[" + (paired() ? "paired" : "failed " + http) + "]";
    }
  }

  /** No code to redeem, or nothing to redeem it with: said without asking the service. */
  static Outcome refused(String reason) {
    return new Outcome(400, "", "", "", "", reason);
  }

  static Outcome unreachable() {
    return new Outcome(0, "", "", "", "", "");
  }

  /** Reads the service's answer. code is what was sent: words that hold it are not repeated. */
  static Outcome outcome(int http, String raw, String code) {
    Map<String, Object> got;
    try {
      got = obj(Values.decode(raw));
    } catch (Exception notJson) {
      got = map();
    }
    String token = s(got, "token");
    Map<String, Object> device = obj(got.get("device"));
    if (http / 100 == 2 && !token.isEmpty() && !device.isEmpty())
      return new Outcome(http, token, s(got, "bundle_hash"), s(device, "id"), s(device, "name"), "");
    if (http / 100 == 2)
      return new Outcome(502, "", "", "", "", "");
    String said = s(got, "problem").strip();
    boolean repeats = !code.isEmpty() && said.contains(code) || !token.isEmpty();
    return new Outcome(http, "", "", "", "", repeats || said.length() > MAX_REASON ? "" : HostLog.redact(said));
  }
}
