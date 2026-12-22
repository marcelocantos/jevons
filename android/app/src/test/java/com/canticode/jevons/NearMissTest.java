// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** A near-miss's audio goes once, and the words that come back count only for it, only now. */
public class NearMissTest {
  private static NearMiss.Miss miss() {
    return new NearMiss.Miss(new PhraseMatch.Hit("wake", "hey evans", "what is on"),
        "Hey Evans, what is on", new byte[] {1, 2}, null);
  }

  @Test
  public void theAudioIsTakenOnceAndOnlyByWhoAsksWhileTold() {
    NearMiss slot = new NearMiss();
    assertNull(slot.take());
    NearMiss.Miss one = miss();
    assertTrue(slot.offer(one, 0));
    assertSame(one, slot.take());
    assertNull("a second ask", slot.take());
    assertArrayEquals(new byte[] {1, 2}, NearMiss.audio(one));
    assertNull("the audio is handed over once", NearMiss.audio(one));
    slot.done(one);
    NearMiss.Miss unasked = miss();
    assertTrue(slot.offer(unasked, 0));
    slot.told(unasked);
    assertNull("not asked for while it was told", slot.take());
    assertNull("and its audio is let go", NearMiss.audio(unasked));
  }

  @Test
  public void oneIsHeardAgainAtATime() {
    NearMiss slot = new NearMiss();
    NearMiss.Miss first = miss();
    slot.offer(first, 0);
    slot.take();
    slot.told(first);
    NearMiss.Miss second = miss();
    assertFalse(slot.offer(second, 1000));
    assertNull(slot.take());
    assertSame(first, slot.confirm(first, 3000));
    assertTrue(slot.offer(second, 3000));
    // One that was never answered does not block the next for good.
    slot.take();
    assertTrue(slot.offer(miss(), 3000 + NearMiss.LIFE_MS + 1));
  }

  @Test
  public void aConfirmCountsOnceWhileFreshAndUndisturbed() {
    NearMiss slot = new NearMiss();
    NearMiss.Miss one = miss();
    assertNull("nothing was heard", slot.confirm(one, 0));
    slot.offer(one, 0);
    assertNull("nothing was sent", slot.confirm(one, 0));
    slot.take();
    assertNull("outside a callback", slot.confirm(null, 0));
    assertSame(one, slot.confirm(one, NearMiss.LIFE_MS));
    assertNull("once", slot.confirm(one, NearMiss.LIFE_MS));

    slot.offer(miss(), 0);
    assertNull("too late", slot.confirm(slot.take(), NearMiss.LIFE_MS + 1));

    slot.offer(miss(), NearMiss.LIFE_MS + 1);
    NearMiss.Miss dropped = slot.take();
    slot.drop();
    assertNull("a phrase, a listen or a stop came between", slot.confirm(dropped, NearMiss.LIFE_MS + 2));

    slot.offer(miss(), 0);
    NearMiss.Miss answered = slot.take();
    slot.done(answered);
    assertNull("its answer has been and gone", slot.confirm(answered, 1));
  }

  @Test
  public void staleAnswerAfterDrop() {
    replaceWhileHearing(true);
  }

  @Test
  public void staleAnswerAfterExpiry() {
    replaceWhileHearing(false);
  }

  private void replaceWhileHearing(boolean drop) {
    NearMiss slot = new NearMiss();
    assertTrue(slot.offer(miss(), 0));
    NearMiss.Miss first = slot.take();
    if (drop)
      slot.drop();
    long now = drop ? 1 : NearMiss.LIFE_MS + 1;
    assertTrue(slot.offer(miss(), now));
    NearMiss.Miss second = slot.take();
    assertNotNull(second);
    // Both matching and nonmatching text must be refused before the phrase check.
    assertNull("the earlier answer must not claim the replacement", slot.confirm(first, now));
    slot.done(first);
    assertSame(second, slot.confirm(second, now));
  }
}
