// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** The rule's own edges. Whole journeys are in LocationReplayTest. */
public class LocationRateTest {
  private static final double LAT = -33.8568, LON = 151.2153;

  private static double north(double metres) {
    return LAT + Math.toDegrees(metres / 6371000);
  }

  private static LocationRate started() {
    LocationRate rate = new LocationRate();
    assertFalse("nothing to send", rate.due(0));
    rate.note(LAT, LON, 5, 0);
    assertTrue("the first position goes at once", rate.due(0));
    rate.sent(rate.mark(0));
    return rate;
  }

  @Test
  public void theThresholdFallsSmoothlyFromFiveMinutesToTheFloor() {
    assertEquals(300, LocationRate.threshold(0), 0);
    assertEquals(150, LocationRate.threshold(20), 0);
    assertEquals(10, LocationRate.threshold(5000), 0);
    double was = 300;
    for (double d = 1; d < 2000; d++) {
      double now = LocationRate.threshold(d);
      assertTrue("a step at " + d, now <= was && was - now < 15);
      was = now;
    }
  }

  @Test
  public void theFurtherItGoesTheSoonerItSends() {
    double[] metres = {0, 40, 280};
    int[] after = {300, 100, 20};
    for (int i = 0; i < metres.length; i++) {
      LocationRate rate = started();
      for (int t = 1; t < after[i]; t++) {
        rate.note(north(metres[i] + 1), LON, 1, t);
        assertFalse(metres[i] + " m sent at " + t, t < after[i] * 0.85 && rate.due(t));
      }
      rate.note(north(metres[i]), LON, 1, after[i] + 5);
      assertTrue(metres[i] + " m not sent", rate.due(after[i] + 5));
    }
  }

  @Test
  public void aFixNoBetterThanItsOwnErrorIsNotMovement() {
    LocationRate rate = new LocationRate();
    rate.note(LAT, LON, 25, 0);
    rate.sent(rate.mark(0));
    rate.note(north(45), LON, 25, 30);
    assertEquals(0, rate.distance(), 0);
    assertFalse(rate.due(290));
    assertTrue(rate.due(300));
  }

  @Test
  public void aGoodFixSoonReplacesARoughFirstOne() {
    LocationRate rate = new LocationRate();
    rate.note(LAT, LON, 1500, 0);
    rate.sent(rate.mark(0));
    rate.note(north(400), LON, 8, 4);
    assertTrue(rate.due(10));
  }

  @Test
  public void aPositionTheHostDidNotTakeIsStillDue() {
    LocationRate rate = started();
    rate.note(north(400), LON, 5, 20);
    assertTrue(rate.due(20));
    rate.note(north(420), LON, 5, 25);
    assertTrue("no send succeeded, so it is still owed", rate.due(25));
    rate.sent(rate.mark(25));
    assertFalse(rate.due(25));
    assertFalse("the same fix again is not news", rate.due(9999));
  }

  @Test
  public void lateMeansSoonWhenFastAndNeverPastSixAndAHalfMinutes() {
    LocationRate rate = started();
    assertEquals(130, rate.every(0));
    for (int t = 5; t <= 60; t += 5)
      rate.note(north(30 * t), LON, 5, t);
    assertTrue("a phone lost on a highway shows late in under two minutes", 3 * rate.every(60) <= 120);
  }

  @Test
  public void settingOffLooksCloselyThenSettles() {
    LocationRate rate = started();
    assertEquals(LocationRate.SAMPLE_MAX_S, rate.sampleS(0), 0);
    rate.setOff(100);
    assertTrue(rate.sampleS(100) < 10);
    assertEquals(LocationRate.SAMPLE_MAX_S, rate.sampleS(500), 0);
  }

  @Test
  public void oneWildFixIsForgottenInMinutes() {
    LocationRate rate = started();
    rate.note(north(700_000), LON, 20, 30);
    rate.note(LAT, LON, 5, 60);
    int t = 60;
    rate.sent(rate.mark(t));
    int sends = 0;
    for (; t < 3600; t += 5) {
      rate.note(LAT, LON, 5, t + 1);
      if (rate.due(t + 1)) {
        rate.sent(rate.mark(t + 1));
        sends++;
      }
    }
    assertTrue("a resting phone sent " + sends + " times in the hour after", sends <= 18);
    assertEquals(130, rate.every(t));
  }

  @Test
  public void anOlderFixIsRefusedAndResetForgets() {
    LocationRate rate = started();
    rate.note(north(400), LON, 5, 60);
    assertFalse(rate.note(LAT, LON, 5, 30));
    rate.reset();
    assertFalse(rate.due(1000));
    assertEquals(LocationRate.SAMPLE_MAX_S, rate.sampleS(1000), 0);
    assertTrue(rate.note(LAT, LON, 5, 30));
    assertTrue(rate.due(30));
  }
}
