// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.io.ByteArrayOutputStream;
import java.util.*;
import java.util.function.Consumer;
import org.junit.Test;

/**
 * A hands-free listen sends nothing until someone speaks, and then loses none of it
 * ({@link FirstSpeech}, {@link WaitingLink}). ios/tests/FirstSpeech has the same sounds.
 */
public class FirstSpeechTest {
  private static final int RATE = HostedSpeech.SAMPLE_RATE, FRAME = HostedSpeech.FRAME_BYTES;

  /** Seconds of sound: a low rumble and hiss of a room, with a 700 Hz voice between two times. */
  static byte[] sound(double seconds, double hiss, double rumble, double voice, double from, double to) {
    Random random = new Random(7);
    byte[] out = new byte[(int) (seconds * RATE) * 2];
    for (int i = 0; i < out.length / 2; i++) {
      double t = i / (double) RATE;
      double x = hiss * random.nextGaussian() + rumble * Math.sin(2 * Math.PI * 60 * t);
      if (t >= from && t < to)
        x += voice * Math.sqrt(2) * Math.sin(2 * Math.PI * 700 * t);
      int v = (int) Math.max(-32768, Math.min(32767, Math.round(x)));
      out[2 * i] = (byte) v;
      out[2 * i + 1] = (byte) (v >> 8);
    }
    return out;
  }

  /** A link that keeps what it is given. */
  private static final class Kept implements VoiceLink {
    final Consumer<String> receive;
    final ByteArrayOutputStream got = new ByteArrayOutputStream();
    Map<String, Object> start;
    boolean stopped, closed;
    Kept(Consumer<String> receive) { this.receive = receive; }
    @Override public void start(Map<String, Object> fields) { start = fields; }
    @Override public void audio(byte[] frame) {
      assertNotNull("started first", start);
      assertFalse(closed);
      got.writeBytes(frame);
    }
    @Override public void stop() { stopped = true; }
    @Override public void ended() {}
    @Override public void close() { closed = true; }
    double seconds() { return got.size() / (2.0 * RATE); }
    void heard(double seconds) { receive.accept(json(map("type", "heard", "seconds", seconds))); }
  }

  /** A waiting listen fed a sound; at is how far into it the microphone is, in bytes. */
  private static final class Listen {
    final List<Kept> links = new ArrayList<>();
    final List<String> told = new ArrayList<>();
    final List<Boolean> openings = new ArrayList<>();
    final byte[] sound;
    int at, openedAt = -1;
    final WaitingLink link;
    Listen(byte[] sound) {
      this(sound, new WaitingLink.Room());
    }
    Listen(byte[] sound, WaitingLink.Room room) {
      this.sound = sound;
      link = new WaitingLink(room, receive -> {
        links.add(new Kept(receive));
        return links.get(links.size() - 1);
      }, told::add, openings::add);
      link.start(map("type", "start", "topic", "k"));
    }
    void until(double seconds) {
      byte[] frame = new byte[FRAME]; // one buffer, as the capture has
      for (; at + FRAME <= Math.min(sound.length, (int) (seconds * RATE) * 2); at += FRAME) {
        System.arraycopy(sound, at, frame, 0, FRAME);
        int before = links.size();
        link.audio(frame);
        if (links.size() > before)
          openedAt = at + FRAME;
      }
    }
    /** As until, with a recogniser that says each second how much it has heard, and finds no words. */
    void wordless(double seconds) {
      for (double t = at / (2.0 * RATE) + 1; t <= seconds; t++) {
        until(t);
        if (link.link() != null)
          last().heard(last().seconds());
      }
    }
    Kept last() { return links.get(links.size() - 1); }
    /** The last link got exactly the sound up to now, in one piece; answers where it began, in seconds. */
    double sent() {
      byte[] got = last().got.toByteArray();
      assertArrayEquals("one piece of the microphone's own sound, up to now",
          Arrays.copyOfRange(sound, at - got.length, at), got);
      return (at - got.length) / (2.0 * RATE);
    }
  }

  @Test public void silenceSendsNothingAndOpensNothing() {
    for (double[] room : new double[][] {{0, 0}, {12, 0}, {60, 0}, {200, 3000}}) {
      Listen l = new Listen(sound(180, room[0], room[1], 0, 0, 0));
      l.until(180);
      assertEquals("a room of " + room[0], 0, l.links.size());
      assertEquals(List.of(), l.told);
    }
  }

  @Test public void aVoiceIsSentWholeFromASecondBefore() {
    // {hiss, rumble, voice}: a quiet room, a soft voice in it, a car.
    for (double[] s : new double[][] {{12, 0, 1500}, {12, 0, 45}, {200, 3000, 500}}) {
      Listen l = new Listen(sound(70, s[0], s[1], s[2], 60.03, 63));
      l.until(60);
      assertEquals(0, l.links.size());
      l.until(70);
      assertEquals(1, l.links.size());
      assertEquals(List.of(true), l.openings);
      double from = l.sent();
      assertTrue("began at " + from, from <= 59.1 && from >= 58.5);
      assertTrue("opened at once", l.openedAt <= 60.3 * 2 * RATE);
      assertEquals("k", l.last().start.get("topic"));
      assertEquals(true, l.last().start.get(WaitingLink.WAITED));
    }
  }

  @Test public void aVoiceFromTheVeryFirstMomentIsSentWhole() {
    // Nothing is known of the room yet, and the voice does not pause for 2 s.
    Listen l = new Listen(sound(8, 12, 0, 900, 0, 2));
    l.until(8);
    assertEquals(1, l.links.size());
    assertEquals(0, l.sent(), 0);
  }

  @Test public void aNoiseClosesOnlyWhenItHasBeenHeardOutAndTheNextVoiceIsWhole() {
    byte[] sound = sound(30, 12, 0, 900, 20, 21);
    byte[] knock = sound(30, 0, 0, 900, 5, 5.2);
    for (int i = 5 * RATE * 2; i < 6 * RATE * 2; i++)
      sound[i] = knock[i];
    Listen l = new Listen(sound);
    l.until(5.5);
    Kept noise = l.last();
    // However long it takes, with no word from the recogniser everything goes on being sent.
    l.until(12);
    assertFalse(noise.closed);
    assertEquals(4, l.sent(), 0.35);
    noise.heard(1.4); // not past the noise yet
    assertFalse(noise.closed);
    noise.heard(noise.seconds() - 1);
    assertTrue(noise.closed);
    assertNull(l.link.link());
    assertEquals(List.of(true, false), l.openings);
    assertEquals("the listen itself is told nothing", List.of(), l.told);
    noise.receive.accept(json(map("type", "end", "reason", "error"))); // the closed one's last word
    assertEquals(List.of(), l.told);
    l.until(19.9);
    assertEquals(1, l.links.size());
    l.until(30);
    assertEquals(2, l.links.size());
    assertEquals(19, l.sent(), 0.3);
  }

  /** seconds of a room with a 0.3 s noise at each of the times. */
  private static byte[] noises(double seconds, double... times) {
    byte[] out = sound(seconds, 12, 0, 0, 0, 0);
    byte[] noise = sound(1, 12, 0, 900, 0, 0.3);
    for (double t : times)
      System.arraycopy(noise, 0, out, (int) (t * RATE) * 2, noise.length);
    return out;
  }

  /** A car: the second connection stays, the next listen connects at once, and quiet ends it. */
  @Test public void aNoisyRoomKeepsItsConnectionAndTheNextListenConnectsAtOnce() {
    WaitingLink.Room room = new WaitingLink.Room();
    Listen car = new Listen(noises(200, 5, 12, 40, 70, 100), room);
    car.wordless(150);
    assertEquals("opened twice, kept", List.of(true, false, true), car.openings);
    assertEquals(11, car.sent(), 0.3);
    car.link.close();
    // The next listen: everything from the first moment, words or none.
    Listen next = new Listen(noises(100), room);
    next.until(0.1);
    assertEquals(1, next.links.size());
    next.wordless(5);
    assertEquals(0, next.sent(), 0);
    next.wordless(100);
    assertEquals("a quiet minute, some of it in the listen before, ends it", List.of(true, false), next.openings);
    assertTrue(next.last().seconds() < 15);
    // And then a room is quiet as at first.
    Listen after = new Listen(noises(20), room);
    after.wordless(20);
    assertEquals(List.of(), after.openings);
  }

  @Test public void aNoiseNowAndThenIsNotANoisyRoom() {
    Listen l = new Listen(noises(300, 10, 80, 150, 220));
    l.wordless(300);
    assertEquals(List.of(true, false, true, false, true, false, true, false), l.openings);
  }

  @Test public void theOwnersWordsAreNotNoise() {
    WaitingLink.Room room = new WaitingLink.Room();
    for (int turn = 0; turn < 5; turn++) {
      Listen l = new Listen(noises(12, 5), room);
      l.until(5.5);
      assertEquals(1, l.links.size());
      l.last().receive.accept(json(map("type", "text", "final", "", "partial", "Yes")));
      l.until(12);
      assertFalse(room.noisy());
    }
  }

  @Test public void onceThereIsAWordItIsAnOrdinaryLinkToTheEnd() {
    Listen l = new Listen(sound(60, 12, 0, 900, 5, 6));
    l.until(7);
    String word = json(map("type", "text", "final", "", "partial", "Yes"));
    l.last().receive.accept(word);
    assertEquals(List.of(word), l.told);
    l.until(60); // a long pause is the module's to end, as ever
    l.last().heard(55);
    assertFalse(l.last().closed);
    assertEquals(List.of(word), l.told);
    l.sent();
    l.link.stop();
    assertTrue(l.last().stopped);
  }

  @Test public void aStopWhileWaitingEndsAtOnceWithNothing() throws Exception {
    Listen l = new Listen(sound(5, 12, 0, 0, 0, 0));
    l.until(5);
    l.link.stop();
    l.link.stop();
    assertEquals(0, l.links.size());
    assertEquals(1, l.told.size());
    Map<String, Object> end = obj(decode(l.told.get(0)));
    assertEquals("end", s(end, "type"));
    assertEquals("stopped", s(end, "reason"));
  }

  /** The direct link: what is already past goes faster; an ordinary listen's pace is as it was. */
  @Test public void onlyAWaitedListenStartsFast() {
    assertEquals(20, DirectRecognition.frameDelay(true, 0));
    assertEquals(20, DirectRecognition.frameDelay(true, 29));
    assertEquals(90, DirectRecognition.frameDelay(true, 30));
    assertEquals(90, DirectRecognition.frameDelay(false, 0));
    DirectRecognition.Soniox r = new DirectRecognition.Soniox();
    String progress = "{\"tokens\":[],\"total_audio_proc_ms\":2500}";
    assertTrue("told nothing when it did not wait", r.read(progress, false, 0).isEmpty());
    r.waited = true;
    assertEquals(2.5, num(r.read(progress, false, 0).get(0).get("seconds"), 0), 0);
    r.read("{\"tokens\":[{\"text\":\"Hi\",\"is_final\":true}],\"total_audio_proc_ms\":2600}", false, 0);
    assertTrue("nor once there are words", r.read(progress, false, 0).isEmpty());
  }
}
