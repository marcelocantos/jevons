// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import org.junit.Test;

/**
 * A link must show on the bubble it is in. The owner, from the Fold: "Change the link text colour
 * in my messages." (Blue on their own blue bubble.)
 */
public final class LinkColourTest {
  @Test
  public void aLinkInLightWordsTakesTheirColour() {
    assertEquals(Integer.valueOf(0xffffffff), PadViews.linkColor(map("color", "white")));
    assertEquals(Integer.valueOf(0xffffffff), PadViews.linkColor(map("foreground", "white")));
  }

  @Test
  public void aLinkInInkKeepsThePlatformsBlue() {
    for (String ink : new String[] {"primary", "secondary", "tertiary", "accent"})
      assertNull(ink, PadViews.linkColor(map("color", ink)));
    assertNull(PadViews.linkColor(map()));
  }
}
