// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.map;
import static org.junit.Assert.*;

import java.util.List;
import org.junit.Test;

/** A phrase is heard when the recogniser paused after it and wrote on (the owner's car, 2026-12-25). */
public class SegmentsTest {
  private static final List<PhraseMatch.Phrase> PHRASES = PhraseMatch.parse(List.of(
      map("id", "wake", "say", List.of("hey jevons"), "like", List.of("hey", "(?:j|g)ev[ao]ns"),
          "confirm", List.of("hey", "evans"), "more", true, "within", true, "anywhere", true),
      map("id", "open", "say", List.of("open otherapp"))));

  private static Segments segments() {
    return new Segments(r -> PhraseMatch.first(PHRASES, r, true) != null);
  }

  private static PhraseMatch.Hit hit(String readings) {
    return PhraseMatch.first(PHRASES, readings, true);
  }

  /** The very callbacks of a lab S21 given "Hey Jevons" and then other talk. */
  @Test
  public void talkAfterThePhraseDoesNotLoseIt() {
    Segments s = segments();
    for (String p : new String[] {"Hey", "Hey Gev", "Hey Gevans"})
      assertFalse(s.partial(p));
    assertTrue("known as soon as its segment ends", s.partial("Hey Gevans\nHey Jevans\nHey Jevis"));
    assertFalse(s.partial("The"));
    assertFalse(s.partial("The roadwork start again"));
    PhraseMatch.Hit hit = hit(s.result("The roadwork start again after the bridge"));
    assertEquals("wake", hit.id);
    assertEquals("The roadwork start again after the bridge", hit.rest);
  }

  @Test
  public void aSecondReadingStillConfirmsTheFirst() {
    Segments s = segments();
    assertTrue(s.partial("Hey Evans\nHey Gevans"));
    s.partial("what is on");
    assertEquals("what is on today", hit(s.result("what is on today")).rest);
  }

  @Test
  public void aRecogniserThatOffersOneReadingIsSeenToBeginAgain() {
    Segments s = segments();
    s.partial("Hey Jevons");
    assertTrue(s.partial("The"));
    assertEquals("The road", hit(s.result("The road")).rest);
  }

  @Test
  public void aRevisedPartialIsNotAPhrase() {
    Segments s = segments();
    assertFalse(s.partial("Hey Jevons"));
    assertFalse(s.partial("Hey Kevin's"));
    assertFalse(s.partial("Hey"));
    assertFalse(s.found());
    assertNull(hit(s.result("Hey Kevin's here")));
  }

  @Test
  public void oneSegmentIsAsItWas() {
    Segments s = segments();
    s.partial("Hey Gevans what is");
    assertEquals("Hey Gevans what is on\nx", s.result("Hey Gevans what is on\nx"));
    assertEquals("an empty final leaves what was written", "Hey Gevans what is", s.result(""));
  }

  @Test
  public void theFinalOfTheSameSegmentIsNotSaidTwice() {
    Segments s = segments();
    s.partial("Hey Gevans what is on\nHey Jevans what is on");
    assertEquals("what is on", hit(s.result("Hey Gevans what is on")).rest);
    assertEquals("what is on", hit(s.result("")).rest);
  }

  private static int hear(Segments s, String now) {
    s.partial(now);
    PhraseMatch.Hit hit = hit(now);
    return s.follow(hit != null && !hit.rest.isBlank());
  }

  @Test public void continuousSpeechDoesNotWaitForTheTwelveSecondCut() {
    Segments s = segments();
    assertEquals(0, hear(s, "The road ahead hey Jevons"));
    int timer = hear(s, "The road ahead hey Jevons find");
    assertTrue(timer > 0);
    assertEquals(0, hear(s, "The road ahead hey Jevons find a park"));
    assertEquals("find a park", hit(s.due(timer)).rest);
    assertEquals(0, hear(s, "The road ahead hey Jevons find a park\nhey Jevons find a park"));
    assertEquals(0, hear(s, "near here"));
    assertEquals("find a park near here", hit(s.due(timer)).rest);
  }

  @Test public void correctedWakeCannotFireAndASecondWakeGetsItsOwnTime() {
    Segments s = segments();
    int first = hear(s, "Hey Jevons go");
    assertEquals(0, hear(s, "Hey Kevin's going"));
    assertEquals("", s.due(first));
    int next = hear(s, "Hey Kevin's going hey Jevons check");
    assertEquals("", s.due(first));
    assertEquals("check", hit(s.due(next)).rest);
    assertEquals(0, hear(segments(), "open otherapp"));
  }

  @Test
  public void aCommandKeepsItsOwnWords() {
    Segments s = segments();
    assertTrue(s.partial("open otherapp\nopen autograph"));
    s.partial("the road");
    assertEquals("open", hit(s.result("the road is long")).id);
  }
}
