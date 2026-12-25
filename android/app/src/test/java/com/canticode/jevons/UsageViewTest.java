// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.UsageFixtures.*;
import static org.junit.Assert.*;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.Test;

/** What the widget says, from the replica alone. */
public final class UsageViewTest {
  private static final List<Map<String, Object>> CLAUDE = list(
      backend("claude", "Claude", "anthropic", NOW - 23 * MINUTE, NOW + 6 * HOUR, false, "available", ""));
  private static final List<Map<String, Object>> WINDOW = list(win("claude", "W", 30, "ok"));

  @Test
  public void aFreshReadingIsDrawnUnderTheTitle() {
    var view = UsageView.compose(replica(CLAUDE, WINDOW), NOW);
    assertEquals("Jevons usage", view.header());
    var bar = view.rows().get(0).bars().get(0);
    assertEquals(Integer.valueOf(30), bar.fillPercent());
    assertEquals(UsageRows.OK, bar.colour());
    assertFalse(bar.dimmed());
  }

  @Test
  public void aReplicaWithNoUsageYetAsksToOpenTheApp() {
    var view = UsageView.compose(null, NOW);
    assertEquals(UsageView.NO_DATA, view.header());
    assertTrue(view.rows().isEmpty());
    assertEquals(UsageView.NO_DATA, UsageView.compose(new UsageView.Replica(null, list(), list()), NOW).header());
  }

  @Test
  public void aMeterWithNothingPublishedSaysSo() {
    assertEquals("Jevons usage · none published yet", UsageView.compose(replica(list(), list()), NOW).header());
  }

  @Test
  public void aStartingMeterDoesNotReplaceTheStoredReadingAndSaysHowOldItIs() {
    // The service records "starting" beside the rows it already holds; it never writes the
    // starting snapshot's figures (planusage.go readPlanUsage).
    var view = UsageView.compose(replica("Usage meter starting.", false, CLAUDE, WINDOW), NOW);
    assertEquals("Jevons usage · meter starting · last reading 23m old", view.header());
    var bar = view.rows().get(0).bars().get(0);
    assertEquals("the stored figure", Integer.valueOf(30), bar.fillPercent());
    assertEquals("in its measured colour", UsageRows.OK, bar.colour());
    assertTrue("dimmed: it is not a fresh reading", bar.dimmed());
    assertNotNull("the pace chevron stays", bar.pacePercent());
    assertNull("the age is in the header, not each column", view.rows().get(0).stale());
  }

  @Test
  public void aMeterThatCannotStartSaysSo() {
    var view = UsageView.compose(replica("Usage meter cannot start: disk I/O error.", false, CLAUDE, WINDOW), NOW);
    assertEquals("Jevons usage · meter cannot start · last reading 23m old", view.header());
    assertEquals(Integer.valueOf(30), view.rows().get(0).bars().get(0).fillPercent());
    assertTrue(view.rows().get(0).bars().get(0).dimmed());
  }

  @Test
  public void aMeterStillGatheringItsFirstBatchIsStartingToo() {
    assertEquals("Jevons usage · meter starting · last reading 23m old",
        UsageView.compose(replica("", true, CLAUDE, WINDOW), NOW).header());
  }

  @Test
  public void anUnavailableFeedKeepsTheReadingAndLabelsIt() {
    var view = UsageView.compose(replica("Usage feed unavailable.", false, CLAUDE, WINDOW), NOW);
    assertEquals("Jevons usage · feed unavailable · last reading 23m old", view.header());
    assertEquals(UsageRows.OK, view.rows().get(0).bars().get(0).colour());
    assertTrue(view.rows().get(0).bars().get(0).dimmed());
  }

  @Test
  public void aReadingJustTakenSaysJustNow() {
    var fresh = list(backend("claude", "Claude", "anthropic", NOW - 20_000, NOW + HOUR, false, "available", ""));
    assertEquals("Jevons usage · meter starting · last reading just now",
        UsageView.compose(replica("Usage meter starting.", false, fresh, WINDOW), NOW).header());
  }

  @Test
  public void withNoStoredReadingThereAreNoNumbersAndNoAge() {
    var view = UsageView.compose(replica("Usage meter starting.", false, list(), list()), NOW);
    assertEquals("Jevons usage · meter starting", view.header());
    assertTrue(view.rows().isEmpty());
  }

  @Test
  public void theAgeIsThatOfTheNewestProviderReading() {
    var two = list(
        backend("claude", "Claude", "anthropic", NOW - 3 * HOUR, 0, false, "available", ""),
        backend("codex", "Codex", "openai", NOW - 5 * MINUTE, 0, false, "available", ""));
    assertEquals("Jevons usage · feed unavailable · last reading 5m old",
        UsageView.compose(replica("Usage feed unavailable.", false, two, list()), NOW).header());
  }

  @Test
  public void theServedDeadlineDimsAHealthyFeedsStaleProvider() {
    var view = UsageView.compose(replica(list(
        backend("claude", "Claude", "anthropic", NOW - 7 * HOUR, NOW - HOUR, false, "available", "")), WINDOW), NOW);
    assertEquals("Jevons usage", view.header());
    assertTrue(view.rows().get(0).bars().get(0).dimmed());
    assertEquals("last known · 7h old", view.rows().get(0).stale());
  }

  // The service writes these words (internal/service/planusage.go); the widget tells them apart
  // by their opening. If either changes, so must the other.
  @Test
  public void theProblemWordsAreTheServices() throws Exception {
    String service = new String(Files.readAllBytes(Path.of("../../internal/service/planusage.go")), java.nio.charset.StandardCharsets.UTF_8);
    assertTrue(service.contains("planProblemStarting    = \"" + UsageView.PROBLEM_STARTING + ".\""));
    assertTrue(service.contains("planProblemCannotStart = \"" + UsageView.PROBLEM_CANNOT_START + "\""));
  }
}
