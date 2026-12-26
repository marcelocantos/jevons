// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.util.*;

/** Keeps the pad's copy of the service's tables level with the service: when to ask, and what to do
 * with a refusal. Its state is the main thread's. The rows are written on the database's writer
 * thread (ServiceTables), and an exchange runs on the network executor. */
final class ChatSync {
  /** Refusals in a row before the copy is thrown away and rebuilt: it is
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

  ChatSync(PadSession session) {
    this.session = session;
    next = session::syncChat;
  }

  private ServiceTables.Now now() {
    return session.device.service.now;
  }

  boolean live() {
    return now().live();
  }

  /** host.chat_info(): {state, seq, refused?}; a replica that is not live may hold a copy. */
  Map<String, Object> info() {
    ServiceTables.Now now = now();
    Map<String, Object> info = map("state", now.name(), "seq", now.seq());
    if (refused)
      info.put("refused", true);
    return info;
  }

  List<Map<String, Object>> query(String sql, Object[] args) throws IOException {
    try {
      return session.device.serviceQuery(sql, args);
    } catch (IllegalArgumentException | IllegalStateException problem) {
      throw new IOException(problem.getMessage(), problem);
    }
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
    run.begin();
  }

  // A lost response can contain a changeset already flushed by the Mac.
  // Reconnect from local rows, never keep reading a possibly stale stream.
  void reconnect() {
    if (current != null) current.pipe.cancel();
    current = null;
    startOver();
    quietUntil = 0;
    quiet = QUIET_MIN_MS;
    session.syncChat();
  }

  /** The next sync converges from the rows held. */
  private void startOver() {
    session.device.service(tables -> { tables.reset(); return null; }, (nothing, problem) -> {
      if (problem != null) HostLog.w("ChatSync", "the service's tables could not start over: " + problem.getMessage());
    });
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
  }

  /** The replica could not converge, or take what the service sent. It converges again
   * after a pause that grows; after REBUILD_AFTER refusals in a row it is
   * thrown away and converges from empty. The pad's own rows are not touched. */
  private void refused(IOException problem) {
    refusals++;
    boolean rebuild = refusals >= REBUILD_AFTER;
    session.event("client.error",
        (rebuild ? "chat replica refused again; rebuilding it: " : "chat replica refused a message; converging again: ")
            + problem.getMessage(),
        map("state", now().name(), "seq", now().seq(), "refusals", refusals));
    pause();
    if (!rebuild) {
      startOver();
      return;
    }
    refusals = 0;
    session.device.service(tables -> { tables.rebuild(); return null; }, (nothing, failure) -> {
      // The next sync tries again, and reports what it meets; the app keeps running.
      if (failure != null) HostLog.e("ChatSync", "chat replica could not be rebuilt: " + failure.getMessage());
    });
  }

  private void pause() {
    quietUntil = android.os.SystemClock.elapsedRealtime() + quiet;
    quiet = Math.min(session.active ? 30_000 : QUIET_MAX_MS, quiet * 2);
  }

  private record Opening(boolean importing, boolean known, byte[] body) {}

  /** One sync: exchanges until the daemon has nothing more to say. */
  private final class Run {
    int rounds, adoptions;
    final PipeClient pipe = new PipeClient(session, PipeClient.SYNC);
    boolean changed, waiting;

    /** What to say first; before the first of all, the rows of the database there used to be. */
    void begin() {
      session.device.service(tables -> {
        if (tables.importOld()) return new Opening(true, true, null);
        return new Opening(false, tables.ready(), tables.begin());
      }, (opening, problem) -> {
        if (session.closed || current != this) return;
        if (problem != null) {
          // It cannot so much as ask. Opened again it can: a reset that keeps failing ends there.
          refused(problem);
          finish();
        } else if (opening.importing) {
          changed = true;
          begin();
        } else {
          if (changed) { // the conversation is here before the service has been reached
            changed = false;
            session.chatChanged();
            UsageWidget.chatChanged(session.context);
          }
          exchange(opening.body, opening.known);
        }
      });
    }

    /** known: the service has said which tables it writes. Until then the first question is that,
     * and is never one it holds. */
    void exchange(byte[] body, boolean known) {
      byte[] batch = body == null ? new byte[0] : SqlReplica.sentAs(SqlReplica.AS_REPLICA, body);
      String sessionID = now().session();
      waiting = rounds++ == 0 && body == null && known;
      String mode = waiting ? (session.active ? "active" : "background") : "";
      session.network.execute(() -> {
        PipeClient.Reply reply = pipe.exchange(batch, sessionID, mode, null);
        session.main.post(() -> answered(reply, sessionID));
      });
    }

    void answered(PipeClient.Reply reply, String sessionID) {
      if (session.closed || current != this)
        return;
      if (!sessionID.equals(now().session())) {
        finish();
        return;
      }
      if (reply.gone()) {
        recoverDevice = true;
        startOver();
        finish();
        return;
      }
      if (reply.status() == 403) {
        if (!refused) startOver();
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
        startOver();
        finish();
        return;
      }
      if (refused) {
        refused = false;
        changed = true;
      }
      session.device.service(
          tables -> tables.take(reply.tables(), SqlReplica.sentBy(SqlReplica.AS_MASTER, reply.body())),
          (took, problem) -> {
            if (session.closed || current != this) return;
            if (problem != null) {
              refused(problem);
              finish();
            } else {
              took(took, reply);
            }
          });
    }

    void took(ServiceTables.Took took, PipeClient.Reply reply) {
      changed = changed || took.changed();
      boolean more = took.next() != null || reply.more();
      if (more && rounds < ROUND_LIMIT && (!took.again() || adoptions++ < ADOPT_LIMIT)) {
        exchange(took.next(), true);
        return;
      }
      if (more || !live()) {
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
      if (changed || (live() && !refused && session.chatUntold()))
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
