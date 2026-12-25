// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.File;
import java.io.IOException;
import java.util.*;

/** Main-thread chat replica. Only the HTTP exchange runs on the network executor. */
final class ChatSync {
  /** No table list: the replica takes every table the service has, so a
   * table the service adds never stops an installed app syncing (a fixed
   * list did, 2026-12-14). */
  static final String[] ALL_TABLES = {};
  /** Refusals in a row before the replica is thrown away and rebuilt: it is
   * a copy the service can always give again, and a replica that refuses
   * every catch-up never recovers by itself (the Fold refused 1,964 in a
   * row, 2026-12-14). */
  static final int REBUILD_AFTER = 3;
  /** The wait after a refusal before the next try, doubling to this. */
  static final long QUIET_MIN_MS = 1000, QUIET_MAX_MS = 300_000;
  /** Most exchanges one sync makes: a handshake is four, then acks. */
  static final int ROUND_LIMIT = 16;
  /** Schema adoptions in a row before giving up for this sync. */
  static final int ADOPT_LIMIT = 2;

  final PadSession session;
  final File file;
  SqlReplica replica;
  private Run current;
  boolean refused;
  private boolean recoverDevice;
  private final Runnable next;
  private int refusals;
  private long quietUntil, quiet = QUIET_MIN_MS;
  /** Called once when the sync under way (or the next one) ends, after the bundle has been
   * told what changed: a closed-app wake waits on this before letting the process go. */
  private final List<Runnable> settled = new ArrayList<>();

  void whenSettled(Runnable then) {
    settled.add(then);
  }

  private ChatSync(PadSession session, File file, SqlReplica replica) {
    this.session = session;
    this.file = file;
    this.replica = replica;
    next = session::syncChat;
  }

  /** The replica under the app's files, or null (logged) when it cannot open. */
  static ChatSync open(PadSession session) {
    File dir = new File(session.context.getFilesDir(), "jevons-replica");
    if (!dir.isDirectory() && !dir.mkdirs()) {
      HostLog.e("ChatSync", "cannot make " + dir);
      return null;
    }
    try {
      File file = new File(dir, "chat.db");
      return new ChatSync(session, file, new SqlReplica(file.getPath(), ALL_TABLES));
    } catch (IOException | UnsatisfiedLinkError problem) {
      HostLog.e("ChatSync", "chat replica unavailable: " + problem.getMessage());
      return null;
    }
  }

  /** host.chat_info(): {state, seq, refused?}; a replica that is not live may hold a copy. */
  Map<String, Object> info() {
    Map<String, Object> info = map("state", replica.stateName(), "seq", replica.seq());
    if (refused)
      info.put("refused", true);
    return info;
  }

  List<Map<String, Object>> query(String sql, Object[] args) throws IOException {
    return replica.query(sql, args);
  }

  /** Brings the replica up to date with the daemon, then tells the bundle (app.on_chat). */
  void sync() {
    if (session.closed || current != null) return;
    session.main.removeCallbacks(next);
    long remaining = quietUntil - android.os.SystemClock.elapsedRealtime();
    if (remaining > 0) {
      session.main.postDelayed(next, remaining);
      return;
    }
    Run run = current = new Run();
    try {
      if (replica.state() == SqlReplica.ERROR)
        replica.reset();
      run.exchange(replica.live() ? null : replica.converge());
    } catch (IOException problem) {
      // It cannot so much as ask. Opened again it can: a reset that keeps failing ends there.
      refused(problem);
      run.finish();
    }
  }

  // A lost response can contain a changeset already flushed by the Mac.
  // Reconnect from local rows, never keep reading a possibly stale stream.
  void reconnect() {
    if (current != null) current.pipe.cancel();
    current = null;
    replica.reset();
    quietUntil = 0;
    quiet = QUIET_MIN_MS;
    session.syncChat();
  }

  void background() {
    if (current != null && current.waiting) reconnect();
  }

  void close() {
    List<Runnable> waiting = new ArrayList<>(settled);
    settled.clear();
    for (Runnable then : waiting) then.run();
    if (current != null) current.pipe.cancel();
    session.main.removeCallbacks(next);
    replica.close();
  }

  /** The replica could not converge, or take what the service sent. It converges again
   * after a pause that grows; after REBUILD_AFTER refusals in a row it is
   * thrown away and converges from empty. */
  private void refused(IOException problem) {
    refusals++;
    boolean rebuild = refusals >= REBUILD_AFTER;
    session.event("client.error",
        (rebuild ? "chat replica refused again; rebuilding it: " : "chat replica refused a message; converging again: ")
            + problem.getMessage(),
        map("state", replica.stateName(), "seq", replica.seq(), "refusals", refusals));
    pause();
    if (!rebuild) {
      replica.reset();
      return;
    }
    refusals = 0;
    replica.close();
    for (String suffix : new String[] {"", "-wal", "-shm", "-journal"})
      new File(file.getPath() + suffix).delete();
    try {
      replica = new SqlReplica(file.getPath(), ALL_TABLES);
    } catch (IOException problem2) {
      // The closed replica answers every call with an error, which the
      // next sync reports; the app keeps running.
      HostLog.e("ChatSync", "chat replica could not be rebuilt: " + problem2.getMessage());
    }
  }

  private void pause() {
    quietUntil = android.os.SystemClock.elapsedRealtime() + quiet;
    quiet = Math.min(session.active ? 30_000 : QUIET_MAX_MS, quiet * 2);
  }

  /** One sync: exchanges until the daemon has nothing more to say. */
  private final class Run {
    int rounds, adoptions;
    final PipeClient pipe = new PipeClient(session, "/v1/pipe/chat");
    boolean changed, waiting;

    void exchange(byte[] body) {
      byte[] batch = body == null ? new byte[0] : body;
      String sessionID = replica.session;
      waiting = rounds++ == 0 && batch.length == 0;
      String mode = waiting ? (session.active ? "active" : "background") : "";
      session.network.execute(() -> {
        PipeClient.Reply reply = pipe.exchange(batch, sessionID, mode);
        session.main.post(() -> answered(reply, sessionID));
      });
    }

    void answered(PipeClient.Reply reply, String sessionID) {
      if (session.closed || current != this)
        return;
      if (!sessionID.equals(replica.session)) {
        finish();
        return;
      }
      if (reply.gone()) {
        recoverDevice = true;
        replica.reset();
        finish();
        return;
      }
      if (reply.status() == 403) {
        if (!refused) replica.reset();
        changed = !refused;
        refused = true;
        pause();
        finish();
        return;
      }
      if (!reply.ok()) {
        recoverDevice = true;
        if (session.active) {
          session.connected = false;
          session.state(reply.status() == 401 ? "pairing_required" : "failed");
        }
        pause();
        // The server may have advanced beyond a lost response. Reconcile from local rows.
        replica.reset();
        finish();
        return;
      }
      if (refused) {
        refused = false;
        changed = true;
      }
      SqlReplica.Received got;
      try {
        got = replica.receive(reply.body());
      } catch (IOException problem) {
        refused(problem);
        finish();
        return;
      }

      changed = changed || got.changed();
      try {
        if (got.reply() != null && rounds < ROUND_LIMIT) {
          exchange(got.reply());
          return;
        }
        if (replica.state() == SqlReplica.INIT && adoptions < ADOPT_LIMIT) {
          adoptions++;
          exchange(replica.converge());
          return;
        }
        if (reply.more() && rounds < ROUND_LIMIT) {
          exchange(null);
          return;
        }
      } catch (IOException problem) {
        refused(problem);
        finish();
        return;
      }
      if (!replica.live() || got.reply() != null || reply.more()) {
        refused(new IOException("chat did not settle"));
      } else {
        refusals = 0;
        quiet = QUIET_MIN_MS;
        if (recoverDevice) {
          recoverDevice = false;
          session.device.reconnect();
        }
        if (session.active && !session.connected) session.refresh();
        // A service rolled back to before held reads must not cause a tight loop.
        if (pipe.legacy) quietUntil = android.os.SystemClock.elapsedRealtime() + 5000;
      }
      finish();
    }

    void finish() {
      current = null;
      // The shade is a function of the replica, not of this sync's delta. A
      // process that starts with the question already stored, or a new bundle,
      // has seen no change, and must still be told once (slice 3).
      if (changed || (replica.live() && !refused && session.chatUntold()))
        session.chatChanged();
      // The usage widget draws from this replica; it learns here that the replica moved.
      if (changed) UsageWidget.chatChanged(session.context);
      List<Runnable> waiting = new ArrayList<>(settled);
      settled.clear();
      for (Runnable then : waiting) then.run();
      session.followServedBundle();
      session.meter.sample();
      session.main.removeCallbacks(next);
      session.main.postDelayed(next, Math.max(0, quietUntil - android.os.SystemClock.elapsedRealtime()));
    }
  }
}
