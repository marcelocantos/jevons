// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

public class DirectRecognitionTest {
  @Test public void relayHintSkipsTheNextGrantAndStaysQuiet() throws Exception {
    DirectVoice.Ahead ahead = new DirectVoice.Ahead(null);
    assertFalse(ahead.useRelay());
    DirectVoice.Grant g = new DirectVoice.Grant(map("provider", "soniox", "url",
        "wss://stt-rt.soniox.com/transcribe-websocket", "relay_for_seconds", 60));
    ahead.routeNext(g.relayForSeconds);
    assertTrue(ahead.useRelay());
    KeptRelay relay = new KeptRelay();
    DirectRecognition d = new DirectRecognition(null, ahead, "d", r -> {}, why -> fail(why), () -> relay);
    d.start = map("type", "start");
    d.audio(frame(1));
    d.connect();
    assertNull(d.problem());
    assertEquals(1, relay.frames.size());
    assertEquals(false, relay.start.get("retried"));
  }

  /**
   * The service's key lives as long on its clock as the pad's relay window does on the pad's:
   * the window ends at the same instant whatever the pad did meanwhile, so it is measured on
   * a clock that runs through sleep (elapsedRealtime), and a hint can never hold the pad off
   * the direct route for longer than the service would.
   */
  @Test public void theRelayWindowEndsWhenTheServicesSlotDoes() {
    long[] now = {5_000_000_000L};
    DirectVoice.Ahead ahead = new DirectVoice.Ahead(null, () -> now[0]);
    ahead.routeNext(0);
    assertFalse("no hint, no window", ahead.useRelay());
    ahead.routeNext(60);
    now[0] += 59_999_000_000L;
    assertTrue(ahead.useRelay());
    ahead.routeNext(0);
    assertTrue("a missing hint never ends a window early", ahead.useRelay());
    now[0] += 1_000_000L;
    assertFalse("the window is over when the slot is free", ahead.useRelay());
    ahead.routeNext(-5);
    assertFalse(ahead.useRelay());
  }

  @Test public void aHintCannotHoldTheDirectRouteOffForLongerThanAKeyLives() {
    long[] now = {1L};
    DirectVoice.Ahead ahead = new DirectVoice.Ahead(null, () -> now[0]);
    ahead.routeNext(Integer.MAX_VALUE);
    now[0] += java.util.concurrent.TimeUnit.SECONDS.toNanos(DirectVoice.Ahead.MAX_RELAY_FOR_SECONDS) + 1;
    assertFalse(ahead.useRelay());
  }

  @Test public void aDelayedOpenPacesTheBacklogAndLiveTailBeforeStop() {
    DirectRecognition d = new DirectRecognition(null, null, "d", r -> {}, why -> fail(why), KeptRelay::new);
    Queue<Runnable> ticks = new ArrayDeque<>();
    List<Object> writes = new ArrayList<>();
    d.schedule = (task, delay) -> {
      assertTrue(delay >= 90 && delay < 100);
      ticks.add(task);
    };
    d.socket = (okhttp3.WebSocket) java.lang.reflect.Proxy.newProxyInstance(
        getClass().getClassLoader(), new Class<?>[] {okhttp3.WebSocket.class}, (proxy, method, args) -> {
          assertEquals("send", method.getName());
          writes.add(args[0]);
          return true;
        });
    d.audio(frame(1));
    d.audio(frame(2));
    d.opened(d.socket, "start");
    d.audio(frame(3));
    d.stop();
    for (int i = 1; i <= 3; i++) {
      assertEquals(i + 1, writes.size());
      assertEquals(okio.ByteString.of(frame(i)), writes.get(i));
      assertEquals(1, ticks.size());
      ticks.remove().run();
    }
    assertEquals("", writes.get(4));
    assertTrue(ticks.isEmpty());
  }

  /** Soniox's responses read as the relay's records: words so far, the tail, doubts, the end. */
  @Test public void readsSonioxAsTheRelaysRecords() {
    DirectRecognition.Soniox r = new DirectRecognition.Soniox();
    List<Map<String, Object>> out = r.read(
        "{\"tokens\":[{\"text\":\"Hello\",\"is_final\":true,\"confidence\":0.98},{\"text\":\" Jev\",\"is_final\":false,\"confidence\":0.4},{\"text\":\"ons\",\"is_final\":false,\"confidence\":0.9}]}",
        false, 3200);
    assertEquals(1, out.size());
    assertEquals("text", s(out.get(0), "type"));
    assertEquals("Hello", s(out.get(0), "final"));
    assertEquals(" Jevons", s(out.get(0), "partial"));
    assertEquals(List.of("jevons"), out.get(0).get("doubts"));
    // A progress response (no tokens) says nothing.
    assertTrue(r.read("{\"tokens\":[]}", false, 6400).isEmpty());
    out = r.read("{\"tokens\":[{\"text\":\" Jevons.\",\"is_final\":true,\"confidence\":0.95},{\"text\":\"<fin>\",\"is_final\":true}],\"finished\":true}", true, 32000);
    Map<String, Object> end = out.get(out.size() - 1);
    assertEquals("end", s(end, "type"));
    assertEquals("stopped", s(end, "reason"));
    assertEquals(true, end.get("complete"));
    assertEquals(1.0, num(end.get("seconds"), 0), 1e-9);
    Map<String, Object> last = out.get(out.size() - 2);
    assertEquals("Hello Jevons.", s(last, "final") + s(last, "partial"));
    assertFalse(end.containsKey("doubts"));
  }

  @Test public void aFinishBeforeStopIsAFailure() {
    List<Map<String, Object>> out = new DirectRecognition.Soniox().read("{\"tokens\":[],\"finished\":true}", false, 0);
    assertEquals("error", s(out.get(0), "reason"));
  }

  /** Soniox's own message is kept out; the owner gets words, and the session limit by name. */
  @Test public void refusalsAreTheOwnersWords() {
    DirectRecognition.Soniox r = new DirectRecognition.Soniox();
    r.maxSeconds = 300;
    Map<String, Object> end = r.read("{\"error_code\":403,\"error_type\":\"temp_api_key_session_expired\",\"error_message\":\"secret detail\"}", false, 0).get(0);
    assertEquals("Dictation reached its 5-minute limit. Review the draft.", s(end, "message"));
    end = r.read("{\"error_code\":401,\"error_type\":\"unauthenticated\",\"error_message\":\"secret detail\"}", false, 0).get(0);
    assertFalse(json(end).contains("secret detail"));
  }

  /** A refusal before any words is told apart from an answer, so the relay can stand in with the audio. */
  @Test public void aRefusalIsToldApartFromAnAnswer() {
    assertEquals(400, DirectRecognition.Soniox.errorCode("{\"error_code\":400,\"error_type\":\"invalid_request\"}"));
    assertEquals(0, DirectRecognition.Soniox.errorCode("{\"tokens\":[{\"text\":\"Hi\",\"is_final\":true}]}"));
    assertEquals(0, DirectRecognition.Soniox.errorCode("not json"));
  }

  /** A report is sent again only when the service was busy or failing; any other answer is final. */
  /** The relay is told the seconds of audio it gets at once, rounded up, up to all the host keeps. */
  @Test public void theBacklogIsTheSecondsKept() {
    java.util.List<byte[]> frames = new java.util.ArrayList<>();
    assertEquals(0, DirectRecognition.backlogSeconds(frames));
    for (int i = 0; i < 10; i++)
      frames.add(new byte[3200]);
    assertEquals(1, DirectRecognition.backlogSeconds(frames));
    frames.add(new byte[3200]);
    assertEquals(2, DirectRecognition.backlogSeconds(frames));
    frames.clear();
    for (int i = 0; i < DirectRecognition.MAX_WAITING + DirectRecognition.MAX_REPLAY; i++)
      frames.add(new byte[3200]);
    assertEquals(25, DirectRecognition.backlogSeconds(frames));
  }

  /** A relay that keeps what it is given, and refuses audio past a limit like a bounded queue. */
  static final class KeptRelay implements VoiceLink {
    final List<byte[]> frames = new ArrayList<>();
    Map<String, Object> start;
    boolean closed;
    int limit = Integer.MAX_VALUE;
    @Override public void start(Map<String, Object> s) { start = s; }
    @Override public void audio(byte[] frame) {
      if (frames.size() >= limit)
        throw new IllegalStateException("voice connection fell behind");
      frames.add(frame);
    }
    @Override public void stop() {}
    @Override public void ended() {}
    @Override public void close() { closed = true; }
  }

  private static byte[] frame(int i) {
    byte[] f = new byte[3200];
    f[0] = (byte) i;
    f[1] = (byte) (i >> 8);
    return f;
  }

  /**
   * The relay takes the whole backlog a direct link hands over, far more than the old 50-frame
   * queue: here ten seconds that waited for a slow credential, in order, then the live audio.
   */
  @Test public void theRelayTakesTheWholeBacklog() {
    KeptRelay relay = new KeptRelay();
    List<String> failures = new ArrayList<>();
    DirectRecognition d = new DirectRecognition(null, null, "d1", r -> {}, failures::add, () -> relay);
    d.start = map("type", "start");
    for (int i = 0; i < DirectRecognition.MAX_WAITING; i++)
      d.audio(frame(i));
    d.toRelay("Soniox could not be reached");
    d.audio(frame(DirectRecognition.MAX_WAITING));
    assertEquals(List.of(), failures);
    assertEquals(DirectRecognition.MAX_WAITING + 1, relay.frames.size());
    for (int i = 0; i < relay.frames.size(); i++)
      assertEquals(i, (relay.frames.get(i)[0] & 0xff) | (relay.frames.get(i)[1] & 0xff) << 8);
    assertEquals(10, num(relay.start.get("backlog"), 0), 0);
    assertEquals("Soniox could not be reached", d.problem());
  }

  /** The relayed pipes queue everything a direct link can hand over, and five seconds more. */
  @Test public void theRelayedPipesHoldTheWholeBacklog() {
    VoicePipes pipes = new VoicePipes(null, r -> {}, () -> {});
    int most = DirectRecognition.MAX_WAITING + DirectRecognition.MAX_REPLAY + 50;
    for (int i = 0; i < most; i++)
      pipes.audio(frame(i));
    // Past that it is a fault, and says so: the listen's capture ends it with words.
    assertThrows(IllegalStateException.class, () -> pipes.audio(frame(0)));
    pipes.close();
  }

  /**
   * A hand-over that throws ends the listen with words, and nothing more is taken: it never
   * leaves the link relaying to nothing, dropping the owner's audio unseen.
   */
  @Test public void aFailedHandOverEndsTheListenWithWords() {
    KeptRelay relay = new KeptRelay();
    relay.limit = 50;
    List<String> failures = new ArrayList<>();
    DirectRecognition d = new DirectRecognition(null, null, "d1", r -> {}, failures::add, () -> relay);
    d.start = map("type", "start");
    for (int i = 0; i < 60; i++)
      d.audio(frame(i));
    d.toRelay("Soniox refused the dictation's start (400)");
    assertEquals(List.of(DirectRecognition.RELAY_FAILED), failures);
    assertTrue(relay.closed);
    // Later audio is dropped, not thrown at the capture, and no second failure is told.
    d.audio(frame(61));
    d.close();
    assertEquals(1, failures.size());
  }

  /**
   * When the service expects the relay to carry a dictation (the device has its three live keys),
   * the relay takes it with nothing shown to the owner; a real failure keeps its words.
   */
  @Test public void anExpectedRelayIsQuiet() {
    KeptRelay relay = new KeptRelay();
    DirectRecognition d = new DirectRecognition(null, null, "d1", r -> {}, why -> fail(why), () -> relay);
    d.start = map("type", "start");
    d.audio(frame(0));
    d.toRelay("this device has three direct dictations in the last five and a half minutes", true);
    assertNull(d.problem());
    assertEquals(1, relay.frames.size());
    DirectRecognition loud = new DirectRecognition(null, null, "d2", r -> {}, why -> fail(why), KeptRelay::new);
    loud.start = map("type", "start");
    loud.toRelay("Soniox could not be reached", false);
    assertEquals("Soniox could not be reached", loud.problem());
  }

  @Test public void onlyBusyOrFailingAnswersAreRetried() {
    for (int code : new int[] {429, 500, 502, 503, 504})
      assertTrue("retried " + code, DirectVoice.retried(code));
    for (int code : new int[] {200, 204, 400, 401, 403, 404, 409, 422})
      assertFalse("final " + code, DirectVoice.retried(code));
  }

  /** A grant never prints its credential: not in a log line, an exception or a crash report. */
  @Test public void aGrantNeverPrintsItsCredential() throws Exception {
    DirectVoice.Grant g = new DirectVoice.Grant(map("provider", "soniox", "url", "wss://stt-rt.soniox.com/transcribe-websocket",
        "header", map("Authorization", "Bearer snx_temp_SECRET"), "body", "{}", "max_seconds", 300));
    assertFalse(g.toString().contains("SECRET"));
    assertFalse(String.valueOf(g).contains("snx_temp"));
    assertThrows(DirectVoice.Problem.class, () -> new DirectVoice.Grant(map("provider", "soniox", "url", "http://example.com/", "header", map())));
  }

  /** Only the two providers, over TLS on their usual port: the service cannot aim the microphone elsewhere. */
  @Test public void grantsNameOnlyTheProviders() throws Exception {
    assertTrue(DirectVoice.secure("wss://stt-rt.soniox.com/transcribe-websocket", false));
    assertTrue(DirectVoice.secure("https://texttospeech.googleapis.com/v1/text:synthesize", false));
    // An empty port is the default one: still Soniox itself.
    assertTrue(DirectVoice.secure("wss://stt-rt.soniox.com:/x", false));
    for (String bad : new String[] {"wss://example.com/transcribe-websocket", "https://stt-rt.soniox.com/x",
             "wss://stt-rt.soniox.com:8443/x", "wss://user@stt-rt.soniox.com/x", "wss://stt-rt.soniox.com.example.com/x",
             "ws://stt-rt.soniox.com/x", "http://127.0.0.1:9/x", "wss://exa mple.com/", "%%", "", "wss:///x",
             // The confirming review's hostile forms (2026-12-14): userinfo, backslash, fragment and
             // query tricks, encoded and full-width dots, control characters, a trailing dot, long s.
             "wss://stt-rt.soniox.com\\@evil.example/x", "wss://evil.example#@stt-rt.soniox.com/x",
             "wss://evil.example/?@stt-rt.soniox.com", "wss://stt-rt.soniox.com:443@evil.example/",
             "wss://stt-rt.soniox.com%2eevil.example/", "wss://stt-rt%2Esoniox.com/x", "wss://stt-rt.soniox.com%00.evil.example/",
             "wss://stt-rt.soniox.com%40evil.example/", "wss://stt-rt.soniox.com\u3002evil.example/",
             "wss://stt-rt.soniox\u3002com/x", "wss://stt-rt.soniox.com\t.evil.example/", "wss://stt-rt.soniox.com\n.evil.example/",
             "wss://stt-rt.soniox.com /x", "wss://stt-rt.soniox.com.:443/x", "wss://stt-rt.soniox.com./x",
             "wss://\u017Ftt-rt.soniox.com/x", "wss://texttospeech.googleapis.com/x",
             "ws://127.0.0.1.evil.example/x", "ws://127.1/x", "wss:stt-rt.soniox.com", "wss:///stt-rt.soniox.com",
             "wss://[::ffff:127.0.0.1]/x", "//stt-rt.soniox.com/x"})
      assertFalse(bad, DirectVoice.secure(bad, false));
    assertTrue(DirectVoice.secure("ws://127.0.0.1:9/x", true));
    assertFalse(DirectVoice.secure("ws://127.0.0.2:9/x", true));
    // An address the service sends malformed is a Problem the host falls back from, not a crash.
    assertThrows(DirectVoice.Problem.class, () -> new DirectVoice.Grant(map("provider", "soniox", "url", "wss://stt-rt.soniox.com/x y", "header", map())));
    DirectVoice.Grant split = new DirectVoice.Grant(map("provider", "soniox", "url", "wss://stt-rt.soniox.com/x", "header", map("Authorization", "Bearer a\nb")));
    DirectVoice.Problem p = assertThrows(DirectVoice.Problem.class, split::request);
    assertFalse(p.getMessage().contains("Bearer"));
  }

  @Test public void doubtsMatchTheService() {
    List<Words.Token> t = List.of(new Words.Token("Don", 0.9, true), new Words.Token("’t", 0.5, true),
        new Words.Token(" go,", 0.99, true), new Words.Token(" maybe", 0.0, false));
    assertEquals(List.of("don't"), Words.doubts(t));
  }

  /** The host's records reach the module with the link, the session and, at the end, the seconds. */
  @Test public void eventsSayWhichWayTheWordsCame() {
    String[] heard = {""};
    HostedSpeech.Outcome o = HostedSpeech.handle(map("type", "text", "final", "Hi", "partial", "", "engine", "direct", "session", "d1"), heard);
    assertEquals("direct", o.event().get("engine"));
    o = HostedSpeech.handle(map("type", "end", "reason", "stopped", "complete", true, "engine", "direct", "session", "d1", "seconds", 2.5), heard);
    assertTrue(o.ended());
    assertEquals("d1", o.event().get("session"));
    assertEquals(2.5, num(o.event().get("seconds"), 0), 1e-9);
    o = HostedSpeech.handle(map("type", "text", "final", "Hi", "partial", ""), heard);
    assertEquals("hosted", o.event().get("engine"));
  }
}
