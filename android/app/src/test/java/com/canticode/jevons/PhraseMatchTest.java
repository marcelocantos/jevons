// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.List;
import java.util.Map;
import org.junit.Test;

/** host.phrases: which registered phrase an utterance carries, in front and behind (🎯T1485). */
public class PhraseMatchTest {
  final List<PhraseMatch.Phrase> phrases = PhraseMatch.parse(List.of(
      map("id", "wake", "say", List.of("hey jevons", "hey jevens"), "more", true, "within", true,
          "anywhere", true),
      map("id", "next", "say", List.of("next topic")),
      map("id", "goto", "say", List.of("go to"), "more", true)));

  @Test
  public void onlyAnOnChoiceOrAMissingRowCanPrepareTheService() {
    assertTrue(WakeService.mayPrepare(List::of));
    assertTrue(WakeService.mayPrepare(() -> List.of(map("listening", 1L))));
    assertFalse(WakeService.mayPrepare(() -> List.of(map("listening", 0L))));
    assertFalse(WakeService.mayPrepare(() -> List.of(map("listening", "bad"))));
    assertFalse(WakeService.mayPrepare(() -> null));
    assertFalse(WakeService.mayPrepare(() -> { throw new IllegalArgumentException("unreadable"); }));
  }

  @Test
  public void behindTheAppOnlyThePhraseMarkedAnywhereIsHeard() {
    assertNull(PhraseMatch.match(phrases, "Next topic", false));
    assertNull(PhraseMatch.match(phrases, "go to the shops", false));
    assertEquals("wake", PhraseMatch.match(phrases, "Hey Jevons", false).id);
    assertEquals("next", PhraseMatch.match(phrases, "Next topic.", true).id);
  }

  @Test
  public void whatFollowsThePhraseComesBackAsItWasSaid() {
    PhraseMatch.Hit hit = PhraseMatch.match(phrases, "Hey, Jevon's! Tell the worker: rebase T3-Code.", false);
    assertEquals("wake", hit.id);
    assertEquals("hey jevons", hit.said);
    assertEquals("Tell the worker: rebase T3-Code.", hit.rest);
    assertEquals("", PhraseMatch.match(phrases, "hey jevens", false).rest);
  }

  @Test
  public void aPhraseMayComeAfterOtherWordsOnlyWhenItSaysSo() {
    assertEquals("wake", PhraseMatch.match(phrases, "so anyway hey jevens next topic", false).id);
    assertEquals("next topic", PhraseMatch.match(phrases, "so anyway hey jevens next topic", true).rest);
    assertNull(PhraseMatch.match(phrases, "and the next topic", true));
  }

  @Test
  public void aCommandIsTheWholeOfWhatWasSaid() {
    assertNull(PhraseMatch.match(phrases, "next topic please and thank you", true));
    assertEquals("the shops", PhraseMatch.match(phrases, "Go to the shops", true).rest);
  }

  @Test
  public void wordsThatOnlyResembleThePhraseAreNotIt() {
    assertNull(PhraseMatch.match(phrases, "hey Evans", false));
    assertNull(PhraseMatch.match(phrases, "they jevons", false));
    assertNull(PhraseMatch.match(phrases, "", false));
    assertNull(PhraseMatch.match(phrases, "hey", false));
  }

  /** "Jevons, mic off" as the module registers it: one phrase a heard form (wake_words.json). */
  private static List<PhraseMatch.Phrase> micOff(Map<String, Object> table, boolean withWake) {
    java.util.ArrayList<Object> specs = new java.util.ArrayList<>();
    if (withWake)
      specs.add(map("id", "wake", "like", table.get("pattern"), "more", true, "within", true, "anywhere", true));
    for (Object like : list(table.get("mic_off_like")))
      specs.add(map("id", "mic_off", "like", like, "more", true, "within", true, "anywhere", true, "busy", true,
          "stay", true));
    return PhraseMatch.parse(specs);
  }

  @Test
  public void micOffIsHeardWhereverItFallsAndOnlyAfterTheName() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> all = micOff(table, true);
    for (Object said : list(table.get("mic_off"))) {
      PhraseMatch.Hit hit = PhraseMatch.first(all, str(said), false);
      // ("Hey Jevons, mic off" is the wake, by the host's earliest rule: the module reads its text.)
      assertNotNull(str(said), hit);
      assertNotNull(str(said), PhraseMatch.first(PhraseMatch.busy(all), str(said), false));
    }
    for (Object said : list(table.get("not_mic_off"))) {
      PhraseMatch.Hit hit = PhraseMatch.first(PhraseMatch.busy(all), str(said), false);
      assertNull(str(said), hit);
    }
  }

  @Test
  public void whileTheAppListensOnlyTheBusyPhrasesAreHeardAndTheyStayWhereTheAppIs() throws Exception {
    List<PhraseMatch.Phrase> all = micOff(table(), true);
    List<PhraseMatch.Phrase> busy = PhraseMatch.busy(all);
    assertFalse(busy.isEmpty());
    for (PhraseMatch.Phrase p : busy) {
      assertEquals("mic_off", p.id);
      assertTrue(p.stay);
      assertTrue(p.firstSpelling().busy);
    }
    assertNull("the wake phrase is not heard in the app's own dictation",
        PhraseMatch.first(busy, "and then hey jevons what's on", false));
    assertEquals("mic_off", PhraseMatch.first(busy, "and then Jevons might off", false).id);
    assertFalse(PhraseMatch.named(all, "wake").busy);
    assertTrue(PhraseMatch.named(all, "mic_off").stay);
    assertTrue(PhraseMatch.busy(phrases).isEmpty());
  }

  /** The table both matchers answer to: the lab devices' spellings wake, other names do not. */
  private static Map<String, Object> table() throws Exception {
    // (Files.readString is not on the classpath the Android tests compile against.)
    return Values.obj(Values.decode(new String(java.nio.file.Files.readAllBytes(
        java.nio.file.Path.of("../../internal/padmod/wake_words.json")),
        java.nio.charset.StandardCharsets.UTF_8)));
  }

  private static List<PhraseMatch.Phrase> wake(Object pattern) {
    return wake(pattern, null);
  }

  private static List<PhraseMatch.Phrase> wake(Object pattern, Object confirm) {
    return wake(pattern, confirm, null);
  }

  private static List<PhraseMatch.Phrase> wake(Object pattern, Object confirm, Object near) {
    return PhraseMatch.parse(List.of(
        map("id", "wake", "say", List.of("hey jevons"), "like", pattern, "confirm", confirm, "near", near,
            "more", true, "within", true, "anywhere", true),
        map("id", "next", "say", List.of("next topic"))));
  }

  @Test
  public void theNameIsHeardAsTheRecognisersSpellItAndNoOtherName() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> phrases = wake(table.get("pattern"));
    List<String> wrong = new java.util.ArrayList<>();
    for (Object heard : Values.list(table.get("wake")))
      for (boolean front : new boolean[] {true, false})
        if (PhraseMatch.match(phrases, (String) heard, front) == null)
          wrong.add("did not wake: " + heard);
    for (Object heard : Values.list(table.get("not_wake")))
      for (String said : new String[] {(String) heard, "so then " + heard + " is coming"})
        if (PhraseMatch.match(phrases, said, true) != null)
          wrong.add("woke: " + said);
    assertEquals(List.of(), wrong);
    PhraseMatch.Hit hit = PhraseMatch.match(phrases, "OK. Hey Gevans, what is on today?", false);
    assertEquals("hey gevans", hit.said);
    assertEquals("what is on today?", hit.rest);
  }

  /** A host from before patterns hears the listed forms only, and takes no more than its cap. */
  @Test
  public void everyFormGivenToAnOlderHostIsKept() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> phrases = PhraseMatch.parse(List.of(
        map("id", "wake", "say", table.get("plain_say"), "more", true, "within", true, "anywhere", true)));
    assertEquals(Values.list(table.get("plain_say")).size(), phrases.get(0).forms.size());
    for (Object heard : Values.list(table.get("older_wake")))
      assertNotNull("did not wake: " + heard, PhraseMatch.match(phrases, (String) heard, false));
  }

  @Test
  public void theNoticeSaysWhyNothingIsHeard() {
    WakeService.Config c = WakeService.parse(map("notice",
        map("text", "Listening", "shared", "Paused for another app")));
    assertEquals("Listening", WakeService.noticeText(c, "", false));
    assertEquals("Paused for another app", WakeService.noticeText(c, "", true));
    assertEquals("the microphone could not be opened",
        WakeService.noticeText(c, "the microphone could not be opened", true));
    assertEquals("Listening", WakeService.noticeText(c, "", false));
  }

  @Test
  public void aKeyedHashNeedsItsKey() {
    byte[] one = new byte[32], other = new byte[32];
    other[0] = 1;
    String id = KeyedHash.of(one, "02:00:00:AA:BB:01");
    assertTrue(id.matches("[0-9a-f]{64}"));
    assertEquals(id, KeyedHash.of(one, "02:00:00:AA:BB:01"));
    assertNotEquals(id, KeyedHash.of(one, "02:00:00:AA:BB:02"));
    assertNotEquals(id, KeyedHash.of(other, "02:00:00:AA:BB:01"));
  }

  @Test
  public void onlyTheRecognisersFirstReadingIsHeard() throws Exception {
    List<PhraseMatch.Phrase> phrases = wake(table().get("pattern"), table().get("confirm"));
    assertEquals("wake", PhraseMatch.first(phrases, "Hey Gevans\nhey everyone", false).id);
    // Leaning towards the phrase, it offers it as another guess at speech that was not it.
    assertNull(PhraseMatch.first(phrases, "Hey everyone\nHey Jevons", false));
    assertNull(PhraseMatch.first(phrases, "", false));
  }

  @Test
  public void evansFirstWakesOnlyWhenAnotherReadingIsTheName() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> phrases = wake(table.get("pattern"), table.get("confirm"));
    assertEquals("wake", PhraseMatch.first(phrases, "Hey Evans\nHey Gevans\nHey jeevans", false).id);
    assertEquals("what is on today?",
        PhraseMatch.first(phrases, "Hey Evans, what is on today?\nHey Gevans, what is on today?", false).rest);
    assertEquals("wake", PhraseMatch.first(phrases, "Hey Evens\nHey jevens", false).id);
    // A bare Evans, with no j/g/ch reading beside it, is someone else's name.
    assertNull(PhraseMatch.first(phrases, "Hey Evans", false));
    assertNull(PhraseMatch.first(phrases, "Hey Evans\nHey Evan", false));
    assertNull(PhraseMatch.first(phrases, "Hey Bevans\nHey Evans", false));
    // Any later reading matching strictly is not enough: the first must be the confirm spelling.
    assertNull(PhraseMatch.first(phrases, "Hey everyone\nHey Jevons", false));
  }

  @Test
  public void aConfirmedWakeKeepsTheFirstReadingsWords() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> phrases = wake(table.get("pattern"), table.get("confirm"));
    // The later reading only says which phrase it was: it is the recogniser's worse guess at the rest.
    PhraseMatch.Hit hit = PhraseMatch.first(phrases,
        "Hey Evans, can you pass the salt?\nHey Gevans, can you pass the sword?", false);
    assertEquals("can you pass the salt?", hit.rest);
    assertEquals("hey evans", hit.said);
    // Nor is it cut short when the later reading is.
    assertEquals("what is on today?",
        PhraseMatch.first(phrases, "Hey Evans, what is on today?\nHey Jevons", false).rest);
  }

  /** A near-miss is not a wake. A wake, including one a later reading confirmed, is not a near-miss. */
  @Test
  public void aNearMissIsHeardAgainAndIsNotAWake() throws Exception {
    Map<String, Object> table = table();
    List<PhraseMatch.Phrase> phrases = wake(table.get("pattern"), table.get("confirm"), table.get("near"));
    for (String heard : List.of("Hey Evans", "Hey Givens", "Hey Devon", "Hey Devons", "Hey Evens", "Hey Devin")) {
      assertNull(heard, PhraseMatch.first(phrases, heard, false));
      assertEquals(heard, "wake", PhraseMatch.near(phrases, heard, false).id);
    }
    for (String heard : List.of("Hey Kevin's", "Hey everyone", "Hey seven", "Hey Bevans", "Hey Siri", "Hey Delon")) {
      assertNull(heard, PhraseMatch.first(phrases, heard, false));
      assertNull(heard, PhraseMatch.near(phrases, heard, false));
    }
    assertEquals("wake", PhraseMatch.first(phrases, "Hey Jevons", false).id);
    assertNull(PhraseMatch.near(phrases, "Hey Jevons", false));
    assertEquals("wake", PhraseMatch.first(phrases, "Hey Evans\nHey Gevans", false).id);
    assertNull(PhraseMatch.near(phrases, "Hey Evans\nHey Gevans", false));
    // Only the start of a stretch is held: a near-miss said later is other talk.
    assertNotNull(PhraseMatch.near(phrases, "okay so, hey Evans", false));
    assertNull(PhraseMatch.near(phrases, "then I said hey Devon are you coming", false));
    assertEquals("what is on today", PhraseMatch.near(phrases, "Hey Evans, what is on today", false).rest);
    // The second hearing says only whether it was that phrase.
    assertTrue(PhraseMatch.says(phrases, "wake", "Hey Jevons, what is", false));
    assertFalse(PhraseMatch.says(phrases, "wake", "Hey Evans", false));
    assertFalse("another phrase", PhraseMatch.says(phrases, "wake", "next topic", true));
  }

  @Test
  public void aPatternIsAWholeWordAndABadOneIsRefused() {
    List<PhraseMatch.Phrase> phrases = PhraseMatch.parse(List.of(
        map("id", "x", "like", List.of("ab|cd"), "within", true, "more", true)));
    assertEquals("x", PhraseMatch.match(phrases, "one cd two", true).id);
    assertNull(PhraseMatch.match(phrases, "abacus", true));
    assertThrows(IllegalArgumentException.class,
        () -> PhraseMatch.parse(List.of(map("id", "x", "like", List.of("(")))));
  }

  @Test
  public void anotherAppsMicrophoneIsNotOurOwnNorTheDevicesSound() {
    assertTrue(WakeEars.otherRecorder(45, android.media.MediaRecorder.AudioSource.MIC, 37));
    assertFalse(WakeEars.otherRecorder(37, android.media.MediaRecorder.AudioSource.VOICE_RECOGNITION, 37));
    assertFalse(WakeEars.otherRecorder(45, android.media.MediaRecorder.AudioSource.REMOTE_SUBMIX, 37));
    assertFalse(WakeEars.otherRecorder(45, 1999, 37));
  }

  @Test
  public void theRecogniserLeansOnlyToWhatIsHeardNow() {
    assertEquals(List.of("hey jevons", "hey jevens"), PhraseMatch.forms(phrases, false, 100));
    assertEquals(4, PhraseMatch.forms(phrases, true, 100).size());
  }

  @Test
  public void aVoiceOpensTheGateAndARoomDoesNot() {
    WakeEars.Gate gate = new WakeEars.Gate();
    for (int i = 0; i < 500; i++)
      assertFalse("a steady room is not a voice", gate.take(100 + (i % 7)));
    boolean voiced = false;
    for (int i = 0; i < 6; i++)
      voiced = gate.take(3000);
    assertTrue(voiced);
    for (int i = 0; i < WakeEars.QUIET_FRAMES; i++)
      gate.take(100);
    assertEquals(WakeEars.QUIET_FRAMES, gate.quietFrames());
    // A room that became loud is learned: it stops reading as a voice.
    WakeEars.Gate noisy = new WakeEars.Gate();
    int opened = 0;
    for (int i = 0; i < 50 * 120; i++) {
      if (noisy.take(900))
        opened++;
      if (noisy.voiced && noisy.quietFrames() == 0 && i % 600 == 599)
        noisy.rest();
    }
    assertFalse("two minutes of a loud room still reads as a voice", noisy.take(900));
  }

  /**
   * A car's steady noise, and four phrases said over it. Told the room the way the wake loop
   * tells it, each phrase is its own stretch. The gate alone never ends the first one, so the
   * twelve-second limit is what cuts the noise, and the phrases are not stretches of their own.
   */
  @Test
  public void aSteadyNoiseIsCutIntoThePhrasesSaidOverIt() {
    java.util.Random random = new java.util.Random(19);
    double[] levels = new double[50 * 20];
    for (int f = 0; f < levels.length; f++) {
      int since = f - 300;
      boolean said = since >= 0 && since < 4 * 135 && since % 135 < 50;
      levels[f] = said ? 3000 : 500 + random.nextGaussian() * 15;
    }
    assertEquals(4, wakeStretches(levels, true));
    assertEquals(2, wakeStretches(levels, false));
  }

  /** How many stretches the wake loop would open on these levels. */
  private static int wakeStretches(double[] levels, boolean told) {
    WakeEars.Gate gate = new WakeEars.Gate();
    Takes.Room room = new Takes.Room();
    int found = 0, length = 0;
    boolean open = false;
    for (double level : levels) {
      if (told)
        gate.room = room.take(level);
      boolean voiced = gate.take(level);
      if (!open) {
        if (!voiced)
          continue;
        open = true;
        length = 0;
        found++;
        continue;
      }
      if (gate.quietFrames() >= WakeEars.QUIET_FRAMES || ++length >= WakeEars.MOST_FRAMES) {
        open = false;
        gate.rest();
      }
    }
    return found;
  }
}
