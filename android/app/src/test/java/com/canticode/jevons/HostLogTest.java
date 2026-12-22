// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.nio.file.Files;
import java.util.*;
import org.junit.Test;

/** The logger: lines are journaled, tokens never are, and a failed send loses nothing. */
public class HostLogTest {
  @Test
  public void linesAreJournaledWithTokensBlankedAndSentUntilAcknowledged() throws Exception {
    LogJournal journal = new LogJournal(Files.createTempDirectory("hostlog").toFile());
    HostLog.use(journal);
    HostLog.secret("s3cr3t-pad-token-value");
    HostLog.i("PadSession", "connected");
    HostLog.module(new Object[] {"token is", "s3cr3t-pad-token-value", map("k", "s3cr3t-pad-token-value")});
    HostLog.e("PadSession", "bundle", new IllegalStateException("boom"));
    List<Object> lines = HostLog.read(0, 10);
    assertEquals(3, lines.size());
    assertEquals("module", s(obj(lines.get(1)), "tag"));
    assertFalse(json(lines).contains("s3cr3t"));
    assertTrue(s(obj(lines.get(1)), "message").contains(HostLog.REDACTED));
    assertTrue(s(obj(lines.get(2)), "message").contains("IllegalStateException: boom"));

    // The daemon is down: nothing is acknowledged, nothing is lost.
    List<Map<String, Object>> sent = Collections.synchronizedList(new ArrayList<>());
    HostLog.ship("android", map(), body -> -1);
    waitForIdle();
    assertTrue(HostLog.pending());
    // It comes back: every line arrives, with the count of sends that failed.
    HostLog.ship("android", map(), body -> {
      sent.add(body);
      List<Object> batch = list(body.get("lines"));
      return (long) n(obj(batch.get(batch.size() - 1)), "seq", 0);
    });
    waitForIdle();
    assertFalse(HostLog.pending());
    assertEquals(1, sent.size());
    assertEquals(3, list(sent.get(0).get("lines")).size());
    assertEquals(1L, ((Number) sent.get(0).get("failed_sends")).longValue());
    assertEquals(journal.id(), sent.get(0).get("journal"));
  }
  private static void waitForIdle() throws Exception {
    for (int i = 0; i < 200; i++) {
      Thread.sleep(10);
      if (!HostLog.shipping())
        return;
    }
    fail("the shipper did not finish");
  }

  /**
   * 🎯T174: one redaction pass over everything: registered secrets, pad tokens, bearer
   * credentials and a URL's secret segment, in the message, the tag and the fields (keys and
   * nested values), with credential fields blanked; the daemon's own route segments stay.
   */
  @Test
  public void everyPartOfALineGoesThroughTheOneRedactionPass() throws Exception {
    LogJournal journal = new LogJournal(Files.createTempDirectory("hostlog").toFile());
    HostLog.use(journal);
    String padToken = "opd_" + "Q".repeat(43);
    HostLog.secretURL("https://example.invalid/abcdefghijklmnopqrstuvwxyz");
    HostLog.log(HostLog.INFO, "tag " + padToken,
        "GET https://example.invalid/abcdefghijklmnopqrstuvwxyz/v1/status with "
            + padToken + " and Authorization: Bearer zzzzzzzzzzzz; segment alone abcdefghijklmnopqrstuvwxyz;"
            + " other wss://x.example/topsecretseg/v1 and https://x.example/v1/status",
        map("token", "plain-value", "nested", map("deep", List.of(padToken)), padToken, "k"));
    String line = json(HostLog.read(0, 10));
    for (String leak : new String[] {"QQQQ", "zzzzzzzz", "abcdefghijklmnopqrstuvwxyz", "topsecretseg",
             "plain-value"})
      assertFalse(leak + " leaked: " + line, line.contains(leak));
    assertTrue(line, line.contains("https://x.example/v1/status"));
    assertTrue(line, line.contains("Bearer " + HostLog.REDACTED));
    assertEquals("crash text too", -1,
        HostLog.redact("at java.net.URL(https://h.example/s3cr3tSegment/v1)").indexOf("s3cr3tSegment"));
    assertEquals("idempotent", HostLog.redact(HostLog.redact(line)), HostLog.redact(line));
  }

  /**
   * Review round 3: the journal counts as shipped only what the daemon confirmed. A daemon that
   * keeps part of a batch is sent the rest again; lines that cannot be sent are passed over only
   * once everything sendable before them is confirmed.
   */
  @Test
  public void theJournalAdvancesOnlyThroughWhatTheDaemonConfirmed() {
    // A batch of lines 11..20, every one sendable; the daemon kept through 14.
    assertEquals(14, HostLog.advance(10, 14, 20, 20));
    // It kept all of it.
    assertEquals(20, HostLog.advance(10, 20, 20, 20));
    // It holds more than it was sent (a resend): never back, and up to what it said.
    assertEquals(25, HostLog.advance(10, 25, 20, 20));
    // It answered with less than the journal already counts: never back.
    assertEquals(10, HostLog.advance(10, 7, 20, 20));
    // Lines 19 and 20 do not parse: passed over once 18, the last sendable, is confirmed.
    assertEquals(20, HostLog.advance(10, 18, 18, 20));
    assertEquals(16, HostLog.advance(10, 16, 18, 20));
    // Nothing in the batch could be sent: all of it is passed over.
    assertEquals(20, HostLog.advance(10, 10, -1, 20));
  }
}
