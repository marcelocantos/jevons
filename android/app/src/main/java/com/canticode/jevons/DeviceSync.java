// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;

/** One writer for pad-owned facts and diagnostics. The journal can retire a
 * line after a durable local commit, even if the daemon is offline. */
final class DeviceSync implements AutoCloseable {
  static { System.loadLibrary("jevons_sqlpipe"); }
  private static final String DDL = """
      CREATE TABLE IF NOT EXISTS pad_state (
        pk INTEGER PRIMARY KEY,
        pad_id TEXT NOT NULL,
        key TEXT NOT NULL,
        value TEXT NOT NULL,
        at INTEGER NOT NULL,
        UNIQUE (pad_id, key)
      );

      CREATE TABLE IF NOT EXISTS pad_log (
        pk INTEGER PRIMARY KEY,
        at INTEGER NOT NULL,
        source TEXT NOT NULL,
        line TEXT NOT NULL
      );
      """;
  private static final int KEEP = 2000, MAX_LINE = 64 * 1024, MAX_ROUNDS = 24;
  /** A wait worth a line in the log: a tenth of what a module's handler may take. */
  private static final int SLOW_MS = 25;
  static native long open(String path, String ddl) throws IOException;
  static native long openReader(String path) throws IOException;
  static native byte[] messages(long db, byte[] message) throws IOException;

  private final ScheduledExecutorService writer = Executors.newSingleThreadScheduledExecutor();
  private final ExecutorService net = Executors.newSingleThreadExecutor();
  private final PipeClient pipe;
  private final String install;
  private long db;
  /** The declared tables' names, as the SQL policy's scope takes them (PadSQL.h). */
  private volatile String tables = "";
  /** The main thread's own connection, for host.device_query; 0 until the writer has the file open. */
  private long reader;
  private volatile boolean opened;
  /** The bundle's own tables (host.device_schema), applied after DDL on every open. */
  private final List<String> declared = new ArrayList<>();
  private boolean live, scheduled, dirty, syncing, reconnected;
  private volatile boolean closed;
  private int delay = 1;
  private ScheduledFuture<?> retryTask;

  DeviceSync(PadSession session) {
    pipe = new PipeClient(session, "/v1/pipe/device");
    install = session.preferences.getString("device_install", UUID.randomUUID().toString());
    session.preferences.edit().putString("device_install", install).apply();
    Map<String,Object> app = map("platform", "android", "installation", install);
    app.putAll(session.exits.app());
    state("app", app);
  }

  private void ensureOpen() throws IOException {
    if (db != 0)
      return;
    String path = path();
    db = open(path, DDL);
    if (!declared.isEmpty() && DeviceSchema.apply(db, declared)) {
      // sqlpipe's master tracks the tables it found when it opened, so it
      // opens again over the new ones; the service's replica adopts them.
      live = false; // before the open, which can fail: the next master starts with no changes to tell
      SqlReplica.close(db);
      db = 0;
      db = open(path, DDL);
    }
    opened = true;
  }

  private String path() {
    return new File(pipe.session.context.getNoBackupFilesDir(), "jevons-device.db").getPath();
  }

  private <T> T onWriter(Callable<T> work) {
    if (closed)
      throw new IllegalStateException("device database closed");
    long asked = System.nanoTime();
    try {
      return writer.submit(work).get();
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      throw new IllegalStateException("interrupted");
    } catch (ExecutionException e) {
      Throwable cause = e.getCause();
      throw new IllegalArgumentException(cause == null ? e.toString() : cause.getMessage());
    } finally {
      // The main thread stood still for this long: a module's handler has 250 ms in all.
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - asked);
      if (ms >= SLOW_MS)
        HostLog.d("DeviceSync", "a handler waited " + ms + " ms for the device database");
    }
  }

  /** host.device_schema(statements): the bundle's own tables. Additive: a
   * table or column the bundle declares and the database lacks is added;
   * nothing is dropped. True when something changed. */
  boolean schema(List<String> statements) {
    return onWriter(() -> declare(statements));
  }

  /** The same without waiting, which the first open after an install needs: done gets null, or
   * why not, on the writer thread. */
  void schemaLater(List<String> statements, java.util.function.Consumer<String> done) {
    if (closed) return;
    writer.execute(() -> {
      String why = null;
      try { declare(statements); }
      catch (IOException | RuntimeException e) { why = String.valueOf(e.getMessage()); }
      done.accept(why);
    });
  }

  private boolean declare(List<String> statements) throws IOException {
    ensureOpen();
    boolean changed = DeviceSchema.apply(db, statements);
    List<String> all = DeviceSchema.merge(declared, statements);
    declared.clear();
    declared.addAll(all);
    tables = DeviceSchema.tables(declared);
    if (!changed)
      return false;
    live = false;
    SqlReplica.close(db);
    db = 0;
    ensureOpen();
    schedule();
    return true;
  }

  /** host.device_exec(sql, args): a write to this device's own facts. */
  int exec(String sql, Object[] args) {
    return onWriter(() -> {
      ensureOpen();
      SqlReplica.scope(db, "w" + tables);
      try {
        int n = SqlReplica.exec(db, sql, args);
        if (n > 0) schedule();
        return n;
      } finally {
        SqlReplica.scope(db, null);
      }
    });
  }

  List<Map<String, Object>> runningBundle(String padID) {
    return onWriter(() -> {
      ensureOpen();
      return SqlReplica.queryHandle(db, "SELECT value FROM pad_state WHERE pad_id=? AND key='running_bundle'",
          new Object[]{padID});
    });
  }

  /** Before device_schema the module's read scope is empty. Only this fixed
   * startup query may read the previous bundle's listening choice. */
  List<Map<String, Object>> listeningChoice() {
    return query("SELECT listening FROM ears WHERE pk = 1", new Object[0], "r,ears");
  }

  /** host.device_query(sql, args): rows of this device's own facts. Read on the calling (main)
   * thread: a render must not stand behind whatever the writer is doing. A write made through
   * exec has committed by the time exec returns, so it is always seen. */
  List<Map<String, Object>> query(String sql, Object[] args) {
    return query(sql, args, "r" + tables);
  }

  private List<Map<String, Object>> query(String sql, Object[] args, String scope) {
    if (closed)
      throw new IllegalStateException("device database closed");
    try {
      if (reader == 0) {
        if (!opened)
          onWriter(() -> { ensureOpen(); return true; });
        reader = openReader(path());
      }
      SqlReplica.scope(reader, scope);
      try {
        return SqlReplica.queryHandle(reader, sql, args);
      } finally {
        SqlReplica.scope(reader, null);
      }
    } catch (IOException e) {
      throw new IllegalArgumentException(e.getMessage());
    }
  }

  /**
   * Writes a device fact only when its value changed. An unchanged hold must
   * not bump the row, or the sync that follows schedules another forever.
   */
  boolean replaceIfChanged(String key, String json) {
    return onWriter(() -> {
      ensureOpen();
      String pad = pipe.session.padID;
      int n;
      SqlReplica.exec(db, "BEGIN IMMEDIATE", null);
      try {
        n = SqlReplica.exec(db, BundleFollow.CLEAR_GAPS, new Object[]{pad, json == null ? "" : key});
        if (json != null)
          n += SqlReplica.exec(db, BundleFollow.REPLACE, new Object[]{pad, key, json, System.currentTimeMillis()});
        SqlReplica.exec(db, "COMMIT", null);
      } catch (IOException | RuntimeException failure) {
        SqlReplica.exec(db, "ROLLBACK", null);
        throw failure;
      }
      if (n > 0)
        schedule(false);
      return n > 0;
    });
  }

  void state(String key, Object value) {
    if (closed) return;
    byte[] data = value == null ? null : json(value).getBytes(StandardCharsets.UTF_8);
    writer.execute(() -> {
      try {
        ensureOpen();
        if (data == null) {
          SqlReplica.exec(db, "DELETE FROM pad_state WHERE pad_id = ? AND key = ?",
              new Object[]{pipe.session.padID, key});
        } else {
          SqlReplica.exec(db, """
              INSERT INTO pad_state (pad_id, key, value, at) VALUES (?, ?, CAST(? AS TEXT), ?)
              ON CONFLICT(pad_id, key) DO UPDATE SET value = excluded.value, at = excluded.at
              """, new Object[]{pipe.session.padID, key, data, System.currentTimeMillis()});
        }
        schedule();
      } catch (IOException e) { fault(e); }
    });
  }

  void log(String source, Object item) {
    if (closed) return;
    writer.execute(() -> {
      try { append(source, List.of(item)); }
      catch (IOException e) { fault(e); }
    });
  }

  // Called only from the existing journal and exit workers, never the UI.
  boolean importBatch(String source, List<Object> rows) {
    if (closed) return false;
    try {
      writer.submit(() -> { append(source, rows); return true; }).get();
      return true;
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
    } catch (ExecutionException | RejectedExecutionException e) { fault(e); }
    return false;
  }

  private void append(String source, List<Object> rows) throws IOException {
    ensureOpen();
    SqlReplica.exec(db, "BEGIN IMMEDIATE", null);
    try {
      for (Object item : rows) {
        byte[] line = json(HostLog.redactValue(item)).getBytes(StandardCharsets.UTF_8);
        if (line.length > MAX_LINE) {
          line = json(map("level","warn","tag","pad_log","message","oversized diagnostic omitted"))
              .getBytes(StandardCharsets.UTF_8);
          item = null;
        }
        // Pass bytes for true UTF-8 (JNI strings use modified UTF-8).
        SqlReplica.exec(db, "INSERT INTO pad_log (at,source,line) VALUES (?,?,CAST(? AS TEXT))",
            new Object[]{System.currentTimeMillis(),item == null ? "host" : source,line});
      }
      SqlReplica.exec(db, "DELETE FROM pad_log WHERE pk <= (SELECT MAX(pk) FROM pad_log) - ?",
          new Object[]{KEEP});
      SqlReplica.exec(db, "COMMIT", null);
    } catch (IOException | RuntimeException e) {
      SqlReplica.exec(db, "ROLLBACK", null);
      throw e;
    }
    schedule();
  }

  void reconnect() {
    if (!closed) writer.execute(() -> {
      if (retryTask != null && retryTask.cancel(false)) scheduled = false;
      delay = 1;
      live = false;
      reconnected = syncing;
      schedule();
    });
  }
  // Reporting an attempt must not itself request another chat pull and
  // therefore another attempt. Coalesced app writes still need their pull.
  private boolean needsChat, pullAfterSync;
  private void schedule() { schedule(true); }
  private void schedule(boolean affectsChat) {
    needsChat |= affectsChat;
    dirty = true;
    if (!scheduled && !closed) {
      scheduled = true;
      writer.execute(this::sync);
    }
  }
  // The writer thread owns the database and never waits on the network: a
  // round's HTTP exchange runs on `net`, and its reply comes back to the
  // writer. host.device_exec, which the owner's Send waits for, is then one
  // local statement, never a pipe round trip behind it (2026-12-14: a send
  // waited behind a slow pipe past Luau's time limit, and a kill in that
  // wait lost the row).
  private void sync() {
    scheduled = false;
    if (closed || syncing || !dirty || !pipe.session.secrets.has("pad-token")) return;
    try {
      ensureOpen();
      List<byte[]> out = SqlReplica.handleResult(messages(db, null)).messages();
      if (!live) out.clear(); // an empty first post requests convergence
      else if (out.isEmpty()) { dirty = false; return; }
      dirty = false;
      syncing = true;
      pullAfterSync |= needsChat;
      needsChat = false;
      round(out, 0, db);
    } catch (IOException e) {
      retry(e);
    }
  }

  private void round(List<byte[]> out, int n, long handle) {
    byte[] batch = out.isEmpty() ? null : SqlReplica.batch(out);
    try {
      net.execute(() -> {
        PipeClient.Reply reply = pipe.exchange(batch, install);
        if (!closed) writer.execute(() -> answered(reply, n, handle));
      });
    } catch (RejectedExecutionException e) {
      syncing = false;
    }
  }

  private void answered(PipeClient.Reply reply, int n, long handle) {
    try {
      if (closed) return;
      // (A bundle's new table reopened the database: the round is over.)
      if (handle != db) throw new IOException("device database reopened during a sync");
      if (!reply.ok()) throw new IOException("master sync HTTP " + reply.status());
      List<byte[]> in = SqlReplica.split(reply.body());
      if (in.isEmpty()) throw new IOException("missing master acknowledgement");
      List<byte[]> out = new ArrayList<>();
      for (byte[] msg : in)
        out.addAll(SqlReplica.handleResult(messages(db, msg)).messages());
      if (!out.isEmpty()) {
        if (n + 1 >= MAX_ROUNDS) throw new IOException("master sync did not settle");
        round(out, n + 1, handle);
        return;
      }
      syncing = false;
      // (A reconnect while the round was out asks for convergence again.)
      live = !reconnected;
      reconnected = false;
      delay = 1;
      if (pullAfterSync) pipe.session.main.post(pipe.session::syncChat);
      pullAfterSync = false;
      // Written while the round was out: another round carries it.
      if (dirty) {
        scheduled = true;
        writer.execute(this::sync);
      }
    } catch (IOException e) {
      syncing = false;
      retry(e);
    }
  }

  private void retry(IOException e) {
    live = false;
    dirty = true;
    if (delay == 1) fault(e);
    if (!closed) {
      scheduled = true;
      retryTask = writer.schedule(this::sync, delay, TimeUnit.SECONDS);
      delay = Math.min(300, 2 * delay);
    }
  }

  /** Publish one device-owned database and finish the acknowledgement exchange. */
  static void publish(long db, PipeClient pipe, String install, boolean live) throws IOException {
    List<byte[]> out = SqlReplica.handleResult(messages(db,null)).messages();
    if (!live) out.clear(); // an empty first post requests convergence
    else if (out.isEmpty()) return;
    for (int round=0; round<MAX_ROUNDS; round++) {
      PipeClient.Reply reply = pipe.exchange(out.isEmpty() ? null : SqlReplica.batch(out),install);
      if (!reply.ok()) throw new IOException("master sync HTTP " + reply.status());
      List<byte[]> in = SqlReplica.split(reply.body());
      if (in.isEmpty()) throw new IOException("missing master acknowledgement");
      out.clear();
      for (byte[] msg : in)
        out.addAll(SqlReplica.handleResult(messages(db,msg)).messages());
      if (out.isEmpty()) return;
    }
    throw new IOException("master sync did not settle");
  }

  private static void fault(Exception e) {
    // Local only. Reporting a failure into this journal would feed itself.
    HostLog.d("DeviceSync", e.toString());
  }
  @Override public void close() {
    closed = true;
    if (reader != 0) SqlReplica.close(reader);
    reader = 0;
    writer.execute(() -> { if (db!=0) SqlReplica.close(db); db=0; });
    if (retryTask != null) retryTask.cancel(false);
    writer.shutdown();
    net.shutdown();
  }
}
