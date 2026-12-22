// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/**
 * The views are rebuilt when the module's tree is unchanged but the platform took a window away
 * (🎯T1457): back cancelling the chat's sheet left the app blank on return.
 */
public final class PresentationStaleTest {
  @Test
  public void aSheetTheTreeNamesThatIsNotShowingIsStale() {
    assertTrue("sheet cancelled by back", PadViews.stale("chat", "", false, true, true));
    assertTrue("dialog gone but id kept", PadViews.stale("chat", "chat", false, true, true));
    assertTrue("another sheet open", PadViews.stale("chat", "settings", true, true, true));
  }

  @Test
  public void aSheetThatIsShowingIsNotStale() {
    assertFalse(PadViews.stale("chat", "chat", true, true, true));
  }

  @Test
  public void aScreenWithNothingBuiltForItIsStale() {
    assertTrue(PadViews.stale("", "", false, true, false));
  }

  @Test
  public void nothingWantedIsNeverStale() {
    assertFalse(PadViews.stale("", "", false, false, false));
    assertFalse("a built screen with no sheet", PadViews.stale("", "", false, true, true));
  }
}
