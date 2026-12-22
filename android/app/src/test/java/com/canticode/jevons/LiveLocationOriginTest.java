// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

public class LiveLocationOriginTest {
  @Test
  public void releasePinsTheFamilyOrigin() {
    assertTrue(LiveLocation.allowedOrigin(LiveLocation.FAMILY_ORIGIN));
    assertTrue(LiveLocation.allowedOrigin(LiveLocation.FAMILY_ORIGIN + "/"));
    assertFalse(LiveLocation.allowedOrigin("https://evil.example"));
    assertFalse(LiveLocation.allowedOrigin("https://share-relay.open-share-host.workers.dev.evil.example"));
    assertFalse(LiveLocation.allowedOrigin("http://share-relay.open-share-host.workers.dev"));
    assertFalse(LiveLocation.allowedOrigin(""));
    assertFalse(LiveLocation.allowedOrigin(null));
  }
}
