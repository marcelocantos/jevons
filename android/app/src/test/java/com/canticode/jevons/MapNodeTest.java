// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

import org.junit.Test;

public final class MapNodeTest {
  @Test public void theFallbackIsExposedOnlyWhenThereIsNoMapView() {
    assertFalse("a working map must not leave 'Map unavailable' in the accessibility tree",
        MapNode.fallbackExposed(true));
    assertTrue("a failed or keyless map says so", MapNode.fallbackExposed(false));
  }
}
