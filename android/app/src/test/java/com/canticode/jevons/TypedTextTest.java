// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

/** A keystroke whose handler was cut off must not cost the owner the words they typed. */
public final class TypedTextTest {
  private final List<String> taken = new ArrayList<>();
  private int failures;
  private final TypedText typed = new TypedText((field, text) -> {
    if (failures > 0) {
      failures--;
      return false;
    }
    taken.add(field + "=" + text);
    return true;
  });

  @Test
  public void takenTextLeavesTheFieldToTheModule() {
    typed.typed("chat.draft", "earl");
    assertFalse(typed.ahead("chat.draft"));
    assertEquals(List.of("chat.draft=earl"), taken);
  }

  @Test
  public void aCutOffKeystrokeKeepsTheFieldAndIsGivenAgain() {
    failures = 1;
    typed.typed("chat.draft", "earlyta");
    assertTrue("the older tree must not be written over the field", typed.ahead("chat.draft"));
    assertTrue(typed.settle());
    assertFalse(typed.ahead("chat.draft"));
    assertEquals(List.of("chat.draft=earlyta"), taken);
  }

  @Test
  public void whatIsPressedWaitsForTheWordsOnScreen() {
    failures = 2;
    typed.typed("chat.draft", "send this");
    assertFalse("a button must not run against older words", typed.settle());
    typed.typed("chat.draft", "send this now");
    assertEquals(List.of("chat.draft=send this now"), taken);
  }

  @Test
  public void nothingIsGivenTwice() {
    typed.typed("chat.draft", "a");
    assertTrue(typed.settle());
    assertTrue(typed.settle());
    assertEquals(1, taken.size());
  }
}
