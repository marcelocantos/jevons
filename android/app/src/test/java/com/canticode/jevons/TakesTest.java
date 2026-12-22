// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.file.Files;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import org.junit.Test;

/** The takes held in memory (Takes): names, what a listing says, what a delete takes, numbers. */
public final class TakesTest {
  private static byte[] seconds(double s) {
    return new byte[(int) (s * VoiceCheck.RATE) * 2];
  }
  @SuppressWarnings("unchecked")
  private static List<Map<String, Object>> takes(String prefix) {
    return (List<Map<String, Object>>) Takes.listing(prefix).get("takes");
  }
  @org.junit.Before
  public void nothingHeld() {
    Takes.delete(List.of(), "", true, true);
  }

  @Test
  public void aTakeIsHeldListedReadAndDropped() throws Exception {
    byte[] pcm = seconds(1.5);
    pcm[0] = 1;
    pcm[1] = 2;
    Takes.save("hj-desk-near-01", pcm, pcm.length);
    Takes.save("nm-bevans-01", seconds(2), 64000);
    Takes.save("syn-un-seven-1", seconds(1), 32000);
    assertEquals(3, takes("").size());
    assertEquals("hj-desk-near-01", takes("hj-").get(0).get("name"));
    assertEquals(1.5, (double) takes("hj-").get(0).get("seconds"), 1e-9);
    assertEquals("every take's bytes, whatever the prefix", 144000.0, (double) Takes.listing("nm-").get("bytes"), 0);
    short[] read = Takes.read("hj-desk-near-01");
    assertEquals(24000, read.length);
    assertEquals(0x0201, read[0]);
    // What is held is its own: the caller's buffer may be used again.
    pcm[0] = 9;
    assertEquals(0x0201, Takes.read("hj-desk-near-01")[0]);
    assertNull(Takes.read("hj-desk-near-02"));
    assertEquals(1, Takes.delete(List.of("hj-desk-near-01", "never-there"), "", false, false));
    assertEquals(1, Takes.delete(List.of(), "syn-", false, false));
    assertEquals(1, takes("").size());
    assertEquals(1, Takes.delete(List.of(), "", true, true));
    assertEquals(0, takes("").size());
  }

  @Test
  public void noMoreSoundIsHeldThanTheLimit() throws Exception {
    byte[] big = new byte[(int) (Takes.MOST_BYTES / 2)];
    Takes.save("talk-01-000", big, big.length);
    Takes.save("talk-01-001", big, big.length);
    assertThrows(java.io.IOException.class, () -> Takes.save("talk-01-002", seconds(1), 32000));
  }

  @Test
  public void aTakesNumbersSurviveBeingPackedForAModuleToKeep() {
    float[][] rows = new float[3][VoiceCheck.DIM];
    for (int r = 0; r < rows.length; r++)
      for (int i = 0; i < VoiceCheck.DIM; i++)
        rows[r][i] = r * 100 + i / 7f - 3;
    byte[] packed = Takes.packed(rows);
    assertEquals(3 * VoiceCheck.DIM * 4, packed.length);
    float[][] back = Takes.unpacked(packed);
    assertEquals(3, back.length);
    for (int r = 0; r < rows.length; r++)
      org.junit.Assert.assertArrayEquals(rows[r], back[r], 0f);
    assertNull("not whole rows", Takes.unpacked(new byte[VoiceCheck.DIM * 4 + 1]));
    assertEquals(0, Takes.unpacked(new byte[0]).length);
  }

  /** How many separate voices the gate finds in these frame levels, told the room as Takes tells it. */
  private static int voices(double[] levels, boolean told) {
    WakeEars.Gate gate = new WakeEars.Gate();
    Takes.Room room = new Takes.Room();
    int found = 0;
    boolean was = false;
    int settling = told ? Takes.SETTLE_FRAMES : 0;
    for (double level : levels) {
      if (told)
        gate.room = room.take(level);
      if (settling-- > 0)
        continue;
      boolean voiced = gate.take(level);
      if (voiced && gate.quietFrames() >= WakeEars.QUIET_FRAMES) {
        gate.rest();
        voiced = false;
      }
      if (voiced && !was)
        found++;
      was = voiced;
    }
    return found;
  }

  @Test
  public void takesAreCutApartInARoomThatIsItselfLoud() {
    // A car: a steady 500 under everything, and the phrase said four times at 3000 for a
    // second with pauses of 1.7 s.
    assertEquals("the room's own sound is not a voice, and each take is its own", 4, voices(car(0), true));
    assertEquals("the gate alone hears the room as one voice that never ends", 1, voices(car(0), false));
    // The engine started a second into the recording: that costs one stretch, which is the
    // room and is turned down for its length, and the takes after it are still cut apart.
    assertEquals(5, voices(car(50), true));
  }

  private static double[] car(int quietFrames) {
    java.util.Random random = new java.util.Random(19);
    double[] levels = new double[50 * 20];
    for (int f = 0; f < levels.length; f++) {
      int since = f - 300;
      boolean said = since >= 0 && since < 4 * 135 && since % 135 < 50;
      levels[f] = said ? 3000 : f < quietFrames ? 20 : 500 + random.nextGaussian() * 15;
    }
    return levels;
  }

  @Test
  public void aNameIsPlainOrRefused() {
    for (String bad : new String[] {"", "../x", "a/b", "A", ".hidden", "x y", "a".repeat(65)}) {
      assertFalse(bad, Takes.named(bad));
      assertThrows(bad, IllegalArgumentException.class, () -> Takes.save(bad, new byte[2], 2));
      assertThrows(bad, IllegalArgumentException.class, () -> Takes.read(bad));
    }
    assertTrue(Takes.named("hj-desk-near-01"));
    assertEquals(0, takes("").size());
  }

  @Test
  public void theDeviceVoicesWavBecomes16kMono() {
    int rate = 24000, frames = 2400;
    ByteBuffer wav = ByteBuffer.allocate(44 + frames * 2).order(ByteOrder.LITTLE_ENDIAN);
    wav.put("RIFF".getBytes()).putInt(36 + frames * 2).put("WAVE".getBytes());
    wav.put("fmt ".getBytes()).putInt(16).putShort((short) 1).putShort((short) 1).putInt(rate)
        .putInt(rate * 2).putShort((short) 2).putShort((short) 16);
    wav.put("data".getBytes()).putInt(frames * 2);
    for (int i = 0; i < frames; i++)
      wav.putShort((short) (i * 10));
    short[] out = Takes.wav16k(wav.array());
    assertEquals(1600, out.length);
    assertEquals(0, out[0]);
    // Sample 100 at 16 kHz is sample 150 at 24 kHz.
    assertEquals(1500, out[100]);
    assertEquals(15, out[1]);
    assertNull("not a WAV", Takes.wav16k(new byte[64]));
    byte[] eight = wav.array().clone();
    eight[34] = 8;
    assertNull("not 16-bit", Takes.wav16k(eight));
  }
}
