// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;

/**
 * The words a recogniser was unsure of, as internal/voice/provider.go's Doubts finds them for
 * the relay, so a direct dictation marks the same words.
 */
final class Words {
  private Words() {}

  /** The confidence below which a word is shown as one the recogniser may have misheard. */
  static final double DOUBT_THRESHOLD = 0.75;

  record Token(String text, double confidence, boolean known) {}

  /**
   * The doubted words in the order said, lower case and without the punctuation around them. A
   * word made of several pieces (a piece with no leading space continues the word before it)
   * takes the least confidence of its pieces; pieces of unknown confidence are never doubted.
   */
  static List<String> doubts(List<Token> tokens) {
    List<String> out = new ArrayList<>();
    StringBuilder word = new StringBuilder();
    boolean low = false, known = false;
    for (Token t : tokens) {
      if (t.text().isEmpty())
        continue;
      char first = t.text().charAt(0);
      if (first == ' ' || first == '\n') {
        flush(out, word, known, low);
        low = false;
        known = false;
      }
      word.append(t.text());
      if (t.known()) {
        known = true;
        if (t.confidence() < DOUBT_THRESHOLD)
          low = true;
      }
    }
    flush(out, word, known, low);
    return out;
  }

  private static void flush(List<String> out, StringBuilder word, boolean known, boolean low) {
    String w = normal(word.toString());
    if (!w.isEmpty() && known && low)
      out.add(w);
    word.setLength(0);
  }

  /** Lower-case letters and digits, with apostrophes inside the word kept. */
  static String normal(String w) {
    StringBuilder b = new StringBuilder();
    w.toLowerCase(Locale.ROOT).codePoints().forEach(r -> {
      if (Character.isLetter(r) || Character.isDigit(r) || r == '\'')
        b.appendCodePoint(r);
      else if (r == '’')
        b.append('\'');
    });
    String s = b.toString();
    int from = 0, to = s.length();
    while (from < to && s.charAt(from) == '\'') from++;
    while (to > from && s.charAt(to - 1) == '\'') to--;
    return s.substring(from, to);
  }
}
