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
    void pause(String fin, String partial, long cut) {
      long halfPause = (long) VoicePitch.PAUSE_MS / 2;
      receive.accept(Values.json(Values.map("type", "text", "final", fin, "partial", partial,
          "final_ms", cut + halfPause, "tokens_from", 0,
          "tokens_final", List.of(Values.map("t", fin, "s", 0, "e", cut - halfPause)))));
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
    first.pause(" Hello there", " and", 600L);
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
    assertTrue(MendedLink.MAX_KEPT_BYTES / (2 * HostedSpeech.SAMPLE_RATE) > MendedLink.SLOW_AFTER_MILLIS / 1000);
    assertTrue(DirectRecognition.MAX_WAITING * HostedSpeech.FRAME_BYTES >= MendedLink.MAX_KEPT_BYTES);
  }

  /** A minute without a network, mid-sentence, then a stop: it all comes, late, and nothing fails. */
  @Test
  public void aLongDropAfterWordsCompletesLate() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 6; i++) l.audio(frame(i));
    relays.get(0).pause("Tell them", "", 500L);
    relays.get(0).failed.run();
    for (int i = 7; i < 66; i++) {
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
    assertEquals(6, (int) back.marks().get(0));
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
    relays.get(0).receive.accept(Values.json(Values.map("type", "end", "reason", "error", "failure", "unavailable", "message", "Dictation is unavailable")));
    assertTrue(out.get(out.size() - 1).contains("unavailable"));
  }

  /** A 40 ms space between tokens is still connected speech. Replay the phrase whole. */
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
    assertEquals(1, (int) relays.get(1).marks().get(0));
    assertEquals(20, relays.get(1).audio.size());
    relays.get(1).words("80 cm deep that", "", 1900L);
    assertTrue(out.get(out.size() - 1), out.get(out.size() - 1).contains("80 cm deep that"));
  }

  /** "But not" became "but But not" when audio began in the middle of a phrase.
   * The recording crosses no pause here. Replay it intact without guessing which
   * repeated words in the new transcript should be deleted. */
  @Test public void theWordBeforeTheSeamIsNotSaidTwice() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 20; i++) l.audio(frame(i));
    relays.get(0).receive.accept(Values.json(Values.map("type", "text", "final", "Thursday but not",
        "partial", " before", "final_ms", 1290, "tokens_from", 0,
        "tokens_final", List.of(Values.map("t", "Thursday", "s", 100, "e", 700),
            Values.map("t", " but", "s", 720, "e", 980), Values.map("t", " not", "s", 1020, "e", 1200)))));
    relays.get(0).failed.run();
    runLater();
    Relay back = relays.get(1);
    assertEquals(relays.get(0).marks(), back.marks());
    back.words("", "Thursday but not bef", null);
    assertEquals("Thursday but not before", HostedSpeech.words(rec(out.get(out.size() - 1))));
    back.receive.accept(Values.json(Values.map("type", "heard", "seconds", 1.5)));
    assertEquals("Thursday but not bef", HostedSpeech.words(rec(out.get(out.size() - 1))));
    back.words("Thursday but not before two", "", 900L);
    assertEquals("Thursday but not before two", HostedSpeech.words(rec(out.get(out.size() - 1))));
    back.words("Thursday but but not", "", 900L);
    assertEquals("Thursday but but not", HostedSpeech.words(rec(out.get(out.size() - 1))));
  }

  /** Two successive empty finals do not make a provisional transcript safe to send. */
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
    runLater();
    assertEquals(2, relays.size());
    Map<String, Object> terminal = rec(out.get(out.size() - 1));
    assertEquals("unconfirmed", terminal.get("failure"));
    assertEquals(false, terminal.get("complete"));
    assertTrue(out.stream().anyMatch(r -> r.contains("Tell them")));
    relays.get(1).failed.run();
    runLater();
    assertEquals(2, relays.size());
  }

  @Test
  public void anUntimedWordDoesNotPreventTheNextTimedPauseFromSettling() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 25; i++) l.audio(frame(i));
    Relay first = relays.get(0);
    first.receive.accept(Values.json(Values.map("type", "text", "final", "Call me",
        "tokens_from", 0, "tokens_final", List.of(Values.map("t", "Call", "s", 100, "e", 350), Values.map("t", " me")))));
    first.receive.accept(Values.json(Values.map("type", "text", "final", "Call me tomorrow",
        "final_ms", 2200, "tokens_from", 2,
        "tokens_final", List.of(Values.map("t", " tomorrow", "s", 900, "e", 1400)))));
    first.failed.run();
    runLater();
    Relay second = relays.get(1);
    assertEquals(List.of(19, 20, 21, 22, 23, 24, 25), second.marks());
    second.receive.accept(Values.json(Values.map("type", "text", "partial", "at noon", "heard_ms", 700,
        "tokens_from", 0, "tokens_partial", List.of(Values.map("t", "at noon", "s", 150, "e", 500)))));
    Map<String, Object> words = rec(out.get(out.size() - 1));
    assertEquals("Call me tomorrow at noon", HostedSpeech.words(words));
    var tail = Values.obj(Values.list(words.get("tokens_partial")).get(0));
    assertEquals(1950, ((Number)tail.get("s")).intValue());
    assertEquals(" at noon", tail.get("t"));
  }

  @Test
  public void permanentRefusalUsesTheTypedReasonAndDoesNotDial() {
    MendedLink l = link();
    l.start(Values.map());
    relays.get(0).receive.accept(Values.json(Values.map("type", "end", "reason", "error",
        "failure", "unavailable", "message", "A new translation")));
    relays.get(0).failed.run();
    runLater();
    assertEquals(1, relays.size());
    assertEquals("unavailable", rec(out.get(out.size() - 1)).get("failure"));
  }

  @Test
  public void finalWordsThatEndInsideAFrameKeepOnlyWhatFollowsThem() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 7; i++) l.audio(frame(i));
    relays.get(0).pause("Hi", "", 450L); // halfway into frame 5
    relays.get(0).failed.run();
    runLater();
    Relay second = relays.get(1);
    assertEquals(7 * HostedSpeech.FRAME_BYTES - 14400, second.bytes());
    assertEquals(List.of(5, 6, 7), second.marks());
  }

  @Test
  public void withoutTokenTimesEvenAReportedFinalPositionDoesNotCutAudio() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 5; i++) l.audio(frame(i));
    relays.get(0).words("Hello", " wor", 300L);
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
  public void aLongOutageDoesNotDeleteTheFirstWord() {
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
    now += 10 * MendedLink.SLOW_AFTER_MILLIS;
    l.stop();
    runLater();
    Relay back = relays.get(relays.size() - 1);
    assertEquals(List.of(1), back.marks());
    assertTrue(back.stopped);
    back.words("Recovered", "", 100L);
    assertEquals(0, failures);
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

  @Test public void aFullRecordingSealsOnceAndReplaysFromTheFirstFrame() {
    MendedLink l = link();
    l.start(Values.map());
    relays.get(0).failed.run();
    int count = MendedLink.MAX_KEPT_BYTES / HostedSpeech.FRAME_BYTES;
    for (int i = 0; i < count; i++) l.audio(frame(i));
    l.stop();
    assertEquals(1, out.stream().map(MendedLinkTest::rec).filter(r -> "capacity".equals(r.get("type"))).count());
    assertTrue(out.stream().map(MendedLinkTest::rec).anyMatch(r -> "local_quiet".equals(r.get("type"))));
    runLater();
    Relay back = relays.get(1);
    assertEquals(count, back.audio.size());
    assertTrue(back.stopped);
    for (int i = 0; i < count; i++) assertEquals((byte)i, back.audio.get(i)[0]);
    back.words("First", "", 100L);
    assertTrue("a long replay is not finished at its first word", l.mending());
    back.words("First and last", "", (long)count * 100);
    assertFalse(l.mending());
  }

  @Test public void evenBeforeWordsPacingIsRecoverableButARefusalIsFinal() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    relays.get(0).receive.accept(Values.json(Values.map("type", "end", "reason", "error",
        "message", "The voice connection fell behind. Please repeat the dictation.")));
    runLater();
    Relay next = relays.get(1);
    assertEquals(List.of(1), next.marks());
    for (int i = 2; i <= 8; i++) l.audio(frame(i));
    next.pause("Last", "", 500L);
    next.failed.run();
    runLater();
    Relay third = relays.get(2);
    third.words("", "words", null);
    assertEquals("Last words", HostedSpeech.words(rec(out.get(out.size()-1))));
    third.receive.accept(Values.json(Values.map("type", "end", "reason", "error",
        "failure", "unavailable", "message", "Dictation is unavailable: today's allowance.")));
    assertEquals("end", rec(out.get(out.size()-1)).get("type"));
    assertTrue(later.isEmpty());
  }

  @Test public void beforeAnyTextAnIncompleteEndIsStillAnOutage() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(4));
    l.stop();
    for (String reason : List.of("error", "limit", "stopped")) {
      relays.get(relays.size() - 1).receive.accept(Values.json(Values.map("type", "end", "reason", reason,
          "message", "What you said last could not be transcribed.", "complete", false)));
      now += MendedLink.RETRY_MILLIS;
      runLater();
      assertTrue(out.isEmpty());
    }
    Relay back = relays.get(3);
    assertEquals(List.of(4), back.marks());
    assertTrue(back.stopped);
    back.words("Finally", "", 100L);
    back.receive.accept(Values.json(Values.map("type", "end", "reason", "stopped", "complete", true)));
    assertEquals("Finally", HostedSpeech.words(rec(out.get(0))));
    assertTrue(Values.yes(rec(out.get(1)).get("complete")));
  }

  @Test public void aConfirmedPauseCarriesOnlyTheWordsBeforeIt() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 20; i++) l.audio(frame(i));
    Relay first = relays.get(0);
    first.receive.accept(Values.json(Values.map("type","text","final","Check","final_ms",800,
        "tokens_from",0,"tokens_final",List.of(Values.map("t","Check","s",100,"e",600)))));
    first.receive.accept(Values.json(Values.map("type","text","final","Check the","final_ms",1700,
        "tokens_from",1,"tokens_final",List.of(Values.map("t"," the","s",1400,"e",1600)))));
    first.failed.run();
    runLater();
    assertEquals(11, (int) relays.get(1).marks().get(0));
    relays.get(1).words("the weather", "", 900L);
    assertEquals("Check the weather", rec(out.get(out.size()-1)).get("final"));
  }

  @Test public void anIntentionalRepeatAtAPauseIsNotAnEcho() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 20; i++) l.audio(frame(i));
    Relay first = relays.get(0);
    first.receive.accept(Values.json(Values.map("type","text","final","No","final_ms",1400,
        "tokens_from",0,"tokens_final",List.of(Values.map("t","No","s",100,"e",600)))));
    first.failed.run();
    runLater();
    relays.get(1).words("no thank you", "", 900L);
    assertEquals("No no thank you", rec(out.get(out.size()-1)).get("final"));
  }

  @Test public void aQuietPrefixOfAReplayIsNotTheWholeOfANoise() {
    MendedLink l = link();
    l.start(Values.map(WaitingLink.WAITED, true));
    for (int i = 0; i < 60; i++) l.audio(frame(i));
    relays.get(0).failed.run();
    runLater();
    Relay next = relays.get(1);
    next.receive.accept(Values.json(Values.map("type", "heard", "seconds", 2)));
    assertTrue(out.isEmpty());
    next.words("Tuesday", "", 5800L);
    assertEquals("Tuesday", HostedSpeech.words(rec(out.get(0))));
    assertFalse(l.mending());
  }

  @Test public void aStaleProviderCannotKeepStopOpenWithRepeatedPartials() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    Relay first = relays.get(0);
    first.words("", "Wednesday", null);
    l.stop();
    now += HostedSpeech.STOP_GRACE_MILLIS + 100;
    first.words("", "Wednesday", null);
    runLater();
    assertTrue(first.closed);
    runLater();
    Relay second = relays.get(1);
    assertTrue(second.stopped);
    assertEquals(first.marks(), second.marks());
  }

  @Test public void liveRelayWithNoProgressRedialsBeforeTheQuietTimer() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    now += MendedLink.SILENT_MILLIS;
    l.audio(frame(2));
    runLater();
    assertEquals(List.of(1, 2), relays.get(1).marks());
    assertTrue(l.mending());
  }

  @Test public void aLargeReplayMustProgressButMustNotEraseTheDraftWhileCatchingUp() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 0; i < 600; i++) l.audio(frame(i));
    Relay first = relays.get(0);
    first.words("", "Check the weather", null);
    first.failed.run();
    l.stop();
    runLater();
    now += MendedLink.SILENT_MILLIS;
    runLater();
    assertTrue(relays.get(1).closed);
    runLater();
    Relay back = relays.get(2);
    assertEquals(first.marks(), back.marks());
    back.words("", "Check", null);
    assertEquals(1, out.size());
    for (int i = 1; i <= 6; i++) {
      now += 10_000;
      back.receive.accept(Values.json(Values.map("type", "heard", "seconds", i * 10)));
      runLater();
      assertFalse(back.closed);
    }
    assertFalse(l.mending());
    back.words("Check the weather tomorrow", "", 60_000L);
    assertEquals("Check the weather tomorrow", HostedSpeech.words(rec(out.get(out.size() - 1))));
  }

  @Test public void aWordsPipeThatPollsButNeverFinishesCannotFreezeStop() {
    MendedLink l = link();
    l.start(Values.map());
    l.audio(frame(1));
    l.stop();
    now += HostedSpeech.STOP_GRACE_MILLIS + 100;
    runLater();
    assertTrue(relays.get(0).closed);
    runLater();
    Relay retry = relays.get(1);
    assertEquals(List.of(1), retry.marks());
    assertTrue(retry.stopped);
    l.ended();
    now += HostedSpeech.STOP_GRACE_MILLIS + 100;
    runLater();
    assertEquals(2, relays.size());
  }

  /** What a relay says of the audio it has heard so far. */
  static void heard(Relay relay, String words, long millis) {
    relay.receive.accept(Values.json(Values.map("type", "text", "final", "", "partial", words, "heard_ms", millis)));
  }

  private Map<String, Object> ended() {
    for (int i = out.size() - 1; i >= 0; i--)
      if ("end".equals(rec(out.get(i)).get("type"))) return rec(out.get(i));
    return null;
  }

  /** Whatever the shape of an end nobody confirmed, one replacement is asked again and no more. */
  @Test public void aReplacementThatReachesTheEndUnconfirmedIsAskedOnceMoreOnly() {
    for (String shape : List.of("silent", "untyped error", "typed unconfirmed", "empty final", "incomplete stop")) {
      relays.clear(); later.clear(); out.clear();
      MendedLink l = link();
      l.start(Values.map());
      for (int i = 1; i <= 10; i++) l.audio(frame(i));
      heard(relays.get(0), "Tell Anna", 1000);
      l.stop();
      for (int n = 0; n < 6 && ended() == null; n++) {
        Relay relay = relays.get(relays.size() - 1);
        if (n > 0) heard(relay, "Tell Anna I am late", 1000);
        switch (shape) {
          case "silent" -> { now += MendedLink.SILENT_MILLIS + 1; runLater(); }
          case "untyped error" -> relay.receive.accept(Values.json(Values.map("type", "end", "reason", "error",
              "complete", false, "message", "Soniox ended the dictation early")));
          case "typed unconfirmed" -> relay.receive.accept(Values.json(Values.map("type", "end", "reason", "error",
              "complete", false, "failure", "unconfirmed")));
          case "empty final" -> {
            relay.words("", "", null);
            relay.receive.accept(Values.json(Values.map("type", "end", "reason", "stopped", "complete", true)));
          }
          default -> relay.receive.accept(Values.json(Values.map("type", "end", "reason", "stopped", "complete", false)));
        }
        runLater();
      }
      assertNotNull(shape, ended());
      assertEquals(shape, "unconfirmed", ended().get("failure"));
      assertEquals(shape + ": asked once more", 2, relays.size());
      runLater();
      assertEquals(shape, 2, relays.size());
    }
  }

  /** A long recording whose replay keeps moving and drops once is finished, however long it takes. */
  @Test public void aMovingReplayThatDropsOnceFinishes() {
    for (long original : List.of(1000L, 55_000L)) {
      relays.clear(); later.clear(); out.clear();
      MendedLink l = link();
      l.start(Values.map());
      for (int i = 0; i < 600; i++) l.audio(frame(i));
      heard(relays.get(0), "Tell Anna", original);
      relays.get(0).failed.run();
      l.stop();
      runLater();
      for (int second = 1; second <= 27; second++) {
        now += 1000;
        heard(relays.get(1), "Tell Anna " + second, second * 1100L);
        runLater();
      }
      relays.get(1).failed.run();
      runLater();
      assertEquals(3, relays.size());
      for (int second = 1; second <= 55; second++) {
        now += 1000;
        heard(relays.get(2), "Tell Anna " + second, second * 1100L);
        runLater();
      }
      relays.get(2).words("Tell Anna I am late.", "", 60_000L);
      relays.get(2).receive.accept(Values.json(Values.map("type", "end", "reason", "stopped", "complete", true)));
      assertEquals("after " + original, "stopped", ended().get("reason"));
      assertEquals(true, ended().get("complete"));
    }
  }

  /** Links that keep dropping half way through a replay do not keep the listen for ever. */
  @Test public void aReplayThatKeepsDroppingIsGivenUp() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 0; i < 100; i++) l.audio(frame(i));
    heard(relays.get(0), "Tell Anna", 1000);
    relays.get(0).failed.run();
    l.stop();
    for (int n = 0; n < 20 && ended() == null; n++) {
      now += 1000;
      runLater();
      heard(relays.get(relays.size() - 1), "Tell Anna " + n, 2000);
      relays.get(relays.size() - 1).failed.run();
    }
    assertEquals("unconfirmed", ended().get("failure"));
    assertTrue("links " + relays.size(), relays.size() <= 1 + MendedLink.MAX_DROPS);
  }

  /** The count runs from the last progress: catching up and losing the link again does not restart it. */
  @Test public void theBoundIsNotRestartedByCatchingUp() {
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 0; i < 100; i++) l.audio(frame(i));
    heard(relays.get(0), "Tell Anna", 1000);
    relays.get(0).failed.run();
    l.stop();
    long stopped = now;
    runLater();
    now += 5000;
    heard(relays.get(1), "Tell Anna I am late", 10_000); // caught up
    assertFalse(l.mending());
    now += 10_000;
    relays.get(1).failed.run();
    while (ended() == null && now - stopped < 60_000) {
      now += 1000;
      runLater();
      if (ended() == null) relays.get(relays.size() - 1).failed.run(); // no route
    }
    assertEquals("unconfirmed", ended().get("failure"));
    long waited = now - stopped - 5000;
    assertTrue("given up " + waited + " ms after the last progress",
        waited >= MendedLink.NO_PROGRESS_MILLIS && waited <= MendedLink.NO_PROGRESS_MILLIS + MendedLink.SLOW_RETRY_MILLIS);
  }

  /** A key the provider will not take gets one new grant, with the recording; a second says why. */
  @Test public void aRefusedTemporaryKeyIsReplacedOnce() {
    String refused = Values.json(Values.map("type", "end", "reason", "error", "complete", false,
        "failure", "credential", "message", "Soniox refused the dictation credential (401)"));
    MendedLink l = link();
    l.start(Values.map());
    for (int i = 1; i <= 5; i++) l.audio(frame(i));
    relays.get(0).receive.accept(refused);
    runLater();
    assertEquals(2, relays.size());
    assertEquals(List.of(1, 2, 3, 4, 5), relays.get(1).marks());
    assertNull(ended());
    relays.get(1).receive.accept(refused);
    runLater();
    assertEquals(2, relays.size());
    assertEquals("unavailable", ended().get("failure"));
    assertEquals("Soniox refused the dictation credential (401)", ended().get("message"));
  }
}
