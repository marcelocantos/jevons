// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import java.util.*;
import org.json.JSONObject;
import org.junit.Test;

/**
 * An agent's secret prompt answered from this host: the values go only into the body posted to
 * the service, and nothing the module is told carries one.
 */
public class SecretAnswerTest {
  private static final String MARKER = "SYNTHETIC-pass-7f3a9c21";

  private static SecretAnswer.Ask ask(boolean decline) {
    return new SecretAnswer.Ask(map("thread_id", "th", "item_id", "it", "decline", decline, "fields",
        List.of(map("name", "ssid", "field", "secrets.field.th/it.1"),
            map("name", "passphrase", "field", "secrets.field.th/it.2"))));
  }

  private static final Map<String, CharSequence> TYPED =
      Map.of("secrets.field.th/it.1", "Lab Home", "secrets.field.th/it.2", MARKER);

  @Test
  public void theValuesGoIntoTheBodyByFieldName() throws Exception {
    byte[] body = SecretAnswer.body(ask(false), TYPED::get);
    JSONObject got = new JSONObject(new String(body, StandardCharsets.UTF_8));
    assertEquals("th", got.getString("thread_id"));
    assertEquals("it", got.getString("item_id"));
    assertEquals(MARKER, got.getJSONObject("values").getString("passphrase"));
    assertEquals("Lab Home", got.getJSONObject("values").getString("ssid"));
    assertFalse(got.has("decline"));
  }

  @Test
  public void aDeclineReadsNoField() {
    byte[] body = SecretAnswer.body(ask(true), id -> {
      throw new AssertionError("a decline read " + id);
    });
    String text = new String(body, StandardCharsets.UTF_8);
    assertTrue(text.contains("\"decline\":true"));
    assertFalse(text.contains("values"));
  }

  @Test
  public void anEmptyOrMissingFieldSendsNothing() {
    assertNull(SecretAnswer.body(ask(false), id -> id.endsWith(".2") ? "   " : "Lab Home"));
    assertNull(SecretAnswer.body(ask(false), id -> id.endsWith(".2") ? null : "Lab Home"));
  }

  @Test
  public void onlySecretFieldIdsAreRead() {
    SecretAnswer.Ask a = new SecretAnswer.Ask(map("thread_id", "th", "item_id", "it", "fields",
        List.of(map("name", "draft", "field", "chat.draft"))));
    assertTrue("a field id outside the card's is dropped", a.fields.isEmpty());
    assertNotNull(a.problem());
  }

  @Test
  public void theModuleIsToldAStatusOrWordsAndNeverAValue() {
    List<CharSequence> sent = List.of("Lab Home", MARKER);
    assertEquals(map("status", "saved"), SecretAnswer.outcome(200, "{\"status\":\"saved\"}", ask(false), sent));
    assertEquals(map("problem", "Fill in every field."),
        SecretAnswer.outcome(400, "{\"problem\":\"Fill in every field.\"}", ask(false), sent));
    // A reply that repeats a value is not passed on.
    Map<String, Object> echoed = SecretAnswer.outcome(502, "{\"problem\":\"Refused " + MARKER + "\"}", ask(false), sent);
    assertFalse(String.valueOf(echoed).contains(MARKER));
    Map<String, Object> smuggled = SecretAnswer.outcome(200, "{\"status\":\"saved\",\"values\":{\"p\":\"" + MARKER + "\"}}", ask(false), sent);
    assertEquals(map("status", "saved"), smuggled);
    assertEquals("This request is no longer waiting.", s(SecretAnswer.outcome(410, "", ask(false), sent), "problem"));
    assertFalse(String.valueOf(SecretAnswer.outcome(500, "<html>" + MARKER, ask(false), sent)).contains(MARKER));
  }

  @Test
  public void anAgentsLinkOpensOnlyOverHttpsToAPlainHost() {
    for (String ok : List.of("https://example.com", "https://example.com:8443/a_b?q={x}#f",
             "https://example.com/u@v"))
      assertTrue(ok, SecretAnswer.safeLink(ok));
    for (String no : List.of("http://example.com", "https://", "https:///path", "https://:443/",
             "https://bank.example@evil.example/", "https://bank.example\\@evil.example",
             "https://exa mple.com", "intent://example.com", "file:///sdcard/x", "HTTPS:example"))
      assertFalse(no, SecretAnswer.safeLink(no));
  }

  @Test
  public void blankReadsInPlace() {
    assertTrue(SecretAnswer.blank(""));
    assertTrue(SecretAnswer.blank(" \t"));
    assertFalse(SecretAnswer.blank(" x "));
  }
}
