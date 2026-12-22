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
