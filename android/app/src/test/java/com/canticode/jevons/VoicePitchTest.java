// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/** The pitch the device measures for owner.luau, and the spans it gives the words. */
public class VoicePitchTest {
  /** A voice-like tone: a fundamental and two harmonics, 16 kHz little-endian. */
  static byte[] voice(double hz, double seconds, double amplitude) {
    int n = (int) (seconds * 16000);
    byte[] out = new byte[n * 2];
    for (int i = 0; i < n; i++) {
      double t = i / 16000.0;
      double v = Math.sin(2 * Math.PI * hz * t) + 0.6 * Math.sin(4 * Math.PI * hz * t) + 0.3 * Math.sin(6 * Math.PI * hz * t);
      int s = (int) (v / 1.9 * amplitude);
      out[2 * i] = (byte) s;
      out[2 * i + 1] = (byte) (s >> 8);
    }
    return out;
  }

  static void feed(VoiceLink link, byte[] pcm) {
    for (int at = 0; at < pcm.length; at += HostedSpeech.FRAME_BYTES)
      link.audio(Arrays.copyOfRange(pcm, at, Math.min(pcm.length, at + HostedSpeech.FRAME_BYTES)));
  }

  static final VoiceLink NOWHERE = new VoiceLink() {
    @Override public void start(Map<String, Object> start) {}
    @Override public void audio(byte[] frame) {}
    @Override public void stop() {}
    @Override public void ended() {}
    @Override public void close() {}
  };

  @Test public void aMansAndAWomansPitchAreMeasured() {
    for (double hz : new double[] {85, 110, 140, 190, 230, 300}) {
      double[] v = VoicePitch.of(voice(hz, 1.0, 8000));
      assertEquals("pitch of " + hz, hz, v[0], hz * 0.03);
      assertTrue(v[1] > 0.8);
    }
  }

  @Test public void silenceAndNoiseAreNoVoice() {
    assertEquals(0, VoicePitch.of(new byte[32000])[0], 0);
    Random r = new Random(1);
    byte[] noise = new byte[32000];
    for (int i = 0; i < noise.length; i += 2) {
      int s = (int) (r.nextGaussian() * 3000);
      noise[i] = (byte) s;
      noise[i + 1] = (byte) (s >> 8);
    }
    assertTrue("white noise is hardly voiced", VoicePitch.of(noise)[1] < 0.2);
  }

  /** The words as spans on the timeline of what was sent: his, then hers after a pause. */
  @Test public void spansCarryThePitchOfWhereTheyWereSaid() {
    VoicePitch.Timeline t = new VoicePitch.Timeline();
    VoiceLink link = t.measured(NOWHERE);
    feed(link, voice(115, 1.5, 8000));
    feed(link, new byte[16000]); // half a second of quiet
    feed(link, voice(210, 1.2, 8000));
    t.take(map("type", "text", "tokens_from", 0,
        "tokens_final", List.of(map("t", "I", "s", 50, "e", 200, "k", "1"), map("t", " want", "s", 250, "e", 600, "k", "1"),
            map("t", " it", "s", 700, "e", 1400, "k", "1")),
        "tokens_partial", List.of(map("t", " So", "s", 2050, "e", 2400, "k", "2"), map("t", " I'm", "s", 2400, "e", 2600, "k", "2"),
            map("t", " here.", "s", 2600, "e", 3100, "k", "2"))));
    List<Object> spans = t.spans();
    assertEquals(2, spans.size());
    Map<String, Object> his = obj(spans.get(0)), hers = obj(spans.get(1));
    assertEquals("I want it", s(his, "text"));
    assertEquals(" So I'm here.", s(hers, "text"));
    assertEquals(true, his.get("final"));
    assertEquals(false, hers.get("final"));
    assertEquals("1", s(his, "speaker"));
    assertEquals(115, num(his.get("hz"), 0), 4);
    assertEquals(210, num(hers.get("hz"), 0), 6);
    // Only new final tokens come in later records: the count before them is said, and a recogniser
    // that started again counts from fewer.
    t.take(map("type", "text", "tokens_from", 3, "tokens_final", List.of(map("t", " So", "s", 2050, "e", 2400, "k", "2")),
        "tokens_partial", List.of()));
    assertEquals(" So", s(obj(t.spans().get(1)), "text"));
    t.take(map("type", "text", "tokens_from", 0, "tokens_final", List.of(map("t", "Again", "s", 50, "e", 500))));
    assertEquals(1, t.spans().size());
    assertEquals("Again", s(obj(t.spans().get(0)), "text"));
  }

  /** A relay mended mid-dictation times its words afresh: no pitch is given for them. */
  @Test public void untimedSpansHaveNoPitch() {
    VoicePitch.Timeline t = new VoicePitch.Timeline();
    feed(t.measured(NOWHERE), voice(115, 1.0, 8000));
    t.untimed();
    t.take(map("tokens_from", 0, "tokens_final", List.of(map("t", "Hi", "s", 100, "e", 800))));
    assertFalse(obj(t.spans().get(0)).containsKey("hz"));
  }

  /** Soniox's times and speaker labels reach the records the direct link makes. */
  @Test public void theDirectReaderPassesTimesAndSpeakers() throws Exception {
    DirectRecognition.Soniox r = new DirectRecognition.Soniox();
    List<Map<String, Object>> out = r.read("{\"tokens\":[{\"text\":\"Hi\",\"is_final\":true,\"start_ms\":10,\"end_ms\":300,\"speaker\":\"1\",\"confidence\":0.9},"
        + "{\"text\":\" there\",\"is_final\":false,\"start_ms\":320,\"end_ms\":600,\"speaker\":\"1\",\"confidence\":0.9}]}", false, 0);
    Map<String, Object> words = out.get(0);
    assertEquals(0, ((Number) words.get("tokens_from")).intValue());
    assertEquals("1", s(obj(list(words.get("tokens_final")).get(0)), "k"));
    assertEquals(" there", s(obj(list(words.get("tokens_partial")).get(0)), "t"));
    out = r.read("{\"tokens\":[{\"text\":\" there\",\"is_final\":true,\"start_ms\":320,\"end_ms\":600,\"speaker\":\"1\"}]}", false, 0);
    assertEquals(1, ((Number) out.get(0).get("tokens_from")).intValue());
    assertEquals(1, list(out.get(0).get("tokens_final")).size());
  }
}
