// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** A module's lead-in, as the host takes it: none unless asked, and never unbounded. */
public class LeadInTest {
  @Test public void noneUnlessAsked() {
    assertEquals(0, LeadIn.millis(0));
    assertEquals(0, LeadIn.millis(-1));
    assertEquals(0, LeadIn.millis(Double.NaN));
  }
  @Test public void asked() {
    assertEquals(500, LeadIn.millis(0.5));
  }
  @Test public void bounded() {
    assertEquals(Math.round(LeadIn.MAX_SECONDS * 1000), LeadIn.millis(60));
    assertEquals(Math.round(LeadIn.MAX_SECONDS * 1000), LeadIn.millis(Double.POSITIVE_INFINITY));
  }
  @Test public void ditherIsInaudibleButNotZero() {
    assertTrue(LeadIn.DITHER > 0);
    // Below -70 dBFS: about 1/3000 of full scale.
    assertTrue(LeadIn.DITHER < Short.MAX_VALUE / 3000);
  }
}
