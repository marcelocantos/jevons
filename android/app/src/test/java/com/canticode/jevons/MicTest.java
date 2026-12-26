// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

/** A listen's reader of the app's one microphone (Mic.Tap). */
public class MicTest {
  private static byte[] frame(int value) {
    byte[] f = new byte[HostedSpeech.FRAME_BYTES];
    java.util.Arrays.fill(f, (byte) value);
    return f;
  }

  // What the microphone gave comes out in order, whole, however the reader asks for it: a listen
  // that begins with what was kept before it (the pre-roll) hears no gap and no repeat.
  @Test public void aReaderGetsEveryByteInOrder() {
    Mic.Tap tap = new Mic.Tap(t -> {});
    tap.give(frame(1));
    tap.give(frame(2));
    byte[] out = new byte[HostedSpeech.FRAME_BYTES * 2];
    int filled = 0;
    while (filled < out.length)
      filled += tap.read(out, filled, Math.min(700, out.length - filled));
    for (int i = 0; i < out.length; i++)
      assertEquals(i < HostedSpeech.FRAME_BYTES ? 1 : 2, out[i]);
  }

  // The pump of a listen takes whole frames from it, as from a recorder, and a stop drains its tail.
  @Test public void aListenPumpsFramesFromIt() {
    Mic.Tap tap = new Mic.Tap(t -> {});
    for (int i = 1; i <= 3; i++)
      tap.give(frame(i));
    List<Byte> firsts = new ArrayList<>();
    boolean[] on = {true};
    boolean failed = HostedSpeech.pump(tap, () -> on[0], frame -> {
      firsts.add(frame[0]);
      if (firsts.size() == 3)
        on[0] = false;
    });
    assertFalse(failed);
    assertEquals(List.of((byte) 1, (byte) 2, (byte) 3), firsts);
  }

  // The microphone going away ends the read once what it gave has been taken: the listen then
  // ends as a failed microphone. Closing the reader tells the microphone, once.
  @Test public void anEndedMicrophoneEndsTheRead() {
    int[] closed = {0};
    Mic.Tap tap = new Mic.Tap(t -> closed[0]++);
    tap.give(frame(7));
    tap.end();
    byte[] out = new byte[HostedSpeech.FRAME_BYTES];
    assertEquals(HostedSpeech.FRAME_BYTES, tap.read(out, 0, out.length));
    assertEquals(-1, tap.read(out, 0, out.length));
    assertTrue(HostedSpeech.pump(tap, () -> true, frame -> fail("nothing more is heard")));
    tap.close();
    assertEquals(1, closed[0]);
  }

  // A reader nobody reads does not grow without end: past ten seconds it ends.
  @Test public void aReaderLeftUnreadEnds() {
    Mic.Tap tap = new Mic.Tap(t -> {});
    for (int i = 0; i <= Mic.TAP_FRAMES; i++)
      tap.give(frame(1));
    byte[] out = new byte[HostedSpeech.FRAME_BYTES];
    for (int i = 0; i < Mic.TAP_FRAMES; i++)
      assertEquals(HostedSpeech.FRAME_BYTES, tap.read(out, 0, out.length));
    assertEquals(-1, tap.read(out, 0, out.length));
  }

  // jevonsVoiceMicRaw: the module asks for no open microphone and says which source it wants
  // (host.mic(false, {raw = true})); each listen then opens the microphone itself. The choice
  // must outlive that "no": until 2026-12-24 it was taken only with an open microphone, so those
  // listens recorded through the echo canceller and the setting did nothing (seen on the lab
  // Pixel Tablet: "microphone open; echo canceller on" for every listen with the setting on).
  @Test public void thePlainSourceIsKeptWhenNoMicrophoneIsAskedFor() {
    Mic.Choice choice = new Mic.Choice();
    assertEquals("as installed: the call source, which the canceller works on",
        android.media.MediaRecorder.AudioSource.VOICE_COMMUNICATION, choice.source());
    choice.say(false, true);
    assertFalse(choice.wanted);
    assertEquals("a listen that opens the microphone now gets the plain source",
        android.media.MediaRecorder.AudioSource.VOICE_RECOGNITION, choice.source());
    // The app goes behind, a call: nothing is held open, and the source is still the one chosen.
    choice.drop();
    assertEquals(android.media.MediaRecorder.AudioSource.VOICE_RECOGNITION, choice.source());
    // The setting turned off again: said with the next beat, open microphone or not.
    choice.say(false, false);
    assertEquals(android.media.MediaRecorder.AudioSource.VOICE_COMMUNICATION, choice.source());
    choice.say(true, false);
    assertTrue(choice.wanted);
    choice.drop();
    assertFalse(choice.wanted);
  }

  // host.audio_gain(level): a clip's own volume, never more than full or less than none, and full
  // for what is not a level (a module's mistake must not leave a reply silent).
  @Test public void aClipsGainStaysInRange() {
    assertEquals(0.3f, AudioHost.clamp(0.3), 0f);
    assertEquals(1f, AudioHost.clamp(7), 0f);
    assertEquals(0f, AudioHost.clamp(-1), 0f);
    assertEquals(1f, AudioHost.clamp(Double.NaN), 0f);
  }

  @Test public void aHeldPauseDrainsAfterTheRecorderIsReleased() {
    List<Mic.Tap> released = new ArrayList<>();
    Mic.Tap tap = new Mic.Tap(released::add);
    tap.holdForContinuation();
    for (int n = 0; n < Mic.TAP_FRAMES * 2; n++) tap.give(frame(n));
    assertFalse(tap.ended());
    tap.close();
    assertEquals(List.of(tap), released);
    tap.give(frame(127));
    assertFalse(tap.drained());
    List<Byte> firsts = new ArrayList<>();
    assertTrue(HostedSpeech.pump(tap, () -> true, f -> firsts.add(f[0])));
    assertTrue(tap.drained());
    assertEquals(Mic.TAP_FRAMES * 2, firsts.size());
    for (int n = 0; n < firsts.size(); n++) assertEquals((byte) n, (byte) firsts.get(n));
  }

  @Test public void aRouteChangeBetweenReadsKeepsTheWholeSamples() {
    Mic.Tap tap = new Mic.Tap(t -> {});
    tap.give(new byte[]{42, 9, 77, 6, 1});
    tap.end();
    List<byte[]> sent = new ArrayList<>();
    assertTrue(HostedSpeech.pump(tap, () -> true, sent::add));
    assertEquals(1, sent.size());
    assertArrayEquals(new byte[]{42, 9, 77, 6}, sent.get(0));
  }
}
