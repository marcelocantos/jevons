// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import android.view.MotionEvent;
import java.util.*;
import org.junit.Test;

/** What decides that a sheet is rebuilt (PadViews.structure), and what is bound in place. */
public final class SheetStructureTest {
  static Map<String, Object> strip(double height, List<Object> rows) {
    return map("type", "scroll", "id", "topics.strip", "height", height,
        "padding", List.of(4.0, 12.0), "children", rows);
  }

  static Map<String, Object> sheet(Map<String, Object> strip) {
    return map("type", "vstack", "children",
        List.of(strip, map("type", "scroll", "id", "chat.list", "anchor", "bottom")));
  }

  /** The topic strip unfolding changes its height and rows, not the sheet's structure. */
  @Test
  public void unfoldingAnIdentifiedScrollDoesNotRebuildTheSheet() {
    Map<String, Object> folded = sheet(strip(52, List.of(map("type", "hstack", "id", "r1"))));
    Map<String, Object> unfolded = sheet(strip(156, List.of(map("type", "hstack", "id", "r1"),
        map("type", "hstack", "id", "r2"))));
    assertEquals(PadViews.structure(folded, true), PadViews.structure(unfolded, true));
    // But the scroll's own structure (what a refill compares) does see the change.
    assertNotEquals(PadViews.structure(strip(52, List.of())), PadViews.structure(strip(156, List.of())));
  }

  /** Asking the strip to reveal a row is bound in place: no rebuild of the sheet, no refill of the rows. */
  @Test
  public void aRevealRequestRebuildsAndRefillsNothing() {
    List<Object> rows = List.of(map("type", "hstack", "id", "topics.row.1"));
    Map<String, Object> quiet = strip(156, rows);
    Map<String, Object> asked = strip(156, rows);
    asked.put("reveal", "topics.row.1");
    asked.put("reveal_token", 3.0);
    assertEquals(PadViews.structure(sheet(quiet), true), PadViews.structure(sheet(asked), true));
    assertEquals(PadViews.filled(quiet), PadViews.filled(asked));
  }

  /** Asking a transcript to ease to its end (the scroll-to-bottom button) is bound in place too. */
  @Test
  public void anEaseToEndRequestRebuildsAndRefillsNothing() {
    List<Object> rows = List.of(map("type", "text", "id", "chat.message.1"));
    Map<String, Object> quiet = map("type", "scroll", "id", "chatTranscript", "anchor", "bottom",
        "on_end", true, "to_end_token", 0.0, "children", rows);
    Map<String, Object> asked = new HashMap<>(quiet);
    asked.put("to_end_token", 1.0);
    asked.put("end_row", "chat.message.1");
    asked.put("end_row_pulls", true);
    asked.put("on_end_token", 5.0);
    assertEquals(PadViews.structure(sheet(quiet), true), PadViews.structure(sheet(asked), true));
    assertEquals(PadViews.filled(quiet), PadViews.filled(asked));
  }

  /** Asking where the reader stands, and asking for a place, are bound in place too. */
  @Test
  public void anAskForAPlaceRebuildsAndRefillsNothing() {
    List<Object> rows = List.of(map("type", "text", "id", "chat.message.1"));
    Map<String, Object> quiet = map("type", "scroll", "id", "chatTranscript", "anchor", "bottom",
        "on_end", true, "to_end_token", 0.0, "children", rows);
    Map<String, Object> asked = new HashMap<>(quiet);
    asked.put("on_place", true);
    asked.put("place", map("row", "chat.message.1", "offset", -40.0, "token", 7.0));
    assertEquals(PadViews.structure(sheet(quiet), true), PadViews.structure(sheet(asked), true));
    assertEquals(PadViews.filled(quiet), PadViews.filled(asked));
  }

  /** A transcript built again opens where a reader away from the end was, and nowhere else. */
  @Test
  public void aReaderAwayFromTheEndIsKeptForTheViewThatReplacesTheirs() {
    PadViews.Reading kept = PadViews.readingAt(PadViews.Stand.AWAY, "chat.message.7", -40);
    assertEquals("chat.message.7", kept.row);
    assertEquals(-40, kept.offset);
    assertNotNull(PadViews.readingAt(PadViews.Stand.WITHIN, "chat.message.7", -900));
    assertNull(PadViews.readingAt(PadViews.Stand.AT_END, "chat.message.7", 0));
    assertNull(PadViews.readingAt(PadViews.Stand.AT_BOTTOM, "chat.message.7", -900));
    assertNull(PadViews.readingAt(PadViews.Stand.AWAY, "", 0));
    // Put there, with the row's top 40 px above the view's.
    assertEquals(940, PadViews.settleTarget(PadViews.Stand.AWAY, true, true, false, false, 0, 2000,
        2000, 0, 900, -40));
  }

  /** A row asked for goes where it was asked to be, or as near as the content allows. */
  @Test
  public void aPlacedRowStopsWithinTheContent() {
    // The row at 900, 40 px of it above the top of the view: scrolled to 940.
    assertEquals(940, PadViews.placeOffset(900, -40, 2000));
    // Its top 30 px below the top of the view.
    assertEquals(870, PadViews.placeOffset(900, 30, 2000));
    // Never past the end of the content, nor before its start.
    assertEquals(1000, PadViews.placeOffset(900, -400, 1000));
    assertEquals(0, PadViews.placeOffset(20, 60, 1000));
  }

  /** A revealed row goes to the top of the view, but never past the end of the content. */
  @Test
  public void aRevealedRowStopsAtTheEndOfTheContent() {
    // Content 500 in a view of 120: the row at 300 can be at the top.
    assertEquals(300, PadViews.revealOffset(300, 500, 120));
    // Few rows below it: the list's end is at the bottom, short of the row at the top.
    assertEquals(380, PadViews.revealOffset(450, 500, 120));
    // Content that fits needs no scroll.
    assertEquals(0, PadViews.revealOffset(60, 100, 120));
  }

  /** A new height alone does not refill a scroll: what is in it (a field, its focus) stays. */
  @Test
  public void resizingAnIdentifiedScrollDoesNotRefillIt() {
    List<Object> rows = List.of(map("type", "secret_field", "id", "secrets.field.1"));
    assertEquals(PadViews.filled(strip(600, rows)), PadViews.filled(strip(420, rows)));
    assertNotEquals(PadViews.filled(strip(600, rows)), PadViews.filled(strip(600, List.of())));
  }

  /** On a sheet, a child that states its height keeps it and the others share what is left. */
  @Test
  public void aStatedHeightIsNotStretched() {
    assertTrue(PadViews.takesTheRest(map("type", "vstack")));
    assertFalse(PadViews.takesTheRest(map("type", "scroll", "id", "secrets.scroll", "height", 432.0)));
    assertFalse(PadViews.takesTheRest(map("type", "text")));
  }

  /** A scroll with no id, or a horizontal one, is built into the sheet: its height is structure. */
  @Test
  public void otherScrollsKeepTheirHeightInTheStructure() {
    Map<String, Object> a = map("type", "scroll", "height", 52.0);
    Map<String, Object> b = map("type", "scroll", "height", 156.0);
    assertNotEquals(PadViews.structure(a, true), PadViews.structure(b, true));
    Map<String, Object> c = map("type", "scroll", "id", "rail", "axis", "horizontal", "height", 52.0);
    Map<String, Object> d = map("type", "scroll", "id", "rail", "axis", "horizontal", "height", 156.0);
    assertNotEquals(PadViews.structure(c, true), PadViews.structure(d, true));
  }

  /** "Connecting…" becoming "Message" is a hint, set in place, not a new sheet. */
  @Test
  public void aPlaceholderChangeDoesNotRebuildTheSheet() {
    Map<String, Object> connecting = map("type", "text_field", "id", "chat.draft",
        "placeholder", "Connecting…", "disabled", true, "value", "");
    Map<String, Object> message = map("type", "text_field", "id", "chat.draft",
        "placeholder", "Message", "disabled", false, "value", "kept");
    assertEquals(PadViews.structure(connecting, true), PadViews.structure(message, true));
  }

  /**
   * Where a module puts the draft's caret (selection) changes with every word it dictates: it is
   * set on the field in place, never a reason to rebuild the sheet (the draft left the window with
   * each word, and the keyboard with it).
   */
  @Test
  public void aChangeOfSelectionDoesNotRebuildTheSheet() {
    Map<String, Object> before = map("type", "text_field", "id", "chat.draft", "value", "I'm",
        "selection", map("start", 3.0, "end", 3.0, "unit", "utf8"));
    Map<String, Object> after = map("type", "text_field", "id", "chat.draft", "value", "I'm tilting",
        "selection", map("start", 11.0, "end", 11.0, "unit", "utf8"));
    assertEquals(PadViews.structure(before, true), PadViews.structure(after, true));
    assertEquals(PadViews.structure(before), PadViews.structure(after));
  }

  /**
   * A change of animate_key is not structure: this host eases nothing, and the chat's status
   * line changes it with every line, which rebuilt the sheet around the draft each time and
   * took the draft's editing menu (Paste) with it.
   */
  @Test
  public void aChangeOfAnimateKeyDoesNotRebuildTheSheet() {
    Map<String, Object> quiet = map("type", "vstack", "id", "statusSlot", "animate_key", "",
        "children", List.of(map("type", "text", "id", "voiceStatus", "text", "")));
    Map<String, Object> working = map("type", "vstack", "id", "statusSlot", "animate_key",
        "Working…", "children", List.of(map("type", "text", "id", "voiceStatus", "text", "Working…")));
    assertEquals(PadViews.structure(quiet, true), PadViews.structure(working, true));
  }

  /**
   * A sideways scroll with an id is not refilled in place, so its children are structure: when
   * they change the sheet is built again. Left out of the outline, the old children stayed on
   * screen (a staged image's spinner never became its picture, 🎯T153).
   */
  @Test
  public void aSidewaysScrollsChildrenAreStructure() {
    Map<String, Object> waiting = map("type", "scroll", "id", "strip", "axis", "horizontal",
        "children", List.of(map("type", "vstack", "id", "tile.waiting")));
    Map<String, Object> arrived = map("type", "scroll", "id", "strip", "axis", "horizontal",
        "children", List.of(map("type", "drawing", "id", "tile.arrived")));
    assertNotEquals(PadViews.structure(waiting, true), PadViews.structure(arrived, true));
  }

  /**
   * A transcript with padding is scrolled by its content less its padded height: 8 dp (22 px)
   * above and below, a 2000 px reply and a 150 px message after it, a 1500 px room.
   */
  @Test
  public void endOfATranscriptAccountsForItsPadding() {
    int room = PadViews.scrollRoom(1544, 22, 22);
    assertEquals(1500, room);
    int target = PadViews.followTarget(true, 2000, 2150, room, room, 500);
    assertEquals(2150 - 1500, target);
    // What a ScrollView does with a target: it stops at content minus the room.
    assertTrue(target <= 2150 - room);
    // The full height would have stopped 44 px short of the end.
    assertEquals(2150 - 1544, PadViews.followTarget(true, 2000, 2150, 1544, 1544, 500));
  }

  /** A cancelled touch is not a tap, and a finger that never landed is not one either. */
  @Test
  public void aCancelledGestureDoesNotReportATap() {
    PadViews.DisabledTap tap = new PadViews.DisabledTap();
    assertFalse(tap.take(MotionEvent.ACTION_DOWN));
    assertFalse(tap.take(MotionEvent.ACTION_CANCEL));
    assertFalse(tap.take(MotionEvent.ACTION_UP));
    assertFalse(tap.take(MotionEvent.ACTION_DOWN));
    assertTrue(tap.take(MotionEvent.ACTION_UP));
    assertFalse(tap.take(MotionEvent.ACTION_UP));
  }
}
