// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

public final class SwipeWatchTest {
  // 200 dp at 2.625 px/dp, in 300 ms, three times as far across as up or down.
  private static final float MIN = 525;
  private static final long MAX_MS = 300;
  private static final float RATIO = 3;

  private static SwipeWatch.Verdict decide(float dx, float dy, long ms) {
    return SwipeWatch.decide(dx, dy, ms, MIN, MAX_MS, RATIO, true, true);
  }

  @Test
  public void aFastLongLevelSwipeIsOneInItsDirection() {
    assertEquals(SwipeWatch.Verdict.RIGHT, decide(600, 40, 180));
    assertEquals(SwipeWatch.Verdict.LEFT, decide(-600, -40, 180));
  }

  @Test
  public void aDragThatHasNotGoneFarEnoughIsStillPending() {
    assertEquals(SwipeWatch.Verdict.PENDING, decide(300, 0, 100));
    assertEquals(SwipeWatch.Verdict.PENDING, decide(-524, 0, 100));
  }

  @Test
  public void aSlowDragIsNeverOne() {
    // A caret dragged or words selected across the field, however far.
    assertEquals(SwipeWatch.Verdict.NEVER, decide(700, 0, 301));
    assertEquals(SwipeWatch.Verdict.NEVER, decide(100, 0, 900));
  }

  @Test
  public void aDiagonalDragIsNotOneUntilItLevelsOut() {
    assertEquals(SwipeWatch.Verdict.PENDING, decide(600, 300, 200));
    assertEquals(SwipeWatch.Verdict.PENDING, decide(600, 201, 200));
    assertEquals(SwipeWatch.Verdict.RIGHT, decide(600, 200, 200));
  }

  @Test
  public void aDirectionNotAskedForIsNeverOne() {
    assertEquals(SwipeWatch.Verdict.NEVER, SwipeWatch.decide(-600, 0, 100, MIN, MAX_MS, RATIO, false, true));
    assertEquals(SwipeWatch.Verdict.NEVER, SwipeWatch.decide(600, 0, 100, MIN, MAX_MS, RATIO, true, false));
  }

  @Test
  public void aWatchReportsTheSwipeOnceWithWhereItWent() {
    SwipeWatch w = new SwipeWatch(MIN, MAX_MS, RATIO, true, true);
    w.down(100, 500);
    assertEquals(SwipeWatch.Verdict.PENDING, w.move(300, 510, 60));
    assertEquals(SwipeWatch.Verdict.RIGHT, w.move(700, 520, 140));
    assertEquals(600, w.dx, 0.01);
    assertEquals(20, w.dy, 0.01);
    assertEquals(140, w.ms);
    // The rest of that touch is not another swipe.
    assertEquals(SwipeWatch.Verdict.NEVER, w.move(900, 520, 200));
  }

  @Test
  public void aSecondFingerEndsIt() {
    SwipeWatch w = new SwipeWatch(MIN, MAX_MS, RATIO, true, true);
    w.down(100, 500);
    w.abandon();
    assertEquals(SwipeWatch.Verdict.NEVER, w.move(800, 500, 100));
  }

  @Test
  public void aTouchThatTookTooLongStaysDeadEvenIfItSpeedsUp() {
    SwipeWatch w = new SwipeWatch(MIN, MAX_MS, RATIO, true, true);
    w.down(0, 0);
    assertEquals(SwipeWatch.Verdict.NEVER, w.move(100, 0, 400));
    assertEquals(SwipeWatch.Verdict.NEVER, w.move(900, 0, 410));
  }
}
