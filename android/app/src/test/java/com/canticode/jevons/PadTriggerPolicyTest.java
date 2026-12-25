// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;

/**
 * The pad's SQL policy (ios/Jevons/Pad/PadSQL.h) and triggers, over the real replica bridge and
 * sqlpipe (make -C android host-replica). sqlpipe's Master puts its own TEMP size-check triggers on
 * every table it publishes: a module's write runs them, and a row no message could carry is refused
 * at the write. No other trigger runs inside a module's statement, and a module can make none.
 */
public class PadTriggerPolicyTest {
  private static final String TABLES = """
      CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value, at INTEGER NOT NULL);
      CREATE TABLE ears (pk INTEGER PRIMARY KEY, listening INTEGER NOT NULL, at INTEGER NOT NULL);
      """;
  private static final String SCOPE = "w,setting,ears";
  private long db;

  @Before public void open() throws IOException {
    db = DeviceSync.open(":memory:", DeviceSync.DDL + TABLES);
  }

  @After public void close() {
    SqlReplica.close(db);
  }

  private int write(String sql, Object... args) throws IOException {
    SqlReplica.scope(db, SCOPE);
    try {
      return SqlReplica.exec(db, sql, args);
    } finally {
      SqlReplica.scope(db, null);
    }
  }

  private void refused(String why, String sql, Object... args) {
    try {
      write(sql, args);
      fail(why + ": " + sql);
    } catch (IOException expected) {
      assertDenied(why + ": " + sql, expected);
    }
  }

  /** The policy refused it, not some other fault of the statement's. */
  private static void assertDenied(String what, IOException refused) {
    String message = refused.getMessage();
    assertTrue(what + ": " + message, message.contains("not authorized") || message.contains("prohibited"));
  }

  private long count(String sql) throws IOException {
    List<Map<String, Object>> rows = SqlReplica.queryHandle(db, sql, new Object[0]);
    return ((Number) rows.get(0).values().iterator().next()).longValue();
  }

  @Test public void sqlpipesSizeChecksRunInsideAModuleWrite() throws IOException {
    assertTrue("sqlpipe made its size checks", count(
        "SELECT count(*) FROM sqlite_temp_master WHERE type = 'trigger' AND name LIKE 'sqlpipe\\_fits\\_%' ESCAPE '\\'") > 0);
    assertEquals(1, write("INSERT INTO setting (name, value, at) VALUES ('a', '1', 1)"));
    assertEquals(1, write("UPDATE setting SET value = '2' WHERE name = 'a'"));
    assertEquals(1, write("INSERT INTO ears (pk, listening, at) VALUES (1, 1, 2)"));
  }

  @Test public void aRowNoMessageCarriesIsRefusedAtTheModulesWrite() throws IOException {
    byte[] big = new byte[64 << 20];
    try {
      write("INSERT INTO setting (name, value, at) VALUES ('big', ?, 1)", (Object) big);
      fail("a 64 MiB row was written");
    } catch (IOException refused) {
      assertTrue(refused.getMessage(), refused.getMessage().contains("more than one message carries"));
    }
    assertEquals(0, count("SELECT count(*) FROM setting"));
    assertEquals(1, write("INSERT INTO setting (name, value, at) VALUES ('small', '1', 1)"));
    try {
      write("UPDATE setting SET value = ? WHERE name = 'small'", (Object) big);
      fail("a row was made 64 MiB");
    } catch (IOException refused) {
      assertTrue(refused.getMessage(), refused.getMessage().contains("more than one message carries"));
    }
    assertEquals(1, count("SELECT count(*) FROM setting WHERE value = '1'"));
  }

  /** SQLite gives the authorizer a view's or CTE's name where it gives a trigger's. */
  @Test public void aModulesOwnNameIsNotSqlpipesTrigger() throws IOException {
    String call = "sqlpipe_row_fits('setting', 1, 5, 'sqlpipe_fits_823b8a195ce2133c_')";
    String[] statements = {
        "WITH sqlpipe_fits_c AS (SELECT " + call + " AS v) SELECT v FROM sqlpipe_fits_c",
        "WITH SQLPIPE_FITS_C AS (SELECT " + call + " AS v) SELECT v FROM SQLPIPE_FITS_C",
        "WITH \"sqlpipe_fits_c\" AS (SELECT " + call + " AS v) SELECT v FROM \"sqlpipe_fits_c\"",
        "WITH [sqlpipe_fits_c] AS (SELECT " + call + " AS v) SELECT v FROM [sqlpipe_fits_c]",
        "WITH `sqlpipe_fits_c` AS (SELECT " + call + " AS v) SELECT v FROM `sqlpipe_fits_c`",
        "WITH 'sqlpipe_fits_c' AS (SELECT " + call + " AS v) SELECT v FROM sqlpipe_fits_c",
        "SELECT v FROM (SELECT " + call + " AS v) AS sqlpipe_fits_s",
        // No literal carries the prefix here: the CTE's name alone.
        "WITH sqlpipe_fits_c AS (SELECT sqlpipe_row_fits('setting', 1, 5, 'x') AS v) SELECT v FROM sqlpipe_fits_c",
        "WITH sqlpipe_fits_c AS (SELECT name FROM setting) SELECT * FROM sqlpipe_fits_c"};
    for (String sql : statements) {
      refused("ran a module's CTE as a trigger", sql);
      SqlReplica.scope(db, "r,setting,ears");
      try {
        SqlReplica.queryHandle(db, sql, new Object[0]);
        fail("ran in read scope: " + sql);
      } catch (IOException expected) {
        assertDenied(sql, expected);
      } finally {
        SqlReplica.scope(db, null);
      }
    }
  }

  /** What sqlpipe's own work needs while a write runs is not the module's to ask for. */
  @Test public void aModuleAsksNothingOfSqlpipesAllowances() throws IOException {
    refused("measured", "SELECT typeof(1)");
    refused("read the schema cookie", "PRAGMA main.schema_version");
    refused("called the size check", "SELECT sqlpipe_row_fits('setting', 1, 5, 'x')");
    // Nor for a second statement under a scope that has already run one.
    SqlReplica.scope(db, SCOPE);
    try {
      SqlReplica.exec(db, "INSERT INTO setting (name, value, at) VALUES ('a', '1', 1)", null);
      for (String sql : new String[] {"SELECT typeof(1)", "PRAGMA main.schema_version"}) {
        try {
          SqlReplica.exec(db, sql, null);
          fail("ran after a write: " + sql);
        } catch (IOException expected) {
          assertDenied(sql, expected);
        }
      }
    } finally {
      SqlReplica.scope(db, null);
    }
  }

  @Test public void aModuleCannotMakeATrigger() throws IOException {
    for (String sql : new String[] {
        "CREATE TEMP TRIGGER sqlpipe_fits_x AFTER INSERT ON setting BEGIN SELECT 1; END",
        "CREATE TRIGGER sqlpipe_fits_y AFTER INSERT ON setting BEGIN SELECT 1; END",
        "CREATE TEMP TRIGGER mine AFTER INSERT ON setting BEGIN DELETE FROM ears; END"}) {
      refused("made a trigger", sql);
    }
    assertEquals(0, count("SELECT count(*) FROM sqlite_temp_master WHERE type = 'trigger' AND name IN ('sqlpipe_fits_x', 'mine')"));
    assertEquals(0, count("SELECT count(*) FROM sqlite_master WHERE type = 'trigger'"));
  }

  @Test public void noOtherTriggerRunsInsideAModuleWrite() throws IOException {
    // Triggers a module could not make, made here by the host: each refuses the module's write.
    String[] triggers = {
        // Not sqlpipe's name, however harmless the body.
        "CREATE TEMP TRIGGER other AFTER INSERT ON setting BEGIN SELECT 1; END",
        // sqlpipe's name, but a write.
        "CREATE TEMP TRIGGER sqlpipe_fits_0000000000000000_99 AFTER INSERT ON setting BEGIN DELETE FROM ears; END",
        // sqlpipe's name, but a table the module may not read.
        "CREATE TEMP TRIGGER sqlpipe_fits_0000000000000000_98 AFTER INSERT ON setting BEGIN SELECT value FROM pad_state; END",
        // sqlpipe's name, but another function.
        "CREATE TEMP TRIGGER sqlpipe_fits_0000000000000000_97 AFTER INSERT ON setting BEGIN SELECT load_extension('x'); END",
        // sqlpipe's name, but functions a module may call for itself, or sqlpipe's measuring may.
        "CREATE TEMP TRIGGER sqlpipe_fits_0000000000000000_95 AFTER INSERT ON setting BEGIN SELECT length('x'); END",
        "CREATE TEMP TRIGGER sqlpipe_fits_0000000000000000_94 AFTER INSERT ON setting BEGIN SELECT typeof(1); END",
        // sqlpipe's name in another case: not sqlpipe's.
        "CREATE TEMP TRIGGER SQLPIPE_FITS_0000000000000000_96 AFTER INSERT ON setting BEGIN SELECT 1; END"};
    for (String trigger : triggers) {
      SqlReplica.exec(db, trigger, null);
      String name = trigger.split(" ")[3];
      try {
        refused("ran " + name, "INSERT INTO setting (name, value, at) VALUES ('a', '1', 1)");
      } finally {
        SqlReplica.exec(db, "DROP TRIGGER temp." + name, null);
      }
    }
    assertEquals(0, count("SELECT count(*) FROM setting"));
    // With them gone, the module's write goes through sqlpipe's checks again.
    assertEquals(1, write("INSERT INTO setting (name, value, at) VALUES ('a', '1', 1)"));
  }
}
