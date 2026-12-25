// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/** The logger: lines wait for the device database, tokens never reach it, and a crash's line is committed. */
public class HostLogTest {
  /** A device database's writer, in memory: rows in order, and what each call was told to wait. */
  static final class Collector implements HostLog.Sink {
    final List<PadLog.Row> rows = Collections.synchronizedList(new ArrayList<>());
    final List<Long> waits = Collections.synchronizedList(new ArrayList<>());
    boolean closed;
    @Override public boolean accept(PadLog.Row row, long waitMs) {
      if (closed) return false;
      rows.add(row);
      waits.add(waitMs);
      return true;
    }
    @Override public void flush(long waitMs) {}
    List<Map<String, Object>> lines() throws Exception {
      List<Map<String, Object>> out = new ArrayList<>();
      for (PadLog.Row row : new ArrayList<>(rows)) out.add(obj(decode(row.line())));
      return out;
    }
  }

  @Test
  public void linesWaitForTheDatabaseThenGoInOrderWithTokensBlanked() throws Exception {
    HostLog.reset();
    HostLog.secret("s3cr3t-pad-token-value");
    HostLog.i("PadSession", "connected");
    HostLog.module(new Object[] {"token is", "s3cr3t-pad-token-value", map("k", "s3cr3t-pad-token-value")});
    HostLog.e("PadSession", "bundle", new IllegalStateException("boom"));
    assertEquals(3, HostLog.waitingRows());
    Collector database = new Collector();
    HostLog.attach(database);
    assertEquals(0, HostLog.waitingRows());
    List<Map<String, Object>> lines = database.lines();
    assertEquals(3, lines.size());
    assertEquals("PadSession", s(lines.get(0), "tag"));
    assertEquals("module", s(lines.get(1), "tag"));
    assertFalse(json(lines).contains("s3cr3t"));
    assertTrue(s(lines.get(1), "message").contains(HostLog.REDACTED));
    assertTrue(s(lines.get(2), "message").contains("IllegalStateException: boom"));
    // The line is about the moment it was logged, not the moment the database opened.
    assertEquals(database.rows.get(0).at(), (long) n(lines.get(0), "t", 0));
    for (PadLog.Row row : database.rows) assertEquals(PadLog.HOST, row.source());
    // From here a line goes straight to the database.
    HostLog.i("PadSession", "later");
    assertEquals(4, database.rows.size());
    assertEquals(0, HostLog.waitingRows());
    HostLog.detach(database);
    HostLog.reset();
  }

  /** Before the database opens the logger holds 2,000 lines, the newest, and says how many it turned away. */
  @Test
  public void theWaitingListIsBoundedAndCountsWhatItDropped() throws Exception {
    HostLog.reset();
    for (int i = 0; i < HostLog.WAITING + 25; i++) HostLog.i("t", "line " + i);
    assertEquals(HostLog.WAITING, HostLog.waitingRows());
    Collector database = new Collector();
    HostLog.attach(database);
    List<Map<String, Object>> lines = database.lines();
    assertEquals(HostLog.WAITING + 1, lines.size());
    assertTrue(s(lines.get(0), "message"), s(lines.get(0), "message").startsWith("25 lines were dropped"));
    assertEquals("line 25", s(lines.get(1), "message"));
    assertEquals("line " + (HostLog.WAITING + 24), s(lines.get(lines.size() - 1), "message"));
    HostLog.detach(database);
    HostLog.reset();
  }

  /** A fatal line and an error off the main thread are waited for; an info line is not. */
  @Test
  public void theLastLinesOfADyingProcessAreWaitedFor() throws Exception {
    HostLog.reset();
    Collector database = new Collector();
    HostLog.attach(database);
    HostLog.i("t", "info");
    HostLog.e("t", "error");
    HostLog.log(HostLog.FATAL, "crash", "uncaught", null);
    assertEquals(List.of(0L, HostLog.ERROR_WAIT_MS, HostLog.FATAL_WAIT_MS), database.waits);
    HostLog.detach(database);
    HostLog.reset();
  }

  /** A sink that closed takes nothing: the line waits for the next one. */
  @Test
  public void aClosedDatabaseLeavesTheLineWaiting() throws Exception {
    HostLog.reset();
    Collector first = new Collector();
    HostLog.attach(first);
    first.closed = true;
    HostLog.i("t", "while closing");
    assertEquals(1, HostLog.waitingRows());
    HostLog.detach(first);
    Collector next = new Collector();
    HostLog.attach(next);
    assertEquals("while closing", s(next.lines().get(0), "message"));
    HostLog.detach(next);
    HostLog.reset();
  }

  /** A fault shows in the first characters of a host line, which is how the table keeps it longer than chatter. */
  @Test
  public void aHostLineSaysItsLevelAtTheFront() {
    String line = PadLog.hostLine(1700000000000L, HostLog.ERROR, "PadSession", "bundle \"x\"", null);
    assertTrue(line.substring(0, 48), line.substring(0, 48).contains("\"level\":\"error\""));
    // Text that looks like a level cannot pass for one: its quotes are escaped.
    String chatter = PadLog.hostLine(1700000000000L, HostLog.INFO, "t", "\"level\":\"error\"", null);
    assertFalse(chatter.substring(0, 48).contains("\"level\":\"error\""));
  }

  /**
   * 🎯T174: one redaction pass over everything: registered secrets, pad tokens, bearer
   * credentials and a URL's secret segment, in the message, the tag and the fields (keys and
   * nested values), with credential fields blanked; the daemon's own route segments stay.
   */
  @Test
  public void everyPartOfALineGoesThroughTheOneRedactionPass() throws Exception {
    HostLog.reset();
    Collector database = new Collector();
    HostLog.attach(database);
    String padToken = "opd_" + "Q".repeat(43);
    HostLog.secretURL("https://example.invalid/abcdefghijklmnopqrstuvwxyz");
    HostLog.log(HostLog.INFO, "tag " + padToken,
        "GET https://example.invalid/abcdefghijklmnopqrstuvwxyz/v1/status with "
            + padToken + " and Authorization: Bearer zzzzzzzzzzzz; segment alone abcdefghijklmnopqrstuvwxyz;"
            + " other wss://x.example/topsecretseg/v1 and https://x.example/v1/status",
        map("token", "plain-value", "nested", map("deep", List.of(padToken)), padToken, "k"));
    String line = json(database.lines());
    HostLog.detach(database);
    HostLog.reset();
    for (String leak : new String[] {"QQQQ", "zzzzzzzz", "abcdefghijklmnopqrstuvwxyz", "topsecretseg",
             "plain-value"})
      assertFalse(leak + " leaked: " + line, line.contains(leak));
    assertTrue(line, line.contains("https://x.example/v1/status"));
    assertTrue(line, line.contains("Bearer " + HostLog.REDACTED));
    assertEquals("crash text too", -1,
        HostLog.redact("at java.net.URL(https://h.example/s3cr3tSegment/v1)").indexOf("s3cr3tSegment"));
    assertEquals("idempotent", HostLog.redact(HostLog.redact(line)), HostLog.redact(line));
  }
}
