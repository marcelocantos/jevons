// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;
import java.util.function.Consumer;

/** One hosted listen. Only the worker owns SQLite. Capture never blocks on the network. */
final class VoicePipes implements VoiceLink {
  private static final String DDL = """
      CREATE TABLE mic (pk INTEGER PRIMARY KEY, value TEXT NOT NULL);
      """;
  private static final int POLL_MS = 100, MAX_ROUNDS = 16;
  // Five seconds of its own, and the backlog it may be handed at once: all that a listen keeps
  // while its link is made again (MendedLink), and what a direct link kept to be heard again.
  private static final int QUEUE_SIZE = 5000 / POLL_MS + DirectRecognition.MAX_WAITING + DirectRecognition.MAX_REPLAY;
  private final BlockingQueue<byte[]> frames = new ArrayBlockingQueue<>(QUEUE_SIZE);
  private final String id = UUID.randomUUID().toString();
  private final PipeClient mic, words;
  private final Consumer<String> receive;
  private final Runnable failed;
  private volatile boolean closed, stopped, ended;
  private long lastWord;

  VoicePipes(PadSession session, Consumer<String> receive, Runnable failed) {
    mic = new PipeClient(session, "/v1/pipe/mic", HostedSpeech.STOP_GRACE_MILLIS);
    words = new PipeClient(session, "/v1/pipe/words", HostedSpeech.STOP_GRACE_MILLIS);
    this.receive = receive;
    this.failed = failed;
  }

  @Override public void start(Map<String, Object> start) {
    new Thread(() -> run(start), "voice-pipes").start();
  }

  @Override public synchronized void audio(byte[] frame) {
    if (!closed && !stopped && !frames.offer(frame.clone()))
      throw new IllegalStateException("voice connection fell behind");
  }

  @Override public synchronized void stop() { stopped = true; }
  @Override public void ended() { ended = true; }

  @Override public synchronized void close() {
    closed = true;
    frames.clear();
    words.cancel();
  }

  private static void append(long db, Map<String, Object> row) throws IOException {
    SqlReplica.exec(db, "INSERT INTO mic (value) VALUES (CAST(? AS TEXT))",
        new Object[]{json(row).getBytes(StandardCharsets.UTF_8)});
  }

  private void run(Map<String, Object> start) {
    long db = 0;
    boolean sentStop = false;
    try (SqlReplica transcript = new SqlReplica(":memory:", new String[]{"words"})) {
      if (closed) return;
      db = DeviceSync.open(":memory:", DDL);
      append(db, start);
      if (closed) return;
      DeviceSync.publish(db, mic, id, false);
      while (!closed) {
        long next = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(POLL_MS);
        boolean changed = false;
        if (!frames.isEmpty()) {
          SqlReplica.exec(db, "BEGIN IMMEDIATE", null);
          for (byte[] frame; !closed && (frame = frames.poll()) != null;) {
            append(db, map("type", "audio", "data", Base64.getEncoder().encodeToString(frame)));
            changed = true;
          }
          if (closed) {
            SqlReplica.exec(db, "ROLLBACK", null);
            break;
          }
          SqlReplica.exec(db, "COMMIT", null);
        }
        if (stopped && !sentStop && frames.isEmpty()) {
          append(db, map("type", "stop"));
          sentStop = true;
          changed = true;
        }
        if (changed) DeviceSync.publish(db, mic, id, true);
        if (!closed) poll(transcript);
        long wait = next - System.nanoTime();
        if (wait > 0 && !closed) TimeUnit.NANOSECONDS.sleep(wait);
      }
      if (!ended && !sentStop) {
        append(db, map("type", "cancel"));
        DeviceSync.publish(db, mic, id, true);
      }
    } catch (PipeClient.Refused problem) {
      if (closed) return;
      String why = DirectVoice.accessRefusal(problem.status);
      if (why == null) failed.run();
      else receive.accept(json(map("type", "end", "reason", "error", "complete", false,
          "failure", "unavailable", "message", why)));
    } catch (IOException | RuntimeException problem) {
      if (!closed) failed.run();
    } catch (InterruptedException interrupted) {
      Thread.currentThread().interrupt();
      if (!closed) failed.run();
    } finally {
      if (db != 0) SqlReplica.close(db);
      frames.clear();
    }
  }

  private void poll(SqlReplica transcript) throws IOException {
    byte[] batch = transcript.live() ? null : transcript.converge();
    for (int round = 0; !closed && round < MAX_ROUNDS; round++) {
      PipeClient.Reply response = words.exchange(batch, id);
      if (closed) return;
      if (!response.ok()) throw new PipeClient.Refused(response.status());
      SqlReplica.Received got = transcript.receive(response.body());
      batch = got.reply();
      if (batch == null && transcript.state() == SqlReplica.INIT)
        batch = transcript.converge();
      if (batch == null && !response.more()) break;
    }
    if (closed || !transcript.live()) return;
    for (Map<String, Object> row : transcript.query(
        "SELECT pk, value FROM words WHERE pk > ? ORDER BY pk", lastWord)) {
      if (closed) return;
      lastWord = ((Number)row.get("pk")).longValue();
      receive.accept(s(row, "value"));
    }
  }
}
