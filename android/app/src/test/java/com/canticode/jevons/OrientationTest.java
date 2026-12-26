// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.pm.ActivityInfo;
import org.junit.Test;

import static org.junit.Assert.assertEquals;

/** Which orientation the window asks for, by the smallest width of the display it is on. */
public final class OrientationTest {
  private static final int PORTRAIT = ActivityInfo.SCREEN_ORIENTATION_PORTRAIT;
  private static final int FOLLOWS = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED;

  @Test
  public void compactDisplaysStayPortraitAndLargerOnesFollowTheDevice() {
    assertEquals(PORTRAIT, SystemUi.requested("any", 360));
    assertEquals(PORTRAIT, SystemUi.requested("any", 599.9));
    assertEquals(FOLLOWS, SystemUi.requested("any", 600));
    assertEquals(FOLLOWS, SystemUi.requested("any", 800));
  }

  @Test
  public void aBundlesOwnAskWinsOnEveryDisplay() {
    for (double width : new double[] {360, 800}) {
      assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT,
          SystemUi.requested("portrait", width));
      assertEquals(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE,
          SystemUi.requested("landscape", width));
      assertEquals(ActivityInfo.SCREEN_ORIENTATION_LOCKED, SystemUi.requested("locked", width));
    }
  }
}
