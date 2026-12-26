// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.assertEquals;

import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

/**
 * The reader's place in a transcript through every kind of update (PadViews.settleTarget), on a
 * model of the rows: at the end, the newest content stays in view; scrolled away, the row they
 * were reading stays where it was on screen. The owner, 18 Dec, on the Fold: "any time something
 * happens, it seems to scroll back up a bit, so I don't actually notice that there's new
 * content coming in on the chat."
 */
public class TranscriptAnchorTest {
  static final int GAP = 10;
  static final int NEAR = 60; // FOLLOW_WITHIN_DP at about 2.5 px per dp

  /** A transcript as EndFollower sees it: rows by id and height, its room, where it stands. */
  static final class Model {
    final List<String> ids = new ArrayList<>();
    final List<Integer> heights = new ArrayList<>();
    int viewport = 1500;
    int scrollY;
    PadViews.Stand stand;
    String settledRow = "";
    String anchor = "";
    int anchorOffset;
    int shortBy;

    Model(int... hs) {
      for (int i = 0; i < hs.length; i++)
        add("m" + i, hs[i]);
      settle(content() - viewport); // opened at the end
    }

    void add(String id, int h) {
      ids.add(id);
      heights.add(h);
    }

    int top(int i) {
      int y = 0;
      for (int j = 0; j < i; j++)
        y += heights.get(j) + GAP;
      return y;
    }

    int content() {
      return ids.isEmpty() ? 0 : top(ids.size() - 1) + heights.get(ids.size() - 1);
    }

    int topOf(String id) {
      int i = ids.indexOf(id);
      return i < 0 ? -1 : top(i);
    }

    /** Settled state, as EndFollower notes it after each move. */
    void settle(int y) {
      scrollY = Math.max(0, Math.min(y, content() - viewport));
      stand = PadViews.standAt(scrollY, end(), bottom(), NEAR);
      shortBy = !stand.follows() ? 0 : (stand == PadViews.Stand.AT_BOTTOM ? bottom() : end()) - scrollY;
      settledRow = newest();
      anchor = "";
      for (int i = 0; i < ids.size(); i++)
        if (top(i) + heights.get(i) > scrollY) {
          anchor = ids.get(i);
          anchorOffset = top(i) - scrollY;
          break;
        }
    }

    /** One update, then the follower's move, as in onPreDraw. */
    void update(Runnable change, boolean readerCaused) {
      update(change, readerCaused, false);
    }

    void update(Runnable change, boolean readerCaused, boolean pulls) {
      int rows = ids.size();
      String last = ids.get(rows - 1);
      int lastHeight = heights.get(rows - 1);
      int room = viewport, was = content();
      change.run();
      boolean aboveEnd = room == viewport && rows == ids.size()
          && last.equals(ids.get(ids.size() - 1)) && lastHeight == heights.get(ids.size() - 1);
      // The ScrollView clamps its offset to the new content first.
      int clamped = Math.max(0, Math.min(scrollY, content() - viewport));
      settle(PadViews.settleTarget(stand, !newest().equals(settledRow), pulls, readerCaused,
          aboveEnd, was == content() ? shortBy : 0, end(), bottom(), clamped, topOf(anchor), anchorOffset));
    }

    void update(Runnable change) {
      update(change, false);
    }

    String newest() {
      return ids.isEmpty() ? "" : ids.get(ids.size() - 1);
    }

    int bottom() {
      return Math.max(0, content() - viewport);
    }

    int end() {
      return PadViews.endOffset(content(), viewport, topOf(newest()), GAP);
    }

    /** How far below the view's top the newest message begins. */
    int newestTop() {
      return topOf(newest()) - scrollY;
    }
  }

  static void atEnd(Model m, String what) {
    assertEquals(what + ": the newest content is in view", m.end(), m.scrollY);
  }

  @Test
  public void atTheEndEveryUpdateKeepsTheEndInView() {
    Model m = new Model(400, 900, 300, 1200);
    m.update(() -> m.add("m4", 250));
    atEnd(m, "a new message");
    m.update(() -> m.heights.set(4, 700));
    atEnd(m, "the newest reply growing");
    m.update(() -> m.heights.set(3, 200));
    atEnd(m, "an earlier reply folding as a new one opens");
    m.update(() -> m.heights.set(2, 800));
    atEnd(m, "an earlier message changing (an edit, a reaction)");
    m.update(() -> m.heights.set(2, 300));
    atEnd(m, "it changing back");
    m.update(() -> m.viewport = 900);
    atEnd(m, "the keyboard or the dictation bar coming up");
    m.update(() -> m.viewport = 1500);
    atEnd(m, "it going");
    m.update(() -> m.viewport = 1440);
    atEnd(m, "the status line coming");
    m.update(() -> m.viewport = 2100);
    atEnd(m, "the device unfolding");
    m.update(() -> {
      m.ids.remove(0);
      m.heights.remove(0);
      m.add("m5", 300);
    });
    atEnd(m, "the oldest message trimmed as one arrives");
    m.update(() -> {
      m.add("tmp", 0);
    });
    m.update(() -> {
      m.ids.remove(m.ids.size() - 1);
      m.heights.remove(m.heights.size() - 1);
    });
    atEnd(m, "a row coming and going at the end");
    // A change that arrives after one above the end is still followed: the reader still counts
    // as at the end. Before, holding the offset there left them off the end for good.
    m.update(() -> m.heights.set(1, 1500));
    m.update(() -> m.add("m6", 400));
    atEnd(m, "a message after an earlier one grew");
  }

  /** The owner, 2026-12-25: "Why does opening a card change the vertical scroll position?" */
  @Test
  public void aReaderJustShortOfTheEndStaysThereUntilTheConversationChanges() {
    Model m = new Model(400, 900, 300, 1200);
    int justShort = m.end() - NEAR / 2;
    m.settle(justShort);
    assertEquals(PadViews.Stand.AT_END, m.stand);
    m.update(() -> {});
    assertEquals("a row redrawn as tall as it was", justShort, m.scrollY);
    m.update(() -> m.viewport -= 45);
    assertEquals("the strip above growing: where it was on the screen", justShort + 45, m.scrollY);
    m.update(() -> m.viewport += 45);
    assertEquals("and shrinking", justShort, m.scrollY);
    m.update(() -> m.add("m4", 250));
    atEnd(m, "and a message is still followed");
  }

  @Test
  public void aViewPushedFromAboveSaysByHowMuch() {
    assertEquals("the strip grew a line", 45, PadViews.topPushed(200, 1700, 245, 1700));
    assertEquals("and shrank", -45, PadViews.topPushed(245, 1700, 200, 1700));
    assertEquals("the keyboard", 0, PadViews.topPushed(200, 1700, 200, 900));
    assertEquals("a sheet sliding in", 0, PadViews.topPushed(900, 2400, 200, 1700));
  }

  /**
   * The owner, 2026-12-23: "the top of the card never disappears off the top of the view ... it
   * should be logically considered to be at the bottom. Such that when the next message comes
   * through, either from me or from you, it continues scrolling up."
   */
  @Test
  public void aMessageTallerThanTheViewStopsWithItsTopInView() {
    Model m = new Model(400, 900, 300);
    m.update(() -> m.add("tall", 4000));
    assertEquals("a tall reply arrives: its top is at the top of the view", GAP, m.newestTop());
    assertEquals(PadViews.Stand.AT_END, m.stand);
    m.update(() -> m.add("mine", 200));
    assertEquals("the next message goes to the bottom", m.bottom(), m.scrollY);
    m.update(() -> m.add("tall2", 300));
    for (int h = 400; h <= 4000; h += 90) {
      int grown = h;
      m.update(() -> m.heights.set(5, grown));
      assertEquals("a reply being written: at the bottom until its top would go",
          Math.min(m.bottom(), m.topOf("tall2") - GAP), m.scrollY);
    }
    m.update(() -> m.viewport = 900);
    assertEquals("the keyboard", GAP, m.newestTop());
    m.update(() -> m.viewport = 1500);
    assertEquals("and it going", GAP, m.newestTop());
    m.update(() -> m.add("tall3", 5000));
    assertEquals("one tall message after another", GAP, m.newestTop());
    m.update(() -> m.heights.set(6, 600));
    assertEquals("it folding", m.bottom(), m.scrollY);
  }

  @Test
  public void aReaderPartWayDownATallMessageKeepsTheirPlaceUntilTheySpeak() {
    Model m = new Model(400, 900, 300);
    m.update(() -> m.add("tall", 6000));
    int reading = m.scrollY + 1200;
    m.settle(reading);
    assertEquals(PadViews.Stand.WITHIN, m.stand);
    m.update(() -> m.heights.set(3, 6600));
    assertEquals("it growing", reading, m.scrollY);
    m.update(() -> m.add("reply", 300));
    assertEquals("a reply after it", reading, m.scrollY);
    assertEquals(PadViews.Stand.AWAY, m.stand);

    Model n = new Model(400, 900, 300);
    n.update(() -> n.add("tall", 6000));
    n.settle(n.scrollY + 1200);
    n.update(() -> n.add("mine", 200), false, true);
    assertEquals("the reader's own message is followed", n.bottom(), n.scrollY);

    Model up = new Model(400, 900, 300, 1200, 800);
    up.settle(100);
    up.update(() -> up.add("mine", 200), false, true);
    assertEquals("but not from above the end", 100, up.scrollY);
  }

  @Test
  public void atTheBottomOfATallMessageTheBottomIsKeptUntilTheNext() {
    Model m = new Model(400, 900, 300);
    m.update(() -> m.add("tall", 4000));
    m.settle(m.bottom());
    assertEquals(PadViews.Stand.AT_BOTTOM, m.stand);
    m.update(() -> m.viewport = 900);
    assertEquals("the keyboard", m.bottom(), m.scrollY);
    m.update(() -> m.heights.set(3, 4400));
    assertEquals("it growing", m.bottom(), m.scrollY);
    m.update(() -> m.add("next", 5000));
    assertEquals("the next message, tall too", GAP, m.newestTop());
  }

  /** One only a little taller than the view: its top stays, though its bottom is near. */
  @Test
  public void aMessageJustTallerThanTheViewKeepsItsTop() {
    Model m = new Model(400, 900, 300);
    m.update(() -> m.add("new", 1480));
    m.update(() -> m.heights.set(3, 1520));
    assertEquals(GAP, m.newestTop());
    m.update(() -> m.heights.set(3, 1700));
    assertEquals(GAP, m.newestTop());
  }

  @Test
  public void aFoldTheReaderOpensAboveTheEndStaysUnderTheirFinger() {
    Model m = new Model(400, 900, 300, 1200);
    m.settle(m.end());
    String reading = m.anchor;
    int was = m.anchorOffset;
    // The reader taps a fold in the reply at the top of the view; it opens downwards.
    int i = m.ids.indexOf(reading);
    m.update(() -> m.heights.set(i, m.heights.get(i) + 600), true);
    assertEquals(was, m.topOf(reading) - m.scrollY);
  }

  @Test
  public void scrolledAwayTheRowBeingReadHoldsItsPlace() {
    Model m = new Model(400, 900, 300, 1200, 500, 800, 600);
    m.settle(1000); // reading, well above the end
    String reading = m.anchor;
    int was = m.anchorOffset;
    Runnable[] changes = {
      () -> m.add("n1", 500), // a new message below
      () -> m.heights.set(m.heights.size() - 1, 1100), // the newest growing
      () -> m.heights.set(0, 100), // a row above folding
      () -> m.heights.set(0, 900), // a row above opening
      () -> { m.ids.remove(0); m.heights.remove(0); }, // the oldest trimmed
      () -> m.viewport = 900, // the keyboard
      () -> m.viewport = 1500,
    };
    for (Runnable change : changes) {
      m.update(change);
      assertEquals("the row being read moved on screen", was, m.topOf(reading) - m.scrollY);
    }
  }
}
