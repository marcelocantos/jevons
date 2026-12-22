// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

public final class PanScrollViewTest {
  @Test
  public void aDragTwiceAsFarAcrossAsUpOrDownIsSideways() {
    assertTrue(PanScrollView.sideways(-100, 10));
    assertTrue(PanScrollView.sideways(-100, -40));
    assertTrue(PanScrollView.sideways(-30, 0));
  }

  @Test
  public void aDiagonalOrVerticalDragIsTheScrolls() {
    assertFalse(PanScrollView.sideways(-100, 50));
    assertFalse(PanScrollView.sideways(-100, 100));
    assertFalse(PanScrollView.sideways(-10, 100));
    assertFalse(PanScrollView.sideways(0, 30));
  }

  private static final float SLOP = 8;

  @Test
  public void aDragThatHasNotLeftTheSlopIsUndecided() {
    assertEquals(PanScrollView.Drag.UNDECIDED, PanScrollView.decide(-5, 5, SLOP));
  }

  @Test
  public void aClearlyVerticalStartIsTheScrollsAtOnce() {
    assertEquals(PanScrollView.Drag.VERTICAL, PanScrollView.decide(0, 12, SLOP));
    assertEquals(PanScrollView.Drag.VERTICAL, PanScrollView.decide(-3, 12, SLOP));
  }

  @Test
  public void aRightwardDragIsTheScrolls() {
    assertEquals(PanScrollView.Drag.VERTICAL, PanScrollView.decide(30, 2, SLOP));
  }

  @Test
  public void aLeftwardSwipeThatWobblesUpFirstIsNotLostToTheScroll() {
    // The finger went 12 across and 12 up on the first sample, then straightened out.
    assertEquals(PanScrollView.Drag.UNDECIDED, PanScrollView.decide(-12, 12, SLOP));
    assertEquals(PanScrollView.Drag.UNDECIDED, PanScrollView.decide(-20, 14, SLOP));
    assertEquals(PanScrollView.Drag.SIDEWAYS, PanScrollView.decide(-40, 14, SLOP));
  }

  @Test
  public void aLeftwardDragThatKeepsGoingUpIsTheScrollsInTheEnd() {
    assertEquals(PanScrollView.Drag.VERTICAL, PanScrollView.decide(-20, 40, SLOP));
  }
}
