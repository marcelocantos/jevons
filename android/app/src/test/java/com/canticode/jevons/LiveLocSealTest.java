// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HexFormat;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

/** Held to relay/vectors.json, as Go and the page are. */
public class LiveLocSealTest {
  static Path vectors() {
    Path here = Path.of("").toAbsolutePath();
    for (Path p = here; p != null; p = p.getParent()) {
      Path candidate = p.resolve("relay/vectors.json");
      if (Files.isRegularFile(candidate))
        return candidate;
    }
    throw new AssertionError("relay/vectors.json not found from " + here);
  }

  /** The token androidEnvelope was sealed under. Not a derivation of the secret. */
  static final String FIXTURE_WRITE = "pwxlTCi5k9zDhA0BAr03qLb3TaHeJRrqkrpkxAC4QKM";

  @Test
  public void selfEnvelopeMatchesTheMac() throws Exception {
    JSONObject v = new JSONArray(new String(Files.readAllBytes(vectors()), StandardCharsets.UTF_8)).getJSONObject(0);
    LiveLocSeal.Share derived = LiveLocSeal.fromSecret(HexFormat.of().parseHex(v.getString("secret")));
    assertEquals("", derived.write);
    LiveLocSeal.Share share = derived.withWrite(FIXTURE_WRITE);
    String sealed = LiveLocSeal.signalSecret(share, "self", v.getJSONObject("message").getLong("until"),
        HexFormat.of().parseHex(v.getString("nonce")));
    assertEquals("oKCgoKCgoKCgoKCg-Ey-5aUIvUUnFwIwSbHjbGRNyLmLVdc6ywyZC84Ccb_PKm86Thm03NKwa7WnVMFx", sealed);
    String hers = LiveLocSeal.signalSecret(share, "wife", v.getJSONObject("message").getLong("until"),
        HexFormat.of().parseHex(v.getString("nonce")));
    assertEquals("oKCgoKCgoKCgoKCgf5fslTwVmLNHEG8lbSVCSomr-zGM4x5msQW6yGpNqjLvrbYbyaEIt_SPNtZ_SVfI", hers);
    for (String none : new String[] {"", "friend", "Wife"})
      assertThrows(IllegalArgumentException.class, () -> LiveLocSeal.signalSecret(share, none, 1, new byte[12]));
  }

  @Test
  public void theSealedBytesAreFixed() throws Exception {
    JSONArray all = new JSONArray(new String(Files.readAllBytes(vectors()), StandardCharsets.UTF_8));
    assertTrue(all.length() > 0);
    HexFormat hex = HexFormat.of();
    for (int i = 0; i < all.length(); i++) {
      JSONObject v = all.getJSONObject(i);
      byte[] secret = hex.parseHex(v.getString("secret"));
      byte[] nonce = hex.parseHex(v.getString("nonce"));
      LiveLocSeal.Share share = LiveLocSeal.fromSecret(secret);
      assertEquals(v.getString("id"), share.id);
      assertEquals("", share.write);
      JSONObject msg = v.getJSONObject("message");
      LiveLocSeal.Message m = new LiveLocSeal.Message();
      m.seq = msg.getLong("seq");
      m.state = msg.getString("s");
      m.until = msg.getLong("until");
      if (msg.has("lat"))
        m.lat = msg.getDouble("lat");
      if (msg.has("lon"))
        m.lon = msg.getDouble("lon");
      if (msg.has("acc"))
        m.accuracy = msg.getDouble("acc");
      if (msg.has("at"))
        m.at = msg.getLong("at");
      if (msg.has("every"))
        m.every = msg.getInt("every");
      byte[] blob = LiveLocSeal.seal(share, m, nonce);
      assertEquals(LiveLocSeal.BLOB_SIZE, blob.length);
      assertEquals(v.getString("blob"), LiveLocSeal.B64.encodeToString(blob));
      LiveLocSeal.Message opened = LiveLocSeal.open(share, blob);
      assertEquals(m.seq, opened.seq);
      assertEquals(m.state, opened.state);
      assertEquals(m.until, opened.until);
    }
  }

  @Test
  public void aBlobGivesNothingAway() {
    LiveLocSeal.Share share = LiveLocSeal.create();
    LiveLocSeal.Share other = LiveLocSeal.create();
    assertNotEquals(share.id, other.id);
    assertNotEquals(share.write, other.write);
    assertEquals(22, share.id.length());
    LiveLocSeal.Message fix = LiveLocSeal.Message.fix(1, 40.7812345, -73.9665432, 12, 1_797_660_000_000L,
        1_797_663_600_000L, 15);
    byte[] live = LiveLocSeal.seal(share, fix);
    byte[] wait = LiveLocSeal.seal(share, LiveLocSeal.Message.waiting(fix.until));
    assertEquals(LiveLocSeal.BLOB_SIZE, live.length);
    assertEquals(LiveLocSeal.BLOB_SIZE, wait.length);
    String asText = new String(live, StandardCharsets.ISO_8859_1);
    assertFalse(asText.contains("40.78"));
    assertFalse(asText.contains("lat"));
    try {
      LiveLocSeal.open(other, live);
      fail("opened with another share");
    } catch (IllegalArgumentException expected) {
    }
  }

  @Test
  public void aLivePositionAtZeroIsStillAPosition() {
    LiveLocSeal.Message m = LiveLocSeal.Message.fix(1, 0, 0, 5, 1, 2, 15);
    String json = LiveLocSeal.json(m);
    assertTrue(json.contains("\"lat\":0"));
    assertTrue(json.contains("\"lon\":0"));
    String waiting = LiveLocSeal.json(LiveLocSeal.Message.waiting(2));
    assertFalse(waiting.contains("\"lat\""));
    assertFalse(waiting.contains("\"lon\""));
  }

  @Test
  public void randomBytesAreTheAskedLength() {
    assertEquals(32, LiveLocSeal.randomBytes(32).length);
    assertEquals(16, LiveLocSeal.randomBytes(16).length);
  }
}
