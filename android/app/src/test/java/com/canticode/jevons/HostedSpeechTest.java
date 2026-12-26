// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/** How the daemon's recognition messages become the events a module already understands. */
public final class HostedSpeechTest {
  private static Map<String, Object> m(Object... pairs) {
    return Values.map(pairs);
  }

  @Test
  public void textIsTheFinalWordsThenTheProvisionalTail() {
    String[] heard = {""};
    HostedSpeech.Outcome o =
        HostedSpeech.handle(m("type", "text", "final", " Hello", "partial", " wor"), heard);
    assertEquals(m("text", "Hello wor", "final", false, "engine", "hosted"), o.event());
    assertFalse(o.ended());
    assertEquals("Hello wor", heard[0]);
  }

  @Test
  public void theWordsTheRecogniserWasUnsureOfComeWithTheWordsAndTheEnd() {
    String[] heard = {""};
    HostedSpeech.Outcome text = HostedSpeech.handle(
        m("type", "text", "final", "Hello Jevons.", "partial", "", "doubts", List.of("jevons")), heard);
    assertEquals(List.of("jevons"), text.event().get("doubts"));
    HostedSpeech.Outcome end = HostedSpeech.handle(
        m("type", "end", "reason", "stopped", "complete", true, "doubts", List.of("jevons")), heard);
    assertEquals(List.of("jevons"), end.event().get("doubts"));
    // A daemon that reports none says nothing: the event has no doubts.
    assertFalse(HostedSpeech.handle(m("type", "text", "final", "Hi", "partial", ""), heard).event()
        .containsKey("doubts"));
  }

  @Test
  public void endsThatAreNotFailuresGiveTheWordsAsTheFinalOnes() {
    for (String reason : new String[] {"stopped", "quiet", "limit", "replaced"}) {
      String[] heard = {"Hello wor"};
      HostedSpeech.Outcome o = HostedSpeech.handle(m("type", "end", "reason", reason), heard);
      // The daemon did not say the provider finished: the words are final and not confirmed.
      assertEquals(reason,
          m("text", "Hello wor", "final", true, "confirmed", false, "engine", "hosted"), o.event());
      assertTrue(reason, o.ended());
    }
  }

  /** Only the daemon's word that the provider itself finished makes a final a confirmed one. */
  @Test
  public void aFinalIsConfirmedOnlyWhenTheDaemonSaysTheProviderFinished() {
    String[] heard = {"Hello world"};
    HostedSpeech.Outcome done =
        HostedSpeech.handle(m("type", "end", "reason", "stopped", "complete", true), heard);
    assertEquals(m("text", "Hello world", "final", true, "confirmed", true, "engine", "hosted"),
        done.event());
    for (Object complete : new Object[] {false, "true", 1.0}) {
      HostedSpeech.Outcome o =
          HostedSpeech.handle(m("type", "end", "reason", "stopped", "complete", complete), heard);
      assertEquals(String.valueOf(complete), false, o.event().get("confirmed"));
    }
  }

  @Test
  public void failuresAreErrorsCarryingTheDaemonsFixedSentence() {
    String[] heard = {"x"};
    HostedSpeech.Outcome o = HostedSpeech.handle(m("type", "end", "reason", "allowance", "message",
        "today's allowance of hosted recognition is used up"), heard);
    assertEquals(m("error", "hosted: today's allowance of hosted recognition is used up"), o.event());
    assertTrue(o.ended());
    o = HostedSpeech.handle(m("type", "end", "reason", "failed"), heard);
    assertEquals(m("error", "hosted: hosted recognition stopped"), o.event());
  }

  /** The daemon briefs a session with the conversation only for the thread the pad names. */
  @Test
  public void theStartMessageNamesTheBoundThreadAndTheOpenTopic() {
    assertEquals(m("type", "start", "topic", "voice", "thread", "thread-1"),
        HostedSpeech.startFields("voice", "thread-1"));
    assertEquals(m("type", "start"), HostedSpeech.startFields("", null));
  }

  @Test
  public void aLatePermissionOpensNoMicrophone() {
    assertTrue(HostedSpeech.mayOpenMicrophone(3, 3, true, false));
    assertFalse("stopping", HostedSpeech.mayOpenMicrophone(3, 3, true, true));
    assertFalse("another listen or a close since", HostedSpeech.mayOpenMicrophone(3, 4, true, false));
    assertFalse("no longer live", HostedSpeech.mayOpenMicrophone(3, 3, false, false));
  }
  @Test
  public void aFailedReadWhileCapturingIsReportedAndOneAfterStopIsNot() {
    byte[] second = new byte[HostedSpeech.FRAME_BYTES];
    List<byte[]> frames = new ArrayList<>();
    int[] reads = {0};
    // Delivers one whole frame, then fails.
    boolean failed = HostedSpeech.pump((b, off, len) -> reads[0]++ == 0 ? len : -3, () -> true,
        frames::add);
    assertTrue("a read that failed while capturing", failed);
    assertEquals(1, frames.size());
    assertEquals(second.length, frames.get(0).length);
    // The same failing read, but capture was switched off first (stop, close): no failure.
    boolean[] capturing = {true};
    boolean stopped = HostedSpeech.pump((b, off, len) -> {
      capturing[0] = false;
      return -1;
    }, () -> capturing[0], f -> fail("no frame was read"));
    assertFalse("a read that ended because capture was stopped", stopped);
    // A zero-length read is no audio either.
    assertTrue(HostedSpeech.pump((b, off, len) -> 0, () -> true, f -> fail("no frame")));
    // Short reads add up to one frame.
    List<byte[]> whole = new ArrayList<>();
    int[] calls = {0};
    boolean[] on = {true};
    HostedSpeech.pump((b, off, len) -> {
      if (++calls[0] > 4) {
        on[0] = false;
        return -1;
      }
      return Math.min(len, HostedSpeech.FRAME_BYTES / 2);
    }, () -> on[0], whole::add);
    assertEquals("two short reads make a frame", 2, whole.size());
  }

  /**
   * A reader still inside read() after Stop, whose read then fails, must not switch off the
   * listen that began since: each listen's capture is its own.
   */
  @Test
  public void anOldReaderCannotSilenceTheNextListen() {
    HostedSpeech.Capture old = new HostedSpeech.Capture();
    HostedSpeech.Capture next = new HostedSpeech.Capture();
    boolean failed = HostedSpeech.pump((b, off, len) -> {
      old.on = false; // Stop: the old listen's capture is switched off ...
      next.on = true; // ... the next listen begins ...
      return -1; // ... and the old reader's read then returns an error.
    }, () -> old.on, f -> fail("no frame"));
    assertFalse("a read that ended with its own capture switched off is no failure", failed);
    assertTrue("the next listen's capture is untouched", next.on);
  }

  /** A read already in progress when capture is switched off returns a frame that is not sent. */
  @Test
  public void aFrameReadAcrossStopIsDropped() {
    HostedSpeech.Capture capture = new HostedSpeech.Capture();
    List<byte[]> sent = new ArrayList<>();
    boolean failed = HostedSpeech.pump((b, off, len) -> {
      capture.on = false; // Stop arrives while read() is blocked ...
      return len; // ... and the read then returns a whole frame.
    }, () -> capture.on, sent::add);
    assertFalse(failed);
    assertTrue("a frame read after stop was handed on", sent.isEmpty());
    // While it is still wanted, the same read is handed on.
    HostedSpeech.Capture live = new HostedSpeech.Capture();
    int[] reads = {0};
    HostedSpeech.pump((b, off, len) -> {
      if (reads[0]++ == 1)
        live.on = false;
      return len;
    }, () -> live.on, sent::add);
    assertEquals(1, sent.size());
  }

  /**
   * A stop is the end of the audio, never a drop of it (2026-12-18: "…for it to not" lost
   * "happen."). The owner taps Stop part-way through a frame, with their last word still in the
   * recorder: every byte read before the tap is sent, the frame being filled included, and the
   * tail after it, and only then does the pump end.
   */
  @Test
  public void aStopSendsEveryWordAlreadySpoken() {
    int chunk = HostedSpeech.FRAME_BYTES / 2 + 1; // reads that straddle frames
    int[] reads = {0}, spoken = {0};
    boolean[] ending = {false};
    List<byte[]> sent = new ArrayList<>();
    boolean failed = HostedSpeech.pump((b, off, len) -> {
      int n = Math.min(len, chunk);
      Arrays.fill(b, off, off + n, (byte) 1);
      if (!ending[0])
        spoken[0] += n;
      if (++reads[0] == 5)
        ending[0] = true; // the tap, mid-frame, after five reads were heard
      return n;
    }, () -> true, () -> ending[0], f -> sent.add(f.clone()));
    assertFalse("a stop is no failure", failed);
    int total = 0;
    for (byte[] f : sent)
      total += f.length;
    assertEquals("the words before the tap and the tail after it are all sent",
        (spoken[0] + HostedSpeech.STOP_TAIL_BYTES) & ~1, total);
    assertNotEquals("the tap fell mid-frame", 0, spoken[0] % HostedSpeech.FRAME_BYTES);
    assertTrue("the last frame goes as far as it was filled",
        sent.get(sent.size() - 1).length < HostedSpeech.FRAME_BYTES);
  }

  /**
   * The audio is 16-bit PCM: a frame is whole samples, or the recogniser reads every sample after
   * it shifted by a byte (Soniox answers such a stream with an error). A stop's last, part-filled
   * frame keeps to whole samples however the reads fell.
   */
  @Test
  public void aStopsLastFrameIsWholeSamples() {
    int[] reads = {0};
    List<byte[]> sent = new ArrayList<>();
    HostedSpeech.pump((b, off, len) -> {
      reads[0]++;
      return Math.min(len, 1001); // odd reads
    }, () -> true, () -> reads[0] >= 3, f -> sent.add(f.clone()));
    assertFalse(sent.isEmpty());
    for (byte[] f : sent)
      assertEquals("a frame of " + f.length + " bytes splits a sample", 0, f.length % 2);
  }

  /** The microphone ending during the stop's tail still sends what it gave. */
  @Test
  public void aMicrophoneThatEndsDuringTheTailStillSendsWhatItGave() {
    int[] reads = {0};
    List<byte[]> sent = new ArrayList<>();
    boolean failed = HostedSpeech.pump((b, off, len) -> {
      if (++reads[0] > 3)
        return -1;
      return Math.min(len, 1000);
    }, () -> true, () -> reads[0] >= 2, f -> sent.add(f.clone()));
    assertFalse(failed);
    int total = 0;
    for (byte[] f : sent)
      total += f.length;
    assertEquals(3000, total);
  }

  @Test
  public void aMessageOfAnUnknownKindOrReadyIsIgnored() {
    String[] heard = {""};
    for (String type : new String[] {"ready", "finalized", "something-new", ""}) {
      HostedSpeech.Outcome o = HostedSpeech.handle(m("type", type), heard);
      assertNull(type, o.event());
      assertFalse(type, o.ended());
    }
  }

  @Test
  public void levelIsZeroToOneAndSilenceIsZero() {
    assertEquals(0, HostedSpeech.level(new byte[0], 0), 0);
    assertEquals(0, HostedSpeech.level(new byte[1000], 1000), 0);
    byte[] loud = new byte[1000];
    for (int i = 0; i < loud.length; i += 2) {
      loud[i] = (byte) 0xFF;
      loud[i + 1] = 0x7F; // Short.MAX_VALUE, little-endian
    }
    assertEquals(1.0, HostedSpeech.level(loud, loud.length), 0.01);
    byte[] quiet = new byte[1000];
    for (int i = 0; i < quiet.length; i += 2) quiet[i + 1] = 0x04; // 1024
    double level = HostedSpeech.level(quiet, quiet.length);
    assertTrue("level " + level, level > 0 && level < 1);
    // A negative sample counts as loudly as a positive one.
    byte[] negative = new byte[1000];
    for (int i = 0; i < negative.length; i += 2) negative[i + 1] = (byte) 0xFC; // -1024
    assertEquals(level, HostedSpeech.level(negative, negative.length), 1e-9);
  }

  @Test
  public void aFrameIsOneHundredMillisecondsAndFitsTheDaemonsLimit() {
    assertEquals(3200, HostedSpeech.FRAME_BYTES);
    assertTrue(HostedSpeech.FRAME_BYTES <= 16000);
    assertEquals(0, HostedSpeech.FRAME_BYTES % 2);
  }

  /** The chat transcript follows new content only when the owner is within 24 dp of its end. */
  @Test
  public void aTranscriptFollowsOnlyAViewerAtItsEnd() {
    int threshold = 24;
    // At the end, and a few pixels short of it: follow.
    assertTrue(PadViews.nearBottom(2000, 800, 1200, threshold));
    assertTrue(PadViews.nearBottom(2000, 800, 1190, threshold));
    // Scrolled up to read: stay.
    assertFalse(PadViews.nearBottom(2000, 800, 1000, threshold));
    assertFalse(PadViews.nearBottom(2000, 800, 0, threshold));
    // Content that fits (nothing to scroll), or a view not laid out yet: follow.
    assertTrue(PadViews.nearBottom(300, 800, 0, threshold));
    assertTrue(PadViews.nearBottom(0, 0, 0, threshold));
  }

  /**
   * The transcript invariant: a reader at the end before any layout change (content or viewport
   * height) is at the end after it; one who had scrolled up keeps their place.
   */
  @Test
  public void aTranscriptFollowsALayoutChangeOnlyIfTheReaderWasAtTheEnd() {
    // New message: content 2000 -> 2400, viewport 800. The end moves from 1200 to 1600.
    assertEquals(1600, PadViews.followTarget(true, 2000, 2400, 800, 800, 1200));
    // Keyboard up: viewport 800 -> 500, content unchanged. The end moves from 1200 to 1500.
    assertEquals(1500, PadViews.followTarget(true, 2000, 2000, 800, 500, 1200));
    // Keyboard down: viewport 500 -> 800. The end moves back to 1200.
    assertEquals(1200, PadViews.followTarget(true, 2000, 2000, 500, 800, 1500));
    // A topic panel opens (viewport shrinks) while a reply grows (content grows).
    assertEquals(2000, PadViews.followTarget(true, 2000, 2500, 800, 500, 1200));
    // Content that fits goes to the top.
    assertEquals(0, PadViews.followTarget(true, 2000, 300, 800, 800, 1200));
    // Nothing changed: stays where it is, even a few pixels short of the end.
    assertEquals(1190, PadViews.followTarget(true, 2000, 2000, 800, 800, 1190));
    // A reader who had scrolled up keeps their place, held within the new height.
    assertEquals(400, PadViews.followTarget(false, 2000, 2400, 800, 800, 400));
    assertEquals(400, PadViews.followTarget(false, 2000, 2000, 800, 500, 400));
    assertEquals(1200, PadViews.followTarget(false, 2400, 2000, 800, 800, 1800));
  }

  @Test public void aParkedCheckOwnsEveryEventEvenAfterTheScreenIsGone() {
    for (String key : List.of("started", "error", "mending", "text", "final")) {
      assertEquals("parked", HostedSpeech.tagged("parked", Values.map(key, true)).get("check"));
      assertFalse(HostedSpeech.tagged("", Values.map(key, true)).containsKey("check"));
    }
  }
}
