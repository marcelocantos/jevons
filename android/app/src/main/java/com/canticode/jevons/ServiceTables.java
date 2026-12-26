// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.File;
import java.io.IOException;

/**
 * The service's tables in the pad's database (docs/sqlpipe-model.md, "Topology"): this end of the
 * channel that brings them down. Everything but `now` runs on the database's one writer thread,
 * which the pad's own rows are written on too; `now` is for any thread, and is replaced only once
 * what it says has been committed.
 */
final class ServiceTables {
  /** scope: what a read of these tables is allowed (PadSQL.h). session: X-Jevons-Replica. */
  record Now(int state, long seq, String session, String scope) {
    boolean live() {
      return state == SqlReplica.LIVE;
    }
    /** For modules: init, syncing, live or error. */
    String name() {
      return switch (state) {
        case SqlReplica.INIT -> "init";
        case SqlReplica.LIVE -> "live";
        case SqlReplica.ERROR -> "error";
        default -> "syncing";
      };
    }
  }

  volatile Now now = new Now(SqlReplica.INIT, 0, SqlReplica.newSession(), "c,");
  /** Where the service's tables were until 2026-12-25, a database of their own. */
  private final File old;
  private final Runnable applied;
  private long db;
  private SqlReplica replica;

  /** applied: called on the writer after rows of these tables were written. */
  ServiceTables(File old, Runnable applied) {
    this.old = old;
    this.applied = applied;
  }

  void opened(long db) throws IOException {
    this.db = db;
    replica = null;
    publish();
  }

  void closed() {
    db = 0;
    replica = null;
  }

  /**
   * Copies one table of the old database in, and says whether to call again. A turn of the writer
   * for each table, so that a handler's own write never waits for the whole conversation. The old
   * files go when all of it is in, or when it cannot be: the service gives every row again.
   */
  boolean importOld() throws IOException {
    if (!old.isFile()) return false;
    long into = open();
    try {
      if (importOld(into, old.getPath())) {
        publish();
        applied.run();
        return true;
      }
      HostLog.i("ServiceTables", "the conversation was moved into the pad's own database");
    } catch (IOException problem) {
      HostLog.w("ServiceTables", "the old conversation could not be moved; the service gives it again: "
          + problem.getMessage());
    }
    for (String suffix : new String[] {"-wal", "-shm", "-journal", ""})
      new File(old.getPath() + suffix).delete();
    old.getParentFile().delete(); // (only if it is empty)
    return false;
  }

  /** The next request's body: null when there is nothing to say but "what is new?". */
  byte[] begin() throws IOException {
    if (!ready()) return null;
    if (replica.state() == SqlReplica.ERROR) replica.reset();
    byte[] body = replica.live() ? null : replica.converge();
    publish();
    return body;
  }

  /** Whether the service has said which tables these are. Until it has, they are asked for. */
  boolean ready() throws IOException {
    if (replica == null && prepare(open())) replica = SqlReplica.on(db);
    return replica != null;
  }

  /** What one answer did: the body to send next (null: none), whether rows changed, and whether
   * the replica began again to take a schema or a list of tables. */
  record Took(byte[] next, boolean changed, boolean again) {}

  /** Takes in an answer: the service's list of its tables, when it gave one, and its messages. */
  Took take(String tables, byte[] messages) throws IOException {
    try {
      if (tables != null && follow(open(), tables)) {
        // Other tables than were asked about: what came with them answers the old question.
        replica = SqlReplica.on(db);
        return new Took(replica.converge(), false, true);
      }
      if (!ready()) throw new IOException("the service did not say which tables it writes");
      SqlReplica.Received got = replica.receive(messages);
      if (got.reply() == null && replica.state() == SqlReplica.INIT)
        return new Took(replica.converge(), got.changed(), true);
      return new Took(got.reply(), got.changed(), false);
    } finally {
      publish();
      applied.run();
    }
  }

  /** Converge again, from the rows held. */
  void reset() throws IOException {
    if (db != 0 && ready()) replica.reset();
    publish();
  }

  /** Converge from nothing: these tables are dropped, and no other row of the pad's is touched. */
  void rebuild() throws IOException {
    replica = null;
    try {
      forget(open());
    } finally {
      publish();
      applied.run();
    }
  }

  private long open() throws IOException {
    if (db == 0) throw new IOException("device database closed");
    return db;
  }

  private void publish() throws IOException {
    if (db == 0) return;
    String scope = scope(db);
    now = replica == null
        ? new Now(SqlReplica.INIT, 0, now.session(), scope)
        : new Now(replica.state(), replica.seq(), replica.session, scope);
  }

  private static native boolean prepare(long db) throws IOException;
  private static native boolean follow(long db, String tables) throws IOException;
  private static native void forget(long db) throws IOException;
  private static native boolean importOld(long db, String path) throws IOException;
  private static native String scope(long db) throws IOException;
}
