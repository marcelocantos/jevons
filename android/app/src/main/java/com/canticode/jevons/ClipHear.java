// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import okhttp3.*;
import okio.ByteString;

/**
 * One near-miss, heard again: a few seconds of audio the ears already held, sent once to Soniox
 * with a credential the service issued for this call alone. The module asks (host.rehear) and is
 * told the words. The audio and the words are not written down; a lab build logs the words the
 * way it logs what the on-device recogniser wrote, and nothing else does.
 *
 * <p>The start message is the service's, and for this call it names nothing. A hint of the
 * wake word makes a near name come back as that word, which the host would then wake on. The
 * owner's topic does not go with a snippet of the room. A start message that names anything
 * (from a service that does not know what a near-miss is) is refused, and nothing is sent.
 */
final class ClipHear {
  /** Reserve the full credential timeout. Confirmation also checks age after main-thread delays. */
  static final long LIMIT_MS = NearMiss.LIFE_MS - DirectVoice.GRANT_CALL_MS;
  static final int CHUNK = 3_200;

  /** Whether a start message tells the recogniser nothing about what it may hear. */
  static boolean namesNothing(String start) {
    try {
      // The decoder is lenient: anything but an object is not a start message.
      return decode(start) instanceof Map<?, ?> m && !m.containsKey("context");
    } catch (Exception unreadable) {
      return false;
    }
  }
  private static final String TAG = "WakeEars";

  private ClipHear() {}

  /** The words Soniox wrote for pcm, or {error}. Never throws. pcm is 16 kHz 16-bit mono. */
  static Map<String, Object> transcribe(PadSession session, byte[] pcm) {
    if (pcm == null || pcm.length == 0)
      return map("error", "nothing was heard");
    String id = sessionId();
    DirectVoice.Grant grant;
    long asked = System.nanoTime();
    try {
      grant = DirectVoice.grant(session, map("kind", "recognition", "session", id, "wake", true));
    } catch (DirectVoice.Problem problem) {
      return map("error", problem.getMessage());
    }
    double seconds = pcm.length / (double) (WakeEars.SAMPLE_RATE * 2);
    try {
      if (grant.body == null || !namesNothing(grant.body))
        return map("error", "the Mac would name words to the speech service; nothing was sent");
      String text = ask(session, grant, pcm);
      long ms = (System.nanoTime() - asked) / 1_000_000L;
      HostLog.i("Jevons", "voice timing: wake rehear ms=" + ms + " bytes=" + pcm.length);
      if (BuildConfig.LAB)
        HostLog.d(TAG, "lab rehear text: " + text + " ms=" + ms);
      return map("text", text, "ms", (double) ms);
    } catch (Exception problem) {
      if (problem instanceof InterruptedException)
        Thread.currentThread().interrupt();
      if (BuildConfig.LAB)
        HostLog.d(TAG, "lab rehear failed");
      return map("error", "the speech service did not answer");
    } finally {
      report(session, grant.id, id, seconds);
    }
  }

  /** The grant's report, sent after the answer: a wake does not wait on it. */
  private static void report(PadSession session, String grantId, String id, double seconds) {
    try {
      session.network.execute(() -> DirectVoice.report(session, grantId, id, seconds, true));
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      // The app is closing: the seconds held stay charged for today.
    }
  }

  /**
   * The words a Soniox stream's messages add up to, for a test of the reading. Markers the
   * service uses to end a flush are not words.
   */
  static String readAll(String... messages) {
    DirectRecognition.Soniox reader = new DirectRecognition.Soniox();
    String text = "";
    for (String message : messages) {
      for (Map<String, Object> rec : reader.read(message, true, 0)) {
        if ("error".equals(s(rec, "reason")))
          return "";
        if ("text".equals(s(rec, "type")))
          text = s(rec, "final");
      }
    }
    return text.trim();
  }

  private static String sessionId() {
    String id = "wake-" + Long.toUnsignedString(System.nanoTime(), 36);
    return id.length() <= 64 ? id : id.substring(0, 64);
  }

  private static String ask(PadSession session, DirectVoice.Grant grant, byte[] pcm)
      throws IOException, InterruptedException, DirectVoice.Problem {
    OkHttpClient http = session.http.newBuilder()
                            .callTimeout(LIMIT_MS, TimeUnit.MILLISECONDS)
                            .readTimeout(LIMIT_MS, TimeUnit.MILLISECONDS)
                            .writeTimeout(LIMIT_MS, TimeUnit.MILLISECONDS)
                            .build();
    CountDownLatch done = new CountDownLatch(1);
    DirectRecognition.Soniox reader = new DirectRecognition.Soniox();
    StringBuilder text = new StringBuilder();
    AtomicReference<String> failed = new AtomicReference<>();
    WebSocket socket = http.newWebSocket(grant.request().build(), new WebSocketListener() {
      @Override
      public void onOpen(WebSocket ws, Response response) {
        if (!ws.send(grant.body)) {
          failed.compareAndSet(null, "closed");
          done.countDown();
          return;
        }
        for (int at = 0; at < pcm.length; at += CHUNK) {
          if (at > 0) {
            try {
              if (done.await(DirectRecognition.FRAME_DELAY_MS, TimeUnit.MILLISECONDS))
                return;
            } catch (InterruptedException interrupted) {
              Thread.currentThread().interrupt();
              failed.compareAndSet(null, "interrupted");
              done.countDown();
              return;
            }
          }
          int n = Math.min(CHUNK, pcm.length - at);
          if (!ws.send(ByteString.of(pcm, at, n))) {
            failed.compareAndSet(null, "closed");
            done.countDown();
            return;
          }
        }
        if (!ws.send("")) {
          failed.compareAndSet(null, "closed");
          done.countDown();
        }
      }
      @Override
      public void onMessage(WebSocket ws, String message) {
        if (DirectRecognition.Soniox.errorCode(message) != 0) {
          failed.compareAndSet(null, "refused");
          done.countDown();
          ws.cancel();
          return;
        }
        for (Map<String, Object> rec : reader.read(message, true, pcm.length)) {
          if ("text".equals(s(rec, "type")) && !s(rec, "final").isEmpty()) {
            text.setLength(0);
            text.append(s(rec, "final"));
          }
          if ("end".equals(s(rec, "type"))) {
            if ("error".equals(s(rec, "reason")))
              failed.compareAndSet(null, "ended");
            done.countDown();
          }
        }
      }
      @Override
      public void onFailure(WebSocket ws, Throwable t, Response response) {
        failed.compareAndSet(null, "unreachable");
        done.countDown();
      }
      @Override
      public void onClosed(WebSocket ws, int code, String reason) {
        done.countDown();
      }
    });
    boolean finished = false;
    try {
      finished = done.await(LIMIT_MS, TimeUnit.MILLISECONDS);
    } finally {
      // Timed out or interrupted: whatever is still queued is not sent.
      if (finished)
        socket.close(1000, "");
      else
        socket.cancel();
    }
    if (!finished || failed.get() != null)
      throw new IOException(finished ? failed.get() : "timeout");
    return text.toString().trim();
  }
}
