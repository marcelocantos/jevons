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
    boolean wasAtEnd;
    String anchor = "";
    int anchorOffset;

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
      wasAtEnd = PadViews.nearBottom(content(), viewport, scrollY, NEAR);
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
      int rows = ids.size();
      String last = ids.get(rows - 1);
      int lastHeight = heights.get(rows - 1);
      int room = viewport;
      change.run();
      boolean aboveEnd = room == viewport && rows == ids.size()
          && last.equals(ids.get(ids.size() - 1)) && lastHeight == heights.get(ids.size() - 1);
      // The ScrollView clamps its offset to the new content first.
      int clamped = Math.max(0, Math.min(scrollY, content() - viewport));
      settle(PadViews.settleTarget(wasAtEnd, readerCaused, aboveEnd, content(), viewport,
          clamped, topOf(anchor), anchorOffset));
    }

    void update(Runnable change) {
      update(change, false);
    }

    int end() {
      return Math.max(0, content() - viewport);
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
