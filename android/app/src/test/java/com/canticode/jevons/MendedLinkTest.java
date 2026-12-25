// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.*;
import java.util.function.Consumer;
import org.junit.Test;

/** A relayed listen that outlives a restart of the service: nothing said is lost or said twice. */
public final class MendedLinkTest {
  /** One relay as the service would be: what it was sent, and its ways back. */
  static final class Relay implements VoiceLink {
    final Consumer<String> receive;
    final Runnable failed;
    Map<String, Object> start;
    final List<byte[]> audio = new ArrayList<>();
    boolean stopped, closed;

    Relay(Consumer<String> receive, Runnable failed) {
      this.receive = receive;
      this.failed = failed;
    }

    @Override public void start(Map<String, Object> s) { start = s; }
    /** How many frames its queue holds before it is full; unlimited when negative. */
    int room = -1;
    @Override public void audio(byte[] frame) {
      if (room >= 0 && audio.size() >= room) throw new IllegalStateException("voice connection fell behind");
      audio.add(frame);
    }
    @Override public void stop() { stopped = true; }
    @Override public void ended() {}
    @Override public void close() { closed = true; }

    long bytes() {
      long n = 0;
      for (byte[] f : audio) n += f.length;
      return n;
    }
    /** The first sample of each frame, which the test numbers. */
    List<Integer> marks() {
      List<Integer> out = new ArrayList<>();
      for (byte[] f : audio) out.add((int) f[0]);
      return out;
    }
    void words(String fin, String partial, Long finalMs) {
      Map<String, Object> r = Values.map("type", "text", "final", fin, "partial", partial);
      if (finalMs != null) r.put("final_ms", finalMs);
      receive.accept(Values.json(r));
    }
  }

  final List<Relay> relays = new ArrayList<>();
  final List<String> out = new ArrayList<>();
  final List<Boolean> mending = new ArrayList<>();
  final List<Runnable> later = new ArrayList<>();
  long now;
  int failures;

  MendedLink link() {
    return new MendedLink((r, f) -> {
      Relay x = new Relay(r, f);
      relays.add(x);
      return x;
    }, out::add, () -> failures++, mending::add, (task, delay) -> later.add(task), () -> now);
  }

  /** A 100 ms frame whose samples all read n. */
  static byte[] frame(int n) {
    byte[] f = new byte[HostedSpeech.FRAME_BYTES];
    Arrays.fill(f, (byte) n);
    return f;
  }

  void runLater() {
    List<Runnable> due = new ArrayList<>(later);
    later.clear();
    due.forEach(Runnable::run);
  }

  static Map<String, Object> rec(String json) {
    try {
      return Values.obj(Values.decode(json));
    } catch (Exception e) {
      throw new AssertionError(e);
    }
  }

  @Test
  public void aNewRelayGetsTheAudioAfterTheFinalWordsAndTheWordsGoOn() {
    MendedLink l = link();
    l.start(Values.map("type", "start", "topic", "t"));
    for (int i = 1; i <= 10; i++) l.audio(frame(i));
    Relay first = relays.get(0);
    // The first 600 ms are final words; the rest is still provisional.
    first.words(" Hello there", " and", 600L);
    first.failed.run(); // the service restarted
    assertEquals(List.of(true), mending);
    assertTrue(l.mending());
    // While it is away the microphone goes on, kept.
    for (int i = 11; i <= 13; i++) l.audio(frame(i));
    runLater(); // the Mac is back
    Relay second = relays.get(1);
    assertEquals(true, second.start.get(WaitingLink.WAITED));
    assertEquals("t", second.start.get("topic"));
    // Frames 7..13: everything after the 600 ms the final words covered, in order.
    assertEquals(List.of(7, 8, 9, 10, 11, 12, 13), second.marks());
    // The microphone goes on while the new relay is yet to say anything: it hears that too
    // (the lab, 22:09:36: 0.3 s between the redial and its first words were kept and never sent).
    l.audio(frame(14));
    assertEquals(List.of(7, 8, 9, 10, 11, 12, 13, 14), second.marks());
    // Its words come out behind the words already final.
    second.words(" and so", " on", 300L);
    assertEquals(List.of(true, false), mending);
    Map<String, Object> last = rec(out.get(out.size() - 1));
    assertEquals(" Hello there and so", last.get("final"));
    assertEquals(" on", last.get("partial"));
    assertFalse(last.containsKey("final_ms"));
    // Frames after it go straight to the new relay.
    l.audio(frame(15));
    assertEquals(15, (int) second.marks().get(second.marks().size() - 1));
    assertEquals(0, failures);
  }

  @Test
  public void aRelayWhoseQueueFillsIsDialledAgainNotTheEndOfTheListen() {
    // 2026-12-22 22:38:42 on the Fold: three seconds into a mend, "the voice connection fell
    // behind" ended the listen. A full relay is a lost one: the audio is kept, and another dialled.
    MendedLink l = link();
    l.start(Values.map("type", "start"));
    for (int i = 1; i <= 3; i++) l.audio(frame(i));
    relays.get(0).failed.run();
    runLater();
    Relay hung = relays.get(1);
    hung.room = 5; // it takes the kept audio and two more frames, then never drains
    for (int i = 4; i <= 8; i++) l.audio(frame(i)); // no exception reaches the microphone
    assertEquals(List.of(1, 2, 3, 4, 5), hung.marks());
    assertTrue(hung.closed);
    assertTrue(l.mending());
    runLater();
    Relay next = relays.get(2);
    assertEquals(List.of(1, 2, 3, 4, 5, 6, 7, 8), next.marks());
    next.words(" all of it", "", 800L);
    assertEquals(List.of(true, false), mending);
    assertEquals(0, failures);
  }

  @Test
  public void whatIsSaidThroughTheLongestOutageIsKept() {
    assertTrue(MendedLink.MAX_KEPT_BYTES / (2 * HostedSpeech.SAMPLE_RATE) > MendedLink.GIVE_UP_MILLIS / 1000);
    assertTrue(DirectRecognition.MAX_WAITING * HostedSpeech.FRAME_BYTES >= MendedLink.MAX_KEPT_BYTES);
  }

  /** A minute without a network, mid-sentence, then a stop: it all comes, late, and nothing fails. */
  @Test
  public void aLongDropAfterWordsCompletesLate() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    relays.get(0).words("Tell them", "", 100L);
    relays.get(0).failed.run();
    for (int i = 2; i < 62; i++) {
      l.audio(frame(i));
      now += 1000;
      runLater();
      relays.get(relays.size() - 1).failed.run();
    }
    l.stop();
    now += 1000;
    runLater();
    Relay back = relays.get(relays.size() - 1);
    assertEquals("everything after the final words", 60, back.audio.size());
    assertEquals(2, (int) back.marks().get(0));
    assertTrue(back.stopped);
    back.words(" I am late", "", 6000L);
    back.receive.accept(Values.json(Values.map("type", "end", "reason", "stopped", "complete", true)));
    assertEquals(0, failures);
    assertTrue(out.get(out.size() - 2).contains("Tell them I am late"));
    assertTrue(out.get(out.size() - 1).contains("stopped"));
  }

  /** A link that ends itself after words (its limit, a refusal, no last words) is not the listen's end. */
  @Test
  public void aLinksOwnEndAfterWordsIsNotTheListens() {
    for (Map<String, Object> end : List.of(
        Values.map("type", "end", "reason", "error", "complete", false, "message", "Soniox stopped the dictation (408)"),
        Values.map("type", "end", "reason", "limit", "complete", false),
        Values.map("type", "end", "reason", "stopped", "complete", false))) {
      relays.clear();
      later.clear();
      MendedLink l = link();
      l.start(Values.map());
      l.audio(frame(1));
      relays.get(0).words("", "Tell", null);
      int before = out.size();
      relays.get(0).receive.accept(Values.json(end));
      assertEquals("nothing is said of it", before, out.size());
      runLater();
      assertEquals(2, relays.size());
      assertEquals(List.of(1), relays.get(1).marks());
    }
    // Before any word it is the listen's own: the day's allowance, say.
    relays.clear();
    MendedLink l = link();
    l.start(Values.map());
    relays.get(0).receive.accept(Values.json(Values.map("type", "end", "reason", "error", "message", "Dictation is unavailable")));
    assertTrue(out.get(out.size() - 1).contains("unavailable"));
  }

  /** The next link hears the last final word again, whole: a count that ends inside a word clips it. */
  @Test
  public void aNewLinkTakesUpBetweenWords() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 20; i++)
      l.audio(frame(i));
    Map<String, Object> r = Values.map("type", "text", "final", "80 cm de", "partial", "ep that", "final_ms", 1290, "tokens_from", 0,
        "tokens_final", List.of(Values.map("t", "80", "s", 100, "e", 500), Values.map("t", " cm", "s", 520, "e", 980),
            Values.map("t", " de", "s", 1020, "e", 1200)));
    relays.get(0).receive.accept(Values.json(r));
    relays.get(0).failed.run();
    runLater();
    // 1000 ms: from the eleventh frame of 100 ms.
    assertEquals(11, (int) relays.get(1).marks().get(0));
    assertEquals(10, relays.get(1).audio.size());
    relays.get(1).words("deep that", "", 900L);
    assertTrue(out.get(out.size() - 1), out.get(out.size() - 1).contains("80 cm deep that"));
  }

  /** The end of the word before the seam is in the audio too, and is not written twice. */
  @Test
  public void theWordBeforeTheSeamIsNotSaidTwice() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 20; i++)
      l.audio(frame(i));
    relays.get(0).receive.accept(Values.json(Values.map("type", "text", "final", "Thursday but not", "partial", " before", "final_ms", 1290,
        "tokens_from", 0, "tokens_final", List.of(Values.map("t", "Thursday", "s", 100, "e", 700),
            Values.map("t", " but", "s", 720, "e", 980), Values.map("t", " not", "s", 1020, "e", 1200)))));
    relays.get(0).failed.run();
    runLater();
    relays.get(1).words("", "But not bef", null);
    assertEquals("Thursday but not bef", said(out.get(out.size() - 1)));
    relays.get(1).words("But not before two", "", 900L);
    assertEquals("Thursday but not before two", said(out.get(out.size() - 1)));
    // A word the owner did say twice stays.
    relays.get(1).words("But but not", "", 900L);
    assertEquals("Thursday but But but not", said(out.get(out.size() - 1)));
  }

  private static String said(String record) {
    try {
      return HostedSpeech.words(Values.obj(Values.decode(record)));
    } catch (Exception unreadable) {
      throw new AssertionError(unreadable);
    }
  }

  /** Words were heard, then the link finished with none: another hears the audio, once. */
  @Test
  public void wordsHeardAndThenDroppedAreAskedForAgain() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    relays.get(0).words("", "Tell them", null);
    l.stop();
    String end = Values.json(Values.map("type", "end", "reason", "stopped", "complete", true));
    relays.get(0).words("", "", null);
    relays.get(0).receive.accept(end);
    runLater();
    assertEquals(2, relays.size());
    relays.get(1).words("", "Tell", null);
    relays.get(1).receive.accept(end);
    assertEquals("not for ever", 2, relays.size());
    assertTrue(out.get(out.size() - 1).contains("stopped"));
  }

  @Test
  public void finalWordsThatEndInsideAFrameKeepOnlyWhatFollowsThem() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 4; i++) l.audio(frame(i));
    relays.get(0).words("Hi", "", 250L); // 4000 bytes: halfway into frame 3
    relays.get(0).failed.run();
    runLater();
    Relay second = relays.get(1);
    assertEquals(4 * HostedSpeech.FRAME_BYTES - 8000, second.bytes());
    assertEquals(List.of(3, 4), second.marks());
  }

  @Test
  public void withoutTheProvidersCountAllOfTheLinksAudioIsHeardAgainAndNothingIsCarried() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 5; i++) l.audio(frame(i));
    relays.get(0).words("Hello", " wor", null);
    relays.get(0).failed.run();
    runLater();
    Relay second = relays.get(1);
    assertEquals(List.of(1, 2, 3, 4, 5), second.marks());
    second.words("Hello world", "", null);
    assertEquals("Hello world", rec(out.get(out.size() - 1)).get("final"));
  }

  @Test
  public void aStopDuringTheGapReachesTheNewRelayAfterItsAudio() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    relays.get(0).failed.run();
    l.audio(frame(2));
    l.stop();
    l.audio(frame(3)); // after the stop: nothing more is sent
    runLater();
    Relay second = relays.get(1);
    assertEquals(List.of(1, 2), second.marks());
    assertTrue(second.stopped);
  }

  @Test
  public void aRelayThatFailsAgainIsDialledEverySecondAndAnOutageEndsTheListen() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    relays.get(0).failed.run();
    for (int tries = 0; tries < 5; tries++) {
      runLater();
      relays.get(relays.size() - 1).failed.run(); // the Mac is still away
      now += MendedLink.RETRY_MILLIS;
    }
    assertEquals(0, failures);
    assertEquals(List.of(true), mending); // said once, however many tries
    now += MendedLink.UNHEARD_MILLIS;
    runLater();
    assertEquals(1, failures);
    assertFalse(l.mending());
  }

  @Test
  public void aDroppedRelaySaysNothingMore() {
    MendedLink l = link();
    l.start(Values.map());
    Relay first = relays.get(0);
    first.failed.run();
    assertTrue(first.closed);
    int before = out.size();
    first.words("late", "", null);
    first.failed.run();
    assertEquals(before, out.size());
    assertEquals(1, later.size());
  }

  @Test
  public void joinedPutsOneSpaceBetweenWords() {
    assertEquals("a b", MendedLink.joined("a", "b"));
    assertEquals("a b", MendedLink.joined("a", " b"));
    assertEquals("a b", MendedLink.joined("a ", "b"));
    assertEquals("b", MendedLink.joined("", "b"));
    assertEquals("a", MendedLink.joined("a", ""));
  }
}
