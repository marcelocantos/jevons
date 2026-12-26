// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import java.util.Map;
import org.json.JSONObject;
import org.junit.Test;

/** A pairing code and the token it is traded for stay in the host. The values are synthetic. */
public class PairingTest {
  private static final String CODE = "SYNTH-CODE", TOKEN = "SYNTHETIC-token-7f3a9c21";

  private static Pairing.Outcome reply(int http, String body) {
    return Pairing.outcome(http, body, CODE);
  }

  @Test public void aLinksCodeIsTheHosts() {
    for (String url : new String[] {"jevons://pair?code=SYNTH-CODE", "JEVONS://PAIR?code=SYNTH-CODE", "jevons://pair/?a=1&code=SYNTH%2DCODE#x"}) {
      assertTrue(url, Pairing.link(url));
      assertEquals(url, CODE, Pairing.linkCode(url));
    }
    for (String url : new String[] {null, "", "jevons://pairs?code=x", "jevons://open?code=x", "jevons-env://pair?code=x", "https://pair?code=x"})
      assertFalse(String.valueOf(url), Pairing.link(url));
    for (String url : new String[] {"jevons://pair", "jevons://pair?", "jevons://pair?daemon=https://evil.example", "jevons://pair?code=%zz",
             "jevons://pair?code=" + "x".repeat(65), "jevons://pair?code=a%0ab", "jevons://pair#?code=x"})
      assertEquals(url, "", Pairing.linkCode(url));
  }

  @Test public void eachWaysCodeLastsAsLongAsItCanBeUsed() {
    Pairing p = new Pairing();
    assertTrue(p.keep(Pairing.DELIVERED, " " + CODE + " "));
    assertEquals("blanked in every log line while it is held", -1, HostLog.redact("code " + CODE).indexOf(CODE));
    assertEquals(CODE, p.code(Pairing.DELIVERED, null));
    assertEquals("tried once", "", p.code(Pairing.DELIVERED, null));
    p.ended(Pairing.DELIVERED, CODE, reply(200, "{}"));

    assertTrue(p.keep(Pairing.LINK, CODE));
    p.ended(Pairing.LINK, CODE, Pairing.unreachable());
    assertEquals("another tap can try it", CODE, p.code(Pairing.LINK, null));
    p.ended(Pairing.LINK, CODE, reply(410, ""));
    assertEquals("the service has judged it", "", p.code(Pairing.LINK, null));
    assertTrue(p.keep(Pairing.LINK, CODE));
    assertFalse(p.keep(Pairing.LINK, ""));
    assertEquals("an empty link replaces the last", "", p.code(Pairing.LINK, null));

    assertEquals(CODE, p.code(Pairing.TYPED, " " + CODE + "\n"));
    assertEquals("", p.code(Pairing.TYPED, null));
    assertEquals("", p.code(Pairing.TAILNET, CODE));
    assertEquals("", p.code("chat.draft", CODE));
    p.keep(Pairing.DELIVERED, CODE);
    p.drop(Pairing.DELIVERED);
    assertEquals("", p.code(Pairing.DELIVERED, null));
    assertEquals("released with the last of them", "code " + CODE, HostLog.redact("code " + CODE));
  }

  @Test public void theBodyNamesTheCodeOnlyWhenThereIsOne() throws Exception {
    JSONObject with = new JSONObject(new String(Pairing.body(CODE, "p", "Fold"), StandardCharsets.UTF_8));
    assertEquals(CODE, with.getString("code"));
    assertEquals("p", with.getString("pad"));
    assertEquals("Fold", with.getString("name"));
    assertFalse(new JSONObject(new String(Pairing.body("", "p", "Fold"), StandardCharsets.UTF_8)).has("code"));
  }

  @Test public void luauHearsNoCredential() {
    Pairing.Outcome paired = reply(200, "{\"token\":\"" + TOKEN + "\",\"bundle_hash\":\"h\",\"device\":{\"id\":\"d1\",\"name\":\"Synth\",\"secret\":\"" + TOKEN + "\"}}");
    assertTrue(paired.paired());
    assertEquals(TOKEN, paired.token);
    assertEquals("h", paired.bundleHash);
    assertEquals(map("status", "paired", "device", map("id", "d1", "name", "Synth")), paired.told());
    for (Pairing.Outcome o : new Pairing.Outcome[] {paired, reply(403, "{\"problem\":\"code SYNTH-CODE is spent\"}"),
             reply(200, "{\"token\":\"" + TOKEN + "\"}"), reply(400, "{\"token\":\"" + TOKEN + "\",\"problem\":\"" + TOKEN + "\"}"),
             reply(500, "<html>" + TOKEN), Pairing.unreachable(), Pairing.refused("There is no pairing code to use.")}) {
      Map<String, Object> told = o.told();
      assertFalse(told.toString().contains(TOKEN) || told.toString().contains(CODE));
      assertFalse(o.toString().contains(TOKEN));
    }
    assertEquals("Too many tries.", reply(429, "{\"problem\":\"Too many tries.\"}").told().get("reason"));
    assertEquals("a success with no token is a failure", 502, reply(200, "{}").told().get("http"));
    assertEquals(0, Pairing.unreachable().told().get("http"));
  }
}
