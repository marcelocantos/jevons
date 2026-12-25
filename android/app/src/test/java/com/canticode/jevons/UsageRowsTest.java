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

/**
 * The widget draws what the meter serves (usage/usage-states.md): every name, vendor, state, band
 * and the pace line arrive in the replica. None of them is derived here but the point on the pace
 * line at this device's clock, which the chat's meter takes the same way.
 */
public final class UsageRowsTest {
  private static List<UsageRows.Row> rows(List<Map<String, Object>> backends, List<Map<String, Object>> windows) {
    return UsageRows.fromRows(backends, windows, NOW, false);
  }

  @Test
  public void barLabelsFillAndColourAreTheServed() {
    var rows = rows(list(backend("claude", "Claude", "anthropic")), list(
        win("claude", "S", 80, "hot"), win("claude", "W", 55, "ok"),
        win("claude", "F", 100, "exhausted", "exhausted", "", WEEK_LINE)));
    var bars = rows.get(0).bars();
    assertEquals(List.of("S", "W", "F"), bars.stream().map(UsageRows.Bar::label).toList());
    assertEquals(List.of(80, 55, 0), bars.stream().map(UsageRows.Bar::fillPercent).toList());
    assertEquals(List.of(UsageRows.CRITICAL, UsageRows.OK, UsageRows.CRITICAL), bars.stream().map(UsageRows.Bar::colour).toList());
    assertEquals("resets in 48h", bars.get(0).reset());
    assertEquals("Claude", rows.get(0).label());
    assertEquals("anthropic", rows.get(0).mark());
  }

  @Test
  public void everyServedBandHasItsColour() {
    var bars = rows(list(backend("codex", "Codex", "openai")), list(
        win("codex", "S", 95, "hot"), win("codex", "W", 60, "ahead"), win("codex", "M", 10, "ok"),
        win("codex", "U", 34, "under"), win("codex", "X", 40, "x-under"), win("codex", "L", 40, "locked"))).get(0).bars();
    assertEquals(List.of(UsageRows.CRITICAL, UsageRows.ELEVATED, UsageRows.OK, UsageRows.UNDER, UsageRows.LOCKED, UsageRows.LOCKED),
        bars.stream().map(UsageRows.Bar::colour).toList());
    assertNull(rows(list(backend("codex", "Codex", "openai")), list(win("codex", "S", 95, "hot"))).get(0).stale());
  }

  @Test
  public void unknownBandHasNoInventedColour() {
    var bars = rows(list(backend("cursor", "Cursor", "cursor")), list(
        win("cursor", "M", 27, ""), win("cursor", "A", 40, "unrecognized"))).get(0).bars();
    assertTrue(bars.stream().allMatch(b -> b.colour() == UsageRows.NO_COLOUR));
  }

  @Test
  public void missingWindowHasNoFillAndAStaleOneKeepsItsBandColourDimmed() {
    var rows = rows(list(
        backend("grok", "Grok", "xai", NOW - 30 * MINUTE, NOW - 15 * MINUTE, false, "available", ""),
        backend("cursor", "Cursor", "cursor")), list(win("grok", "W", 10, "ok"), win("grok", "S", null, "")));
    var grok = rows.get(0);
    assertEquals(Integer.valueOf(10), grok.bars().get(0).fillPercent());
    assertEquals("a stale bar keeps its band colour", UsageRows.OK, grok.bars().get(0).colour());
    assertTrue("and is dimmed", grok.bars().get(0).dimmed());
    assertEquals(0x80, UsageRows.fillColour(grok.bars().get(0)) >>> 24);
    assertEquals(UsageRows.OK & 0x00ffffff, UsageRows.fillColour(grok.bars().get(0)) & 0x00ffffff);
    assertNull("a window with no number is never a fabricated 0%", grok.bars().get(1).fillPercent());
    assertEquals("last known · 30m old", grok.stale());
    assertEquals("no published window", rows.get(1).stale());
    assertTrue(rows.get(1).bars().isEmpty());
  }

  @Test
  public void theStaleRuleIsTheServedFlagTheServedDeadlineAndALostFeed() {
    var one = list(backend("claude", "Claude", "anthropic", FRESH, NOW + 10 * MINUTE, false, "available", ""));
    var window = list(win("claude", "W", 40, "ok"));
    assertFalse(UsageRows.fromRows(one, window, NOW, false).get(0).bars().get(0).dimmed());
    assertTrue("the deadline passes with no new reading",
        UsageRows.fromRows(one, window, NOW + 11 * MINUTE, false).get(0).bars().get(0).dimmed());
    assertTrue("a lost feed", UsageRows.fromRows(one, window, NOW, true).get(0).bars().get(0).dimmed());
    var flagged = list(backend("claude", "Claude", "anthropic", FRESH, NOW + 6 * HOUR, true, "available", ""));
    assertTrue(UsageRows.fromRows(flagged, window, NOW, false).get(0).bars().get(0).dimmed());
    var old = list(backend("claude", "Claude", "anthropic", NOW - 8 * 24 * HOUR, 0, false, "available", ""));
    assertFalse("no age limit of its own: an old reading with no served stale is not stale",
        UsageRows.fromRows(old, window, NOW, false).get(0).bars().get(0).dimmed());
  }

  @Test
  public void aLostFeedKeepsAFreshReadingsMeasuredColourAndLeavesTheAgeToTheHeader() {
    var backends = list(backend("claude", "Claude", "anthropic"));
    var window = list(win("claude", "S", 40, "hot"));
    assertEquals(UsageRows.CRITICAL, UsageRows.fromRows(backends, window, NOW, false).get(0).bars().get(0).colour());
    var lost = UsageRows.fromRows(backends, window, NOW, true).get(0);
    assertEquals(UsageRows.CRITICAL, lost.bars().get(0).colour());
    assertTrue(lost.bars().get(0).dimmed());
    assertEquals(Integer.valueOf(40), lost.bars().get(0).fillPercent());
    assertNull("the widget header carries the age", lost.stale());
  }

  @Test
  public void unavailableProviderShowsItsLastBandAndExplainsTheFailure() {
    var row = rows(list(backend("cursor", "Cursor", "cursor", NOW - 2 * HOUR, NOW - HOUR, true, "unavailable",
        "cursor usage: HTTP 401 (token may be expired)")), list(win("cursor", "M", 73, "under"))).get(0);
    assertEquals("the band is the meter's served one", UsageRows.UNDER, row.bars().get(0).colour());
    assertEquals(Integer.valueOf(73), row.bars().get(0).fillPercent());
    assertEquals("last known · 2h old", row.stale());
    assertTrue(row.failure().contains("HTTP 401"));
    assertEquals("the detail in brackets does not fit a column", "cursor usage: HTTP 401", UsageRender.failureLine(row));
  }

  @Test
  public void unavailableBackendSaysSoInsteadOfAnAge() {
    var row = rows(list(backend("ollama", "ollama", "", 0, 0, false, "unavailable", "")), list()).get(0);
    assertEquals("unavailable", row.stale());
  }

  @Test
  public void aBackendWithoutALabelIsNamedByItsProvider() {
    assertEquals("mystery-instance", rows(list(backend("mystery-instance", "", "")), list()).get(0).label());
  }

  @Test
  public void staleAgeUsesCockpitScaleNotUnboundedMinutes() {
    assertEquals("now", UsageRows.relativeAge(NOW - 5_000, NOW));
    assertEquals("2h", UsageRows.relativeAge(NOW - 2 * HOUR, NOW));
    assertEquals("3d", UsageRows.relativeAge(NOW - 3 * 24 * HOUR, NOW));
    assertFalse(UsageRows.relativeAge(NOW - 432054 * MINUTE, NOW).endsWith("m"));
  }

  @Test
  public void exhaustedWindowGetsTheCockpitBorderOnlyWhileCurrent() {
    var windows = list(win("cursor", "M", 44, "ok"), win("cursor", "A", 100, "exhausted", "exhausted", "", WEEK_LINE));
    var bars = rows(list(backend("cursor", "Cursor", "cursor")), windows).get(0).bars();
    assertFalse(bars.get(0).exhausted());
    assertTrue(bars.get(1).exhausted());
    assertEquals(Integer.valueOf(0), bars.get(1).fillPercent());
    assertEquals("exhausted bars are empty", 0f, UsageRows.fillDp(bars.get(1), 72f), 0f);
    var stale = UsageRows.fromRows(list(backend("cursor", "Cursor", "cursor", FRESH, 0, true, "available", "")),
        windows, NOW, false).get(0).bars();
    assertFalse("a stale spent window never looks current", stale.get(1).exhausted());
  }

  // The pace line is [[at_ms, used_percent], ...]: the point on it at this clock is the marker.

  @Test
  public void paceIsThePointOnTheServedLineAtThisDevicesClock() {
    assertEquals(3.0 / 7 * 100, UsageRows.paceAt(WEEK_LINE, NOW), 1e-6);
    assertEquals("before the first point: its value", 10, UsageRows.paceAt("[[1000,10],[2000,20]]", 500), 0);
    assertEquals(15, UsageRows.paceAt("[[1000,10],[2000,20]]", 1500), 1e-9);
    assertEquals("after the last: its value", 20, UsageRows.paceAt("[[1000,10],[2000,20]]", 9000), 0);
    assertNull(UsageRows.paceAt("[]", NOW));
    assertNull(UsageRows.paceAt("not json", NOW));
    assertNull(UsageRows.paceAt(null, NOW));
    var later = UsageRows.fromRows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "W", 30, "ok")),
        NOW + 24 * HOUR, false).get(0).bars().get(0);
    var now = rows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "W", 30, "ok"))).get(0).bars().get(0);
    assertEquals(Integer.valueOf(43), now.pacePercent());
    assertEquals("the marker moves with the clock, the reading does not", Integer.valueOf(57), later.pacePercent());
  }

  @Test
  public void aStaleBarKeepsItsPaceChevron() {
    var backends = list(backend("claude", "Claude", "anthropic", NOW - 7 * HOUR, NOW - HOUR, false, "available", ""));
    var bar = rows(backends, list(win("claude", "W", 30, "ahead"))).get(0).bars().get(0);
    assertTrue(bar.dimmed());
    assertEquals("a stale reading keeps its marker", Integer.valueOf(43), bar.pacePercent());
    assertFalse(bar.exhausted());
    assertNotEquals("it keeps a band colour", UsageRows.NO_COLOUR, bar.colour());
    assertTrue("and still draws its fill", UsageRows.fillDp(bar, 72f) > 0f);
    var lost = UsageRows.fromRows(backends, list(win("claude", "W", 30, "ahead")), NOW, true).get(0).bars().get(0);
    assertEquals("a lost feed keeps it too", Integer.valueOf(43), lost.pacePercent());
  }

  @Test
  public void nothingIsInventedWhenNoPaceLineIsServed() {
    var bar = rows(list(backend("claude", "Claude", "anthropic")),
        list(win("claude", "W", 40, "ok", "normal", "", "[]"))).get(0).bars().get(0);
    assertNull("no pace line, no chevron: never linear time", bar.pacePercent());
  }

  @Test
  public void aMissingWindowDrawsNoMarkerAndNoFill() {
    var bar = rows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "G", null, ""))).get(0).bars().get(0);
    assertNull(bar.fillPercent());
    assertNull("missing draws no marker", bar.pacePercent());
    assertEquals(0f, UsageRows.fillDp(bar, 72f), 0f);
    assertFalse("a missing window is the meter's, not a stale one's", bar.exhausted());
  }

  @Test
  public void aReadingAlwaysDrawsItsDivotTrueToTheNumber() {
    var bar = rows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "O", 0, "ok"))).get(0).bars().get(0);
    assertEquals("the number stays true", Integer.valueOf(0), bar.fillPercent());
    assertTrue(UsageRows.fillDp(bar, 72f) >= UsageRows.MIN_FILL_DP);
    var real = rows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "W", 60, "ok"))).get(0).bars().get(0);
    assertEquals("a real fill is not stretched", 43.2f, UsageRows.fillDp(real, 72f), 0.01f);
  }

  @Test
  public void familiesAndPeriodLettersAreServed() {
    var windows = list(
        win("antigravity", "5", 1, "ok", "normal", "Gem", WEEK_LINE), win("antigravity", "W", 2, "ahead", "normal", "Gem", WEEK_LINE),
        win("antigravity", "A", 3, "ok", "normal", "", WEEK_LINE),
        win("antigravity", "5", 4, "ok", "normal", "3P", WEEK_LINE), win("antigravity", "W", 5, "ok", "normal", "3P", WEEK_LINE));
    var bars = rows(list(backend("antigravity", "Antigravity", "antigravity")), windows).get(0).bars();
    assertEquals(List.of("5", "W", "A", "5", "W"), bars.stream().map(UsageRows.Bar::label).toList());
    assertEquals(java.util.Arrays.asList("Gem", "Gem", null, "3P", "3P"), bars.stream().map(UsageRows.Bar::group).toList());
    assertEquals(List.of(new UsageRows.BarGroup("Gem", 2), new UsageRows.BarGroup("", 1), new UsageRows.BarGroup("3P", 2)),
        UsageRows.barGroups(bars));
    var plain = rows(list(backend("claude", "Claude", "anthropic")), list(win("claude", "F", 1, "ok"))).get(0).bars();
    assertTrue("a window with no family is not grouped", UsageRows.barGroups(plain).isEmpty());
  }

  @Test
  public void windowsBelongToTheirOwnProvider() {
    var rows = rows(list(backend("claude", "Claude", "anthropic"), backend("codex", "Codex", "openai")),
        list(win("claude", "W", 10, "ok"), win("codex", "W", 20, "ok"), win("codex", "S", 30, "ok")));
    assertEquals(1, rows.get(0).bars().size());
    assertEquals(2, rows.get(1).bars().size());
  }

  // The widget keeps no name table, provider filter, state rule or age limit of its own; the
  // meter serves them (usage/usage-states.md). The same scan guards the pad
  // (internal/webpad/luau/usage_states_test.mjs) and the panel (check-single-pace.ts).
  @Test
  public void theSourceKeepsNoTableOrRuleTheMeterServes() throws Exception {
    String source = new String(Files.readAllBytes(Path.of("src/main/java/com/canticode/jevons/UsageRows.java")), java.nio.charset.StandardCharsets.UTF_8);
    for (String forbidden : List.of("PROVIDER_LABELS", "COMPANY", "periodAndGroup", "HIDDEN_PROVIDERS", "MAX_AGE_SECONDS",
        "bedrock", "\"weekly\"", "\"session\"", "measuredBand", "elapsed")) {
      assertFalse("UsageRows.java must not contain " + forbidden, source.contains(forbidden));
    }
  }
}
