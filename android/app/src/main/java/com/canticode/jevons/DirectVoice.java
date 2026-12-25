// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.util.*;
import okhttp3.*;

/**
 * The direct voice link (owner, 2026-12-14): this device reaches the voice providers itself
 * with a credential the service issues for one session.
 *
 * <p>The credential is this class's alone. It is fetched over the authenticated HTTPS channel
 * (never sqlpipe), held in a {@link Grant} in memory for the one session it is for, and
 * dropped with it. It is never handed to Luau, written to a replica, preference, file or the
 * Keystore, logged, or put in an exception's message: {@link Grant#toString} names only the
 * provider, and a {@link Problem} carries only words the owner can act on.
 */
final class DirectVoice {
  private DirectVoice() {}

  /** The service's endpoint for a session's credential (internal/service/credential.go). */
  static final String CREDENTIAL_PATH = "/v1/voice/credential";
  /** The service's endpoint for this host's account of a recognition grant it used. */
  static final String DICTATION_PATH = "/v1/voice/dictation";
  /** The service's endpoint for a dictation's start message as of now (credential.go). */
  /**
   * The only provider addresses a grant may name, by scheme and host: a service that is not
   * what it should be still cannot send the microphone or a reply anywhere else.
   */
  static final Set<String> PROVIDERS = Set.of("wss://stt-rt.soniox.com", "https://texttospeech.googleapis.com");
  /** Each voice call's limit: a report, a credential, the start message as of now, a spoken reply. */
  static final long REPORT_CALL_MS = 2_500, GRANT_CALL_MS = 5_000, SPEECH_CALL_MS = 20_000;
  /** The most a credential answer or a provider's spoken reply may be. */
  static final long MAX_GRANT_BYTES = 64 << 10, MAX_SPEECH_BYTES = 4L << 20;

  /** What went wrong, in words the owner can act on. Never a credential or a provider body. */
  static final class Problem extends Exception {
    /** The service declined this session (a reply not to be read, a bad request): no relay. */
    final boolean declined;
    /**
     * The service expects the relay to carry this dictation (the device has its three live
     * keys): nothing went wrong, so the owner is told nothing. The words are for the log.
     */
    final boolean quiet;
    Problem(String words) {
      this(words, false, false);
    }
    Problem(String words, boolean declined) {
      this(words, declined, false);
    }
    Problem(String words, boolean declined, boolean quiet) {
      super(words);
      this.declined = declined;
      this.quiet = quiet;
    }
  }

  /** One session's credential and how to use it. */
  static final class Grant {
    /** The service's name for a recognition grant, for this host's reports on it. Not secret. */
    final String id;
    final String provider, url, body, mime, field;
    final Map<String, String> header;
    final int maxSeconds, relayForSeconds;
    /** The key was kept warm on the Mac ahead of the tap: for the timing log. */
    final boolean warm;
    Grant(Map<String, Object> m) throws Problem {
      relayForSeconds = (int) num(m.get("relay_for_seconds"), 0);
      warm = yes(m.get("warm"));
      id = s(m, "id");
      provider = s(m, "provider");
      url = s(m, "url");
      body = s(m, "body");
      mime = s(m, "mime");
      field = s(m, "field");
      maxSeconds = (int) num(m.get("max_seconds"), 0);
      header = new LinkedHashMap<>();
      for (Map.Entry<String, Object> e : obj(m.get("header")).entrySet())
        header.put(e.getKey(), String.valueOf(e.getValue()));
      if (provider.isEmpty() || !secure(url))
        throw new Problem("the Mac gave an unusable voice link");
    }
    /** The request to the provider; a Problem if OkHttp will not take the address or a header. */
    Request.Builder request() throws Problem {
      try {
        Request.Builder r = new Request.Builder().url(url);
        for (Map.Entry<String, String> e : header.entrySet())
          r.header(e.getKey(), e.getValue());
        return r;
      } catch (IllegalArgumentException unusable) {
        // OkHttp's message can quote a header's value: it goes no further.
        throw new Problem("the Mac gave an unusable voice link");
      }
    }
    /** Never the credential. */
    @Override public String toString() {
      return "Grant[" + provider + "]";
    }
  }

  /**
   * Whether a provider address may be used: one of {@link #PROVIDERS}, over TLS on its usual
   * port, with no user in it. A lab build also takes loopback, where its own fake provider runs.
   */
  static boolean secure(String url) {
    return secure(url, BuildConfig.LAB);
  }

  static boolean secure(String url, boolean lab) {
    java.net.URI u;
    try {
      u = new java.net.URI(url);
    } catch (java.net.URISyntaxException | NullPointerException unusable) {
      return false;
    }
    String scheme = u.getScheme(), host = u.getHost();
    if (scheme == null || host == null || u.getRawUserInfo() != null)
      return false;
    if (lab && host.equals("127.0.0.1") && (scheme.equals("http") || scheme.equals("ws")))
      return true;
    return u.getPort() == -1 && PROVIDERS.contains(scheme + "://" + host);
  }

  /**
   * When a report goes unanswered it is sent again after these waits: about a minute in all,
   * well inside the ten minutes the service still takes it (credential.go, reportGrace).
   */
  static final long[] REPORT_RETRY_MS = {15_000, 45_000};

  /**
   * Network thread: tells the service how a recognition grant was used: when it ended, with
   * the seconds of audio sent. The service holds the most the grant
   * allows until it hears, so a report that goes unanswered is sent again: the report is
   * idempotent and names the grant by its id alone. The first try is made here, on this thread.
   */
  static void report(PadSession session, String grantId, String dictation, double seconds, boolean ended) {
    report(session, grantId, dictation, seconds, ended, null);
  }

  /** The same; afterFirstTry runs once the first try has an answer, or has failed. */
  static void report(PadSession session, String grantId, String dictation, double seconds, boolean ended, Runnable afterFirstTry) {
    boolean answered;
    try {
      answered = sendReport(session, grantId, dictation, seconds, ended);
    } finally {
      if (afterFirstTry != null)
        afterFirstTry.run();
    }
    if (!answered)
      retry(session, grantId, dictation, seconds, ended, 0);
  }

  private static void report(PadSession session, String grantId, String dictation, double seconds, boolean ended, int tried) {
    if (sendReport(session, grantId, dictation, seconds, ended))
      return;
    retry(session, grantId, dictation, seconds, ended, tried);
  }

  private static void retry(PadSession session, String grantId, String dictation, double seconds, boolean ended, int tried) {
    if (tried >= REPORT_RETRY_MS.length) {
      HostLog.i("Jevons", "voice: dictation report not delivered; the seconds held for it stay charged for today");
      return;
    }
    session.main.postDelayed(() -> {
      try {
        session.network.execute(() -> report(session, grantId, dictation, seconds, ended, tried + 1));
      } catch (java.util.concurrent.RejectedExecutionException closing) {
        // The app is closing: the seconds held stay charged for today.
      }
    }, REPORT_RETRY_MS[tried]);
  }

  /** One try: true once the service has answered for good, false to try again. */
  static boolean sendReport(PadSession session, String grantId, String dictation, double seconds, boolean ended) {
    Request request;
    try {
      request = session.requestBuilder(DICTATION_PATH)
                    .post(RequestBody.create(json(map("grant", grantId, "session", dictation, "seconds", seconds, "ended", ended)),
                        MediaType.get("application/json")))
                    .build();
    } catch (RuntimeException notPaired) {
      return true;
    }
    try (Response response = call(session, request, REPORT_CALL_MS)) {
      int code = response.code();
      if (!retried(code) && !response.isSuccessful())
        HostLog.i("Jevons", "voice: dictation report refused (" + code + ")");
      return !retried(code);
    } catch (IOException problem) {
      return false;
    }
  }

  /**
   * Whether a report answered with code is sent again: the service was busy (429) or failing
   * (5xx). Any other answer is final; a network failure is always retried.
   */
  static boolean retried(int code) {
    return code == 429 || code >= 500;
  }

  /**
   * One call to the service or a provider, bounded by ms in all. The client's own limit (120 s)
   * is for the replica; every voice call is on a path someone waits on and has its own.
   */
  static Response call(PadSession session, Request request, long ms) throws IOException {
    Call call = session.http.newCall(request);
    call.timeout().timeout(ms, java.util.concurrent.TimeUnit.MILLISECONDS);
    return call.execute();
  }

  /** The service's client, which never follows a redirect (the pad token rides on it). */
  static Grant grant(PadSession session, Map<String, Object> ask) throws Problem {
    Request request;
    try {
      request = session.requestBuilder(CREDENTIAL_PATH)
                    .post(RequestBody.create(json(ask), MediaType.get("application/json")))
                    .build();
    } catch (RuntimeException problem) {
      throw new Problem("this device is not paired");
    }
    try (Response response = call(session, request, GRANT_CALL_MS)) {
      byte[] raw = PadSession.readCapped(response.body(), MAX_GRANT_BYTES);
      Map<String, Object> answer;
      try {
        answer = obj(decode(new String(raw, java.nio.charset.StandardCharsets.UTF_8)));
      } catch (Exception unreadable) {
        answer = map();
      }
      if (!response.isSuccessful()) {
        String why = s(answer, "problem");
        switch (response.code()) {
          case 401:
            throw new Problem("this device is no longer paired");
          case 403:
            throw new Problem("chat is off for this device");
          case 404:
            throw new Problem("the Mac does not offer a direct voice link yet");
          case 400:
          case 409:
          case 422:
            throw new Problem(why.isEmpty() ? "declined (" + response.code() + ")" : why, true);
          default:
            if (yes(answer.get("quiet")))
              throw new Problem(why, false, true);
            throw new Problem(why.isEmpty() ? "the Mac refused the voice link (" + response.code() + ")" : why);
        }
      }
      return new Grant(answer);
    } catch (IOException problem) {
      throw new Problem("the Mac could not be reached for the voice link");
    }
  }

  /**
   * A spoken reply fetched from the speech provider: {data (base64), mime}, ready for
   * {@link AudioHost#play}. what is the request Luau made: {thread, message, grant} or {sample, voice, grant}; grant is
   * Luau's name for this fetch, by which the Mac settles the grant's charge (the pad reports on it,
   * and a relayed retry names it).
   */
  static Map<String, Object> speech(PadSession session, Map<String, Object> what) throws Problem {
    long asked = System.nanoTime();
    Map<String, Object> ask = map("kind", "speech");
    for (String key : new String[] {"thread", "message", "voice", "grant"})
      if (!s(what, key).isEmpty())
        ask.put(key, s(what, key));
    if (yes(what.get("sample")))
      ask.put("sample", true);
    Grant grant = grant(session, ask);
    long granted = System.nanoTime();
    String name = grant.provider.isEmpty() ? "the speech service" : grant.provider;
    Request request = grant.request()
                          .post(RequestBody.create(grant.body, MediaType.get("application/json")))
                          .build();
    try (Response response = call(session, request, SPEECH_CALL_MS)) {
      if (!response.isSuccessful())
        throw new Problem(name + " declined the reply (" + response.code() + ")");
      byte[] raw = PadSession.readCapped(response.body(), MAX_SPEECH_BYTES);
      String data;
      try {
        data = s(obj(decode(new String(raw, java.nio.charset.StandardCharsets.UTF_8))), grant.field);
      } catch (Exception unreadable) {
        data = "";
      }
      if (data.isEmpty())
        throw new Problem(name + " returned no audio");
      HostLog.i("Jevons", "voice timing: speech direct credential_ms=" + ms(asked, granted)
          + " provider_ms=" + ms(granted, System.nanoTime()));
      return map("data", data, "mime", grant.mime.isEmpty() ? "audio/mpeg" : grant.mime);
    } catch (IOException problem) {
      throw new Problem(name + " could not be reached");
    }
  }

  static long ms(long from, long to) {
    return (to - from) / 1_000_000;
  }

  /**
   * Tells the service, while dictation is likely, that it is (the Overseer, 2026-12-14), so it
   * keeps a recognition key ready on the Mac for this device's next tap and the first words are
   * not held up by a key request to Soniox. Luau says when (host.prepare_listen); while it is
   * and the app is in the foreground, a note goes every {@link #EVERY_MS}, and again just after
   * a tap, so the next dictation finds a key too. When nothing has happened for
   * {@link #QUIET_AFTER_MS} (no change, tap, reply or return to the app) the notes stop until
   * something does: the next tap then asks for its own key. No key comes back: the key leaves the Mac only
   * as a tap's own credential, so nothing made ahead is ever on this device.
   */
  static final class Ahead {
    /** How often the note goes while dictation is likely: inside the service's 45 s. */
    static final long EVERY_MS = 20_000;
    /** How long after the last sign that dictation may follow the notes go on. */
    static final long QUIET_AFTER_MS = 120_000;

    private long stirred;
    private final PadSession session;
    private final Runnable note = this::note;
    private boolean wanted, paused, sending;
    /**
     * The longest the service can ask the pad to dictate through the relay: a key's whole life
     * (credential.go keyLife, 335 s) with room to spare. A hint is a waiting time, never a
     * sentence: whatever arrives, the direct route is back within this.
     */
    static final int MAX_RELAY_FOR_SECONDS = 600;

    private final java.util.function.LongSupplier clock;
    private long relayUntil;

    /**
     * The service holds a key's slot for a span on its clock; the pad counts the same span on a
     * clock that keeps running while it sleeps, so a pad that slept through the wait is not
     * held off the direct route after the service has freed the slot (System.nanoTime stops in
     * deep sleep). Nothing here is read from the wall clock, so setting it changes nothing.
     */
    synchronized void routeNext(int seconds) {
      if (seconds > 0)
        relayUntil = clock.getAsLong()
            + java.util.concurrent.TimeUnit.SECONDS.toNanos(Math.min(seconds, MAX_RELAY_FOR_SECONDS));
    }

    synchronized boolean useRelay() {
      return relayUntil != 0 && relayUntil - clock.getAsLong() > 0;
    }

    Ahead(PadSession session) {
      this(session, android.os.SystemClock::elapsedRealtimeNanos);
    }

    Ahead(PadSession session, java.util.function.LongSupplier clock) {
      this.session = session;
      this.clock = clock;
    }

    /** Main thread: whether dictation is likely now. */
    void want(boolean on) {
      synchronized (this) {
        wanted = on;
        stir();
      }
      session.main.removeCallbacks(note);
      if (on)
        note();
    }

    /** Main thread: the app left the foreground; no note goes until it is back. */
    void pause() {
      session.main.removeCallbacks(note);
      synchronized (this) {
        paused = true;
      }
    }

    /** Main thread: the app is in the foreground again. */
    void resume() {
      boolean on;
      synchronized (this) {
        paused = false;
        stir();
        on = wanted;
      }
      if (on)
        note();
    }

    /** Any thread: a tap took the warm key; another is asked for now. */
    void tapped() {
      synchronized (this) {
        stir();
      }
      session.main.post(() -> {
        session.main.removeCallbacks(note);
        note();
      });
    }

    /** Something happened after which dictation may well follow. */
    synchronized void stir() {
      stirred = clock.getAsLong();
    }

    /** Whether the last such sign is recent enough for the notes to go on. */
    synchronized boolean stirring() {
      return clock.getAsLong() - stirred <= java.util.concurrent.TimeUnit.MILLISECONDS.toNanos(QUIET_AFTER_MS);
    }

    private void note() {
      session.main.removeCallbacks(note);
      synchronized (this) {
        if (!wanted || paused || !session.active || !stirring())
          return;
        session.main.postDelayed(note, EVERY_MS);
        if (sending || useRelay())
          return;
        sending = true;
      }
      try {
        session.network.execute(() -> {
          try {
            likely(session);
          } finally {
            synchronized (Ahead.this) {
              sending = false;
            }
          }
        });
      } catch (java.util.concurrent.RejectedExecutionException closing) {
        synchronized (this) {
          sending = false;
        }
      }
    }
  }

  /** Network thread: the note that dictation is likely; the answer carries no key. */
  static void likely(PadSession session) {
    Request request;
    try {
      request = session.requestBuilder(CREDENTIAL_PATH)
                    .post(RequestBody.create(json(map("kind", "recognition")), MediaType.get("application/json")))
                    .build();
    } catch (RuntimeException notPaired) {
      return;
    }
    try (Response response = call(session, request, GRANT_CALL_MS)) {
      if (!response.isSuccessful())
        HostLog.i("Jevons", "voice: dictation likely, not noted (" + response.code() + ")");
    } catch (IOException unreachable) {
      HostLog.i("Jevons", "voice: dictation likely, not noted (the Mac could not be reached)");
    }
  }
}
