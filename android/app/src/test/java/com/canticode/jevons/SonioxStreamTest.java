// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import okhttp3.*;
import okio.ByteString;
import org.junit.Test;

/** Drive the shipping socket listener without clocks, a microphone, a grant or a network. */
public final class SonioxStreamTest {
  static final String URL = "wss://stt-rt.soniox.com/transcribe-websocket";
  private final Request request = new Request.Builder().url(URL).build();
  private final Response upgrade = new Response.Builder().request(request).protocol(Protocol.HTTP_1_1)
      .code(101).message("Switching Protocols").build();
  private final List<Object> writes = new ArrayList<>();
  private final List<String> received = new ArrayList<>();
  private final List<Boolean> changes = new ArrayList<>();
  private final ArrayDeque<Runnable> timers = new ArrayDeque<>();
  private int failed, dials;
  private Wire wire;
  private final class Wire implements WebSocket {
    boolean ended;
    @Override public Request request() { return request; }
    @Override public long queueSize() { return 0; }
    @Override public boolean send(String text) { writes.add(text); return true; }
    @Override public boolean send(ByteString bytes) { writes.add(bytes); return true; }
    @Override public boolean close(int code, String reason) { ended = true; return true; }
    @Override public void cancel() { ended = true; }
  }
  private final SonioxStream stream = new SonioxStream((r, sink) -> {
    dials++;
    return wire = new Wire();
  }, request, new WebSocketListener() {
    @Override public void onMessage(WebSocket ws, String text) { received.add(text); }
    @Override public void onFailure(WebSocket ws, Throwable t, Response r) { failed++; }
  }, (task, ms) -> { if (ms == 0) timers.addFirst(task); else timers.addLast(task); }, changes::add);

  private void open(String url) {
    stream.connect();
    stream.onOpen(wire, upgrade);
    stream.send("{}");
    assertTrue(writes.get(0).toString().contains("\"enable_reconnect\":true"));
    stream.onMessage(wire, json(map("type", "reconnect", "reconnect_url", url, "reconnect_token", "dummy")));
    writes.clear();
  }

  @Test public void reconnectResendsOnlyMissingAudioThenOneEndAndIgnoresLateCallbacks() throws Exception {
    open(URL + "?reconnect=true");
    stream.send(ByteString.encodeUtf8("A"));
    stream.send(ByteString.encodeUtf8("B"));
    stream.onMessage(wire, "{\"seq\":1}");
    Wire old = wire;
    stream.interrupt();
    stream.send(ByteString.encodeUtf8("C"));
    stream.send("");
    assertTrue(old.ended);
    assertEquals(2, writes.size());
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    assertEquals(1, ((Number)obj(decode((String)writes.get(2))).get("last_seq")).intValue());
    stream.onMessage(old, "{\"seq\":2}");
    stream.onFailure(old, new java.io.IOException(), null);
    stream.onMessage(wire, "{\"type\":\"reconnected\",\"last_request\":1,\"reconnect_token\":\"dummy2\"}");
    assertEquals(List.of(ByteString.encodeUtf8("B"), ByteString.encodeUtf8("C"), ""), writes.subList(3, writes.size()));
    stream.onMessage(wire, "{\"seq\":1}");
    stream.onMessage(wire, "{\"seq\":2}");
    assertEquals(List.of("{\"seq\":1}", "{\"seq\":2}"), received);
    assertEquals(List.of(true, false), changes);
    assertEquals(0, failed);
    stream.cancel();
    while (!timers.isEmpty()) timers.remove().run();
    assertEquals(2, dials);
  }

  @Test public void badResumeOriginCannotReceiveACredentialOrAudio() {
    open("wss://stt-rt.soniox.com.invalid/transcribe-websocket");
    assertEquals(1, failed);
    assertEquals(1, dials);
    assertFalse(stream.send("ignored"));
  }

  @Test public void heartbeatDetectsADeadSocketEvenAfterStopAndDoesNotRepeatTheEnd() {
    open(URL);
    stream.send(ByteString.encodeUtf8("A"));
    stream.send("");
    timers.remove().run(); // initial connect deadline
    timers.remove().run(); // ping
    timers.remove().run(); // no pong
    assertTrue(stream.resuming());
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    stream.onMessage(wire, "{\"type\":\"reconnected\",\"last_request\":2,\"reconnect_token\":\"dummy2\"}");
    assertEquals(1, Collections.frequency(writes, ""));
    assertEquals(List.of(true, false), changes);
  }

  @Test public void aConfirmedPrefixCannotBeRewoundByAStaleResume() {
    open(URL);
    stream.send(ByteString.encodeUtf8("A"));
    timers.remove().run();
    timers.remove().run();
    stream.onMessage(wire, "{\"type\":\"pong\",\"id\":1}");
    stream.interrupt();
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    stream.onMessage(wire, "{\"type\":\"reconnected\",\"last_request\":0,\"reconnect_token\":\"dummy2\"}");
    assertEquals(1, failed);
  }

  @Test public void aCloseBeforeTheFirstProviderPacketReleasesTheRecordingForAFreshGrant() {
    stream.connect();
    stream.onClosing(wire, 1001, "");
    stream.onClosed(wire, 1001, "");
    while (!timers.isEmpty()) timers.remove().run();
    assertEquals(1, failed);
    assertEquals(1, dials);
  }

  @Test public void aHealthyStreamWithoutAnOfferDoesNotReconnect() {
    stream.connect();
    stream.onOpen(wire, upgrade);
    stream.onMessage(wire, "{\"tokens\":[]}");
    while (!timers.isEmpty()) timers.remove().run();
    assertEquals(0, failed);
    assertEquals(1, received.size());
    assertTrue(stream.send(ByteString.encodeUtf8("still listening")));
    stream.interrupt();
    assertEquals(1, failed);
    assertEquals(1, dials);
  }

  @Test public void aRevokedCredentialDuringResumeReachesTheListen() {
    open(URL);
    stream.interrupt();
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    String refusal = json(map("error_code", 401, "error_type", "authentication_failed"));
    stream.onMessage(wire, refusal);
    assertEquals(List.of(refusal), received);
    assertEquals(0, failed);
    assertEquals(2, dials);
  }

  @Test public void cancelledDuringAnOutageDoesNotDialOrSendQueuedWords() {
    open(URL);
    stream.interrupt();
    assertTrue(stream.send(ByteString.encodeUtf8("pending")));
    stream.cancel();
    while (!timers.isEmpty()) timers.remove().run();
    assertEquals(1, dials);
    assertEquals(0, failed);
    assertTrue(writes.isEmpty());
  }

  @Test public void repeatedDisconnectsUseTheNewResumeTokenAndBoundFailedDials() throws Exception {
    open(URL);
    stream.interrupt();
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    stream.onMessage(wire, "{\"type\":\"reconnected\",\"last_request\":0,\"reconnect_token\":\"rotated-fixture\"}");
    stream.interrupt();
    timers.remove().run();
    stream.onOpen(wire, upgrade);
    assertTrue("a new resume must use the latest token",
        "rotated-fixture".equals(s(obj(decode((String)writes.get(1))), "reconnect_token")));
    while (!timers.isEmpty()) timers.remove().run();
    assertEquals(1, failed);
    assertEquals(4, dials);
  }
}
