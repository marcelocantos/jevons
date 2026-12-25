// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/**
 * A change to one part of the tree never rebuilds another (PadViews.regraft). The chat as the
 * Fold shows it: a bar with the Mac's and the plans' widgets, a transcript, and the message box.
 * The owner, 2026-12-19: "the keyboard keeps spontaneously dismissing … whenever the widgets
 * in the Jevons bar update."
 */
public final class RegraftTest {
  static final Set<String> LIVE = Set.of("machine.open", "usage.open", "chat.close", "chat.list",
      "composer", "chat.draft", "chat.send", "statusSlot", "dup");

  static Map<String, Object> mac(String label, double width) {
    return map("type", "drawing", "id", "machine.open", "on_tap", true, "label", label,
        "width", width, "height", 34.0, "ops", List.of(map("op", "rect", "h", label.length())));
  }

  static Map<String, Object> composer(double spacing) {
    return map("type", "hstack", "id", "composer", "spacing", spacing, "children",
        List.of(map("type", "text_field", "id", "chat.draft", "value", "", "multiline", true),
            map("type", "button", "id", "chat.send", "icon", "send")));
  }

  static Map<String, Object> chat(Map<String, Object> mac, Map<String, Object> composer) {
    return map("type", "navigation", "title", "Jevons",
        "trailing", List.of(mac, map("type", "drawing", "id", "usage.open", "width", 60.0, "height", 34.0),
            map("type", "button", "id", "chat.close", "icon", "close")),
        "children", List.of(map("type", "vstack", "spacing", 0.0, "children",
            List.of(map("type", "scroll", "id", "chat.list", "anchor", "bottom", "children", List.of()),
                composer))));
  }

  static List<String> ids(PadViews.Regraft plan) {
    List<String> out = new ArrayList<>();
    for (Map<String, Object> node : plan.nodes) out.add(s(node, "id"));
    return out;
  }

  /**
   * The scroll-to-bottom button comes and goes inside its slot, which is always in the transcript's
   * frame: only the slot is built again. Without the slot, a child added to the frame rebuilt the
   * transcript with it, and a rebuilt transcript goes back to its end under the reader.
   */
  @Test
  public void theScrollToBottomButtonComingAndGoingRebuildsOnlyItsSlot() {
    Map<String, Object> list = map("type", "scroll", "id", "chatTranscript", "anchor", "bottom",
        "on_end", true, "to_end_token", 0.0, "children", List.of(map("type", "text", "id", "m1")));
    Map<String, Object> away = map("type", "zstack", "id", "chat.toend.slot", "frame_align", "bottomTrailing",
        "children", List.of(map("type", "zstack", "children", List.of(map("type", "button", "id", "chat.toend")))));
    Map<String, Object> home = map("type", "zstack", "id", "chat.toend.slot", "frame_align", "bottomTrailing",
        "children", map());
    Map<String, Object> at = map("type", "vstack", "children",
        List.of(map("type", "zstack", "children", List.of(list, home))));
    Map<String, Object> scrolledUp = map("type", "vstack", "children",
        List.of(map("type", "zstack", "children", List.of(list, away))));
    PadViews.Regraft plan = PadViews.regraft(at, scrolledUp, Set.of("chatTranscript", "chat.toend.slot"));
    assertTrue(plan.confined());
    assertEquals(List.of("chat.toend.slot"), ids(plan));
    plan = PadViews.regraft(scrolledUp, at, Set.of("chatTranscript", "chat.toend.slot"));
    assertTrue(plan.confined());
    assertEquals(List.of("chat.toend.slot"), ids(plan));
  }

  /** The fault itself: a new reading is a new label and new bars, and neither is structure. */
  @Test
  public void aWidgetsNewReadingIsSetInPlace() {
    Map<String, Object> before = chat(mac("Mac: CPU 12%, GPU 3%", 44), composer(8));
    Map<String, Object> after = chat(mac("Mac: CPU 31%, GPU 9%", 44), composer(8));
    assertEquals(PadViews.structure(before, true), PadViews.structure(after, true));
    PadViews.Regraft plan = PadViews.regraft(before, after, LIVE);
    assertTrue(plan.confined());
    assertEquals(List.of(), ids(plan));
  }

  /** The class: a widget that changes what it is built from is built again alone. */
  @Test
  public void aWidgetThatChangesShapeIsTheOnlyViewBuiltAgain() {
    Map<String, Object> before = chat(mac("Mac", 44), composer(8));
    Map<String, Object> after = chat(mac("Mac", 58), composer(8));
    assertNotEquals(PadViews.structure(before, true), PadViews.structure(after, true));
    PadViews.Regraft plan = PadViews.regraft(before, after, LIVE);
    assertTrue(plan.confined());
    assertEquals(List.of("machine.open"), ids(plan));
    // And it is the new node that is built.
    assertEquals(58.0, plan.nodes.get(0).get("width"));
  }

  /** A plan is empty exactly when the structures are equal: the two never disagree. */
  @Test
  public void noStructuralChangeIsAnEmptyPlan() {
    Map<String, Object> before = chat(mac("a", 44), composer(8));
    Map<String, Object> after = chat(mac("b", 44), composer(8));
    obj(list(obj(list(after.get("children")).get(0)).get("children")).get(0))
        .put("children", List.of(map("type", "text", "id", "m1", "text", "hello")));
    assertEquals(PadViews.structure(before, true), PadViews.structure(after, true));
    assertEquals(List.of(), ids(PadViews.regraft(before, after, LIVE)));
  }

  /** Changes in two places are two views, and a change inside a changed node is that node's. */
  @Test
  public void eachChangeIsConfinedToItsOutermostNode() {
    Map<String, Object> before = chat(mac("Mac", 44), composer(8));
    Map<String, Object> changedInside = composer(12);
    obj(list(changedInside.get("children")).get(1)).put("icon", "stop");
    Map<String, Object> after = chat(mac("Mac", 58), changedInside);
    PadViews.Regraft plan = PadViews.regraft(before, after, LIVE);
    assertTrue(plan.confined());
    // (In the order the tree is read: its content, then its bar.)
    assertEquals(List.of("composer", "machine.open"), ids(plan));
  }

  /** A change to a node with no id belongs to the nearest node above it that can be swapped. */
  @Test
  public void aChangeNothingConfinesSaysWhere() {
    Map<String, Object> before = chat(mac("Mac", 44), composer(8));
    Map<String, Object> after = chat(mac("Mac", 44), composer(8));
    obj(list(after.get("children")).get(0)).put("spacing", 4.0);
    PadViews.Regraft plan = PadViews.regraft(before, after, LIVE);
    assertFalse(plan.confined());
    assertEquals("navigation.children.vstack.spacing", plan.unconfined);
    // A child added or taken away is the container's change.
    after = chat(mac("Mac", 44), composer(8));
    after.put("trailing", List.of(mac("Mac", 44)));
    plan = PadViews.regraft(before, after, LIVE);
    assertEquals("navigation.trailing", plan.unconfined);
  }

  /** A view that is not in the window cannot be swapped, nor one whose id another node has. */
  @Test
  public void onlyAViewInTheWindowWithItsOwnIdIsSwapped() {
    Map<String, Object> before = chat(mac("Mac", 44), composer(8));
    Map<String, Object> after = chat(mac("Mac", 58), composer(8));
    assertFalse(PadViews.regraft(before, after, Set.of("composer")).confined());
    Map<String, Object> twice = map("type", "hstack", "children", List.of(
        map("type", "text", "id", "dup", "lines", 1.0), map("type", "text", "id", "dup", "lines", 1.0)));
    Map<String, Object> twiceChanged = map("type", "hstack", "children", List.of(
        map("type", "text", "id", "dup", "lines", 2.0), map("type", "text", "id", "dup", "lines", 1.0)));
    assertFalse(PadViews.regraft(twice, twiceChanged, LIVE).confined());
  }

  /** What a container reads to place a child is the container's change, except in a bar. */
  @Test
  public void aChangeOfPlaceBelongsToTheContainer() {
    Map<String, Object> narrow = map("type", "vstack", "children",
        List.of(map("type", "text", "id", "statusSlot", "lines", 1.0)));
    Map<String, Object> wide = map("type", "vstack", "children",
        List.of(map("type", "text", "id", "statusSlot", "lines", 1.0, "max_width", "infinity")));
    assertFalse(PadViews.regraft(narrow, wide, LIVE).confined());
    Map<String, Object> lines = map("type", "vstack", "children",
        List.of(map("type", "text", "id", "statusSlot", "lines", 2.0)));
    assertEquals(List.of("statusSlot"), ids(PadViews.regraft(narrow, lines, LIVE)));
  }

  /** A button's content is built knowing it is in a button: it is not swapped on its own. */
  @Test
  public void whatIsInsideAButtonIsTheButtonsChange() {
    Map<String, Object> before = map("type", "hstack", "children", List.of(map("type", "button", "id", "chat.send",
        "content", map("type", "hstack", "children", List.of(map("type", "text", "id", "statusSlot", "lines", 1.0))))));
    Map<String, Object> after = map("type", "hstack", "children", List.of(map("type", "button", "id", "chat.send",
        "content", map("type", "hstack", "children", List.of(map("type", "text", "id", "statusSlot", "lines", 2.0))))));
    assertEquals(List.of("chat.send"), ids(PadViews.regraft(before, after, LIVE)));
  }
}
