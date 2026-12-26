// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;

/** One writer for pad-owned facts and diagnostics. A log line or an exit report is written here
 * first, into pad_log (PadLog), and sqlpipe carries it to the daemon when it can: a line
 * committed before the daemon is reached is not lost with the process. */
final class DeviceSync implements AutoCloseable, HostLog.Sink {
  static { System.loadLibrary("jevons_sqlpipe"); }
  static final String DDL = """
      CREATE TABLE IF NOT EXISTS pad_state (
        pk INTEGER PRIMARY KEY,
        pad_id TEXT NOT NULL,
        key TEXT NOT NULL,
        value TEXT NOT NULL,
        at INTEGER NOT NULL,
        UNIQUE (pad_id, key)
      );
      """ + PadLog.DDL;
  private static final int MAX_ROUNDS = 24;
  /** Rows waiting for the writer: past this the oldest ordinary ones are dropped and counted. */
  private static final int MAX_QUEUE = 2000;
  /** How long a log-only change waits to be synced, so a burst of lines is one round. */
  private static final long LOG_SYNC_MS = 1000;
  /** A wait worth a line in the log: a tenth of what a module's handler may take. */
  private static final int SLOW_MS = 25;
  static native long open(String path, String ddl) throws IOException;
  static native long openReader(String path) throws IOException;
  /** DeviceSchema's: tables[i] is what statements[i] declares. True when the database changed. */
  static native boolean declare(long db, String[] tables, String[] statements) throws IOException;
  /** The master again, over the pad's tables as they are now. */
  static native void remaster(long db) throws IOException;
  static native byte[] messages(long db, byte[] message) throws IOException;
  static native byte[] watchSubscribe(long db, String sql, String scope) throws IOException;
  static native void watchUnsubscribe(long db, long id) throws IOException;
  static native byte[] watchNotify(long db) throws IOException;

  /** What a watch is told: the rows its query gives now, or null and why it cannot be watched. */
  interface Watcher { void rows(List<Map<String, Object>> rows, String why); }
  /** A module's subscription (host.device_watch). id is sqlpipe's for it on the open database. */
  private static final class Watch {
    final String sql;
    final Watcher watcher;
    long id = -1;
    Watch(String sql, Watcher watcher) { this.sql = sql; this.watcher = watcher; }
  }
  /** By the token the module holds. The writer thread's, like the database. */
  private final Map<Long, Watch> watches = new LinkedHashMap<>();
  private final java.util.concurrent.atomic.AtomicLong watchTokens = new java.util.concurrent.atomic.AtomicLong();

  private volatile Thread writerThread;
  private final ScheduledExecutorService writer = Executors.newSingleThreadScheduledExecutor(r -> {
    Thread t = new Thread(r, "device-db");
    writerThread = t;
    return t;
  });
  /** Rows accepted from any thread and not yet committed, in order; and the count lost since the last row written. */
  private final ArrayDeque<PadLog.Row> queue = new ArrayDeque<>();
  private int lostRows;
  private ScheduledFuture<?> lazySync;
  private final ExecutorService net = Executors.newSingleThreadExecutor();
  private final PipeClient pipe;
  private final String install;
  private long db;
  /** The service's tables in the same database, written on the same thread. */
  final ServiceTables service;
  /** The declared tables' names, as the SQL policy's scope takes them (PadSQL.h). */
  private volatile String tables = "";
  /** The main thread's own connection, for host.device_query; 0 until the writer has the file open. */
  private long reader;
  private volatile boolean opened;
  /** The bundle's own tables (host.device_schema), applied after DDL on every open. */
  private final List<String> declared = new ArrayList<>();
  private boolean live, scheduled, dirty, syncing, reconnected;
  /** Goes up when the master is made again: a round out from before then is over. */
  private int masters;
  /** The tables this pad writes, for the service (X-Jevons-Tables). */
  private String own = "";
  private volatile boolean closed;
  private int delay = 1;
  private ScheduledFuture<?> retryTask;

  DeviceSync(PadSession session) {
    pipe = new PipeClient(session, PipeClient.SYNC);
    service = new ServiceTables(new File(new File(session.context.getFilesDir(), "jevons-replica"), "chat.db"), this::told);
    install = session.preferences.getString("device_install", UUID.randomUUID().toString());
    session.preferences.edit().putString("device_install", install).apply();
    Map<String,Object> app = map("platform", "android", "installation", install);
    app.putAll(session.exits.app());
    state("app", app);
    HostLog.attach(this);
  }

  private void ensureOpen() throws IOException {
    if (db != 0)
      return;
    long made = open(path(), DDL);
    try {
      service.opened(made);
      own = ownTables(made);
    } catch (IOException | RuntimeException failure) {
      service.closed();
      SqlReplica.close(made);
      throw failure;
    }
    db = made;
    opened = true;
  }

  private String path() {
    return file(pipe.session.context).getPath();
  }

  /** The pad's one database (docs/sqlpipe-model.md, "Topology"). */
  static File file(android.content.Context context) {
    return new File(context.getNoBackupFilesDir(), "jevons-device.db");
  }

  /** The tables the master publishes: the pad's own, as PadChannels.h tells them apart. */
  private static String ownTables(long db) throws IOException {
    StringBuilder names = new StringBuilder();
    for (Map<String, Object> row : SqlReplica.queryHandle(db, """
        SELECT name FROM main.sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite~_%' ESCAPE '~'
        AND name NOT LIKE '~_%' ESCAPE '~' AND name NOT IN (SELECT name FROM main._jevons_incoming) ORDER BY name
        """, new Object[0]))
      names.append(names.isEmpty() ? "" : ",").append(row.get("name"));
    return names.toString();
  }

  /** Work on the service's tables, on the writer: done is given its answer, or why there is none,
   * on the main thread. */
  <T> void service(ServiceWork<T> work, java.util.function.BiConsumer<T, IOException> done) {
    if (closed) return;
    writer.execute(() -> {
      T answer = null;
      IOException problem = null;
      try {
        ensureOpen();
        answer = work.on(service);
      } catch (IOException e) {
        problem = e;
      } catch (RuntimeException e) {
        problem = new IOException(e);
      }
      T given = answer;
      IOException why = problem;
      pipe.session.main.post(() -> done.accept(given, why));
    });
  }
  interface ServiceWork<T> { T on(ServiceTables tables) throws IOException; }

  /** host.chat_query(sql, args): rows of the service's tables, read as query reads the pad's. */
  List<Map<String, Object>> serviceQuery(String sql, Object[] args) {
    openForReading();
    return query(sql, args, service.now.scope());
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
    // sqlpipe's master tracks the tables it found when it opened, so it is
    // made again over the new ones; the service's replica adopts them. The
    // service's tables and the watches are on the same connection and stay.
    live = false; // first: the next master starts with no changes to tell
    masters++;
    own = ownTables(db);
    remaster(db);
    schedule();
    return true;
  }

  /** host.device_exec(sql, args): a write to this device's own facts. */
  int exec(String sql, Object[] args) {
    return onWriter(() -> {
      ensureOpen();
      SqlReplica.scope(db, "w" + tables);
      int n;
      try {
        n = SqlReplica.exec(db, sql, args);
        if (n > 0) schedule();
      } finally {
        SqlReplica.scope(db, null);
      }
      // Before the write's caller goes on: what watches the rows hears of it next.
      if (n > 0) told();
      return n;
    });
  }

  // MARK: Watches (host.device_watch)

  /**
   * Subscribes a module to a query over its own tables: the watcher is given the rows soon after,
   * and again whenever a write through this database changes them, whoever made it. Never waits
   * for the writer. Returns the token unwatch takes.
   */
  long watch(String sql, Watcher watcher) {
    long token = watchTokens.incrementAndGet();
    if (closed) return token;
    writer.execute(() -> {
      Watch w = new Watch(sql, watcher);
      watches.put(token, w);
      try {
        ensureOpen();
        subscribe(w);
      } catch (IOException | RuntimeException e) {
        watches.remove(token);
        watcher.rows(null, String.valueOf(e.getMessage()));
      }
    });
    return token;
  }

  void unwatch(long token) {
    if (closed) return;
    writer.execute(() -> {
      Watch w = watches.remove(token);
      if (w == null || w.id < 0 || db == 0) return;
      try { watchUnsubscribe(db, w.id); }
      catch (IOException | RuntimeException e) { fault(e); }
    });
  }

  /** On the writer: one subscription on the open database, and its rows to its watcher. */
  private void subscribe(Watch w) throws IOException {
    WatchRows.Result first = WatchRows.result(watchSubscribe(db, w.sql, "r" + tables));
    w.id = first.id();
    w.watcher.rows(first.rows(), null);
  }

  /** On the writer, after a write: the watchers whose rows it changed are given them. */
  private void told() {
    // (With nobody watching too: sqlpipe's record of what was written is emptied here.)
    if (db == 0) return;
    try {
      WatchRows.Told told = WatchRows.told(watchNotify(db));
      for (WatchRows.Result r : told.results())
        for (Watch w : watches.values())
          if (w.id == r.id()) w.watcher.rows(r.rows(), null);
      for (String why : told.failures())
        HostLog.e("DeviceSync", "a watched query failed: " + why);
    } catch (IOException | RuntimeException e) {
      // Not silent: the module's reads still go to the rows, and the next write tells again.
      HostLog.e("DeviceSync", "the watches could not be told of a write: " + e.getMessage());
    }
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

  List<Map<String, Object>> query(String sql, Object[] args, String scope) {
    openForReading();
    try {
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

  private void openForReading() {
    if (closed)
      throw new IllegalStateException("device database closed");
    if (reader != 0) return;
    if (!opened)
      onWriter(() -> { ensureOpen(); return true; });
    try {
      reader = openReader(path());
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
      if (n > 0) {
        schedule(false);
        told();
      }
      return n > 0;
    });
  }

  void state(String key, Object value) {
    if (closed) return;
    byte[] data = value == null ? null : json(value).getBytes(StandardCharsets.UTF_8);
    writer.execute(() -> {
      try {
        writeState(key, data);
        schedule();
        told();
      } catch (IOException e) { fault(e); }
    });
  }

  /** Enqueues a state write. Encoding and SQLite both run off the main thread. */
  boolean stateLater(String key, Object value, java.util.function.Consumer<Boolean> done) {
    if (closed) return false;
    writer.execute(() -> {
      boolean kept = false;
      try {
        byte[] data = value == null ? null : json(value).getBytes(StandardCharsets.UTF_8);
        writeState(key, data);
        kept = true;
        schedule();
        told();
      } catch (IOException | RuntimeException e) {
        fault(e);
      } finally {
        done.accept(kept);
      }
    });
    return true;
  }

  /**
   * The same, committed before it returns, and true only then. For a row a module goes on to act
   * on (a request, "request/<id>": compose.luau accepts a picture only once its bytes are kept):
   * said to be stored before it was, a failed write would leave the module waiting for an answer
   * to a request that does not exist.
   */
  boolean stateKept(String key, Object value) {
    byte[] data = value == null ? null : json(value).getBytes(StandardCharsets.UTF_8);
    try {
      return onWriter(() -> {
        writeState(key, data);
        schedule();
        told();
        return true;
      });
    } catch (RuntimeException e) {
      fault(e);
      return false;
    }
  }

  /** On the writer. */
  private void writeState(String key, byte[] data) throws IOException {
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
  }

  /** A fact the pad reports about itself (an event): written to pad_log at the time it happened. */
  void log(String source, Object item) {
    long at = System.currentTimeMillis();
    accept(new PadLog.Row(source, json(HostLog.redactValue(item)), at), 0);
  }

  /**
   * HostLog's rows, and the platform's exit records: queued for the writer, which commits
   * everything queued in one transaction. Waits up to waitMs for that, except on the writer
   * itself (it commits what it has before it returns to its caller).
   */
  @Override public boolean accept(PadLog.Row row, long waitMs) {
    if (closed) return false;
    synchronized (queue) {
      queue.add(row);
      if (queue.size() > MAX_QUEUE)
        for (Iterator<PadLog.Row> it = queue.iterator(); it.hasNext() && queue.size() > MAX_QUEUE;) {
          PadLog.Row old = it.next();
          if (old.key() == null && old.committed() == null) { // an exit report is kept: the platform does not wait
            it.remove();
            lostRows++;
          }
        }
    }
    return commit(waitMs);
  }

  @Override public void flush(long waitMs) {
    if (!closed) commit(waitMs);
  }

  private boolean commit(long waitMs) {
    if (Thread.currentThread() == writerThread) {
      writeQueued();
      return true;
    }
    try {
      Future<?> done = writer.submit(this::writeQueued);
      if (waitMs > 0)
        done.get(waitMs, TimeUnit.MILLISECONDS);
      return true;
    } catch (RejectedExecutionException shutDown) {
      return false;
    } catch (TimeoutException | ExecutionException late) {
      return true; // queued: the writer commits it when it can
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      return true;
    }
  }

  /** On the writer: one transaction for everything queued. A failure leaves it queued for the next try. */
  private void writeQueued() {
    List<PadLog.Row> batch;
    int lost;
    synchronized (queue) {
      if (queue.isEmpty()) return;
      batch = new ArrayList<>(queue);
      queue.clear();
      lost = lostRows;
      lostRows = 0;
    }
    try {
      ensureOpen();
      if (lost > 0)
        batch.add(0, new PadLog.Row(PadLog.HOST, PadLog.hostLine(System.currentTimeMillis(), HostLog.WARN, "pad_log",
            lost + " lines were dropped because the device database would not take them", null),
            System.currentTimeMillis()));
      PadLog.append(db, batch);
    } catch (IOException | RuntimeException e) {
      synchronized (queue) {
        lostRows += lost;
        for (int i = batch.size() - 1; i >= 0; i--)
          queue.addFirst(batch.get(i));
      }
      fault(e);
      return;
    }
    for (PadLog.Row row : batch)
      if (row.committed() != null) row.committed().run();
    schedule(false, LOG_SYNC_MS);
    told(); // (also empties the watch's record of the lines just written)
  }

  /** host.logs(...): the host's own lines from pad_log, oldest first, after the row number given. */
  List<Object> hostLines(long after, int limit) {
    return onWriter(() -> {
      ensureOpen();
      writeQueued();
      return PadLog.hostLines(db, after, limit);
    });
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
    schedule(affectsChat, 0);
  }
  /**
   * A change to send. A burst of log lines waits the given time to be one round; any other change
   * ends that wait and goes now (the owner's own writes never stand behind a log).
   */
  private void schedule(boolean affectsChat, long delayMs) {
    needsChat |= affectsChat;
    dirty = true;
    if (closed) return;
    if (!scheduled) {
      scheduled = true;
      if (delayMs > 0) lazySync = writer.schedule(this::sync, delayMs, TimeUnit.MILLISECONDS);
      else writer.execute(this::sync);
    } else if (delayMs == 0 && lazySync != null && lazySync.cancel(false)) {
      lazySync = null;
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
      round(out, 0, masters);
    } catch (IOException e) {
      retry(e);
    }
  }

  private void round(List<byte[]> out, int n, int of) {
    byte[] batch = out.isEmpty() ? null : SqlReplica.sentAs(SqlReplica.AS_MASTER, SqlReplica.batch(out));
    String tables = own;
    try {
      net.execute(() -> {
        PipeClient.Reply reply = pipe.exchange(batch, install, "", tables);
        if (!closed) writer.execute(() -> answered(reply, n, of));
      });
    } catch (RejectedExecutionException e) {
      syncing = false;
    }
  }

  private void answered(PipeClient.Reply reply, int n, int of) {
    try {
      if (closed) return;
      // (A bundle's new table made the master again: the round is over.)
      if (of != masters) throw new IOException("the pad's tables changed during a sync");
      if (!reply.ok()) throw new PipeClient.Refused(reply.status());
      List<byte[]> in = SqlReplica.split(SqlReplica.sentBy(SqlReplica.AS_REPLICA, reply.body()));
      if (in.isEmpty()) throw new IOException("missing master acknowledgement");
      List<byte[]> out = new ArrayList<>();
      for (byte[] msg : in)
        out.addAll(SqlReplica.handleResult(messages(db, msg)).messages());
      if (!out.isEmpty()) {
        if (n + 1 >= MAX_ROUNDS) throw new IOException("master sync did not settle");
        round(out, n + 1, of);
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

  /** Publish a listen's microphone rows and finish the acknowledgement exchange. */
  static void publish(long db, PipeClient pipe, String install, boolean live) throws IOException {
    List<byte[]> out = SqlReplica.handleResult(messages(db,null)).messages();
    if (!live) out.clear(); // an empty first post requests convergence
    else if (out.isEmpty()) return;
    for (int round=0; round<MAX_ROUNDS; round++) {
      PipeClient.Reply reply = pipe.exchange(out.isEmpty() ? null : SqlReplica.batch(out),install);
      if (!reply.ok()) throw new PipeClient.Refused(reply.status());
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
    HostLog.detach(this); // from here lines wait in HostLog for the next session's database
    closed = true;
    if (reader != 0) SqlReplica.close(reader);
    reader = 0;
    writer.execute(() -> {
      writeQueued(); // what was accepted before the close is committed before the database is
      service.closed();
      if (db!=0) SqlReplica.close(db);
      db=0;
    });
    if (retryTask != null) retryTask.cancel(false);
    writer.shutdown();
    net.shutdown();
  }
}
