// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;
import static com.canticode.jevons.Values.map;

import android.app.ApplicationExitInfo;
import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

public class ExitReporterTest {
  @Test
  public void reasonsHaveTheirPlatformNames() {
    assertEquals("PACKAGE_UPDATED", ExitReporter.reasonName(ApplicationExitInfo.REASON_PACKAGE_UPDATED));
    assertEquals("USER_REQUESTED", ExitReporter.reasonName(ApplicationExitInfo.REASON_USER_REQUESTED));
    assertEquals("CRASH", ExitReporter.reasonName(ApplicationExitInfo.REASON_CRASH));
    assertEquals("CRASH_NATIVE", ExitReporter.reasonName(ApplicationExitInfo.REASON_CRASH_NATIVE));
    assertEquals("ANR", ExitReporter.reasonName(ApplicationExitInfo.REASON_ANR));
    assertEquals("LOW_MEMORY", ExitReporter.reasonName(ApplicationExitInfo.REASON_LOW_MEMORY));
    assertEquals("SIGNALED", ExitReporter.reasonName(ApplicationExitInfo.REASON_SIGNALED));
    // A reason this build has never heard of is still recorded, by number.
    assertEquals("REASON_9999", ExitReporter.reasonName(9999));
  }

  @Test
  public void importanceSaysWhetherTheAppWasInTheForeground() {
    assertEquals("FOREGROUND", ExitReporter.importanceName(100));
    assertEquals("CACHED", ExitReporter.importanceName(400));
    assertEquals("IMPORTANCE_12345", ExitReporter.importanceName(12345));
  }

  @Test
  public void aTraceKeepsItsFirstLinesAndTurnsBinaryIntoDots() {
    StringBuilder many = new StringBuilder();
    for (int i = 0; i < 100; i++) many.append("line ").append(i).append('\n');
    String head = ExitReporter.traceHead(many.toString().getBytes());
    assertTrue(head.startsWith("line 0\nline 1"));
    assertFalse(head.contains("line 50"));
    // A native tombstone is binary: its text runs survive, joined, and its noise does not.
    assertEquals("SIGSEGV | null pointer dereference", ExitReporter.traceHead(
        new byte[] {0, 8, 'S', 'I', 'G', 'S', 'E', 'G', 'V', 0, 1, 'x', 0, 'n', 'u', 'l', 'l', ' ', 'p', 'o', 'i', 'n', 't', 'e', 'r',
                    ' ', 'd', 'e', 'r', 'e', 'f', 'e', 'r', 'e', 'n', 'c', 'e', 0}));
  }

  /**
   * The first start after an earlier build: what its queue held becomes rows named by their own
   * ids, the preferences it kept are deleted once the last row is committed, and the rows are
   * the same ones whenever they are read again.
   */
  @Test
  public void aQueueFromAnEarlierBuildMovesIntoThePadLogOnceAndTheKeysGo() {
    MemoryPreferences prefs = new MemoryPreferences();
    prefs.edit().putString("exit.queue",
        "[{\"id\":\"4321@1700000000123\",\"reason\":\"CRASH\",\"description\":\"x\"},{\"id\":\"77@1700000009999\",\"reason\":\"ANR\"}]")
        .putLong("exit.lastReported", 1700000009999L).putString("exit.runs", "[]").apply();
    List<PadLog.Row> rows = ExitReporter.legacyQueue(prefs);
    assertEquals(2, rows.size());
    PadLog.Row first = rows.get(0);
    assertEquals(PadLog.EXIT, first.source());
    assertEquals(1700000000123L, first.at());
    assertEquals("\"id\":\"4321@1700000000123\"", first.key());
    assertTrue(first.line(), first.line().contains(first.key()));
    // Again: the same rows, so the table writes them once.
    assertEquals(first.key(), ExitReporter.legacyQueue(prefs).get(0).key());

    HostLog.reset();
    HostLogTest.Collector database = new HostLogTest.Collector();
    HostLog.attach(database);
    ExitReporter.write(rows, prefs);
    assertEquals(2, database.rows.size());
    // The keys stay until the last row has been committed.
    assertTrue(prefs.contains("exit.queue"));
    database.rows.get(1).committed().run();
    assertFalse(prefs.contains("exit.queue"));
    assertFalse(prefs.contains("exit.lastReported"));
    assertFalse(prefs.contains("exit.runs"));
    // Nothing to move: the keys go at once.
    prefs.edit().putString("exit.queue", "[]").apply();
    ExitReporter.write(new ArrayList<>(), prefs);
    assertFalse(prefs.contains("exit.queue"));
    HostLog.detach(database);
    HostLog.reset();
  }

  @Test
  public void theSummaryTheCrashLeavesFitsThePlatformsLimitAndCarriesTheBuild() {
    String identity = "0.1.2345 abc1234";
    String summary = ExitReporter.crashSummary(identity,
        new IllegalStateException("bundle " + "x".repeat(300) + " \u00e9\n"));
    assertTrue(summary, summary.getBytes(java.nio.charset.StandardCharsets.US_ASCII).length <= 128);
    assertTrue(summary, summary.startsWith(identity + " | crash IllegalStateException: bundle xxx"));
    assertEquals(identity, ExitReporter.buildOf(summary.getBytes()));
    assertTrue(ExitReporter.crashOf(summary.getBytes()).startsWith("IllegalStateException: bundle"));
    // A record from a process that did not crash names only its build; one from an old build, nothing.
    assertEquals(identity, ExitReporter.buildOf(identity.getBytes()));
    assertEquals("", ExitReporter.crashOf(identity.getBytes()));
    assertEquals("", ExitReporter.buildOf(null));
    assertEquals("", ExitReporter.crashOf(new byte[0]));
    assertTrue(ExitReporter.crashSummary(identity, null).endsWith("| crash ?"));
  }

  @Test
  public void anExitIsRowNamedByItsOwnIdentity() {
    PadLog.Row row = ExitReporter.row(map("id", "12@34", "at", 34L, "reason", "LOW_MEMORY"));
    assertEquals(PadLog.EXIT, row.source());
    assertEquals(34L, row.at());
    assertEquals("\"id\":\"12@34\"", row.key());
    assertTrue(row.line().contains(row.key()));
  }

  /** SharedPreferences in memory: enough for the queue. */
  static final class MemoryPreferences implements android.content.SharedPreferences {
    final java.util.Map<String, Object> values = new java.util.HashMap<>();
    public java.util.Map<String, ?> getAll() { return values; }
    public String getString(String k, String d) { Object v = values.get(k); return v instanceof String ? (String) v : d; }
    public java.util.Set<String> getStringSet(String k, java.util.Set<String> d) { return d; }
    public int getInt(String k, int d) { Object v = values.get(k); return v instanceof Integer ? (Integer) v : d; }
    public long getLong(String k, long d) { Object v = values.get(k); return v instanceof Long ? (Long) v : d; }
    public float getFloat(String k, float d) { return d; }
    public boolean getBoolean(String k, boolean d) { Object v = values.get(k); return v instanceof Boolean ? (Boolean) v : d; }
    public boolean contains(String k) { return values.containsKey(k); }
    public void registerOnSharedPreferenceChangeListener(OnSharedPreferenceChangeListener l) {}
    public void unregisterOnSharedPreferenceChangeListener(OnSharedPreferenceChangeListener l) {}
    public Editor edit() {
      java.util.Map<String, Object> staged = new java.util.HashMap<>();
      return new Editor() {
        public Editor putString(String k, String v) { staged.put(k, v); return this; }
        public Editor putStringSet(String k, java.util.Set<String> v) { staged.put(k, v); return this; }
        public Editor putInt(String k, int v) { staged.put(k, v); return this; }
        public Editor putLong(String k, long v) { staged.put(k, v); return this; }
        public Editor putFloat(String k, float v) { staged.put(k, v); return this; }
        public Editor putBoolean(String k, boolean v) { staged.put(k, v); return this; }
        public Editor remove(String k) { staged.put(k, null); return this; }
        public Editor clear() { values.clear(); return this; }
        public boolean commit() { apply(); return true; }
        public void apply() { for (java.util.Map.Entry<String, Object> e : staged.entrySet()) { if (e.getValue() == null) values.remove(e.getKey()); else values.put(e.getKey(), e.getValue()); } }
      };
    }
  }
}
