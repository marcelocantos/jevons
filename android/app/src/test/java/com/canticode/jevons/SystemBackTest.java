// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/** System back asks the module first and falls through to the platform unless it took it. */
public final class SystemBackTest {
  /** The usage charts open over the chat: the module takes back, and the sheet stays. */
  @Test
  public void aBackTheModuleTakesDoesNotCloseTheSheet() {
    List<Map<String, Object>> asked = new ArrayList<>();
    int[] platform = {0};
    boolean taken = SystemBack.press(data -> { asked.add(data); return true; }, "chat", () -> platform[0]++);
    assertTrue(taken);
    assertEquals(0, platform[0]);
    assertEquals(List.of(map("sheet", "chat")), asked);
  }

  /** Nothing open: the platform's own back runs (the sheet closes, or the app leaves). */
  @Test
  public void aBackTheModuleLeavesIsThePlatforms() {
    int[] platform = {0};
    for (Object answer : new Object[] {false, null, "yes", 1.0}) {
      assertFalse(SystemBack.press(data -> answer, "chat", () -> platform[0]++));
    }
    assertEquals("only true takes it", 4, platform[0]);
  }

  /** A module that fails to answer has not taken back: back always does something. */
  @Test
  public void aModuleThatThrowsLeavesBackToThePlatform() {
    int[] platform = {0};
    assertFalse(SystemBack.press(data -> { throw new IllegalStateException("vm gone"); }, null, () -> platform[0]++));
    assertEquals(1, platform[0]);
  }

  /** The canvas's window says no sheet; a sheet's says its id. */
  @Test
  public void theWindowIsNamed() {
    assertEquals(map(), SystemBack.data(null));
    assertEquals(map(), SystemBack.data(""));
    assertEquals(map("sheet", "docs"), SystemBack.data("docs"));
  }
}
