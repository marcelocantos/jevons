// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Random;
import org.junit.Test;

/** The check fitted to the owner's takes (VoiceCheck): the arithmetic, on made-up embeddings. */
public final class VoiceCheckTest {
  /** Rows around a centre: what one way of saying something embeds as. */
  private static float[][] rows(Random random, float[] centre, int count, double noise) {
    float[][] out = new float[count][VoiceCheck.DIM];
    for (float[] row : out)
      for (int i = 0; i < row.length; i++)
        row[i] = (float) (centre[i] + random.nextGaussian() * noise);
    return out;
  }
  private static float[] centre(Random random) {
    float[] c = new float[VoiceCheck.DIM];
    for (int i = 0; i < c.length; i++)
      c[i] = (float) random.nextGaussian();
    return c;
  }
  /** A take: quiet, then the sound, ending where the voice ends (row 14 of 25). */
  private static float[][] take(Random random, float[] quiet, float[] sound) {
    float[][] out = rows(random, quiet, 25, 0.3);
    float[][] said = rows(random, sound, 9, 0.3);
    System.arraycopy(said, 0, out, 6, 9);
    return out;
  }
  private static final int VOICE_END = VoiceCheck.ROW_COVER + 14 * VoiceCheck.ROW_STEP;

  @Test
  public void aFitTellsThePhraseFromItsNearMissAndNeverSawTheTakesItIsTestedOn() {
    Random random = new Random(7);
    float[] quiet = centre(random), phrase = centre(random), near = phrase.clone();
    // The near-miss differs in a few numbers only, as one consonant does.
    for (int i = 0; i < 12; i++)
      near[i] += 1.5f;
    List<VoiceCheck.Clip> yes = new ArrayList<>(), no = new ArrayList<>();
    for (int i = 0; i < 20; i++)
      yes.add(VoiceCheck.spoken(take(random, quiet, phrase), VOICE_END));
    for (int i = 0; i < 20; i++)
      no.add(new VoiceCheck.Clip(VoiceCheck.windows(take(random, quiet, near))));
    // Ordinary talk, in parts as it is recorded: each fifth held out has its like among the rest.
    float[] talk = centre(random);
    for (int i = 0; i < 10; i++)
      no.add(new VoiceCheck.Clip(VoiceCheck.windows(rows(random, talk, 40, 1.0))));
    VoiceCheck.Fit fit = VoiceCheck.fit(yes, no);
    assertEquals("its own estimate of misses", 0, fit.missed);
    assertEquals("its own estimate of false passes", 0, fit.passed);
    int missed = 0, woke = 0;
    for (int i = 0; i < 40; i++) {
      missed += fit.model.passes(VoiceCheck.windows(take(random, quiet, phrase))) ? 0 : 1;
      woke += fit.model.passes(VoiceCheck.windows(take(random, quiet, near))) ? 1 : 0;
    }
    assertEquals("held-out takes of the phrase that did not pass", 0, missed);
    assertEquals("held-out near-misses that passed", 0, woke);
    assertFalse("quiet alone", fit.model.passes(VoiceCheck.windows(rows(random, quiet, 30, 0.3))));
    assertFalse("a clip too short to hold the phrase", fit.model.passes(VoiceCheck.windows(rows(random, phrase, 3, 0.3))));
  }

  @Test
  public void thePhraseIsFoundWithWordsAfterIt() {
    Random random = new Random(11);
    float[] quiet = centre(random), phrase = centre(random), other = centre(random);
    List<VoiceCheck.Clip> yes = new ArrayList<>(), no = new ArrayList<>();
    for (int i = 0; i < 12; i++)
      yes.add(VoiceCheck.spoken(take(random, quiet, phrase), VOICE_END));
    for (int i = 0; i < 12; i++)
      no.add(new VoiceCheck.Clip(VoiceCheck.windows(take(random, quiet, other))));
    VoiceCheck.Model model = VoiceCheck.fit(yes, no).model;
    float[][] longer = new float[60][];
    float[][] start = take(random, quiet, phrase), rest = rows(random, other, 35, 0.3);
    System.arraycopy(start, 0, longer, 0, 25);
    System.arraycopy(rest, 0, longer, 25, 35);
    assertTrue(model.passes(VoiceCheck.windows(longer)));
  }

  @Test
  public void aModelComesBackFromWhatAModuleKeptAndNothingElseDoes() {
    float[] weights = new float[VoiceCheck.SPAN * VoiceCheck.DIM];
    for (int i = 0; i < weights.length; i++)
      weights[i] = i / 100f - 2;
    VoiceCheck.Model model = new VoiceCheck.Model(weights, -0.25, 0.6);
    Map<String, Object> kept = model.table();
    VoiceCheck.Model back = VoiceCheck.Model.from(kept);
    assertNotNull(back);
    assertArrayEquals(weights, back.weights, 0f);
    assertEquals(-0.25, back.offset, 0);
    assertEquals(0.6, back.threshold, 0);
    kept.put("weights", "not base64 !");
    assertNull(VoiceCheck.Model.from(kept));
    kept.put("weights", "AAAA");
    assertNull("the wrong number of weights", VoiceCheck.Model.from(kept));
    Map<String, Object> other = model.table();
    other.put("span", 16.0);
    assertNull("a model of another shape", VoiceCheck.Model.from(other));
    assertNull(VoiceCheck.Model.from(Values.map()));
  }

  @Test
  public void tooLittleToFitIsSaid() {
    List<VoiceCheck.Clip> none = new ArrayList<>(), some = new ArrayList<>();
    Random random = new Random(3);
    some.add(new VoiceCheck.Clip(VoiceCheck.windows(rows(random, centre(random), 20, 0.2))));
    assertThrows(IllegalArgumentException.class, () -> VoiceCheck.fit(none, some));
    List<VoiceCheck.Clip> yes = new ArrayList<>();
    for (int i = 0; i < 3; i++)
      yes.add(VoiceCheck.spoken(rows(random, centre(random), 25, 0.2), VOICE_END));
    assertThrows(IllegalArgumentException.class, () -> VoiceCheck.fit(yes, none));
  }

  @Test
  public void theVoiceEndsAtItsLastLoudFrame() {
    short[] pcm = new short[VoiceCheck.RATE * 2];
    Random random = new Random(5);
    for (int i = 0; i < pcm.length; i++)
      pcm[i] = (short) (random.nextGaussian() * 40);
    for (int i = 8000; i < 20000; i++)
      pcm[i] = (short) (Math.sin(i / 8.0) * 6000);
    assertEquals(20160, VoiceCheck.voiceEnd(pcm));
    assertEquals("nothing loud: the whole clip", 3200, VoiceCheck.voiceEnd(new short[3200]));
    // The windows that end there, one row early to two late.
    VoiceCheck.Clip clip = VoiceCheck.spoken(new float[25][VoiceCheck.DIM], VOICE_END);
    assertEquals(20, clip.windows.length);
    assertEquals(8, clip.from);
    assertEquals(12, clip.to);
  }
}
