// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package com.canticode.jevons;

import static com.canticode.jevons.Values.list;
import static com.canticode.jevons.Values.map;
import static com.canticode.jevons.Values.obj;
import static com.canticode.jevons.Values.s;

import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.json.JSONObject;

/**
 * An agent's secret prompt, answered from this host (docs/design/secret-cards.md). The pad's
 * Luau draws the card from the service's secret_card row; each input is a secret_field, whose
 * text this host keeps in its own view and never gives to Luau (PadViews says only whether one
 * is filled, and host.field refuses one). host.secret_answer(ask, cb) names the card and which
 * field holds which value; the host reads its fields, posts the values to the service at
 * POST /v1/secrets/answer over the authenticated pad session (the service passes them straight
 * to T3), clears the fields once the service has them, and answers cb with {status} or
 * {problem}, never with a value. Nothing here logs, stores or echoes them.
 *
 * <p>The parts that touch no view are here, so the JVM tests can hold them to that.
 */
final class SecretAnswer {
  static final String PATH = "/v1/secrets/answer";
  /** The longest the service may take: it answers T3 before it answers here. */
  static final long CALL_MS = 25_000;
  /** The most an answer from the service may be: a status or a sentence. */
  static final int MAX_REPLY_BYTES = 4 << 10;

  private SecretAnswer() {}

  /** Reads a secret field's text: the host's view, by the id Luau gave it. Null when none. */
  interface Fields {
    CharSequence text(String id);
  }

  /** What host.secret_answer asked for: the card, and a decline or its fields by name. */
  static final class Ask {
    final String thread, item;
    final boolean decline;
    /** Field name to the id of the secret_field that holds its value, in the card's order. */
    final Map<String, String> fields = new LinkedHashMap<>();

    Ask(Map<String, Object> raw) {
      thread = s(raw, "thread_id");
      item = s(raw, "item_id");
      decline = Boolean.TRUE.equals(raw.get("decline"));
      for (Object f : list(raw.get("fields"))) {
        Map<String, Object> field = obj(f);
        if (!s(field, "name").isEmpty() && s(field, "field").startsWith("secrets.field."))
          fields.put(s(field, "name"), s(field, "field"));
      }
    }

    /** Why it cannot be sent as asked, in the owner's words; null when it can. */
    String problem() {
      if (thread.isEmpty() || item.isEmpty())
        return "This request could not be read. Answer it in T3 Code.";
      if (!decline && fields.isEmpty())
        return "This request has no fields to send.";
      return null;
    }
  }

  /**
   * The body to post: {thread_id, item_id, decline} or {thread_id, item_id, values}. A field
   * that is not on screen or is empty makes it null: the owner is asked to fill it in.
   */
  static byte[] body(Ask ask, Fields fields) {
    JSONObject out = new JSONObject();
    try {
      out.put("thread_id", ask.thread).put("item_id", ask.item);
      if (ask.decline) {
        out.put("decline", true);
      } else {
        JSONObject values = new JSONObject();
        for (Map.Entry<String, String> e : ask.fields.entrySet()) {
          CharSequence text = fields.text(e.getValue());
          if (text == null || blank(text))
            return null;
          values.put(e.getKey(), text.toString());
        }
        out.put("values", values);
      }
    } catch (org.json.JSONException impossible) {
      return null;
    }
    return out.toString().getBytes(StandardCharsets.UTF_8);
  }

  /** Whether text is empty or only spaces, read in place: no copy of it is made. */
  static boolean blank(CharSequence text) {
    for (int i = 0; i < text.length(); i++)
      if (!Character.isWhitespace(text.charAt(i)))
        return false;
    return true;
  }

  /**
   * What cb is told of the service's reply: {status} when it took the answer, otherwise
   * {problem} in the service's words or this host's. The reply is the service's; it is
   * checked for each value all the same, and one that holds one is not repeated.
   */
  static Map<String, Object> outcome(int code, String reply, Ask ask, List<CharSequence> sent) {
    Map<String, Object> got;
    try {
      got = Values.obj(Values.decode(reply));
    } catch (Exception unreadable) {
      got = map();
    }
    String status = s(got, "status");
    if (code == 200 && (status.equals("saved") || status.equals("declined")))
      return map("status", status);
    String problem = s(got, "problem");
    for (CharSequence value : sent)
      if (value.length() > 0 && problem.contains(value))
        problem = "";
    if (!problem.isEmpty())
      return map("problem", problem);
    return map("problem", code == 401 ? "This device is no longer paired."
        : code == 403 ? "Chat is off for this device."
        : code == 410 ? "This request is no longer waiting."
        : "It may not have been sent. Try again.");
  }

  /**
   * Whether an address an agent gave may be opened: https, with a host, and no userinfo to
   * dress one host up as another. A backslash or a space is refused too, since browsers do
   * not agree on where the host then ends.
   */
  static boolean safeLink(String url) {
    if (!url.startsWith("https://"))
      return false;
    for (int i = 0; i < url.length(); i++) {
      char c = url.charAt(i);
      if (c <= ' ' || c == '\\' || c == 0x7f)
        return false;
    }
    int end = 8;
    while (end < url.length() && "/?#".indexOf(url.charAt(end)) < 0)
      end++;
    String authority = url.substring(8, end);
    return !authority.isEmpty() && authority.indexOf('@') < 0 && !authority.startsWith(":");
  }
}
