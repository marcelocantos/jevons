// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** Where a field's caret goes when a module changes its text. */
public final class FieldEditTest {
  static int moved(String before, String after, int caret) {
    return FieldEdit.between(before, after, caret).moved(caret);
  }

  /** Dictation streaming into the box: the caret stays after the newest word. */
  @Test
  public void wordsAppendedAtTheCaretLeaveItAfterThem() {
    assertEquals(5, moved("", "check", 0));
    assertEquals(13, moved("check", "check whether", 5));
    // The recogniser revising a word it had not finished with.
    assertEquals(22, moved("check weather", "check whether actually", 13));
  }

  /** The owner's caret sits mid-text while words arrive at the end: it does not move. */
  @Test
  public void aCaretBeforeTheChangeStays() {
    assertEquals(14, moved("check whether actually", "check whether actually works", 14));
    assertEquals(0, moved("check whether", "check whether actually", 0));
  }

  /** Words put in mid-text, then revised: the caret is at the end of what was put in. */
  @Test
  public void wordsInsertedMidTextLeaveTheCaretAtTheirEnd() {
    assertEquals(10, moved("alpha omega", "alpha one omega", 6));
    assertEquals(14, moved("alpha one omega", "alpha one two omega", 10));
    assertEquals(14, moved("alpha one two omega", "alpha won too omega", 14));
    // Revised to something shorter, the caret inside what went.
    assertEquals(10, moved("alpha one two omega", "alpha one omega", 12));
  }

  /** An edit before the caret carries it along; the text after it is the same text. */
  @Test
  public void aCaretAfterTheChangeKeepsItsPlaceInTheText() {
    assertEquals(17, moved("alpha won too omega", "an alpha won too omega", 14));
    assertEquals(3, moved("an alpha", "alpha", 6));
  }

  /** A selection is two carets. */
  @Test
  public void aSelectionMovesEndByEnd() {
    FieldEdit edit = FieldEdit.between("one two three", "one 2 three", 0);
    assertEquals(0, edit.moved(0));
    assertEquals(5, edit.moved(7));
    assertEquals(11, edit.moved(13));
  }

  /** Cleared, as after a send: the caret is at the start of nothing. */
  @Test
  public void clearingTheTextPutsTheCaretAtTheStart() {
    assertEquals(0, moved("sent words", "", 10));
    assertEquals(0, moved("sent words", "", 4));
  }

  /** The same text is no edit, and no caret moves. */
  @Test
  public void theSameTextMovesNothing() {
    for (int caret = 0; caret <= 4; caret++) {
      FieldEdit edit = FieldEdit.between("same", "same", caret);
      assertEquals("", edit.text);
      assertEquals(edit.from, edit.to);
      for (int other = 0; other <= 4; other++)
        assertEquals(other, edit.moved(other));
    }
  }

  /** The same edit could be made at more than one place: it is made at the caret. */
  @Test
  public void anEditThatCouldSlideIsMadeAtTheCaret() {
    FieldEdit edit = FieldEdit.between("alpha omega", "alpha one omega", 6);
    assertEquals(6, edit.from);
    assertEquals(6, edit.to);
    assertEquals("one ", edit.text);
    // A caret elsewhere: the nearest place the edit can be.
    assertEquals(5, FieldEdit.between("alpha omega", "alpha one omega", 0).from);
    assertEquals(7, FieldEdit.between("alpha omega", "alpha one omega", 11).from);
  }

  /** Emoji that share half of their surrogate pair: the edit never cuts a pair in half. */
  @Test
  public void anEditNeverSplitsASurrogatePair() {
    String grin = "\uD83D\uDE00", wink = "\uD83D\uDE09", sign = "\uD83C\uDE00";
    FieldEdit head = FieldEdit.between("a" + grin + "b", "a" + wink + "b", 0);
    assertEquals(1, head.from);
    assertEquals(3, head.to);
    assertEquals(wink, head.text);
    FieldEdit tail = FieldEdit.between("x" + grin, "x" + sign, 0);
    assertEquals(1, tail.from);
    assertEquals(3, tail.to);
    assertEquals(sign, tail.text);
  }

  /** A module's offsets are bytes of UTF-8; the field's are UTF-16 indices. */
  @Test
  public void offsetsGoBetweenBytesAndIndices() {
    String text = "é😀x"; // 2 bytes, 4 bytes, 1 byte; 1, 2 and 1 UTF-16 units
    assertEquals(0, FieldEdit.bytes(text, 0));
    assertEquals(2, FieldEdit.bytes(text, 1));
    assertEquals(6, FieldEdit.bytes(text, 3));
    assertEquals(7, FieldEdit.bytes(text, 4));
    assertEquals(7, FieldEdit.bytes(text, 99));
    assertEquals(0, FieldEdit.index(text, 0));
    assertEquals(1, FieldEdit.index(text, 2));
    assertEquals(3, FieldEdit.index(text, 6));
    assertEquals(4, FieldEdit.index(text, 7));
    assertEquals(4, FieldEdit.index(text, 99));
    // Inside a character: its start, never half of it.
    assertEquals(0, FieldEdit.index(text, 1));
    assertEquals(1, FieldEdit.index(text, 4));
    for (int i : new int[] {0, 1, 3, 4})
      assertEquals(i, FieldEdit.index(text, FieldEdit.bytes(text, i)));
  }
}
