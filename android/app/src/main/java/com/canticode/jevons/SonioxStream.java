// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.util.*;
import java.util.function.BiConsumer;
import java.util.function.Consumer;
import okhttp3.*;
import okio.ByteString;

/**
 * One Soniox stream across several sockets. See docs.soniox.com/stt/rt/stream-reconnect.
 * The server numbers responses. It also counts our audio messages and the empty end frame,
 * but not pings. Keep exactly the suffix it has not confirmed. A resume uses the original
 * grant, even after its opening window, and does not charge the audio twice. If the stream
 * itself has gone, MendedLink still has the audio beyond the last final words.
 *
 * No URL, token, request or provider exception leaves this object. Never call the listen
 * while holding this lock: capture can be in send() with the listen's lock.
 */
final class SonioxStream extends WebSocketListener implements WebSocket {
  // One quarter of Soniox's default 20 s idle timeout, including the time to dial again.
  static final long PING_MS = 5000;
  private static final int RESUME_ATTEMPTS = 2;
  private final WebSocket.Factory factory;
  private final Request first;
  private final WebSocketListener listener;
  private final BiConsumer<Runnable, Long> schedule;
  private final Consumer<Boolean> mending;
  private final ArrayDeque<ByteString> pending = new ArrayDeque<>();
  private WebSocket wire;
  private Request resume;
  private String token;
  private long seq, accepted, sent, ping, pingThrough;
  private boolean outstanding, resuming, closed, opened, withoutResume;
  private int attempts;

  SonioxStream(WebSocket.Factory factory, Request request, WebSocketListener listener,
      BiConsumer<Runnable, Long> schedule, Consumer<Boolean> mending) {
    this.factory = factory;
    first = request;
    this.listener = listener;
    this.schedule = schedule;
    this.mending = mending;
  }

  synchronized void connect() {
    wire = factory.newWebSocket(first, this);
    deadline(wire);
  }

  // Also bound the initial TLS upgrade and the wait for the first response. A socket that
  // accepts a write is not evidence the recogniser is there.
  private void deadline(WebSocket ws) {
    schedule.accept(() -> {
      synchronized (this) {
        if (closed || wire != ws || (!resuming && opened)) return;
      }
      lost(ws, null);
    }, resuming ? PING_MS : 2 * PING_MS);
  }

  @Override public Request request() { return first; }
  @Override public synchronized long queueSize() { return wire == null ? 0 : wire.queueSize(); }

  @Override public synchronized boolean send(String text) {
    if (closed) return false;
    if (text.isEmpty()) return send(ByteString.EMPTY);
    try {
      Map<String, Object> config = obj(decode(text));
      config.put("enable_reconnect", true);
      return wire.send(json(config));
    } catch (Exception unusable) {
      return false;
    }
  }

  @Override public synchronized boolean send(ByteString data) {
    if (closed) return false;
    if (!withoutResume) {
      pending.addLast(data);
      sent++;
    }
    if (!resuming && !write(data)) {
      WebSocket current = wire;
      schedule.accept(() -> lost(current, null), 0L);
    }
    return true;
  }

  private boolean write(ByteString data) {
    return data.size() == 0 ? wire.send("") : wire.send(data);
  }

  @Override public synchronized void cancel() { close(1000, null); }

  @Override public synchronized boolean close(int code, String reason) {
    if (closed) return false;
    closed = true;
    pending.clear();
    token = null;
    resume = null;
    if (wire != null && !wire.close(code, reason)) wire.cancel();
    wire = null;
    return true;
  }

  @Override public void onOpen(WebSocket ws, Response response) {
    synchronized (this) {
      if (closed || ws != wire) return;
      if (resuming) {
        if (!ws.send(json(map("type", "reconnect", "reconnect_token", token, "last_seq", seq))))
          schedule.accept(() -> lost(ws, null), 0L);
        return;
      }
      opened = true;
    }
    listener.onOpen(this, response);
  }

  @Override public void onFailure(WebSocket ws, Throwable problem, Response response) {
    lost(ws, response);
  }

  @Override public void onClosing(WebSocket ws, int code, String reason) {
    lost(ws, null);
  }

  @Override public void onClosed(WebSocket ws, int code, String reason) {
    lost(ws, null);
  }

  synchronized boolean resuming() { return resuming; }

  /** Break only the current socket, leaving capture running. Also the parked voice check. */
  void interrupt() {
    WebSocket old;
    synchronized (this) { old = wire; }
    if (old != null) lost(old, null);
  }

  private void lost(WebSocket ws, Response response) {
    boolean firstDrop, exhausted;
    synchronized (this) {
      if (closed || ws != wire) return;
      wire = null;
      ws.cancel();
      firstDrop = !resuming;
      resuming = true;
      outstanding = false;
      exhausted = resume == null || ++attempts > RESUME_ATTEMPTS
          || (response != null && DirectRecognition.Soniox.unavailable(response.code()));
      if (exhausted) close(1000, null);
    }
    if (exhausted) {
      listener.onFailure(this, new IOException("speech link ended"), response);
    } else {
      if (firstDrop) mending.accept(true);
      schedule.accept(this::redial, firstDrop ? 0L : MendedLink.RETRY_MILLIS);
    }
  }

  private synchronized void redial() {
    if (closed || wire != null) return;
    wire = factory.newWebSocket(resume, this);
    deadline(wire);
  }

  private void ping(WebSocket ws) {
    synchronized (this) {
      if (closed || wire != ws || resuming) return;
      if (!outstanding && ws.send(json(map("type", "ping", "id", ++ping)))) {
        outstanding = true;
        pingThrough = sent;
        schedule.accept(() -> ping(ws), PING_MS);
        return;
      }
    }
    lost(ws, null);
  }

  private boolean through(long n) {
    if (n < accepted || n > sent) return false;
    while (accepted < n) {
      pending.removeFirst();
      accepted++;
    }
    return true;
  }

  @Override public void onMessage(WebSocket ws, String text) {
    boolean back = false;
    boolean refused = false;
    synchronized (this) {
      if (closed || ws != wire) return;
      try {
        Map<String, Object> packet = obj(decode(text));
        switch (s(packet, "type")) {
          case "reconnect":
            if (withoutResume) return;
            String url = s(packet, "reconnect_url");
            token = s(packet, "reconnect_token");
            // The original authorization header may ONLY go back to this same origin and path.
            if (resuming || resume != null || token.isEmpty() || !url.startsWith("wss://")
                || !DirectVoice.secure(url, false)) throw new IOException();
            Request next = first.newBuilder().url(url).build();
            if (next.url().port() != first.url().port() || !next.url().host().equals(first.url().host())
                || !next.url().encodedPath().equals(first.url().encodedPath())) throw new IOException();
            resume = next;
            schedule.accept(() -> ping(ws), PING_MS);
            return;
          case "pong":
            if (!resuming && outstanding && num(packet.get("id"), -1) == ping) {
              through(pingThrough);
              outstanding = false;
            }
            return;
          case "reconnected":
            if (!resuming || !through((long) num(packet.get("last_request"), -1))) throw new IOException();
            token = s(packet, "reconnect_token");
            if (token.isEmpty()) throw new IOException();
            for (ByteString frame : pending) {
              if (!write(frame)) {
                schedule.accept(() -> lost(ws, null), 0L);
                return;
              }
            }
            resuming = false;
            attempts = 0;
            schedule.accept(() -> ping(ws), PING_MS);
            back = true;
            break;
          default:
            if (resuming) {
              // The temporary stream can expire or refuse its resume.
              // A credential refusal applies to the listen itself.
              if (DirectRecognition.Soniox.permanentRefusal((int) num(packet.get("error_code"), 0),
                  s(packet, "error_type"))) break;
              throw new IOException();
            }
            if (resume == null) {
              // The provider answered without offering a resume. The
              // stream is healthy, but there's no suffix to retain for it.
              withoutResume = true;
              pending.clear();
            }
            if (packet.containsKey("seq")) {
              long n = (long) num(packet.get("seq"), -1);
              if (n <= seq) return;
              if (n != seq + 1) throw new IOException();
              seq = n;
            }
        }
      } catch (Exception malformed) {
        resume = null;
        refused = true;
      }
    }
    if (refused) lost(ws, null);
    else if (back) mending.accept(false);
    else listener.onMessage(this, text);
  }
}
