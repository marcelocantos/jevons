// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

/**
 * A text field's caret belongs to the field. A module that changes the field's text and does not
 * say where the caret goes (its node has no selection) leaves it to the field, and the host never
 * guesses "the start" or "the end": the change is applied as the smallest edit that makes it (what
 * the old and new text share at each end is left alone), and the caret moves as that edit would
 * move it. A module that dictates into the field does say, with every change of its text (the
 * draft's selection, decided in turn.luau), and then the caret is where the node says and nowhere
 * else: the host keeps none of its own across a rebuilt window.
 *
 * <ul>
 *   <li>A caret before the changed span stays where it is.
 *   <li>A caret at or after the span's end keeps its distance from the end of the text, so words
 *       put in at the caret leave it after them.
 *   <li>A caret inside the span goes to the end of what replaced it.
 * </ul>
 *
 * Offsets a module sees are UTF-8 byte offsets, the unit of its own strings; the field's are
 * UTF-16 indices. {@link #bytes} and {@link #index} go between the two.
 */
final class FieldEdit {
  /** Replace [from, to) of the old text with {@code text}. */
  final int from, to;
  final String text;

  private FieldEdit(int from, int to, String text) {
    this.from = from;
    this.to = to;
    this.text = text;
  }

  /**
   * The smallest edit that turns one text into another, never splitting a surrogate pair.
   * Where the same edit could be made at more than one place ("alpha omega" becoming "alpha
   * one omega" is "one " put in after the space or "ne o" put in after the o), it is the
   * place nearest the caret: words a module puts in at the caret are put in at the caret.
   */
  static FieldEdit between(String before, String after, int caret) {
    int most = Math.min(before.length(), after.length());
    int head = 0;
    while (head < most && before.charAt(head) == after.charAt(head))
      head++;
    int tail = 0;
    while (tail < most
        && before.charAt(before.length() - 1 - tail) == after.charAt(after.length() - 1 - tail))
      tail++;
    if (head + tail > most)
      head = Math.max(most - tail, Math.min(head, caret));
    if (head > 0 && Character.isHighSurrogate(before.charAt(head - 1)))
      head--;
    tail = Math.min(tail, most - head);
    if (tail > 0 && Character.isLowSurrogate(before.charAt(before.length() - tail)))
      tail--;
    return new FieldEdit(head, before.length() - tail, after.substring(head, after.length() - tail));
  }

  /** Where a caret (or one end of a selection) of the old text is once the edit is made. */
  int moved(int caret) {
    if (caret < from)
      return caret;
    if (caret >= to)
      return caret + text.length() - (to - from);
    return from + text.length();
  }

  /** The UTF-8 byte offset of a UTF-16 index of a text. */
  static int bytes(CharSequence text, int index) {
    int end = Math.max(0, Math.min(text.length(), index)), count = 0;
    for (int i = 0; i < end;) {
      int point = Character.codePointAt(text, i);
      count += point < 0x80 ? 1 : point < 0x800 ? 2 : point < 0x10000 ? 3 : 4;
      i += Character.charCount(point);
    }
    return count;
  }

  /**
   * The UTF-16 index of a UTF-8 byte offset of a text. An offset inside a character is taken
   * as the character's start, and one past the end as the end: never half a character.
   */
  static int index(CharSequence text, int bytes) {
    int count = 0, i = 0;
    while (i < text.length()) {
      int point = Character.codePointAt(text, i);
      count += point < 0x80 ? 1 : point < 0x800 ? 2 : point < 0x10000 ? 3 : 4;
      if (count > bytes)
        return i;
      i += Character.charCount(point);
    }
    return i;
  }
}
