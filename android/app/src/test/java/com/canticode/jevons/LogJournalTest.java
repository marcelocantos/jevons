// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.*;
import org.junit.Test;

/** The journal's rules: nothing is lost offline or across a crash, and a gap is counted. */
public class LogJournalTest {
  private static File folder() throws Exception {
    return Files.createTempDirectory("hostlog").toFile();
  }
  private static String body(String message) {
    return "\"t\":1,\"level\":\"info\",\"tag\":\"t\",\"message\":\"" + message + "\"";
  }

  @Test
  public void linesSurviveAProcessThatDiesAndAreSentInOrderOnce() throws Exception {
    File dir = folder();
    LogJournal first = new LogJournal(dir);
    for (int i = 1; i <= 5; i++)
      assertEquals(i, first.append(body("line " + i), false));
    // The process dies here: no close, no acknowledgement.
    LogJournal second = new LogJournal(dir);
    assertEquals(first.id(), second.id());
    assertEquals(5, second.last());
    assertTrue(second.pending());
    List<String> batch = second.read(second.shipped(), 3, Long.MAX_VALUE);
    assertEquals(3, batch.size());
    assertEquals(1, LogJournal.seq(batch.get(0)));
    // The reply is lost: the same lines are read again.
    assertEquals(batch, second.read(second.shipped(), 3, Long.MAX_VALUE));
    second.acked(3);
    assertEquals(4, LogJournal.seq(second.read(second.shipped(), 10, Long.MAX_VALUE).get(0)));
    assertEquals(6, second.append(body("after restart"), true));
    second.acked(6);
    assertFalse(second.pending());
    // What was sent is known across another restart, and numbers are never reused.
    LogJournal third = new LogJournal(dir);
    assertEquals(6, third.shipped());
    assertEquals(7, third.append(body("next"), false));
  }

  @Test
  public void aLineCutShortByACrashIsLeftOutAndDoesNotSpoilTheNext() throws Exception {
    File dir = folder();
    LogJournal journal = new LogJournal(dir);
    journal.append(body("whole"), false);
    journal.close();
    File segment = Objects.requireNonNull(dir.listFiles((d, n) -> n.endsWith(".log")))[0];
    try (FileOutputStream out = new FileOutputStream(segment, true)) {
      out.write("{\"seq\":2,\"t\":1,\"level\":\"in".getBytes(StandardCharsets.UTF_8));
    }
    LogJournal reopened = new LogJournal(dir);
    long seq = reopened.append(body("after the torn line"), false);
    List<String> lines = reopened.read(0, 10, Long.MAX_VALUE);
    assertEquals(2, lines.size());
    assertEquals(seq, LogJournal.seq(lines.get(1)));
    assertTrue(lines.get(1).contains("after the torn line"));
  }

  @Test
  public void overItsSizeTheOldestGoFirstAndUnsentLossesAreCounted() throws Exception {
    File dir = folder();
    // Tiny segments: about two lines each, four segments in all.
    LogJournal journal = new LogJournal(dir, 100, 400);
    for (int i = 1; i <= 6; i++)
      journal.append(body("sent " + i), false);
    journal.acked(6);
    for (int i = 7; i <= 40; i++)
      journal.append(body("unsent " + i), false);
    // Sent lines went first; unsent ones went only once those were gone.
    assertTrue(journal.dropped() > 0);
    long before = journal.droppedBefore();
    List<String> rest = journal.read(journal.shipped(), 100, Long.MAX_VALUE);
    assertEquals(before, LogJournal.seq(rest.get(0)));
    assertEquals(40, LogJournal.seq(rest.get(rest.size() - 1)));
    // Every unsent line is either still here or counted as dropped.
    assertEquals(34, journal.dropped() + rest.size());
    journal.acked(40);
    assertEquals(0, journal.dropped());
  }
}
