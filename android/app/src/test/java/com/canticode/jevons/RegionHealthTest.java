// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** A phone that is not watching must never say that it is. */
public class RegionHealthTest {
  @Test
  public void aLateMotionAnswerDoesNotHideAFailedCircle() {
    RegionHealth h = new RegionHealth();
    h.begin(true, true);
    h.fence(false);
    assertEquals(RegionHealth.FAILED, h.status());
    h.motion(true);
    assertEquals(RegionHealth.FAILED, h.status());
  }

  @Test
  public void watchingNeedsBothAnswers() {
    RegionHealth h = new RegionHealth();
    h.begin(true, true);
    assertEquals("registering", h.status());
    h.motion(true);
    assertEquals("registering", h.status());
    h.fence(true);
    assertEquals("watching", h.status());
  }

  @Test
  public void withoutMotionTheCirclesAloneAreRegionsOnly() {
    RegionHealth h = new RegionHealth();
    h.begin(false, true);
    assertEquals("registering", h.status());
    h.fence(true);
    assertEquals("regions only", h.status());
  }

  @Test
  public void aCircleNobodyConfirmedIsAFailureNotAWatch() {
    RegionHealth h = new RegionHealth();
    h.begin(true, true);
    h.motion(true);
    h.timedOut();
    assertEquals(RegionHealth.FAILED, h.status());
  }

  @Test
  public void unconfirmedMotionIsOnlyMissing() {
    RegionHealth h = new RegionHealth();
    h.begin(true, true);
    h.fence(true);
    h.timedOut();
    assertEquals("regions only", h.status());
  }

  @Test
  public void aFailureIsRetriedAFewTimesThenLeftVisible() {
    RegionHealth h = new RegionHealth();
    h.begin(true, true);
    h.fence(false);
    assertEquals(30_000, h.nextRetry());
    h.begin(true, false);
    h.fence(false);
    assertEquals(120_000, h.nextRetry());
    h.begin(true, false);
    h.fence(false);
    assertEquals(600_000, h.nextRetry());
    assertEquals(-1, h.nextRetry());
    assertEquals(RegionHealth.FAILED, h.status());
    // New circles, or a success, start the count again.
    h.begin(true, true);
    assertEquals(30_000, h.nextRetry());
  }

  /** A removal Play refused is tried once more, then said, not spun forever. */
  @Test
  public void aRefusedRemovalIsTriedOnce() {
    RegionHealth h = new RegionHealth();
    assertTrue(h.retryRemoval());
    assertFalse(h.retryRemoval());
    h.begin(true, true);
    assertTrue(h.retryRemoval());
  }
}
