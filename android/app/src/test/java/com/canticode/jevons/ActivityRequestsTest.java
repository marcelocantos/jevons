// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import android.content.ActivityNotFoundException;
import org.junit.Test;

public final class ActivityRequestsTest {
  @Test
  public void aMissingActivityIsAbsenceAndARefusalIsNot() {
    assertEquals("unavailable", ActivityRequests.failure(new ActivityNotFoundException()));
    assertEquals("denied", ActivityRequests.failure(new SecurityException("not granted")));
    assertEquals("the camera returned no photo",
        ActivityRequests.failure(new IllegalStateException("the camera returned no photo")));
  }
}
