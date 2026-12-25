// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.io.IOException;
import java.util.*;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;

/**
 * The pad_log table over the real replica bridge and sqlpipe (make -C android host-replica): what
 * is written, what is never written twice, and the bound that keeps a crash's evidence when a log
 * storm follows it.
 */
public class PadLogTest {
  private long db;

  @Before public void open() throws IOException {
    db = DeviceSync.open(":memory:", DeviceSync.DDL);
  }

  @After public void close() {
    SqlReplica.close(db);
  }

  private int count(String where) throws IOException {
    return (int) n(SqlReplica.queryHandle(db, "SELECT count(*) AS n FROM pad_log WHERE " + where, new Object[0]).get(0), "n", -1);
  }

  private static PadLog.Row line(String level, String message) {
    long at = System.currentTimeMillis();
    return new PadLog.Row(PadLog.HOST, PadLog.hostLine(at, level, "t", message, null), at);
  }

  private static PadLog.Row exit(String id) {
    return ExitReporter.row(map("id", id, "at", 1700000000000L, "reason", "CRASH"));
  }

  @Test public void rowsKeepTheirOwnTimeAndSourceAndOrder() throws IOException {
    PadLog.append(db, List.of(new PadLog.Row(PadLog.HOST, "{\"t\":5}", 5), new PadLog.Row(PadLog.EVENT, "{\"kind\":\"x\"}", 9)));
    List<Map<String, Object>> rows = SqlReplica.queryHandle(db, "SELECT at, source, line FROM pad_log ORDER BY pk", new Object[0]);
    assertEquals(2, rows.size());
    assertEquals(5.0, n(rows.get(0), "at", 0), 0);
    assertEquals("host", rows.get(0).get("source"));
    assertEquals("{\"kind\":\"x\"}", rows.get(1).get("line"));
  }

  /** Reading the platform's record again at every start writes it once. */
  @Test public void anExitIsWrittenOnceWhateverNumberOfStartsReadIt() throws IOException {
    assertEquals(2, PadLog.append(db, List.of(exit("12@34"), line("info", "x"))));
    assertEquals(0, PadLog.append(db, List.of(exit("12@34"))));
    assertEquals(1, PadLog.append(db, List.of(exit("12@35"))));
    // Twice in the one batch.
    assertEquals(1, PadLog.append(db, List.of(exit("99@1"), exit("99@1"))));
    assertEquals(3, count("source = 'exit'"));
    // A different pid at the same time is a different process.
    assertEquals(1, PadLog.append(db, List.of(exit("13@34"))));
  }

  /** A batch is one transaction: a row that cannot be written leaves none of it. */
  @Test public void aFailedBatchWritesNothing() throws IOException {
    PadLog.append(db, List.of(line("info", "kept")));
    try {
      PadLog.append(db, Arrays.asList(line("info", "a"), null));
      fail("a null row is a bug");
    } catch (RuntimeException expected) {
      // The transaction was rolled back.
    }
    assertEquals(1, count("1 = 1"));
    PadLog.append(db, List.of(line("info", "next"))); // and the database still takes writes
    assertEquals(2, count("1 = 1"));
  }

  @Test public void aLineTooLongIsReplacedByAnAccountOfIt() throws IOException {
    PadLog.append(db, List.of(new PadLog.Row(PadLog.EVENT, "x".repeat(PadLog.MAX_LINE + 1), 1)));
    List<Map<String, Object>> rows = SqlReplica.queryHandle(db, "SELECT source, line FROM pad_log", new Object[0]);
    assertEquals(1, rows.size());
    assertEquals("host", rows.get(0).get("source"));
    assertTrue(rows.get(0).get("line").toString().contains("oversized diagnostic omitted"));
  }

  /** UTF-8 goes in as UTF-8. */
  @Test public void textSurvivesAsUtf8() throws IOException {
    PadLog.append(db, List.of(line("info", "caf\u00e9 \ud83d\ude80 \u2014")));
    assertEquals("caf\u00e9 \ud83d\ude80 \u2014", s(obj(PadLog.hostLines(db, 0, 10).get(0)), "message"));
  }

  /**
   * The bound: a storm of ordinary lines, then of errors, then of exits, each cannot push out
   * the others' newest. The whole table never passes the sum of the tiers and the slack.
   */
  @Test public void theTableIsBoundedInTiersAndKeepsEvidenceThroughAStorm() throws IOException {
    int bound = PadLog.KEEP_LINES + PadLog.KEEP_FAULTS + PadLog.KEEP_EXITS + PadLog.SLACK;
    PadLog.append(db, List.of(exit("1@1"), line("fatal", "the crash"), line("error", "first error")));
    List<PadLog.Row> storm = new ArrayList<>();
    for (int i = 0; i < 10_000; i++) storm.add(line("info", "chatter " + i));
    for (int from = 0; from < storm.size(); from += 1000) PadLog.append(db, storm.subList(from, from + 1000));
    // A storm of ordinary lines did not push out the evidence, and the newest of it remains.
    assertEquals(1, count("source = 'exit'"));
    assertEquals(2, count("line LIKE '%\"level\":\"fatal\"%' OR line LIKE '%\"level\":\"error\"%'"));
    assertTrue("table: " + count("1 = 1"), count("1 = 1") <= bound);
    assertTrue(count("line LIKE '%chatter%'") >= PadLog.KEEP_LINES);
    assertEquals(1, count("line LIKE '%chatter 9999%'"));
    assertEquals(0, count("line LIKE '%\"chatter 0\"%'"));

    // A storm of errors: the newest KEEP_FAULTS remain; the exit and the chatter are untouched.
    int chatter = count("line LIKE '%chatter%'");
    List<PadLog.Row> errors = new ArrayList<>();
    for (int i = 0; i < 1000; i++) errors.add(line(i % 2 == 0 ? "error" : "fatal", "e" + i));
    PadLog.append(db, errors);
    assertEquals(1, count("source = 'exit'"));
    assertEquals(PadLog.KEEP_FAULTS, count("line LIKE '%\"level\":\"error\"%' OR line LIKE '%\"level\":\"fatal\"%'"));
    assertEquals(1, count("line LIKE '%\"message\":\"e999\"%'"));
    assertEquals(0, count("line LIKE '%the crash%'"));
    assertEquals(chatter, count("line LIKE '%chatter%'"));

    // A crash loop: the newest KEEP_EXITS exit reports remain.
    for (int i = 0; i < 300; i++) PadLog.append(db, List.of(exit("5@" + i)));
    PadLog.append(db, storm.subList(0, 3000));
    assertEquals(PadLog.KEEP_EXITS, count("source = 'exit'"));
    assertEquals(1, count("source = 'exit' AND line LIKE '%5@299%'"));
    assertEquals(0, count("source = 'exit' AND line LIKE '%\"5@0\"%'"));
    assertTrue("table: " + count("1 = 1"), count("1 = 1") <= bound);
  }

  @Test public void hostLinesAreTheHostsOwnAfterARowNumber() throws IOException {
    PadLog.append(db, List.of(line("info", "one"), new PadLog.Row(PadLog.EXIT, "{\"id\":\"1@1\"}", 1, null, null), line("warn", "two"), line("info", "three")));
    List<Object> all = PadLog.hostLines(db, 0, 10);
    assertEquals(3, all.size());
    assertEquals("one", s(obj(all.get(0)), "message"));
    long after = (long) n(obj(all.get(0)), "seq", 0);
    List<Object> rest = PadLog.hostLines(db, after, 10);
    assertEquals(List.of("two", "three"), List.of(s(obj(rest.get(0)), "message"), s(obj(rest.get(1)), "message")));
    assertEquals(1, PadLog.hostLines(db, 0, 1).size());
  }
}
