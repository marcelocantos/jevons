// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.IOException;
import java.util.*;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;

/**
 * host.device_watch over the real replica bridge and sqlpipe (make -C android host-replica): a
 * module's subscription to a query over its own tables is told of every write that changes its
 * rows, whoever made it, and of no other; the module's SQL policy holds for what it may watch;
 * and the same database still gives the service its changes.
 */
public class DeviceWatchTest {
  private static final String TABLES = """
      CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT NOT NULL, at INTEGER NOT NULL);
      CREATE TABLE ears (pk INTEGER PRIMARY KEY, listening INTEGER NOT NULL, at INTEGER NOT NULL);
      """;
  private static final String SCOPE = ",setting,ears";
  private long db;

  @Before public void open() throws IOException {
    db = DeviceSync.open(":memory:", DeviceSync.DDL + TABLES);
  }

  @After public void close() {
    SqlReplica.close(db);
  }

  /** A module's write, as host.device_exec makes it. */
  private int write(String sql, Object... args) throws IOException {
    SqlReplica.scope(db, "w" + SCOPE);
    try {
      return SqlReplica.exec(db, sql, args);
    } finally {
      SqlReplica.scope(db, null);
    }
  }

  private WatchRows.Told told() throws IOException {
    return WatchRows.told(DeviceSync.watchNotify(db));
  }

  @Test public void aWatchIsToldOfEveryChangeToItsRowsAndOfNoOther() throws IOException {
    assertNull("nothing is watched yet", DeviceSync.watchNotify(db));
    WatchRows.Result settings = WatchRows.result(DeviceSync.watchSubscribe(db, "SELECT name, value FROM setting ORDER BY name", "r" + SCOPE));
    WatchRows.Result ears = WatchRows.result(DeviceSync.watchSubscribe(db, "SELECT listening FROM ears", "r" + SCOPE));
    assertEquals(List.of(), settings.rows());
    assertNotEquals(settings.id(), ears.id());

    assertEquals(1, write("INSERT INTO setting (name, value, at) VALUES ('left_handed', 'true', 5)"));
    WatchRows.Told first = told();
    assertEquals("only the watch whose rows changed", 1, first.results().size());
    assertEquals(settings.id(), first.results().get(0).id());
    assertEquals(List.of(Map.of("name", "left_handed", "value", "true")), first.results().get(0).rows());
    assertEquals(List.of(), first.failures());

    // The same value written again, and a change no query reads (its time), tell nobody.
    write("UPDATE setting SET value = 'true' WHERE name = 'left_handed'");
    assertEquals(0, told().results().size());
    write("UPDATE setting SET at = 6 WHERE name = 'left_handed'");
    assertEquals(0, told().results().size());

    // The host's own write, outside any module scope, is heard as a module's is.
    SqlReplica.exec(db, "INSERT INTO ears (pk, listening, at) VALUES (1, 0, 7)", new Object[0]);
    WatchRows.Told second = told();
    assertEquals(1, second.results().size());
    assertEquals(ears.id(), second.results().get(0).id());
    assertEquals(0.0, ((Number) second.results().get(0).rows().get(0).get("listening")).doubleValue(), 0);

    // A log line is nobody's rows.
    PadLog.append(db, List.of(new PadLog.Row(PadLog.HOST, "{\"t\":5}", 5)));
    assertEquals(0, told().results().size());

    // Several writes before the watchers are told are one telling, of the rows as they stand.
    write("INSERT INTO setting (name, value, at) VALUES ('mute_media', 'true', 8)");
    write("UPDATE setting SET value = 'false' WHERE name = 'left_handed'");
    WatchRows.Told third = told();
    assertEquals(1, third.results().size());
    assertEquals(List.of(Map.of("name", "left_handed", "value", "false"), Map.of("name", "mute_media", "value", "true")),
        third.results().get(0).rows());

    // An ended watch is not told.
    DeviceSync.watchUnsubscribe(db, settings.id());
    write("DELETE FROM setting");
    assertEquals(0, told().results().size());

    // The service still gets every one of those changes from the same database.
    assertFalse(SqlReplica.handleResult(DeviceSync.messages(db, null)).messages().isEmpty());
  }

  @Test public void aModuleWatchesOnlyWhatItMayRead() throws IOException {
    for (String sql : new String[] {
        "SELECT value FROM pad_state", "SELECT line FROM pad_log", "SELECT name FROM sqlite_master",
        "DELETE FROM setting", "SELECT load_extension('x')", "SELECT name FROM setting; DROP TABLE setting"}) {
      try {
        DeviceSync.watchSubscribe(db, sql, "r" + SCOPE);
        fail("watched: " + sql);
      } catch (IOException refused) {
        // as host.device_query refuses it
      }
    }
    // Nothing was subscribed, and the table is still there.
    write("INSERT INTO setting (name, value, at) VALUES ('a', '1', 1)");
    assertEquals(0, told().results().size());
    // And a table the module has not declared is not its to watch.
    try {
      DeviceSync.watchSubscribe(db, "SELECT listening FROM ears", "r,setting");
      fail("watched a table outside the module's scope");
    } catch (IOException refused) {
      assertNotNull(refused.getMessage());
    }
  }
}
