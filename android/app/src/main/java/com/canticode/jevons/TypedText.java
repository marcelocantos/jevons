// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.LinkedHashMap;
import java.util.Map;
import java.util.function.BiPredicate;

/**
 * What the owner has typed in a field and the module has not taken yet. A handler can be cut off
 * by its time limit before it has the words, and the tree it leaves then still holds the ones
 * from before. Until the module takes them, the field on screen is right and the tree is not:
 * the field is never written over, and the words are given again before anything else is.
 */
final class TypedText {
  private final Map<String, String> waiting = new LinkedHashMap<>();
  /** Gives a field's text to the module: true once its handler has run to its end. */
  private final BiPredicate<String, String> give;
  private boolean giving;

  TypedText(BiPredicate<String, String> give) {
    this.give = give;
  }

  /** The owner changed a field: this is all of its text. */
  void typed(String field, String text) {
    waiting.put(field, text);
    settle();
  }

  /** Whether the module has yet to take this field's text. */
  boolean ahead(String field) {
    return waiting.containsKey(field);
  }

  /**
   * Gives the module what it has not taken. False when some is still untaken: what the owner
   * pressed was meant for the words on screen, so it must not run against older ones.
   */
  boolean settle() {
    if (giving)
      return true;
    giving = true;
    try {
      while (!waiting.isEmpty()) {
        Map.Entry<String, String> next = waiting.entrySet().iterator().next();
        String field = next.getKey(), text = next.getValue();
        if (!give.test(field, text))
          return false;
        waiting.remove(field, text);
      }
      return true;
    } finally {
      giving = false;
    }
  }
}
