// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/**
 * A view the host rebuilds, regrafts or lays out again is the host's own business: the focus and
 * the caret of the field in it move, and none of that is the owner editing. Unfolding the Fold
 * resized the window (no recreate) and regrafted the composer under the keyboard; the field's
 * blur and focus reached the module as the owner reaching into the draft, and hands-free paused
 * (2026-12-23, journey handsfree-rotate-android-lab).
 */
public final class HostRebuildTest {
  /** The owner's own focus is reported, whichever field. */
  @Test
  public void anOwnersFocusIsReported() {
    assertTrue(PadViews.focusReported(false, false, false, false, true));
    assertTrue(PadViews.focusReported(false, false, false, false, false));
  }

  /** The class: no change of focus while the host rebuilds is reported, to or from any field. */
  @Test
  public void focusChangedWhileTheHostRebuildsIsNotReported() {
    assertFalse(PadViews.focusReported(false, true, false, false, true));
    assertFalse(PadViews.focusReported(false, true, false, false, false));
  }

  /** A recreated window (handingOver) and the field it gets back (restoring) stay silent as before. */
  @Test
  public void aRecreatedWindowStaysSilent() {
    assertFalse(PadViews.focusReported(true, false, false, false, false));
    assertFalse(PadViews.focusReported(true, true, true, false, true));
    assertFalse(PadViews.focusReported(false, false, false, true, true));
  }

  /** What the module itself asked for it hears, even in the host's pass that applied the request. */
  @Test
  public void aFocusTheModuleAskedForIsReported() {
    assertTrue(PadViews.focusReported(false, true, true, false, true));
  }

  @Test
  public void aCaretMovedWhileTheHostRebuildsIsNotReported() {
    assertTrue(PadViews.selectionReported(false, false, false));
    assertFalse(PadViews.selectionReported(false, true, false));
    assertFalse(PadViews.selectionReported(true, false, false));
    assertFalse(PadViews.selectionReported(false, false, true));
  }
}
