// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static java.util.concurrent.TimeUnit.*;
import static org.junit.Assert.*;
import static org.mockito.Mockito.*;

import java.io.*;
import java.nio.file.*;
import java.security.SecureRandom;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.*;
import okhttp3.*;
import org.junit.*;
import org.junit.rules.TemporaryFolder;
import org.junit.runner.RunWith;
import org.junit.runners.BlockJUnit4ClassRunner;
import org.junit.runners.model.*;

/**
 * Paid, opt-in Android host test. Only Android's main looper and the microphone are replaced.
 * Real private Mac lab, DirectVoice grant/report, OkHttp, Soniox, capture frames and final event.
 * Faults cut or delay the actual stream. A scenario must prove the fault happened as well as
 * return every word in order once. JUnit owns every file and the lab can reach no real chat.
 */
@RunWith(SonioxOutageTest.IndependentClips.class)
public final class SonioxOutageTest {
  // Separate private services, pairing codes, credentials, clocks and sockets. Bound the
  // parallel work to three streams so the one long expiry recording overlaps short checks.
  public static final class IndependentClips extends BlockJUnit4ClassRunner {
    public IndependentClips(Class<?> type) throws InitializationError {
      super(type);
      if (Boolean.getBoolean("voiceOutages")) setScheduler(new RunnerScheduler() {
        private final ExecutorService clips = Executors.newFixedThreadPool(3);
        @Override public void schedule(Runnable test) { clips.execute(test); }
        @Override public void finished() {
          clips.shutdown();
          try {
            // A wall bound for the suite, including private service startup and
            // TTS on a shared host. Every stream has its own shorter deadline.
            assertTrue("an outage check hung", clips.awaitTermination(10, MINUTES));
          } catch (InterruptedException stopped) {
            Thread.currentThread().interrupt();
            throw new AssertionError(stopped);
          } finally {
            clips.shutdownNow();
          }
        }
      });
    }
  }
  @BeforeClass public static void paid() {
    Assume.assumeTrue(Boolean.getBoolean("voiceOutages"));
    assertEquals("keychain opt-in", "1", System.getenv("JEVONS_KEYCHAIN_TESTS"));
  }

  @Rule public TemporaryFolder scratch = new TemporaryFolder();
  private static final String SCRIPT = "Please check the weather in Melbourne tomorrow morning. " +
      "Then call the bank about the invoice on Friday.";
  private final ScheduledExecutorService timer = Executors.newSingleThreadScheduledExecutor();
  private final ExecutorService network = Executors.newFixedThreadPool(3);
  private final OkHttpClient http = new OkHttpClient.Builder().followRedirects(false).followSslRedirects(false).build();
  private final AtomicReference<WebSocket> wire = new AtomicReference<>();
  private final AtomicInteger sockets = new AtomicInteger(), resumed = new AtomicInteger(), breaks = new AtomicInteger();
  private final CompletableFuture<Map<String,Object>> result = new CompletableFuture<>();
  private final List<DirectRecognition> streams = new CopyOnWriteArrayList<>();
  /** What the provider refused with: the code and type only, never its words or any key. */
  private final List<String> refusals = new CopyOnWriteArrayList<>();
  private Process lab;
  private PadSession pad;
  private byte[] pcm;
  private String id;
  private final String[] heard = {""};

  private void run(String... command) throws Exception {
    Process p = new ProcessBuilder(command).redirectError(ProcessBuilder.Redirect.to(new File("/dev/null"))).start();
    try {
      assertTrue("speech synthesis timeout", p.waitFor(30, SECONDS));
      assertEquals("speech synthesis failed", 0, p.exitValue());
    } finally {
      if (p.isAlive()) p.destroyForcibly();
    }
  }

  private void set(String name, Object value) throws Exception {
    var field = PadSession.class.getDeclaredField(name);
    field.setAccessible(true);
    field.set(pad, value);
  }

  @Before public void prepare() throws Exception {
    var root = scratch.getRoot().toPath();
    var aiff = root.resolve("clip.aiff");
    var raw = root.resolve("clip.pcm");
    run("/usr/bin/say", "-o", aiff.toString(), "-v", "Karen", "-r", "170", SCRIPT);
    run("ffmpeg", "-v", "error", "-nostdin", "-i", aiff.toString(), "-ar", "16000", "-ac", "1",
        "-f", "s16le", raw.toString());
    byte[] clip = Files.readAllBytes(raw);
    pcm = Arrays.copyOf(clip, clip.length + HostedSpeech.STOP_TAIL_BYTES);
    assertTrue(clip.length > 0);
    lab = new ProcessBuilder("../../bin/jevons", "lab", "--home", scratch.newFolder().getAbsolutePath(),
        "--addr", "127.0.0.1:0", "--live-voice").redirectError(ProcessBuilder.Redirect.to(new File("/dev/null"))).start();
    StringBuilder code = new StringBuilder();
    SecureRandom random = new SecureRandom();
    for (int i = 0; i < 8; i++) code.append((char)('A' + random.nextInt(26)));
    lab.getOutputStream().write((code + "\n").getBytes(java.nio.charset.StandardCharsets.US_ASCII));
    lab.getOutputStream().flush();
    String ready = network.submit(() -> new BufferedReader(new InputStreamReader(lab.getInputStream())).readLine()).get(20, SECONDS);
    assertTrue("private live-voice lab unavailable", ready != null && ready.startsWith("READY "));
    int port = Integer.parseInt(ready.split(" ")[1].replaceFirst("^.*:", ""));
    assertTrue(port > 0 && port != 13741);
    String origin = "http://127.0.0.1:" + port;
    String access;
    try (Response r = http.newCall(new Request.Builder().url(origin + "/v1/pad/pair")
        .post(RequestBody.create(json(map("code", code.toString())), MediaType.get("application/json"))).build()).execute()) {
      assertEquals("private lab pairing", 200, r.code());
      access = s(obj(decode(r.body().string())), "token");
      assertFalse(access.isEmpty());
    }
    pad = mock(PadSession.class);
    when(pad.requestBuilder(anyString())).thenAnswer(call -> new Request.Builder()
        .url(origin + (String) call.getArgument(0)).header("X-Jevons-Pad-Token", access));
    set("network", network);
    set("http", http);
    id = UUID.randomUUID().toString();
  }

  @After public void cleanUp() throws Exception {
    timer.shutdownNow();
    network.shutdown();
    try {
      assertTrue("grant reports did not drain", network.awaitTermination(15, SECONDS));
    } finally {
      if (lab != null) {
        lab.destroy();
        if (!lab.waitFor(5, SECONDS)) lab.destroyForcibly().waitFor();
      }
      http.dispatcher().executorService().shutdownNow();
      http.connectionPool().evictAll();
    }
  }

  private static String words(String text) {
    return text.toLowerCase(Locale.ROOT).replaceAll("[^\\p{L}\\p{N}]+", " ").trim();
  }

  private void receive(String text) {
    try {
      var outcome = HostedSpeech.handle(obj(decode(text)), heard);
      if (outcome.ended()) result.complete(outcome.event());
    } catch (Exception invalid) {
      result.completeExceptionally(new AssertionError("unreadable speech event"));
    }
  }

  private enum Fault {
    CLEAN, DROP, LATENCY, THROTTLED, BLACKHOLE, LATE_FINAL, AFTER_EXPIRY, REFUSED, PARKED,
    SLOW_NETWORK, REPEATED, STALE, SESSION_LIMIT, SUFFIX, PAUSE, FOLD, RELAY, DELAYED_RELAY, OFFLINE, UNHEARD, LOST_FINAL;

    boolean relay() { return this == RELAY || this == DELAYED_RELAY; }
    boolean twoClips() { return this == SUFFIX || this == PAUSE; }
    boolean refuseResume() { return this == REFUSED || twoClips(); }
    boolean cut() { return this == DROP || this == OFFLINE || this == BLACKHOLE || this == AFTER_EXPIRY
        || refuseResume() || this == SESSION_LIMIT; }
  }
  @Test public void unheard() throws Exception { exercise(Fault.UNHEARD); }
  @Test public void lostFinal() throws Exception { exercise(Fault.LOST_FINAL); }
  @Test public void offline() throws Exception { exercise(Fault.OFFLINE); }
  @Test public void delayedRelay() throws Exception { exercise(Fault.DELAYED_RELAY); }
  @Test public void relay() throws Exception { exercise(Fault.RELAY); }
  @Test public void pause() throws Exception { exercise(Fault.PAUSE); }
  @Test public void suffix() throws Exception { exercise(Fault.SUFFIX); }
  @Test public void fold() throws Exception { exercise(Fault.FOLD); }
  @Test public void stale() throws Exception { exercise(Fault.STALE); }
  @Test public void sessionLimit() throws Exception { exercise(Fault.SESSION_LIMIT); }
  @Test public void slowNetwork() throws Exception { exercise(Fault.SLOW_NETWORK); }
  @Test public void repeated() throws Exception { exercise(Fault.REPEATED); }
  @Test public void refused() throws Exception { exercise(Fault.REFUSED); }
  @Test public void parked() throws Exception { exercise(Fault.PARKED); }
  @Test public void clean() throws Exception { exercise(Fault.CLEAN); }
  @Test public void drop() throws Exception { exercise(Fault.DROP); }
  @Test public void latency() throws Exception { exercise(Fault.LATENCY); }
  @Test public void throttled() throws Exception { exercise(Fault.THROTTLED); }
  @Test public void blackhole() throws Exception { exercise(Fault.BLACKHOLE); }
  @Test public void lateFinal() throws Exception { exercise(Fault.LATE_FINAL); }
  @Test public void afterExpiry() throws Exception { exercise(Fault.AFTER_EXPIRY); }

  private WebSocket dial(Request request, WebSocketListener sink, Fault fault) {
    int number = sockets.incrementAndGet();
    WebSocket socket = http.newWebSocket(request, new WebSocketListener() {
      @Override public void onOpen(WebSocket ws, Response response) {
        // The first resume dial never answers. The microphone and stop must both
        // survive the timeout, then the next socket has to finish the same stream.
        if (fault == Fault.OFFLINE && number == 2) return;
        if ((fault == Fault.LATENCY || fault == Fault.FOLD) && number == 1) {
          breaks.incrementAndGet();
          // The Fold took up to 5.5 s to open. Build enough real backlog for the
          // pacer to remain engaged once the first three seconds have gone quickly.
          timer.schedule(() -> sink.onOpen(ws, response), fault == Fault.FOLD ? 4 : 2, SECONDS);
        } else sink.onOpen(ws, response);
      }
      @Override public void onMessage(WebSocket ws, String text) {
        refusal(text);
        if (fault == Fault.SLOW_NETWORK && number == 1 && breaks.get() < 12) {
          // Throttle reads on OkHttp's single ordered listener, then drain the backlog.
          // Scheduling all the overdue callbacks for the same instant can reorder them.
          breaks.incrementAndGet();
          try {
            timer.schedule(() -> {}, SECONDS.toNanos(1) / 3, NANOSECONDS).get(5, SECONDS);
          } catch (Exception failure) {
            result.completeExceptionally(new AssertionError("downlink timer failed"));
            return;
          }
        }
        if (fault == Fault.SESSION_LIMIT && number == 1 && dropping) {
          // The provider's session-duration refusal, distinct from the opening window.
          sink.onMessage(ws, json(map("error_code", 403, "error_type", "temp_api_key_session_expired")));
          return;
        }
        if (fault == Fault.BLACKHOLE && number == 1 && dropping) return;
        if (fault.refuseResume() && number == 2) {
          // Lose the resume window. The next stream has to obtain a fresh single-use grant.
          sink.onMessage(ws, json(map("error_code", 400, "error_type", "reconnect_failed")));
          return;
        }
        if (fault == Fault.LOST_FINAL && number == 1 && finished(text)) {
          breaks.incrementAndGet();
          return;
        }
        if (fault == Fault.LATE_FINAL && finished(text)) {
          breaks.incrementAndGet();
          timer.schedule(() -> sink.onMessage(ws, text), 3, SECONDS);
        } else sink.onMessage(ws, text);
      }
      @Override public void onFailure(WebSocket ws, Throwable t, Response response) {
        if (response != null) refusals.add(response.code() + " upgrade");
        sink.onFailure(ws, t, response);
      }
      @Override public void onClosed(WebSocket ws, int code, String reason) {
        sink.onClosed(ws, code, reason);
      }
    });
    wire.set(socket);
    return socket;
  }

  private void refusal(String text) {
    try {
      var packet = obj(decode(text));
      if (packet.get("error_code") != null)
        refusals.add((int) num(packet.get("error_code"), 0) + " " + s(packet, "error_type"));
    } catch (Exception bad) {
      throw new AssertionError("malformed provider event");
    }
  }

  private static boolean finished(String text) {
    try {
      return yes(obj(decode(text)).get("finished"));
    } catch (Exception bad) {
      throw new AssertionError("malformed provider event");
    }
  }

  private volatile boolean dropping;
  private void exercise(Fault fault) throws Exception {
    // Let the single-use key's real 30 s opening window lapse, with the same stream still
    // running. A drop in the middle of the sentence must resume under that very grant.
    if (fault.twoClips()) {
      byte[] clip = pcm;
      pcm = Arrays.copyOf(clip, clip.length * 2 + (fault == Fault.PAUSE ? 5 : 1) * 2 * HostedSpeech.SAMPLE_RATE);
      System.arraycopy(clip, 0, pcm, pcm.length - clip.length, clip.length);
    }
    if (fault == Fault.AFTER_EXPIRY || fault == Fault.FOLD) {
      int prefix = (fault == Fault.FOLD ? 42 : 31) * 2 * HostedSpeech.SAMPLE_RATE;
      byte[] longClip = new byte[prefix + pcm.length];
      System.arraycopy(pcm, 0, longClip, prefix, pcm.length);
      pcm = longClip;
    }
    if (fault == Fault.STALE) {
      // Delay a real grant in transit past its opening window. The same authenticated
      // private lab supplies the next one. No key leaves the in-memory HTTP response.
      var ask = pad.requestBuilder(DirectVoice.CREDENTIAL_PATH).post(RequestBody.create(
          json(map("kind", "recognition", "session", id)), MediaType.get("application/json"))).build();
      byte[] grant;
      try (Response reply = DirectVoice.call(pad, ask, DirectVoice.GRANT_CALL_MS)) {
        assertEquals(200, reply.code());
        grant = PadSession.readCapped(reply.body(), DirectVoice.MAX_GRANT_BYTES);
      }
      timer.schedule(() -> {}, 31, SECONDS).get(40, SECONDS);
      var delayed = new AtomicReference<>(grant);
      set("http", http.newBuilder().addInterceptor(chain -> {
        Request req = chain.request();
        if (req.url().encodedPath().equals(DirectVoice.CREDENTIAL_PATH)) {
          byte[] body = delayed.getAndSet(null);
          if (body != null) {
            breaks.incrementAndGet();
            return new Response.Builder().request(req).protocol(Protocol.HTTP_1_1).code(200).message("OK")
                .body(ResponseBody.create(body, MediaType.get("application/json"))).build();
          }
        }
        return chain.proceed(req);
      }).build());
    }
    // Fail the first grant request. The real sqlpipe relay must carry microphone frames
    // to the private Mac. Either hold back microphone updates so they arrive in a batch
    // or break the words pipe mid-utterance and allow a direct grant.
    AtomicInteger grants = new AtomicInteger();
    AtomicInteger published = new AtomicInteger();
    if (fault.relay()) {
      set("http", http.newBuilder().addInterceptor(chain -> {
        String path = chain.request().url().encodedPath();
        if (path.equals(DirectVoice.CREDENTIAL_PATH) && grants.getAndIncrement() == 0)
          throw new IOException("grant route down");
        if (fault == Fault.DELAYED_RELAY && path.equals("/v1/pipe/mic")
            && published.get() > 0 && breaks.compareAndSet(0, 1)) {
          try {
            timer.schedule(() -> {}, 2, SECONDS).get(5, SECONDS);
          } catch (InterruptedException stopped) {
            Thread.currentThread().interrupt();
            throw new IOException("relay delay interrupted");
          } catch (ExecutionException | TimeoutException failed) {
            throw new IOException("relay delay failed");
          }
        }
        if (path.equals("/v1/pipe/words") && dropping && breaks.compareAndSet(0, 1))
          throw new IOException("relay disconnected");
        Response reply = chain.proceed(chain.request());
        if (path.equals("/v1/pipe/mic") && reply.isSuccessful()) published.incrementAndGet();
        return reply;
      }).build());
    }
    long started = System.nanoTime();
    if (fault == Fault.UNHEARD) {
      // No Mac for longer than the old limit, including when the owner
      // stops. Recover through the real service when it becomes reachable.
      set("http", http.newBuilder().addInterceptor(chain -> {
        if (System.nanoTime() - started < SECONDS.toNanos(21)) {
          breaks.incrementAndGet();
          throw new IOException("offline before first word");
        }
        return chain.proceed(chain.request());
      }).build());
    }
    var link = new MendedLink((receive, failed) -> {
      DirectRecognition direct = new DirectRecognition(pad, null, id, receive, why -> failed.run(),
          () -> {
            if (fault == Fault.UNHEARD || (fault.relay() && streams.size() == 1)) return new VoicePipes(pad, receive, failed);
            result.completeExceptionally(new AssertionError("unexpected relay fallback"));
            throw new IllegalStateException("expected the direct path");
          });
      direct.kept = true;
      streams.add(direct);
      direct.transport = (request, listener) -> dial(request, listener, fault);
      direct.checkDrop = fault == Fault.PARKED && streams.size() == 1;
      direct.resuming = down -> {
        if (!down) resumed.incrementAndGet();
        if (down && fault == Fault.PARKED) breaks.incrementAndGet();
      };
      if (fault == Fault.THROTTLED || fault == Fault.FOLD) direct.schedule = (task, ms) -> {
        long lag = 0;
        if (ms <= 100) {
          breaks.incrementAndGet();
          lag = 45; // the Fold's main looper was busy for longer than the 10 ms/frame headroom
        }
        timer.schedule(task, ms + lag, MILLISECONDS);
      };
      return direct;
    }, this::receive, () -> result.completeExceptionally(new AssertionError("link abandoned")), ignored -> {},
        (task, ms) -> timer.schedule(task, ms, MILLISECONDS), () -> NANOSECONDS.toMillis(System.nanoTime()));
    try (link) {
      link.start(HostedSpeech.startFields(null, null));
      int cut = pcm.length / 2;
      if (fault == Fault.AFTER_EXPIRY || fault.twoClips()) cut = pcm.length - 3 * 2 * HostedSpeech.SAMPLE_RATE;
      int halfway = cut;
      int[] at = {0};
      var source = new HostedSpeech.Replay(pcm, () -> true);
      List<byte[]> burst = new ArrayList<>();
      boolean bad = HostedSpeech.capture(source, () -> at[0] < pcm.length, frame -> {
        at[0] += frame.length;
        if (fault == Fault.FOLD) {
          // Deliver one Android recorder buffer (400 ms) at a time. The delayed looper
          // must catch up between bursts rather than fall 45 ms further behind per frame.
          burst.add(frame.clone());
          if (burst.size() == 4 || at[0] >= pcm.length) {
            burst.forEach(link::audio);
            burst.clear();
          }
        } else link.audio(frame);
        if (fault == Fault.REPEATED && ((breaks.get() == 0 && at[0] >= pcm.length / 3)
            || (breaks.get() == 1 && resumed.get() == 1 && at[0] >= 2 * pcm.length / 3))) {
          breaks.incrementAndGet();
          wire.get().cancel();
        }
        if (fault == Fault.RELAY && at[0] >= halfway) dropping = true;
        if (at[0] >= halfway && !dropping && fault.cut()) {
          dropping = true;
          breaks.incrementAndGet();
          if (fault != Fault.BLACKHOLE && fault != Fault.SESSION_LIMIT) wire.get().cancel();
        }
      });
      assertFalse("audio capture failed", bad);
      if (fault == Fault.FOLD)
        assertTrue("the phone still has over one second queued at stop",
            pcm.length / (2.0 * HostedSpeech.SAMPLE_RATE) - streams.get(0).seconds() < 1);
      link.stop();
      var event = result.get(fault == Fault.UNHEARD ? 60 : 40, SECONDS);
      link.ended();
      assertTrue("the provider did not confirm the end", yes(event.get("confirmed")));
      assertEquals(words(fault.twoClips() ? SCRIPT + " " + SCRIPT : SCRIPT), words(s(event, "text")));
      if (fault == Fault.PAUSE) assertTrue("the provider's final prefix was needlessly replayed",
          streams.get(1).seconds() < pcm.length / (2.0 * HostedSpeech.SAMPLE_RATE) - 3);
      if (fault == Fault.STALE) {
        // The expired temporary key: refused as unauthorised, and one new grant finishes.
        assertEquals("the expired key was not the one refusal", 1, refusals.size());
        assertTrue("an expired key is no longer refused as unauthorised: " + refusals, refusals.get(0).startsWith("401 "));
      }
      if (fault == Fault.FOLD) assertTrue("no sustained scheduling lag", breaks.get() > 100);
      if (fault != Fault.CLEAN) assertTrue("fault did not fire", breaks.get() > 0);
      if (fault == Fault.OFFLINE) assertEquals("the first reconnect must time out", 3, sockets.get());
      if (fault == Fault.REPEATED) assertEquals("both drops must resume", 2, resumed.get());
      if (fault == Fault.UNHEARD) {
        assertTrue("no new dial after the old limit", System.nanoTime() - started >= SECONDS.toNanos(21));
        assertTrue("no failure before replay", streams.size() > 1);
        assertEquals("only one stream reached Soniox", 1, sockets.get());
      } else if (fault == Fault.LOST_FINAL) {
        assertTrue("the missing final was never sought again", sockets.get() > 1);
      } else if (fault == Fault.DELAYED_RELAY) {
        assertTrue("the Mac did not receive voice frames", published.get() > 1);
        assertEquals("hosted", s(event, "engine"));
        assertEquals(1, grants.get());
        assertEquals(0, sockets.get());
        assertEquals(1, streams.size());
      } else if (fault == Fault.RELAY) {
        assertTrue("the Mac did not receive voice frames", published.get() > 1);
        assertEquals(2, grants.get());
        assertEquals(1, sockets.get());
        assertEquals(2, streams.size());
      } else if (fault.refuseResume() || fault == Fault.STALE || fault == Fault.SESSION_LIMIT) {
        assertEquals("a refusal did not lead to a fresh grant", 2, streams.size());
        assertEquals(fault.refuseResume() ? 3 : 2, sockets.get());
      } else {
        if (dropping || fault == Fault.PARKED) assertTrue("same stream did not resume", resumed.get() > 0);
        assertEquals("a new grant hid a failed resume", 1, streams.size());
      }
    } finally {
      double seconds = streams.stream().mapToDouble(DirectRecognition::seconds).sum();
      if (fault == Fault.DELAYED_RELAY) seconds += pcm.length / (2.0 * HostedSpeech.SAMPLE_RATE);
      if (streams.size() > 1)
        System.out.printf(Locale.ROOT, "replay=%.2fs%n", streams.get(1).seconds());
      if (fault == Fault.RELAY)
        System.out.printf(Locale.ROOT, "relay capture at cut=%.2fs%n",
            Math.ceil(pcm.length / (2.0 * HostedSpeech.FRAME_BYTES)) / 10);
      System.out.printf(Locale.ROOT, "%s audio=%.2fs wall=%.2fs sockets=%d resumed=%d links=%d faults=%d refusals=%s%n",
          fault, seconds, (System.nanoTime() - started) / 1e9, sockets.get(), resumed.get(), streams.size(), breaks.get(), refusals);
    }
  }
}
