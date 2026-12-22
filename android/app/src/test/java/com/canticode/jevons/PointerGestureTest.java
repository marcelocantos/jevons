// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** Gesture ids stay stable for the finger that is down and change for the next one. */
public final class PointerGestureTest {
  @Test
  public void aNewFingerIsANewGestureAndTheLiftClearsIt() {
    PointerGesture gestures = new PointerGesture();
    assertEquals(0, gestures.current());
    assertEquals(1, gestures.down(4));
    assertEquals(1, gestures.current());
    assertEquals(1, gestures.id(4));
    assertEquals(0, gestures.id(9));
    gestures.up(4);
    assertEquals(0, gestures.current());
    assertEquals(0, gestures.id(4));
    assertEquals(2, gestures.down(4));
    assertEquals(2, gestures.id(4));
  }

  @Test
  public void aSecondFingerKeepsALiveGestureWhenTheLatestLifts() {
    PointerGesture gestures = new PointerGesture();
    assertEquals(1, gestures.down(1));
    assertEquals(2, gestures.down(2));
    gestures.up(2);
    assertEquals(1, gestures.current());
    assertEquals(1, gestures.id(1));
    gestures.up(1);
    assertEquals(0, gestures.current());
  }

  @Test
  public void cancelClearsEveryFinger() {
    PointerGesture gestures = new PointerGesture();
    gestures.down(1);
    gestures.down(2);
    gestures.clear();
    assertEquals(0, gestures.current());
    assertEquals(0, gestures.id(1));
    assertEquals(3, gestures.down(1));
  }
}
