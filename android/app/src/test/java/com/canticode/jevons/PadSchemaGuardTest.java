// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.*;
import java.util.regex.*;
import org.junit.After;
import org.junit.Before;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;

/**
 * A module's table declarations (ios/Jevons/Pad/PadSchema.h), over the real bridge and sqlpipe
 * (make -C android host-replica). A CHECK, DEFAULT or generated column is module SQL that runs at
 * every later write with no authorizer asked, so one that calls what a module may not is refused
 * before it reaches the database, which still opens and works afterwards.
 */
public class PadSchemaGuardTest {
  @Rule public final TemporaryFolder folder = new TemporaryFolder();
  private static final String SETTING =
      "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT)";
  private String path;
  private long db;

  @Before public void open() throws IOException {
    path = new File(folder.getRoot(), "device.db").getPath();
    db = DeviceSync.open(path, DeviceSync.DDL);
    assertTrue(declare(SETTING));
    reopen();
  }

  @After public void close() {
    SqlReplica.close(db);
  }

  private boolean declare(String... statements) throws IOException {
    return DeviceSchema.apply(db, List.of(statements));
  }

  private void reopen() throws IOException {
    SqlReplica.close(db);
    db = DeviceSync.open(path, DeviceSync.DDL);
  }

  private int write(String sql, Object... args) throws IOException {
    SqlReplica.scope(db, "w,setting,extra");
    try {
      return SqlReplica.exec(db, sql, args);
    } finally {
      SqlReplica.scope(db, null);
    }
  }

  private List<Object> column(String sql) throws IOException {
    List<Object> out = new ArrayList<>();
    for (Map<String, Object> row : SqlReplica.queryHandle(db, sql, new Object[0]))
      out.add(row.values().iterator().next());
    return out;
  }

  private String schema() throws IOException {
    return String.valueOf(column("SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name"));
  }

  /** Refused with a reason, nothing changed, and the database opens again and works. */
  private void refused(String... statements) throws IOException {
    String before = schema();
    try {
      declare(statements);
      fail("accepted: " + Arrays.toString(statements));
    } catch (IOException expected) {
      assertTrue(expected.getMessage(), expected.getMessage().startsWith("device_schema: "));
    }
    assertEquals(Arrays.toString(statements), before, schema());
    reopen();
    assertEquals(1, write("INSERT OR REPLACE INTO setting (name, value) VALUES ('a', '1')"));
  }

  private static final String[] CALLS = {
      "sqlpipe_row_fits('setting', 1, 5, 'x')", "hex(1)", "typeof(1)", "randomblob(8)", "zeroblob(1)",
      "nobody_registered(1)"};

  @Test public void aCheckCallingWhatAModuleMayNotIsRefused() throws IOException {
    for (String call : CALLS) {
      refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, CHECK (" + call + " IS NOT NULL OR c IS NULL))");
      refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT CHECK (c IS NULL OR " + call + " IS NOT NULL))");
    }
  }

  @Test public void aDefaultCallingWhatAModuleMayNotIsRefused() throws IOException {
    for (String call : CALLS)
      refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c DEFAULT (" + call + "))");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c DEFAULT CURRENT_TIMESTAMP)");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c DEFAULT (length(hex(1))))");
  }

  @Test public void aGeneratedColumnCallingWhatAModuleMayNotIsRefused() throws IOException {
    for (String call : CALLS) {
      refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, g AS (" + call + "))");
      refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT, g TEXT AS (" + call + ") STORED)");
    }
  }

  @Test public void anAddedColumnIsCheckedToo() throws IOException {
    String old = "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT, ";
    for (String call : CALLS)
      refused(old + "extra_at DEFAULT (" + call + "))");
    // Constraints of a column added to a table already there are not carried over, but a
    // declaration naming such a call is refused all the same.
    refused(old + "extra_at TEXT CHECK (hex(extra_at) <> ''))");
    // SQLite reads a quoted type back bare, and it is written into ALTER TABLE so: what it makes
    // is checked as the column it becomes.
    refused(old + "extra_at \"TEXT DEFAULT (hex(1))\")");
    refused(old + "extra_at \"TEXT CHECK (hex(extra_at) IS NOT NULL)\")");
  }

  @Test public void oneRefusedStatementLeavesTheWholeDeclarationUnapplied() throws IOException {
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY)", "CREATE TABLE worse (pk INTEGER PRIMARY KEY, c DEFAULT (hex(1)))");
    assertEquals(List.of(), column("SELECT name FROM sqlite_master WHERE name IN ('extra', 'worse')"));
  }

  @Test public void theReservedPrefixAndASecondStatementAreRefused() throws IOException {
    refused("CREATE TABLE sqlpipe_mine (pk INTEGER PRIMARY KEY)");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c DEFAULT 'SQLPIPE_fits_x')");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY); DELETE FROM setting");
  }

  /** SQLite takes these, sqlpipe does not: only the trial open of sqlpipe on the changed copy
   * (PadSchema.h, pad_declare) refuses them before the device database is touched. */
  @Test public void whatSqlpipeCannotOpenIsRefused() throws IOException {
    refused("CREATE TABLE extra (a TEXT, b TEXT, PRIMARY KEY (a, b))");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, c TEXT) WITHOUT ROWID");
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY, rowid TEXT)");
  }

  /** A reason holding a character outside the Basic Multilingual Plane, whole or cut short by the
   * 512-byte buffer, crosses JNI as text (ThrowNew's modified UTF-8 cannot carry it, and CheckJNI
   * aborts a debuggable app on it). */
  @Test public void aReasonCrossesAsTextWhateverItHolds() throws IOException {
    String face = "\uD83D\uDE00";
    try {
      declare("CREATE TABLE extra (pk INTEGER PRIMARY KEY) " + face);
      fail("accepted");
    } catch (IOException expected) {
      assertTrue(expected.getMessage(), expected.getMessage().endsWith("unknown table option: " + face));
    }
    // 484 bytes of name, ": unknown table option: " and then the faces: the buffer's 511 bytes
    // end inside the first.
    String table = "t" + "x".repeat(483);
    try {
      declare("CREATE TABLE " + table + " (pk INTEGER PRIMARY KEY) " + face.repeat(8));
      fail("accepted");
    } catch (IOException expected) {
      assertEquals("device_schema: " + table + ": unknown table option: ", expected.getMessage());
    }
    List<Map<String, Object>> rows = SqlReplica.queryHandle(db, "SELECT 1 AS \"" + face + "\"", new Object[0]);
    assertEquals(Set.of(face), rows.get(0).keySet());
    // And into SQLite as UTF-8: a bound value and a literal are stored as the same four bytes.
    assertEquals(List.of("F09F9880"), column("SELECT hex('" + face + "')"));
    rows = SqlReplica.queryHandle(db, "SELECT hex(?) AS h", new Object[] {face});
    assertEquals("F09F9880", rows.get(0).get("h"));
  }

  @Test public void aChangeSqliteRefusesIsRolledBackWhole() throws IOException {
    // With a row there, SQLite refuses the column on the device database itself, after the empty
    // copy took it: the table made before it goes too.
    assertEquals(1, write("INSERT INTO setting (name, value) VALUES ('a', '1')"));
    refused("CREATE TABLE extra (pk INTEGER PRIMARY KEY)",
        "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT, must TEXT NOT NULL)");
  }

  @Test public void plainDeclarationsWork() throws IOException {
    String extra = "CREATE TABLE extra (pk INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('a', 'b') AND length(kind) = 1),"
        + " n INTEGER NOT NULL DEFAULT -1, s TEXT NOT NULL DEFAULT '', g AS (coalesce(s, kind)), UNIQUE (kind, n))";
    assertTrue(declare(extra));
    assertFalse("declared again", declare(extra));
    String grown = "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT,"
        + " at INTEGER NOT NULL DEFAULT 0, \"two words\" TEXT DEFAULT 'x', \"order\" INTEGER)";
    assertTrue(declare(grown));
    reopen();
    assertFalse(declare(extra, grown));
    assertEquals(1, write("INSERT INTO extra (kind) VALUES ('a')"));
    assertEquals(1, write("INSERT INTO setting (name, value) VALUES ('a', '1')"));
    assertEquals(List.of("x"), column("SELECT \"two words\" FROM setting"));
  }

  /** The tables the pad's own bundle declares (facts.luau) all pass. */
  @Test public void thePadsOwnTablesAreAccepted() throws IOException {
    String facts = new String(Files.readAllBytes(new File("../../internal/padmod/bundle/facts.luau").toPath()),
        StandardCharsets.UTF_8);
    String block = facts.substring(facts.indexOf("local TABLES = {"), facts.indexOf("\n}", facts.indexOf("local TABLES = {")));
    List<String> tables = new ArrayList<>();
    Matcher m = Pattern.compile("\\[\\[(CREATE TABLE.*?)\\]\\]", Pattern.DOTALL).matcher(block);
    while (m.find())
      tables.add(m.group(1));
    assertTrue("found " + tables.size(), tables.size() > 30);
    File fresh = new File(folder.getRoot(), "facts.db");
    long other = DeviceSync.open(fresh.getPath(), DeviceSync.DDL);
    try {
      assertTrue(DeviceSchema.apply(other, tables));
      SqlReplica.close(other);
      other = DeviceSync.open(fresh.getPath(), DeviceSync.DDL);
      assertFalse(DeviceSchema.apply(other, tables));
    } finally {
      SqlReplica.close(other);
    }
  }

  @Test public void aRefusalForTheReservedPrefixSaysSo() throws IOException {
    for (String sql : new String[] {
        "INSERT INTO setting (name, value) VALUES ('sqlpipe_fits_x', '1')",
        "INSERT INTO setting (name, value) VALUES ('a', '1') -- sqlpipe_fits_"}) {
      try {
        write(sql);
        fail("ran: " + sql);
      } catch (IOException expected) {
        String why = expected.getMessage();
        assertTrue(why, why.contains("not authorized") && why.contains("\"sqlpipe_fits_\", a prefix reserved for sqlpipe"));
      }
    }
    assertEquals(1, write("INSERT INTO setting (name, value) VALUES (?, '1')", "sqlpipe_fits_x"));
  }
}
