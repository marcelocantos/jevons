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
        "wss://stt-rt.soniox.com/transcribe-websocket", "relay_for_seconds", 60, "expires", "2026-12-25T00:05:00Z"));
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

  /** A silent chat in front stops telling the Mac that dictation is likely, until something happens. */
  @Test public void theLikelyNotesStopWhenNothingHappens() {
    long[] now = {1L};
    DirectVoice.Ahead ahead = new DirectVoice.Ahead(null, () -> now[0]);
    ahead.stir();
    now[0] += java.util.concurrent.TimeUnit.MILLISECONDS.toNanos(DirectVoice.Ahead.QUIET_AFTER_MS);
    assertTrue(ahead.stirring());
    now[0] += 1;
    assertFalse(ahead.stirring());
    ahead.stir();
    assertTrue(ahead.stirring());
  }

  @Test public void aHintCannotHoldTheDirectRouteOffForLongerThanAKeyLives() {
    long[] now = {1L};
    DirectVoice.Ahead ahead = new DirectVoice.Ahead(null, () -> now[0]);
    ahead.routeNext(Integer.MAX_VALUE);
    now[0] += java.util.concurrent.TimeUnit.SECONDS.toNanos(DirectVoice.Ahead.MAX_RELAY_FOR_SECONDS) + 1;
    assertFalse(ahead.useRelay());
  }

  /** A main thread by a made-up clock: what is posted runs late by however busy it is. */
  static final class Thread0 {
    long now = 1_000_000_000L, lateMs;
    private final List<Object[]> posted = new ArrayList<>();
    void post(Runnable task, long delay) {
      posted.add(new Object[] {now + (delay + (delay > 0 ? lateMs : 0)) * 1_000_000, task});
    }
    /** Runs what falls due in the next ms milliseconds, in order. */
    void pass(long ms) {
      long end = now + ms * 1_000_000;
      while (true) {
        Object[] next = null;
        for (Object[] p : posted)
          if ((long) p[0] <= end && (next == null || (long) p[0] < (long) next[0]))
            next = p;
        if (next == null)
          break;
        posted.remove(next);
        now = Math.max(now, (long) next[0]);
        ((Runnable) next[1]).run();
      }
      now = end;
    }
  }

  /** A direct link over a socket that keeps what it is given. */
  private DirectRecognition over(Thread0 main, List<Object> writes, java.util.function.Consumer<String> got) {
    DirectRecognition d = new DirectRecognition(null, null, "d", got, why -> fail(why), KeptRelay::new);
    d.start = map("type", "start");
    d.schedule = main::post;
    d.clock = () -> main.now;
    d.socket = (okhttp3.WebSocket) java.lang.reflect.Proxy.newProxyInstance(
        getClass().getClassLoader(), new Class<?>[] {okhttp3.WebSocket.class}, (proxy, method, args) -> {
          assertEquals("send", method.getName());
          writes.add(args[0]);
          return true;
        });
    return d;
  }

  @Test public void aDelayedOpenPacesTheBacklogAndLiveTailBeforeStop() {
    Thread0 main = new Thread0();
    List<Object> writes = new ArrayList<>();
    DirectRecognition d = over(main, writes, r -> {});
    for (int i = 1; i <= 40; i++)
      d.audio(frame(i));
    d.opened(d.socket, "start");
    assertEquals("one at once", 2, writes.size());
    main.pass(30 * DirectRecognition.QUICK_DELAY_MS);
    assertEquals("the past goes quickly, a short burst of it", 1 + 31, writes.size());
    d.audio(frame(41));
    d.stop();
    main.pass(5 * DirectRecognition.FRAME_DELAY_MS);
    assertEquals("then little faster than it was spoken", 1 + 36, writes.size());
    main.pass(10 * DirectRecognition.FRAME_DELAY_MS);
    for (int i = 1; i <= 41; i++)
      assertEquals(okio.ByteString.of(frame(i)), writes.get(i));
    assertEquals("", writes.get(42));
  }

  /**
   * The owner's words arrived later and later as they spoke: each frame went 90 ms after the last
   * had gone, and a main thread 42 ms late each time made that 132 ms for every 100 ms of sound
   * (the Fold, 2026-12-25: 9 s from the end of a 23 s dictation to its last words).
   */
  @Test public void aBusyMainThreadDoesNotPutTheAudioFurtherBehindTheVoice() {
    Thread0 main = new Thread0();
    main.lateMs = 42;
    List<Object> writes = new ArrayList<>();
    DirectRecognition d = over(main, writes, r -> {});
    for (int i = 0; i < 9; i++) // what was said while the link opened
      d.audio(frame(1));
    d.opened(d.socket, "start");
    for (int i = 0; i < 230; i++) {
      main.pass(100);
      d.audio(frame(1));
      if (i % 20 == 0)
        d.message("{\"tokens\":[]}");
    }
    int behind = 9 + 230 - (writes.size() - 1);
    assertTrue("behind by " + behind + " frames of 100 ms", behind <= 1);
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

  /**
   * A listen opened because the owner spoke as the pause ran out, who had then finished: the
   * provider listened to all of it and gave no word. That is its end, with nothing asked again
   * (2026-12-25: the relay was asked to hear the silence again, and the turn gave up on it).
   */
  @Test public void silenceInAListenTakenUpIsItsEnd() throws Exception {
    List<String> got = new ArrayList<>();
    Thread0 main = new Thread0();
    DirectRecognition d = over(main, new ArrayList<>(), got::add);
    d.start = map("type", "start", HostedSpeech.CARRIED, true);
    d.opened(d.socket, "{}");
    for (int i = 0; i < 20; i++)
      d.audio(new byte[HostedSpeech.FRAME_BYTES]);
    d.stop();
    main.pass(3000);
    d.message("{\"tokens\":[],\"total_audio_proc_ms\":2000,\"finished\":true}");
    Map<String, Object> end = obj(decode(got.get(got.size() - 1)));
    assertEquals("stopped", s(end, "reason"));
    assertEquals(true, end.get("complete"));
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
    assertEquals((DirectRecognition.MAX_WAITING + DirectRecognition.MAX_REPLAY) / 10, DirectRecognition.backlogSeconds(frames));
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
   * queue: here all that may wait, in order, then the live audio.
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
    assertEquals(DirectRecognition.MAX_WAITING / 10, num(relay.start.get("backlog"), 0), 0);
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
        "header", map("Authorization", "Bearer snx_temp_SECRET"), "body", "{}", "max_seconds", 300, "expires", "2026-12-25T00:05:00Z"));
    assertFalse(g.toString().contains("SECRET"));
    assertFalse(String.valueOf(g).contains("snx_temp"));
    assertThrows(DirectVoice.Problem.class, () -> new DirectVoice.Grant(map("provider", "soniox", "url", "http://example.com/", "header", map(), "expires", "2026-12-25T00:05:00Z")));
  }

  /** A key with no end was not made for this session: it is refused, and the relay is used. */
  @Test public void aGrantWithNoEndIsRefused() throws Exception {
    Map<String, Object> grant = map("provider", "soniox", "url", "wss://stt-rt.soniox.com/x", "header", map("Authorization", "Bearer a"));
    DirectVoice.Problem p = assertThrows(DirectVoice.Problem.class, () -> new DirectVoice.Grant(grant));
    assertEquals("the Mac gave an unusable voice link", p.getMessage());
    grant.put("expires", "2026-12-25T00:05:00Z");
    new DirectVoice.Grant(grant);
  }

  /** Only the recognition provider, over TLS on their usual port: the service cannot aim the microphone elsewhere. */
  @Test public void grantsNameOnlyTheProvider() throws Exception {
    assertTrue(DirectVoice.secure("wss://stt-rt.soniox.com/transcribe-websocket", false));
    // Spoken replies come through the Mac: Google's key has no short-lived form.
    assertFalse(DirectVoice.secure("https://texttospeech.googleapis.com/v1/text:synthesize", false));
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
    assertThrows(DirectVoice.Problem.class, () -> new DirectVoice.Grant(map("provider", "soniox", "url", "wss://stt-rt.soniox.com/x y", "header", map(), "expires", "2026-12-25T00:05:00Z")));
    DirectVoice.Grant split = new DirectVoice.Grant(map("provider", "soniox", "url", "wss://stt-rt.soniox.com/x", "header", map("Authorization", "Bearer a\nb"), "expires", "2026-12-25T00:05:00Z"));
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

  /** A lost resume window is no refusal of the credential, whatever code it comes with. */
  @Test
  public void aFailedResumeIsNeverAPermanentRefusal() {
    assertFalse(DirectRecognition.Soniox.permanentRefusal(401, "reconnect_failed"));
    assertTrue(DirectRecognition.Soniox.permanentRefusal(401, "unauthenticated"));
  }

  /** A temporary key refused is the keeper's to replace; without a keeper it ends as it did. */
  @Test public void aRefusedTemporaryKeyIsToldAsSuchOnlyToAKeeper() throws Exception {
    for (boolean kept : new boolean[] {true, false}) {
      Thread0 main = new Thread0();
      List<String> got = new ArrayList<>();
      DirectRecognition d = over(main, new ArrayList<>(), got::add);
      d.kept = kept;
      d.opened(d.socket, "start");
      d.message(json(map("error_code", 401, "error_type", "unauthenticated")));
      Map<String, Object> end = obj(decode(got.get(got.size() - 1)));
      assertEquals(kept ? "credential" : "unavailable", end.get("failure"));
      assertEquals("Soniox refused the dictation credential (401)", end.get("message"));
    }
  }

  /** A kept listen is told of a stopped stream's silence, and of its refusal, as ends. */
  @Test public void aKeptListenIsToldOfAStoppedStreamsEnd() throws Exception {
    Thread0 main = new Thread0();
    List<String> got = new ArrayList<>();
    DirectRecognition d = over(main, new ArrayList<>(), got::add);
    d.kept = true;
    d.opened(d.socket, "start");
    d.stop();
    d.stalled(d.socket);
    Map<String, Object> end = obj(decode(got.get(got.size() - 1)));
    assertEquals("end", end.get("type"));
    assertEquals("Soniox stopped answering", end.get("message"));
    assertNull(end.get("failure"));

    got.clear();
    DirectRecognition refused = over(main, new ArrayList<>(), got::add);
    refused.kept = true;
    refused.socket = new SonioxStream((request, listener) -> null, new okhttp3.Request.Builder()
        .url("https://stt-rt.soniox.com/transcribe-websocket").build(), new okhttp3.WebSocketListener() {},
        (task, ms) -> {}, on -> {});
    refused.message(json(map("error_code", 500, "error_type", "internal")));
    end = obj(decode(got.get(got.size() - 1)));
    assertEquals("error", end.get("reason"));
    assertNull(end.get("failure"));
  }
}
