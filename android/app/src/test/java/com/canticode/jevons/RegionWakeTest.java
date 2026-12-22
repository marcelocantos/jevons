// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;
import org.junit.Test;

/** A region wake is an enter or an exit. It never carries a position. */
public class RegionWakeTest {
  @Test
  public void edgesOnly() {
    assertEquals("enter", RegionWake.edge(1));
    assertEquals("exit", RegionWake.edge(2));
    assertNull(RegionWake.edge(4));
  }

  @Test
  public void noProximityThrottleAndNoTriggeringFix() throws Exception {
    String wake = new String(Files.readAllBytes(Paths.get("src/main/java/com/canticode/jevons/RegionWake.java")), StandardCharsets.UTF_8);
    String watch = new String(Files.readAllBytes(Paths.get("src/main/java/com/canticode/jevons/RegionWatch.java")), StandardCharsets.UTF_8);
    String both = wake + watch;
    assertFalse(both.contains("addProximityAlert"));
    assertFalse(both.contains("KEY_PROXIMITY_ENTERING"));
    assertFalse(both.contains("getTriggeringLocation"));
    assertTrue(watch.contains("GeofencingClient"));
  }

  /**
   * Closing the session (the owner backs out of the window) must leave the circles with Play
   * services. Removing them there ends the watch the moment the app is left (🎯T1503).
   */
  @Test
  public void closingTheSessionLeavesTheCircles() throws Exception {
    String watch = new String(Files.readAllBytes(Paths.get("src/main/java/com/canticode/jevons/RegionWatch.java")), StandardCharsets.UTF_8);
    int start = watch.indexOf("void close() {");
    assertTrue(start > 0);
    String body = watch.substring(start, watch.indexOf("\n  }\n", start));
    assertFalse(body, body.contains("removeFences"));
  }

  /** Play's "not available" is a distinct card token. The words live in Luau. */
  @Test
  public void geofenceNotAvailableAsksForLocationAccuracy() throws Exception {
    String wake = new String(Files.readAllBytes(Paths.get("src/main/java/com/canticode/jevons/RegionWake.java")), StandardCharsets.UTF_8);
    assertTrue(wake.contains("location_accuracy"));
    assertFalse(wake.contains("GEOFENCE_NOT_AVAILABLE ? \"Turn on location\""));
  }
}
