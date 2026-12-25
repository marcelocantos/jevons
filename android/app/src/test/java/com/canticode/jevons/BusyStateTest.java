// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class BusyStateTest {
  @Test
  public void anIdleAppWithNoUpdateSaysOnlyWhatItAlwaysSaid() {
    assertEquals("state=idle\npid=42\nat=1000\n", BusyState.text("idle", 42, 1000, 0));
  }

  @Test
  public void aSilentInstallInFlightIsClaimedOnItsOwnLine() {
    // 🎯T1541: Spyder's standing order reads this line and leaves the same build to Android.
    assertEquals("state=idle\npid=42\nat=1000\nupdating=723\n", BusyState.text("idle", 42, 1000, 723));
  }

  @Test
  public void anUpdateDoesNotChangeTheAudioState() {
    assertEquals("state=recording\npid=7\nat=5\nupdating=9\n", BusyState.text("recording", 7, 5, 9));
  }
}
