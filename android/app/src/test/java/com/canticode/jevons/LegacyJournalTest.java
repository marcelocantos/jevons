// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.io.File;
import java.nio.file.Files;
import java.util.*;
import org.junit.Test;

/** The file journal earlier builds kept moves into pad_log once, and is deleted. */
public class LegacyJournalTest {
  private static File journal(long shipped, String... lines) throws Exception {
    File dir = Files.createTempDirectory("jevons-log").toFile();
    Files.write(new File(dir, "state.json").toPath(), ("journal-id\n" + shipped + "\n0\n0\n").getBytes());
    Files.write(new File(dir, "000000000001.log").toPath(), (String.join("\n", lines) + "\n").getBytes());
    return dir;
  }

  @Test public void unshippedLinesBecomeRowsOldestFirstAndShippedOnesStay() throws Exception {
    File dir = journal(2,
        "{\"seq\":1,\"t\":100,\"level\":\"info\",\"tag\":\"A\",\"message\":\"shipped\"}",
        "{\"seq\":2,\"t\":200,\"level\":\"info\",\"tag\":\"A\",\"message\":\"shipped too\"}",
        "{\"seq\":3,\"t\":300,\"level\":\"error\",\"tag\":\"B\",\"message\":\"first\",\"fields\":{\"k\":1}}",
        "{\"seq\":4,\"t\":400,\"level\":\"fatal\",\"tag\":\"crash\",\"message\":\"second\"}",
        "{\"seq\":5,\"t\":500,\"level\":\"info\",\"tag\":\"cut");
    List<PadLog.Row> rows = LegacyJournal.unshipped(dir);
    assertEquals(2, rows.size());
    assertEquals(300, rows.get(0).at());
    Map<String, Object> first = obj(decode(rows.get(0).line()));
    assertEquals("first", s(first, "message"));
    assertEquals("error", s(first, "level"));
    assertEquals(1.0, n(obj(first.get("fields")), "k", 0), 0);
    assertFalse("the journal's number is not carried", first.containsKey("seq"));
    // In the form the table reads a fault by.
    assertTrue(rows.get(1).line().substring(0, 48).contains("\"level\":\"fatal\""));
    assertEquals(PadLog.HOST, rows.get(0).source());
  }

  @Test public void theFolderGoesWhenTheLastRowIsCommitted() throws Exception {
    File dir = journal(0, "{\"seq\":1,\"t\":1,\"level\":\"info\",\"tag\":\"A\",\"message\":\"m\"}",
        "{\"seq\":2,\"t\":2,\"level\":\"info\",\"tag\":\"A\",\"message\":\"n\"}");
    HostLog.reset();
    HostLogTest.Collector database = new HostLogTest.Collector();
    HostLog.attach(database);
    LegacyJournal.migrate(dir);
    assertEquals(2, database.rows.size());
    assertTrue("kept until committed", dir.exists());
    assertNull(database.rows.get(0).committed());
    database.rows.get(1).committed().run();
    assertFalse(dir.exists());
    HostLog.detach(database);
    HostLog.reset();
  }

  @Test public void aJournalWithNothingToMoveIsDeletedAtOnce() throws Exception {
    File dir = journal(1, "{\"seq\":1,\"t\":1,\"level\":\"info\",\"tag\":\"A\",\"message\":\"m\"}");
    LegacyJournal.migrate(dir);
    assertFalse(dir.exists());
    LegacyJournal.migrate(dir); // and a device that never had one
  }

  @Test public void aBigJournalMovesOnlyItsNewestLines() throws Exception {
    String[] lines = new String[LegacyJournal.MAX_LINES + 50];
    for (int i = 0; i < lines.length; i++)
      lines[i] = "{\"seq\":" + (i + 1) + ",\"t\":" + (i + 1) + ",\"level\":\"info\",\"tag\":\"A\",\"message\":\"m" + i + "\"}";
    List<PadLog.Row> rows = LegacyJournal.unshipped(journal(0, lines));
    assertEquals(LegacyJournal.MAX_LINES, rows.size());
    assertEquals("m" + (lines.length - 1), s(obj(decode(rows.get(rows.size() - 1).line())), "message"));
    assertEquals("m50", s(obj(decode(rows.get(0).line())), "message"));
  }
}
