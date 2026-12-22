// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/** The host takes only the keys the module named, whole presses at a time, and never keeps one
 * from the system for a module that cannot answer. */
public class HardwareKeysTest {
  final List<Map<String, Object>> got = new ArrayList<>();
  boolean answers = true;
  final HardwareKeys keys = new HardwareKeys(ev -> {
    got.add(ev);
    return answers;
  }, code -> true);

  @Test
  public void nothingIsTakenUntilTheModuleAsks() {
    assertFalse(keys.event("volume_down", true, 0, 1, false));
    assertFalse(keys.event("volume_down", false, 0, 1.1, false));
    assertTrue(got.isEmpty());
  }
  @Test
  public void aCapturedKeyIsHandedOverAsItIsAndOthersAreNot() {
    keys.capture(List.of("volume_down"));
    assertTrue(keys.event("volume_down", true, 0, 1, false));
    assertTrue(keys.event("volume_down", true, 1, 1.5, false));
    assertTrue(keys.event("volume_down", false, 0, 2, false));
    assertFalse(keys.event("volume_up", true, 0, 3, false));
    assertEquals(3, got.size());
    assertEquals("down", got.get(0).get("phase"));
    assertEquals(1.0, got.get(1).get("repeat"));
    assertEquals("up", got.get(2).get("phase"));
    assertEquals(2.0, got.get(2).get("t"));
  }
  @Test
  public void aPressBelongsToWhoeverHadTheKeyWhenItWentDown() {
    // Captured mid-press: the rest of that press stays the system's.
    assertFalse(keys.event("volume_down", true, 0, 1, false));
    keys.capture(List.of("volume_down"));
    assertFalse(keys.event("volume_down", true, 1, 1.5, false));
    assertFalse(keys.event("volume_down", false, 0, 2, false));
    // Let go of mid-press: the rest of that press is still the module's.
    assertTrue(keys.event("volume_down", true, 0, 3, false));
    keys.capture(List.of());
    assertTrue(keys.event("volume_down", false, 0, 4, false));
    assertFalse(keys.event("volume_down", true, 0, 5, false));
  }
  @Test
  public void aModuleThatFailsLosesTheKeys() {
    keys.capture(List.of("volume_down"));
    answers = false;
    assertFalse("the failed event goes to the system", keys.event("volume_down", true, 0, 1, false));
    answers = true;
    assertFalse(keys.event("volume_down", false, 0, 2, false));
    assertFalse("and so does every press after it", keys.event("volume_down", true, 0, 3, false));
    assertEquals(1, got.size());
  }
  @Test
  public void aKeyHeldWhenTheWindowLosesTheKeysIsReleasedCancelled() {
    keys.capture(List.of("volume_down"));
    keys.event("volume_down", true, 0, 1, false);
    keys.release(2);
    assertEquals("up", got.get(1).get("phase"));
    assertEquals(true, got.get(1).get("canceled"));
    assertFalse("the real release, if it comes, is not the module's", keys.event("volume_down", false, 0, 3, false));
    keys.release(4);
    assertEquals(2, got.size());
  }
}
