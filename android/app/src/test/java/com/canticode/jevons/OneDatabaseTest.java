// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.io.IOException;
import java.util.*;
import org.junit.After;
import org.junit.Before;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;

/**
 * The pad's one database (docs/sqlpipe-model.md, "Topology"), over the real replica bridge and
 * sqlpipe (make -C android host-replica): its own rows go up on one channel, the service's tables
 * come down on the other, and neither can touch the other's. The service here is a master of the
 * same library, over tables of its own.
 */
public class OneDatabaseTest {
  @Rule public final TemporaryFolder folder = new TemporaryFolder();

  private static final String SERVICE = """
      CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
      CREATE TABLE topics (pk INTEGER PRIMARY KEY, title TEXT NOT NULL);
      CREATE TABLE parked_draft_shared (pk INTEGER PRIMARY KEY, text TEXT NOT NULL);
      """;
  private static final String NAMES = "message,parked_draft_shared,topics";
  /** The owner's own state: what a pad has that nobody can give it again. */
  private static final List<String> OWN = List.of(
      "CREATE TABLE draft (pk INTEGER PRIMARY KEY, thread TEXT NOT NULL, text TEXT NOT NULL)",
      "CREATE TABLE topic_choice (pk INTEGER PRIMARY KEY, topic TEXT NOT NULL)",
      "CREATE TABLE view_state (pk INTEGER PRIMARY KEY, scroll REAL NOT NULL)",
      "CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL, value TEXT NOT NULL)",
      "CREATE TABLE parked_draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL)");

  private long service, pad;
  private File file, old;
  private int told;
  private ServiceTables tables;

  @Before public void open() throws IOException {
    service = DeviceSync.open(":memory:", SERVICE);
    file = new File(folder.getRoot(), "jevons-device.db");
    old = new File(folder.newFolder("jevons-replica"), "chat.db");
    start();
    DeviceSchema.apply(pad, OWN);
    DeviceSync.remaster(pad);
    run(pad, "INSERT INTO draft (thread, text) VALUES ('t1', 'half a thought')");
    run(pad, "INSERT INTO topic_choice (topic) VALUES ('t1')");
    run(pad, "INSERT INTO view_state (scroll) VALUES (0.25)");
    run(pad, "INSERT INTO setting (name, value) VALUES ('left_handed', 'true')");
    run(pad, "INSERT INTO parked_draft (text) VALUES ('for later')");
    PadLog.append(pad, List.of(new PadLog.Row(PadLog.HOST, "{\"t\":5}", 5)));
    run(service, "INSERT INTO message (text) VALUES ('hello'), ('there')");
    run(service, "INSERT INTO topics (title) VALUES ('Jevons')");
  }

  @After public void close() {
    SqlReplica.close(pad);
    SqlReplica.close(service);
  }

  private void start() throws IOException {
    pad = DeviceSync.open(file.getPath(), DeviceSync.DDL);
    tables = new ServiceTables(old, () -> told++);
    tables.opened(pad);
  }

  private void restart() throws IOException {
    tables.closed();
    SqlReplica.close(pad);
    start();
  }

  private static void run(long db, String sql) throws IOException {
    SqlReplica.exec(db, sql, new Object[0]);
  }

  private static List<Object> column(long db, String sql) throws IOException {
    List<Object> out = new ArrayList<>();
    for (Map<String, Object> row : SqlReplica.queryHandle(db, sql, new Object[0])) out.addAll(row.values());
    return out;
  }

  /** What the pad alone holds, as it stands. */
  private List<Object> ownRows() throws IOException {
    List<Object> out = new ArrayList<>();
    for (String table : List.of("draft", "topic_choice", "view_state", "setting", "parked_draft", "pad_log"))
      out.addAll(column(pad, "SELECT * FROM " + table + " ORDER BY pk"));
    return out;
  }

  private byte[] answer(byte[] body) throws IOException {
    List<byte[]> out = new ArrayList<>();
    if (body == null) out.addAll(SqlReplica.handleResult(DeviceSync.messages(service, null)).messages());
    for (byte[] m : SqlReplica.split(body))
      out.addAll(SqlReplica.handleResult(DeviceSync.messages(service, m)).messages());
    return SqlReplica.batch(out);
  }

  /** One sync, as ChatSync's Run makes it. */
  private void sync(String names) throws IOException {
    byte[] body = tables.begin();
    if (!tables.ready()) body = tables.take(names, SqlReplica.batch(List.of())).next();
    for (int round = 0; round < 16; round++) {
      ServiceTables.Took took = tables.take(null, answer(body));
      body = took.next();
      if (body == null) return;
    }
    fail("the service's tables did not settle");
  }

  private List<Object> messages() throws IOException {
    return column(pad, "SELECT text FROM message ORDER BY pk");
  }

  @Test public void theServicesTablesComeDownBesideThePadsOwn() throws IOException {
    List<Object> own = ownRows();
    assertFalse("nothing is known of the service's tables yet", tables.ready());
    sync(NAMES);
    assertTrue(tables.now.live());
    assertTrue("the watches hear of rows that came down", told > 0);
    assertEquals(List.of("hello", "there"), messages());
    assertEquals(own, ownRows());

    // Each side's later changes cross, and what came down is not sent back up.
    DeviceSync.messages(pad, null);
    run(service, "INSERT INTO message (text) VALUES ('again')");
    sync(null);
    assertEquals(List.of("hello", "there", "again"), messages());
    assertEquals(List.of(), SqlReplica.handleResult(DeviceSync.messages(pad, null)).messages());
    run(pad, "UPDATE draft SET text = 'a whole one'");
    assertFalse(SqlReplica.handleResult(DeviceSync.messages(pad, null)).messages().isEmpty());

    // After the app is started again it knows the tables, and converges from what it has.
    restart();
    assertTrue(tables.ready());
    assertEquals(List.of("hello", "there", "again"), messages());
    sync(null);
    assertTrue(tables.now.live());
    assertEquals(List.of("a whole one"), column(pad, "SELECT text FROM draft"));
  }

  @Test public void theOldConversationMovesInAndNothingOfThePadsIsTouched() throws IOException {
    // The database of the service's tables an app before this one kept.
    run(service, "CREATE TABLE parked_draft (pk INTEGER PRIMARY KEY, text TEXT NOT NULL)");
    run(service, "INSERT INTO parked_draft (text) VALUES ('as the service had it')");
    DeviceSync.remaster(service);
    try (SqlReplica before = new SqlReplica(old.getPath(), new String[0])) {
      byte[] body = before.converge();
      for (int round = 0; round < 16 && body != null; round++) {
        body = before.receive(answer(body)).reply();
        if (body == null && before.state() == SqlReplica.INIT) body = before.converge();
      }
      assertTrue(before.live());
    }
    List<Object> own = ownRows();
    int turns = 0;
    while (tables.importOld()) turns++;
    assertEquals("a turn of the writer for each table", 3, turns);
    assertEquals("the conversation is there before the service is reached", List.of("hello", "there"), messages());
    assertEquals(List.of("Jevons"), column(pad, "SELECT title FROM topics"));
    assertEquals("the pad's own parked draft, not the service's old copy", own, ownRows());
    assertFalse("the old database is gone", old.getParentFile().exists());
    assertFalse("and there is nothing more to do", tables.importOld());

    run(service, "DROP TABLE parked_draft");
    DeviceSync.remaster(service);
    run(service, "INSERT INTO message (text) VALUES ('since')");
    sync(null);
    assertTrue(tables.now.live());
    assertEquals(List.of("hello", "there", "since"), messages());
    assertEquals(own, ownRows());
  }

  @Test public void anOldDatabaseThatCannotBeReadIsLetGo() throws IOException {
    java.nio.file.Files.write(old.toPath(), "this is no database, however long it is made to be".getBytes());
    List<Object> own = ownRows();
    assertFalse(tables.importOld());
    assertFalse(old.exists());
    assertEquals(own, ownRows());
    sync(NAMES);
    assertEquals(List.of("hello", "there"), messages());
  }

  @Test public void aRebuildDropsTheServicesTablesAndNoOthers() throws IOException {
    sync(NAMES);
    List<Object> own = ownRows();
    tables.rebuild();
    assertFalse(tables.ready());
    assertEquals(own, ownRows());
    assertEquals(List.of(), column(pad, "SELECT name FROM sqlite_schema WHERE name IN ('message', 'topics')"));
    restart();
    sync(NAMES);
    assertEquals(List.of("hello", "there"), messages());
    assertEquals(own, ownRows());
  }

  @Test public void aNameThatIsThePadsOwnIsRefusedAndNothingChanges() throws IOException {
    sync(NAMES);
    List<Object> own = ownRows();
    for (String bad : List.of("message,draft", "message,DRAFT", "message,_jevons_incoming", "", "message,,topics",
        "message;draft", "sqlite_schema"))
      assertThrows(bad, IOException.class, () -> tables.take(bad, SqlReplica.batch(List.of())));
    assertEquals(own, ownRows());
    assertEquals(List.of("hello", "there"), messages());
    // Nor can the bundle declare a table that the service writes.
    assertThrows(IOException.class, () ->
        DeviceSchema.apply(pad, List.of("CREATE TABLE message (pk INTEGER PRIMARY KEY, mine TEXT)")));
  }

  @Test public void aTableTheServiceAddsOrDropsNeedsNoAppRelease() throws IOException {
    sync(NAMES);
    List<Object> own = ownRows();
    run(service, "CREATE TABLE reminder (pk INTEGER PRIMARY KEY, text TEXT NOT NULL)");
    run(service, "INSERT INTO reminder (text) VALUES ('bins')");
    run(service, "DROP TABLE topics");
    DeviceSync.remaster(service);
    ServiceTables.Took took = tables.take("message,parked_draft_shared,reminder", SqlReplica.batch(List.of()));
    assertTrue("other tables: it converges again", took.again());
    sync(null);
    assertEquals(List.of("bins"), column(pad, "SELECT text FROM reminder"));
    assertEquals(List.of(), column(pad, "SELECT name FROM sqlite_schema WHERE name = 'topics'"));
    assertEquals(own, ownRows());
  }

  @Test public void aTableTheBundleAddsLeavesTheWatchesAndTheServicesTablesAsTheyWere() throws IOException {
    sync(NAMES);
    WatchRows.Result drafts = WatchRows.result(DeviceSync.watchSubscribe(pad, "SELECT text FROM draft", "r,draft"));
    DeviceSync.watchNotify(pad);
    String session = tables.now.session();
    assertTrue(DeviceSchema.apply(pad, List.of("CREATE TABLE extra (pk INTEGER PRIMARY KEY, n INTEGER)")));
    DeviceSync.remaster(pad);
    assertTrue(tables.now.live());
    assertEquals(session, tables.now.session());
    run(pad, "UPDATE draft SET text = 'changed'");
    WatchRows.Told now = WatchRows.told(DeviceSync.watchNotify(pad));
    assertEquals(1, now.results().size());
    assertEquals(drafts.id(), now.results().get(0).id());
    run(service, "INSERT INTO message (text) VALUES ('after')");
    sync(null);
    assertEquals(List.of("hello", "there", "after"), messages());
  }

  /** Each side of the file is read by its own call, and a module writes only the pad's. */
  @Test public void aModuleReadsEachSideByItsOwnCallAndWritesOnlyThePads() throws IOException {
    sync(NAMES);
    long reader = DeviceSync.openReader(file.getPath());
    try {
      SqlReplica.scope(reader, tables.now.scope());
      assertEquals(List.of("hello", "there"), column(reader, "SELECT text FROM message ORDER BY pk"));
      for (String hidden : List.of("draft", "setting", "pad_log", "pad_state", "_jevons_incoming", "sqlite_schema"))
        assertThrows(hidden, IOException.class, () -> column(reader, "SELECT * FROM " + hidden));
      SqlReplica.scope(reader, "r,draft,setting");
      assertEquals(1, column(reader, "SELECT text FROM draft").size());
      assertThrows(IOException.class, () -> column(reader, "SELECT text FROM message"));
    } finally {
      SqlReplica.close(reader);
    }
    for (String scope : List.of("w,draft,setting", tables.now.scope())) {
      SqlReplica.scope(pad, scope);
      assertThrows(scope, IOException.class, () -> run(pad, "DELETE FROM message"));
      SqlReplica.scope(pad, null);
    }
    assertEquals(List.of("hello", "there"), messages());
  }

  @Test public void aMessageNamesTheEndThatSentIt() throws IOException {
    byte[] plain = tablesHello();
    byte[] sent = SqlReplica.sentAs(SqlReplica.AS_REPLICA, plain);
    assertArrayEquals(plain, SqlReplica.sentBy(SqlReplica.AS_REPLICA, sent));
    assertEquals(0, SqlReplica.count(SqlReplica.sentBy(SqlReplica.AS_MASTER, sent)));
    assertThrows(IOException.class, () -> SqlReplica.sentBy(SqlReplica.AS_MASTER, new byte[2]));
    assertThrows("an answer cut short is not an empty one", IOException.class,
        () -> SqlReplica.sentBy(SqlReplica.AS_REPLICA, Arrays.copyOf(sent, sent.length - 1)));
  }

  private byte[] tablesHello() throws IOException {
    return tables.take(NAMES, SqlReplica.batch(List.of())).next();
  }
}
