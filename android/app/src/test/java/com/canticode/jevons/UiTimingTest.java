// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.Test;

/** Where the main thread's time goes, as the log is told it: names and durations only. */
public class UiTimingTest {
  static final long MS = 1_000_000L;
  long now = 1_000 * MS;
  final List<Object[]> lines = new ArrayList<>();
  final UiTiming timing =
      new UiTiming((level, message, fields) -> lines.add(new Object[] {level, message, fields}),
          () -> now);

  void work(String stage, long ms) {
    long start = timing.begin(stage);
    now += ms * MS;
    timing.end(stage, start);
  }

  @Test
  public void aSlowUpdateIsLoggedAtOnceWithItsStages() {
    work("luau.on_action", 2);
    work("luau.view", 60);
    work("apply.compare", 10);
    timing.endUpdate();
    assertEquals(1, lines.size());
    assertEquals("warn", lines.get(0)[0]);
    assertEquals("slow update: 72 ms after luau.on_action", lines.get(0)[1]);
    @SuppressWarnings("unchecked")
    Map<String, Object> fields = (Map<String, Object>) lines.get(0)[2];
    @SuppressWarnings("unchecked")
    Map<String, Object> stages = (Map<String, Object>) fields.get("stages_ms");
    assertEquals(60.0, stages.get("luau.view"));
    assertEquals(10.0, stages.get("apply.compare"));
  }

  @Test
  public void aQuickUpdateIsNotLoggedAndSlowOnesAreRateLimited() {
    work("luau.view", 5);
    timing.endUpdate();
    assertTrue(lines.isEmpty());
    for (int i = 0; i < 3; i++) {
      work("luau.view", 80);
      timing.endUpdate();
    }
    assertEquals("only the first slow update within the gap is logged", 1, lines.size());
    now += UiTiming.SLOW_GAP_MS * MS;
    work("luau.view", 80);
    timing.endUpdate();
    assertEquals(2, lines.size());
    @SuppressWarnings("unchecked")
    Map<String, Object> fields = (Map<String, Object>) lines.get(1)[2];
    assertEquals(2, fields.get("slow_not_logged"));
  }

  @Test
  public void workThatAppliedNoTreeDoesNotCountTowardsTheNextUpdate() {
    work("luau.callback", 1);
    now += 5_000 * MS; // idle: that callback changed nothing
    work("luau.on_action", 1);
    work("luau.view", 10);
    timing.endUpdate();
    assertTrue("an idle gap is not an update's time", lines.isEmpty());
  }

  @Test
  public void aSummaryComesOncePerPeriodWithEachStage() {
    for (int i = 0; i < 10; i++) {
      work("luau.view", 4 + i);
      timing.endUpdate();
    }
    timing.frame(1, 2, 8);
    timing.poll("poll.scene_compare", 3);
    assertTrue(lines.isEmpty());
    now += UiTiming.REPORT_EVERY_MS * MS;
    work("luau.view", 4);
    timing.endUpdate();
    assertEquals(1, lines.size());
    assertEquals("info", lines.get(0)[0]);
    assertTrue((String) lines.get(0)[1], ((String) lines.get(0)[1]).startsWith("ui timing: 11 updates"));
    @SuppressWarnings("unchecked")
    Map<String, Object> stages =
        (Map<String, Object>) ((Map<String, Object>) lines.get(0)[2]).get("stages");
    assertTrue(stages.containsKey("luau.view"));
    assertTrue(stages.containsKey("frame.total"));
    assertTrue(stages.containsKey("poll.scene_compare"));
  }
}
