// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.IOException;
import okhttp3.*;

/**
 * One exchange with the daemon over sqlpipe (the pad's database, or a listen's): a batch of
 * messages out, the daemon's batch back. Blocking; call it off the main thread.
 */
final class PipeClient {
  /** The replica's session header, and the daemon's "ask again, more is queued". */
  static final String SESSION_HEADER = "X-Jevons-Replica", MORE_HEADER = "X-Jevons-Pipe-More";
  /** The most one response may be: the daemon bounds responses to a few megabytes. */
  static final long MAX_RESPONSE_BYTES = 96L << 20;
  /** Where the pad's database syncs, and the header that names the tables its sender writes. */
  static final String SYNC = "/v1/pipe/sync", TABLES_HEADER = "X-Jevons-Tables";
  static final MediaType BINARY = MediaType.get("application/octet-stream");

  /** status: the HTTP status (0: unreachable); more: the daemon holds more for this session;
   * tables: the tables the daemon writes, when it named them. */
  record Reply(int status, byte[] body, boolean more, String error, String tables) {
    Reply(int status, String error) {
      this(status, new byte[0], false, error, null);
    }
    boolean ok() {
      return status == 200;
    }
    /** The daemon has no such session (expired, fell behind, restarted): reset and converge. */
    boolean gone() {
      return status == 410;
    }
  }

  static final class Refused extends IOException {
    final int status;
    Refused(int status) {
      super("pipe HTTP " + status);
      this.status = status;
    }
  }

  final PadSession session;
  final String path;
  private final long timeoutMs;
  private volatile Call current;
  private volatile boolean closed;

  void cancel() {
    closed = true;
    Call pending = current;
    if (pending != null) pending.cancel();
  }

  PipeClient(PadSession session, String path) {
    this(session, path, 0);
  }

  PipeClient(PadSession session, String path, long timeoutMs) {
    this.timeoutMs = timeoutMs;
    this.session = session;
    this.path = path;
  }

  boolean legacy;
  Reply exchange(byte[] batch, String replicaSession) {
    return exchange(batch, replicaSession, "", null);
  }

  /** wait: "active" or "background" to hold the answer until there is news. tables: the pad's own,
   * when this is about them. */
  Reply exchange(byte[] batch, String replicaSession, String wait, String tables) {
    try {
      Request.Builder builder = session.requestBuilder(path);
      if (tables != null) builder.header(TABLES_HEADER, tables);
      if (!wait.isEmpty()) builder.header("X-Jevons-Wait", wait);
      Request request = builder
                            .header(SESSION_HEADER, replicaSession)
                            .post(RequestBody.create(batch == null ? new byte[0] : batch, BINARY))
                            .build();
      Call call = (wait.isEmpty() ? session.http : session.heldHttp).newCall(request);
      if (timeoutMs > 0)
        call.timeout().timeout(timeoutMs, java.util.concurrent.TimeUnit.MILLISECONDS);
      current = call;
      if (closed) call.cancel();
      if (!closed) PowerMeter.sent(batch);
      try (Response response = call.execute()) {
        if (!response.isSuccessful()) {
          String text = response.body() == null ? "" : response.body().string();
          return new Reply(response.code(), text.trim());
        }
        legacy = !wait.isEmpty() && response.header("X-Jevons-Wait") == null;
        byte[] body = PadSession.readCapped(response.body(), MAX_RESPONSE_BYTES);
        return new Reply(200, body, "1".equals(response.header(MORE_HEADER)), "", response.header(TABLES_HEADER));
      }
    } catch (IOException | RuntimeException problem) {
      return new Reply(0, String.valueOf(problem.getMessage()));
    } finally {
      current = null;
    }
  }
}
