// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** What a level_meter draws: the same rules as ios/tests/Loudness. */
public class LoudnessTest {
  private final Loudness loudness = new Loudness();
  private long now = 1000;

  private float[] bars(long at) {
    return loudness.heights(7, 1.5, 0.45, at);
  }
  private void quiet(int n) {
    for (int i = 0; i < n; i++, now += 100) loudness.heard(0.04, now);
  }

  @Test
  public void aQuietRoomIsStillAndASoundMovesAlong() {
    assertFalse("nothing is heard before the microphone is open", loudness.live());
    quiet(20);
    assertArrayEquals(new float[7], bars(now), 0);
    loudness.heard(0.3, now);
    float[] b = bars(now);
    assertTrue(b[6] > 0.5 && b[5] == 0);
    now += 100;
    loudness.heard(0.04, now);
    b = bars(now);
    assertTrue(b[6] == 0 && b[5] > 0.5);
  }

  @Test
  public void theRingEmptiesInOneTurnOfTheCountedPauseAndASoundStillEnters() {
    Orbit o = new Orbit();
    assertEquals("a full ring from the start", 14, o.at(10_000, 3000, 14, false, 0.012, 0.2).size());
    for (long t = 10_000; t <= 20_000; t += 16)
      assertTrue(o.at(t, 3000, 14, false, 0.012, 0.2).size() >= 13);
    int was = o.at(20_016, 3000, 14, true, 0.012, 0.2).size();
    for (long t = 20_032; t < 22_990; t += 16) {
      int is = o.at(t, 3000, 14, true, 0.012, 0.2).size();
      assertTrue("nothing silent enters", is <= was);
      was = is;
    }
    assertEquals("empty as the pause runs out", 0, o.at(23_000, 3000, 14, true, 0.012, 0.2).size());
    o.heard(0.3);
    assertEquals("a sound enters", 1, o.at(23_300, 3000, 14, true, 0.012, 0.2).size());
  }

  @Test
  public void aBarGoesRoundOnceWhateverThePause() {
    for (long period : new long[] {3000, 4000, 6000}) {
      Orbit o = new Orbit();
      o.at(10_000, period, 14, true, 0.012, 0.2);
      o.heard(0.3);
      assertEquals(1, o.at(10_000 + period / 14, period, 14, true, 0.012, 0.2).size());
      assertEquals(1, o.at(10_000 + period - 1, period, 14, true, 0.012, 0.2).size());
      assertEquals(0, o.at(10_000 + period / 14 + period, period, 14, true, 0.012, 0.2).size());
    }
  }

  @Test
  public void aLevelSoonerThanTheEyeNeedsIsDropped() {
    quiet(5);
    loudness.heard(0.3, now);
    float[] before = bars(now);
    loudness.heard(0.9, now + 20);
    assertArrayEquals(before, bars(now + 20), 0);
  }

  @Test
  public void theBarsFallWhenTheLevelsStopAndGoWithTheCapture() {
    quiet(5);
    loudness.heard(0.4, now);
    assertArrayEquals(new float[7], bars(now + Loudness.STALE_MS), 0);
    loudness.ended();
    assertFalse(loudness.live());
  }

  @Test
  public void aNoisyRoomIsLearntAndAVoiceStillShowsOverIt() {
    for (int i = 0; i < 20; i++, now += 100) loudness.heard(0.1, now);
    assertArrayEquals("steady noise is silence", new float[7], bars(now), 0);
    loudness.heard(0.35, now);
    assertTrue(bars(now)[6] > 0.5);
  }

  @Test
  public void theRecognisersLoudnessIsALevel() {
    assertEquals(0, Loudness.fromRecogniser(-2), 0);
    assertEquals(0.45, Loudness.fromRecogniser(10), 1e-9);
  }
}
