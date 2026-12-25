// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.Test;

/** The sound model before the recogniser: what reaches the recogniser, and from where. */
public class PhraseWatchTest {
  /** An ear that hears its phrase in a frame whose first byte is 9, and counts what it is given. */
  private static final class Heard implements PhraseWatch.Ear {
    final List<Integer> given = new ArrayList<>();
    int resets;
    @Override
    public void reset() {
      resets++;
      given.clear();
    }
    @Override
    public boolean take(byte[] frame) {
      given.add((int) frame[1]);
      return frame[0] == 9;
    }
  }

  private static byte[] frame(int kind, int number) {
    byte[] f = new byte[WakeEars.FRAME_BYTES];
    f[0] = (byte) kind;
    f[1] = (byte) number;
    return f;
  }

  @Test
  public void aQuietRoomAsksNothing() {
    Heard ear = new Heard();
    PhraseWatch watch = new PhraseWatch(ear);
    for (int i = 0; i < 1000; i++)
      assertNull(watch.take(frame(9, i), false, false, true));
    assertEquals(0, ear.given.size());
    assertFalse(watch.active());
  }

  @Test
  public void aVoiceWithoutThePhraseNeverReachesTheRecogniser() {
    Heard ear = new Heard();
    PhraseWatch watch = new PhraseWatch(ear);
    for (int i = 0; i < 5000; i++)
      assertNull(watch.take(frame(1, i), true, false, true));
    assertTrue(watch.active());
    assertNull(watch.take(frame(1, 0), true, true, true));
    assertFalse("the stretch ended", watch.active());
    watch.take(frame(1, 0), true, false, true);
    assertEquals("the next voice is listened to afresh", 2, ear.resets);
  }

  @Test
  public void theRecogniserHearsFromBeforeThePhraseBegan() {
    PhraseWatch watch = new PhraseWatch(new Heard());
    for (int i = 0; i < 200; i++)
      assertNull(watch.take(frame(1, i % 100), i > 20, false, true));
    List<byte[]> first = watch.take(frame(9, 77), true, false, true);
    assertEquals(PhraseWatch.REPLAY, first.size());
    assertEquals(77, first.get(first.size() - 1)[1]);
    for (int k = 1; k < first.size(); k++)
      assertEquals("in order, none left out", (200 - k) % 100, first.get(first.size() - 1 - k)[1]);
    assertFalse(watch.active());
  }

  /** The device's recogniser gives up on a phrase with two seconds of quiet before it. */
  @Test
  public void noMoreQuietComesBeforeTheVoiceThanWithoutTheEar() {
    PhraseWatch watch = new PhraseWatch(new Heard());
    for (int i = 0; i < 200; i++)
      watch.take(frame(0, 0), false, false, true);
    for (int i = 0; i < 50; i++)
      assertNull(watch.take(frame(1, 1), true, false, true));
    List<byte[]> first = watch.take(frame(9, 1), true, false, true);
    assertEquals(WakeEars.PREROLL_FRAMES + 50, first.size());
    assertEquals("the voice begins where a stretch without the ear would have it",
        1, first.get(WakeEars.PREROLL_FRAMES - 1)[0]);
    assertEquals(0, first.get(WakeEars.PREROLL_FRAMES - 2)[0]);
  }

  /** Said just as the ears open or a stretch ends, there is less behind the phrase than the ear judges at once. */
  @Test
  public void silenceStandsForSoundThatIsNotThere() {
    Heard ear = new Heard();
    PhraseWatch watch = new PhraseWatch(ear);
    for (int i = 0; i < 4; i++)
      watch.take(frame(1, 5), i == 3, false, true);
    assertEquals(PhraseWatch.LOOK_BACK, ear.given.size());
    assertEquals(0, (int) ear.given.get(0));
    assertEquals(5, (int) ear.given.get(PhraseWatch.LOOK_BACK - 4));
  }

  @Test
  public void aPhraseSaidWhileTheRecogniserIsBusyWaitsForIt() {
    PhraseWatch watch = new PhraseWatch(new Heard());
    assertNull(watch.take(frame(9, 1), true, false, false));
    for (int i = 0; i < 100; i++)
      assertNull(watch.take(frame(1, 2), true, i == 50, false));
    assertTrue("noticed, though its voice has ended", watch.active());
    List<byte[]> first = watch.take(frame(1, 3), false, false, true);
    assertEquals(102, first.size());
    assertEquals("the phrase itself is still there", 9, first.get(0)[0]);
  }

  private static Map<String, Object> phrase(String id, boolean anywhere, boolean busy, String sound) {
    return Values.map("id", id, "say", List.of(id), "anywhere", anywhere, "busy", busy, "sound", sound);
  }

  @Test
  public void theEarStandsOnlyWhereEveryPhraseHasASound() {
    Map<String, Object> wake = phrase("wake", true, false, "hey_jevons");
    assertTrue(PhraseMatch.sounded(PhraseMatch.parse(List.of(wake))));
    assertTrue("commands are for the front, a busy phrase for while the app listens",
        PhraseMatch.sounded(PhraseMatch.parse(List.of(wake, phrase("settings", false, false, ""), phrase("mic_off", true, true, "")))));
    assertFalse(PhraseMatch.sounded(PhraseMatch.parse(List.of(wake, phrase("other", true, false, "")))));
    assertFalse("a model this host has not", PhraseMatch.sounded(PhraseMatch.parse(List.of(phrase("wake", true, false, "hey_anna")))));
    assertFalse(PhraseMatch.sounded(PhraseMatch.parse(List.of(phrase("mic_off", true, true, "")))));
  }
}
