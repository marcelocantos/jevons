// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.function.Consumer;
import java.util.function.LongSupplier;
import java.util.function.Supplier;
import okhttp3.*;
import okio.ByteString;

/**
 * One hosted listen over the direct link: the microphone goes from this device to the
 * recognition provider (Soniox's real-time WebSocket), with a credential the service issued
 * for this dictation alone (DirectVoice).
 *
 * <p>It speaks the same records to {@link HostedSpeech} as the relayed {@link VoicePipes}
 * ({type = text, final, partial, doubts} and {type = end, reason, complete, ...}), so the
 * listen itself does not care which way the audio went. Each record it makes also says
 * engine = "direct", the dictation's session id, and, at the end, how many seconds of audio
 * went, which the pad reports so the service can count the day's allowance.
 *
 * <p>Audio captured before the provider's stream is open waits here. If the link cannot be
 * made (no credential, the provider unreachable or refusing it) before the stream opens, the
 * waiting audio and the rest go through the relay instead, nothing lost, and {@link #problem}
 * says why, for the owner to see. A short recording stays available for one relay retry even after
 * provisional words arrive.
 *
 * <p>The start message tells the recogniser the owner's context; the service makes it at the
 * tap, with the credential. The credential is the key the service kept warm on the Mac for this
 * device when dictation was likely (DirectVoice.Ahead), or one made for the tap. When the device
 * has its three live keys the service says to use the relay, quietly: the owner is shown nothing.
 */
final class DirectRecognition implements VoiceLink {
  /**
   * Audio held while the link opens or catches up: all a listen's keeper may give it
   * (MendedLink). A link that has gone quiet is found by {@link #STALLED_MS}, not by this.
   */
  static final int MAX_WAITING = MendedLink.MAX_KEPT_BYTES / HostedSpeech.FRAME_BYTES;
  /** Audio kept for the relay for one retry: fifteen seconds. */
  static final int MAX_REPLAY = 150;
  /** The longest the relay waits for the service to answer the grant's ending report. */
  static final long PRE_RELAY_REPORT_MS = 2_500;

  // One clock for all listens. A delayed UI frame must never delay the pacer, the
  // heartbeat or the deadline that notices a dead connection. Callbacks into the
  // pad still go through HostedSpeech.step on the main thread.
  private static final java.util.concurrent.ScheduledExecutorService TIMER =
      java.util.concurrent.Executors.newSingleThreadScheduledExecutor(task -> {
        Thread clock = new Thread(task, "voice-clock");
        clock.setDaemon(true);
        return clock;
      });

  private final PadSession session;
  /** Told when a tap took the key kept warm, so another is asked for; null in tests. */
  private final DirectVoice.Ahead ahead;
  private final String dictation;
  private final Consumer<String> receive;
  private final Consumer<String> failed;
  private final Supplier<VoiceLink> relayLink;
  private final List<byte[]> waiting = new ArrayList<>();
  private final Soniox reader = new Soniox();
  /** The listen's start fields; package-private so a test can hand a link over without a session. */
  Map<String, Object> start;
  WebSocket socket;
  // A parked check cuts one live connection, never the microphone or the network.
  static final long CHECK_DROP_MS = 2500;
  boolean checkDrop, cut;
  WebSocket.Factory transport;
  Consumer<Boolean> resuming = on -> {};
  java.util.function.BiConsumer<Runnable, Long> schedule;
  private VoiceLink relay;
  private String problem;
  private boolean open, stopped, sentStop, closed, done;
  /** The grant in use; whether its end has been reported. */
  private String grantId = "";
  private boolean reported;
  /** The relay is about to stand in: nothing more goes to the provider. */
  private boolean relaying;
  /**
   * The listen keeps the audio itself and makes another link (MendedLink): a stream that ends
   * after it opened is told to it, and it sends again only what the final words do not cover. The
   * relay here would be sent everything again, at the speed it was spoken.
   */
  boolean kept;
  /** Complete audio sent so far, or null past MAX_REPLAY. */
  private List<byte[]> sent = new ArrayList<>();
  private long bytes;
  private final long asked = System.nanoTime();
  private long opened;

  /**
   * receive gets each record as JSON; failed gets the owner's words for a failure after the
   * stream opened; relayLink makes the relayed pipes if the direct link cannot be made.
   */
  DirectRecognition(PadSession session, DirectVoice.Ahead ahead, String dictation,
      Consumer<String> receive, Consumer<String> failed, Supplier<VoiceLink> relayLink) {
    this.session = session;
    transport = session == null ? null : session.http;
    schedule = (task, delay) -> TIMER.schedule(HostedSpeech.guarded(task,
        problem -> lost("The voice connection stopped")), delay, java.util.concurrent.TimeUnit.MILLISECONDS);
    this.ahead = ahead;
    this.dictation = dictation;
    this.receive = receive;
    this.failed = failed;
    this.relayLink = relayLink;
  }

  String session() {
    return dictation;
  }

  /** The seconds of audio sent to the provider so far. */
  synchronized double seconds() {
    return bytes / (double) (2 * HostedSpeech.SAMPLE_RATE);
  }

  /** Why the direct link was not used, when the relay stood in; null otherwise. */
  synchronized String problem() {
    return problem;
  }

  /** Whether the key this dictation used was kept warm on the Mac; null until it has one. */
  private Boolean warm;

  synchronized Boolean warm() {
    return warm;
  }

  @Override public synchronized void start(Map<String, Object> startFields) {
    start = startFields;
    try {
      session.network.execute(this::connect);
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      failed.accept(CLOSING);
    }
  }

  /** The owner's words when the app's network has shut down under a dictation. */
  static final String CLOSING = "The app was closing, so the dictation stopped";
  /** The owner's words when the relay could not take a dictation over. */
  static final String RELAY_FAILED = "The voice relay could not take over the dictation";

  void connect() {
    if (ahead != null && ahead.useRelay()) {
      toRelay("scheduled relay", true);
      return;
    }
    DirectVoice.Grant grant;
    try {
      grant = DirectVoice.grant(session, map("kind", "recognition", "session", dictation));
    } catch (DirectVoice.Problem p) {
      if (p.unavailable || p.declined) unavailable(p.getMessage());
      else toRelay(p.getMessage(), p.quiet);
      return;
    }
    if (ahead != null)
      ahead.routeNext(grant.relayForSeconds);
    long granted = System.nanoTime();
    HostLog.i("Jevons", "voice timing: dictation direct credential_ms=" + DirectVoice.ms(asked, granted)
        + " ahead=" + (grant.warm ? 1 : 0));
    // The key kept warm went to this dictation: the next one is asked for now.
    if (grant.warm && ahead != null)
      ahead.tapped();
    synchronized (this) {
      warm = grant.warm;
      // From here the service hears how this grant ended, whichever way that is.
      grantId = grant.id;
      if (closed) {
        // Closed while the grant was on its way: nothing was sent.
        reportEnd();
        return;
      }
    }
    Request request;
    try {
      request = grant.request().build();
    } catch (DirectVoice.Problem p) {
      toRelay(p.getMessage());
      return;
    }
    synchronized (this) {
      if (closed)
        return; // close() reported it
      reader.maxSeconds = grant.maxSeconds;
      // The start message was made by the service at the tap: the owner's context as of now.
      String body = grant.body;
      WebSocketListener events = new WebSocketListener() {
        @Override public void onOpen(WebSocket ws, Response response) {
          opened(ws, body);
        }
        @Override public void onMessage(WebSocket ws, String text) {
          message(text);
        }
        @Override public void onClosed(WebSocket ws, int code, String reason) {
          ended(ws, "Soniox closed the dictation");
        }
        @Override public void onFailure(WebSocket ws, Throwable t, Response response) {
          int code = response == null ? 0 : response.code();
          if (Soniox.unavailable(code)) {
            synchronized (DirectRecognition.this) {
              if (ws != socket) return;
            }
            // A temporary key the provider will not take is a new grant's to fix: the keeper
            // makes one, once. A revoked key is refused by the Mac when it is asked for.
            end(code == 401 && kept ? "credential" : "unavailable", reader.refusal(code, ""));
          } else {
            ended(ws, code == 0 ? "Soniox could not be reached" : "Soniox refused the dictation (" + code + ")");
          }
        }
      };
      if (request.url().isHttps()) {
        SonioxStream stream = new SonioxStream(transport, request, events, schedule, resuming);
        socket = stream;
        stream.connect();
      } else {
        // The lab's loopback provider does not speak Soniox reconnect.
        socket = transport.newWebSocket(request, events);
      }
    }
  }

  /**
   * The provider's socket ended. While the complete recording is still available, the
   * relay takes over with the audio so far. After, the listen ends with why. Decided under the
   * lock; the relay, which reports to the service first, is started after leaving it, so a slow
   * service never holds up the microphone, a stop or a close.
   */
  private void ended(WebSocket ws, String why) {
    boolean relay;
    synchronized (this) {
      if (ws != socket)
        return;
      relay = !open || sent != null && !kept;
      if (!open)
        socket = null;
    }
    if (relay)
      toRelay(why);
    else
      lost(why);
  }

  synchronized void opened(WebSocket ws, String startMessage) {
    if (closed || ws != socket)
      return;
    open = true;
    opened = System.nanoTime();
    HostLog.i("Jevons", "voice timing: dictation direct open_ms=" + DirectVoice.ms(asked, opened));
    if (!ws.send(startMessage)) {
      writeFailed();
      return;
    }
    if (checkDrop && ws instanceof SonioxStream stream) {
      schedule.accept(() -> {
        synchronized (this) {
          if (closed || done || relaying || ws != socket || stopped || stream.resuming()) return;
          cut = true;
        }
        stream.interrupt();
      }, CHECK_DROP_MS);
    }
    answered = clock.getAsLong();
    schedule.accept(() -> watch(ws), WATCH_MS);
    pump();
  }

  /**
   * How long the provider may say nothing while it is owed an answer (it reports its progress
   * through silence too) before its link is taken for dead: a phone that changes networks may
   * be told nothing of the connection it had.
   */
  static final long STALLED_MS = 6000;
  private static final long WATCH_MS = 1000;
  LongSupplier clock = System::nanoTime;
  /** When the provider last said anything, and how much it had been sent by then. */
  private long answered, answeredBytes;
  private boolean probed;

  private void watch(WebSocket ws) {
    SonioxStream probe = null;
    synchronized (this) {
      if (closed || done || relaying || ws != socket)
        return;
      boolean owed = sentStop || bytes - answeredBytes >= STALLED_MS / 2 * 2 * HostedSpeech.SAMPLE_RATE / 1000;
      if (!owed || clock.getAsLong() - answered < STALLED_MS * 1_000_000
          || (ws instanceof SonioxStream stream && stream.resuming())) {
        schedule.accept(() -> watch(ws), WATCH_MS);
        return;
      }
      if (!probed && ws instanceof SonioxStream stream) {
        probe = stream;
        probed = true;
        answered = clock.getAsLong();
        schedule.accept(() -> watch(ws), WATCH_MS);
      }
    }
    if (probe != null) {
      probe.interrupt();
      return;
    }
    try {
      session.network.execute(() -> stalled(ws));
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      failed.accept(CLOSING);
    }
  }

  /**
   * The provider says nothing more. A listen whose keeper owns the audio is told of a stopped
   * one as an end without a confirmation, not as a lost connection: the keeper asks once more,
   * and no oftener.
   */
  void stalled(WebSocket ws) {
    boolean ended;
    synchronized (this) {
      if (ws != socket) return;
      ended = kept && stopped && open;
    }
    if (ended) end("", "Soniox stopped answering");
    else ended(ws, "Soniox stopped answering");
  }

  // Match the relay: 100 ms PCM frames, with a small margin to catch up.
  static final long FRAME_DELAY_MS = 90;
  /**
   * How late a frame may go and the next still keep its time. The time between frames is counted
   * from when each was due, not from when it went: counted from when it went, every delay of
   * the main thread was added to all the audio after it, and a Fold sent 100 ms of sound every
   * 132 ms, so the words of a 23 s dictation ended 9 s after the voice (2026-12-25).
   */
  static final long LATE_MS = 500;
  private boolean pacing;
  /** When the next frame is due; 0 before the first. */
  private long due;

  private synchronized void pump() {
    if (!open || closed || done || relaying || pacing)
      return;
    while (!waiting.isEmpty()) {
      long now = clock.getAsLong();
      if (due == 0)
        due = now;
      if (due > now) {
        pacing = true;
        schedule.accept(() -> {
          synchronized (this) {
            pacing = false;
            pump();
          }
        }, (due - now + 999_999) / 1_000_000);
        return;
      }
      send(waiting.remove(0));
      due = Math.max(due, now - LATE_MS * 1_000_000) + frameDelay(!waiting.isEmpty(), paced++) * 1_000_000;
    }
    if (stopped)
      sendStop();
  }

  /**
   * What a listen heard while its link opened is already past: the time the link took, and in
   * hands-free the second before the voice. It goes at five times the speed it was spoken, at
   * most QUICK_FRAMES of it, so the first words are not late (Soniox takes brief bursts and
   * catches up: docs.soniox.com/stt/rt/error-handling). The relay does the same (voice.go).
   */
  static final int QUICK_FRAMES = 30;
  static final long QUICK_DELAY_MS = 20;
  private int paced;

  static long frameDelay(boolean behind, int frame) {
    return behind && frame < QUICK_FRAMES ? QUICK_DELAY_MS : FRAME_DELAY_MS;
  }

  private boolean waited() {
    return start != null && yes(start.get(WaitingLink.WAITED));
  }

  private void send(byte[] frame) {
    bytes += frame.length;
    if (sent != null) {
      if (sent.size() < MAX_REPLAY)
        sent.add(frame.clone());
      else
        sent = null;
    }
    if (!socket.send(ByteString.of(frame)))
      writeFailed();
  }

  private void writeFailed() {
    WebSocket ws = socket;
    try {
      session.network.execute(() -> ended(ws, "Soniox stopped taking audio"));
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      failed.accept(CLOSING);
    }
  }

  private void sendStop() {
    if (sentStop)
      return;
    sentStop = true;
    // An empty text frame ends Soniox's stream; it then finishes what it heard.
    if (!socket.send(""))
      writeFailed();
  }

  /**
   * Before the provider answered: everything goes the relayed way, the audio already sent (if
   * the stream had opened) and the waiting audio first. The grant's use is reported first, the
   * seconds sent to the provider and no more, so the relay does not find the day's allowance
   * held by a stream that is over (credential.go). If the hand-over itself fails (the relay
   * refuses the backlog, the app is closing), the listen ends with words: once relaying is set
   * nothing else would end it, and the audio would go nowhere unseen.
   */
  void toRelay(String why) {
    toRelay(why, false);
  }

  /** quiet: the service expected the relay to carry it; the owner is told nothing. */
  void toRelay(String why, boolean quiet) {
    String id;
    double secs;
    synchronized (this) {
      if (closed || done || relay != null || relaying)
        return;
      relaying = true;
      if (!quiet)
        problem = why;
      HostLog.i("Jevons", "voice: direct dictation link not made (" + why + "); relayed through the Mac"
          + (quiet ? " quietly" : ""));
      if (sent != null && !sent.isEmpty())
        waiting.addAll(0, sent);
      sent = null;
      if (socket != null)
        socket.cancel();
      socket = null;
      id = reported ? "" : grantId;
      secs = seconds();
      reported = true;
    }
    if (session == null) {
      startRelay(); // Socket-free fixtures have no network executor.
      return;
    }
    // The status report may release reserved budget. Its HTTP call and the
    // relay's open never hold the shared voice clock or a socket callback.
    try {
      if (id.isEmpty()) {
        session.network.execute(this::startRelay);
      } else {
        session.network.execute(() -> DirectVoice.report(session, id, dictation, secs, true, this::startRelay));
        schedule.accept(() -> {
          try {
            session.network.execute(this::startRelay);
          } catch (java.util.concurrent.RejectedExecutionException closing) {
            relayFailed(null, CLOSING, closing);
          }
        }, PRE_RELAY_REPORT_MS);
      }
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      relayFailed(null, CLOSING, closing);
    }
  }

  private boolean relayOpening;

  private void startRelay() {
    synchronized (this) {
      if (closed || done || relay != null || relayOpening) return;
      relayOpening = true;
    }
    VoiceLink r = null;
    try {
      Map<String, Object> relayStart;
      synchronized (this) {
        if (closed)
          return;
        // The audio that waited goes at once behind the start: the relay is told how much, so
        // it does not take it for audio arriving too quickly (voice.go).
        relayStart = new java.util.HashMap<>(start);
        relayStart.put("backlog", backlogSeconds(waiting));
        relayStart.put("retried", bytes > 0 || yes(start.get("retried")));
        HostLog.i("Jevons", "voice: the relay takes the dictation with " + waiting.size() + " frames kept");
      }
      r = relayLink.get();
      r.start(relayStart);
      synchronized (this) {
        if (closed) {
          r.close();
          return;
        }
        // In order: what waited, then (relay set) what comes after.
        for (byte[] frame : waiting)
          r.audio(frame);
        waiting.clear();
        relay = r;
        if (stopped)
          r.stop();
      }
    } catch (RuntimeException problem) {
      relayFailed(r, RELAY_FAILED, problem);
    }
  }

  /**
   * The relay could not take the dictation: nothing carries it now, so it ends, with words for
   * the owner. What waited is dropped, and audio that comes after is not taken.
   */
  private void relayFailed(VoiceLink r, String why, RuntimeException problem) {
    HostLog.e("Jevons", "voice: the relay could not take the dictation (" + why + ")", problem);
    synchronized (this) {
      if (closed)
        return;
      stopped = true;
      waiting.clear();
      relay = null;
    }
    if (r != null)
      r.close();
    failed.accept(why);
  }

  /** The seconds of audio in frames, rounded up: what a relay is told it gets at once. */
  static int backlogSeconds(List<byte[]> frames) {
    long bytes = 0;
    for (byte[] frame : frames)
      bytes += frame.length;
    long perSecond = 2L * HostedSpeech.SAMPLE_RATE;
    return (int) ((bytes + perSecond - 1) / perSecond);
  }

  @Override public synchronized void audio(byte[] frame) {
    if (closed || stopped || done)
      return;
    if (relay != null) {
      relay.audio(frame);
      return;
    }
    if (waiting.size() >= MAX_WAITING + MAX_REPLAY)
      throw new IllegalStateException("voice connection fell behind");
    waiting.add(frame.clone());
    pump();
  }

  @Override public synchronized void stop() {
    if (stopped)
      return;
    stopped = true;
    if (relay != null)
      relay.stop();
    else
      pump();
  }

  @Override public synchronized boolean mending() {
    return socket instanceof SonioxStream stream ? stream.resuming() : relay != null && relay.mending();
  }

  @Override public synchronized void ended() {
    done = true;
    if (relay != null)
      relay.ended();
  }

  @Override public synchronized void close() {
    if (closed)
      return;
    closed = true;
    reportEnd();
    // No audio outlives the dictation.
    waiting.clear();
    sent = null;
    if (relay != null)
      relay.close();
    if (socket != null)
      socket.cancel();
    socket = null;
  }

  /**
   * However the dictation ends (the owner stopped, it failed, the app left the foreground, a new
   * listen replaced it), the service hears once how much audio went, so it can give back what
   * its hold did not use. The caller holds this.
   */
  private void reportEnd() {
    if (reported || grantId.isEmpty())
      return;
    reported = true;
    String id = grantId;
    double secs = seconds();
    try {
      session.network.execute(() -> DirectVoice.report(session, id, dictation, secs, true));
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      // The app is closing: the service keeps the whole hold.
    }
  }

  void message(String text) {
    List<Map<String, Object>> out;
    String refused = null;
    synchronized (this) {
      if (closed || done || relay != null || relaying)
        return;
      answered = clock.getAsLong();
      answeredBytes = bytes;
      probed = false;
      reader.waited = waited();
      reader.progress = kept;
      out = reader.read(text, sentStop, bytes);
      for (Map<String, Object> record : out) {
        if ("end".equals(s(record, "type"))) {
          if ("unavailable".equals(s(record, "failure"))) {
            if (kept && Soniox.errorCode(text) == 401) record.put("failure", "credential");
            done = true;
            break;
          }
          if (kept && socket instanceof SonioxStream && "error".equals(s(record, "reason"))) {
            // A provider refusal or an expired session needs a new grant: the keeper is told of
            // the end, keeps the audio and decides how often to ask again.
            done = true;
            break;
          }
          if (sent != null && ("error".equals(s(record, "reason")) ||
              (!kept && bytes > 0 && reader.finalText.length() == 0 && !silence())))
            refused = "Soniox did not finish the dictation";
          else
            done = true;
        }
      }
    }
    if (refused != null) {
      String why = refused;
      try {
        session.network.execute(() -> toRelay(why));
      } catch (java.util.concurrent.RejectedExecutionException closing) {
        failed.accept(CLOSING);
      }
      return;
    }
    for (Map<String, Object> record : out) {
      record.put("engine", "direct");
      record.put("session", dictation);
      if ("end".equals(s(record, "type"))) {
        synchronized (this) {
          if (socket instanceof SonioxStream stream) stream.close(1000, null);
        }
        HostLog.i("Jevons", "voice timing: dictation direct end reason=" + s(record, "reason"));
      }
      receive.accept(json(record));
    }
  }

  /**
   * Whether a listen that takes up where the last one stopped (HostedSpeech.CARRIED) heard only
   * silence: the provider says it listened to all of it, and never gave a word. That is the
   * owner having finished, and an answer. Asking the relay to hear the same silence again took
   * longer than the turn waits, and the owner was told words were missing when none were
   * (2026-12-25, in the car).
   */
  private boolean silence() {
    return start != null && yes(start.get(HostedSpeech.CARRIED)) && !reader.spoke
        && reader.heardSeconds >= seconds() - 1;
  }

  private void unavailable(String why) {
    end("unavailable", why);
  }

  /** The link's own end, told as a record; failure names what kind, or is empty. */
  private void end(String failure, String why) {
    String record;
    synchronized (this) {
      if (closed || done || relay != null || relaying) return;
      done = true;
      Map<String, Object> m = map("type", "end", "reason", "error", "complete", false,
          "message", why, "engine", "direct", "session", dictation, "seconds", seconds());
      if (!failure.isEmpty()) m.put("failure", failure);
      record = json(m);
    }
    receive.accept(record);
  }

  private void lost(String why) {
    synchronized (this) {
      if (closed || done || relay != null || relaying)
        return;
      done = true;
    }
    failed.accept(why);
  }

  /**
   * Soniox's responses as the relay's records (internal/voice/soniox.go reads them the same
   * way): the words made final so far, the provisional tail, the doubted words, and the end.
   */
  static final class Soniox {
    private final StringBuilder finalText = new StringBuilder();
    private final List<Words.Token> finalTokens = new ArrayList<>();
    /** The final tokens with their times and speakers (VoicePitch), and how many a record carried. */
    private final List<Object> finalTimed = new ArrayList<>();
    private int told;
    private boolean timed;
    int maxSeconds;
    /** Whether any word was ever heard, final or not, and how much of the audio was listened to. */
    boolean spoke;
    double heardSeconds;
    /** The listen waited for a voice: it is told how much has been heard while there are no words. */
    boolean waited, progress;

    /** The error a Soniox response carries; 0 for none or an unreadable one. */
    static int errorCode(String text) {
      try {
        return (int) num(obj(decode(text)).get("error_code"), 0);
      } catch (Exception unreadable) {
        return 0;
      }
    }

    List<Map<String, Object>> read(String text, boolean stopping, long bytesSent) {
      List<Map<String, Object>> out = new ArrayList<>();
      Map<String, Object> r;
      try {
        r = obj(decode(text));
      } catch (Exception unreadable) {
        out.add(end("error", false, "Soniox sent something unreadable", bytesSent));
        return out;
      }
      int code = (int) num(r.get("error_code"), 0);
      if (code != 0) {
        String type = s(r, "error_type");
        Map<String, Object> end = end("error", false, refusal(code, type), bytesSent);
        if (permanentRefusal(code, type)) end.put("failure", "unavailable");
        out.add(end);
        return out;
      }
      if (r.get("total_audio_proc_ms") instanceof Number heard)
        heardSeconds = Math.max(heardSeconds, heard.doubleValue() / 1000);
      List<Object> tokens = list(r.get("tokens"));
      StringBuilder partial = new StringBuilder();
      List<Words.Token> partialTokens = new ArrayList<>();
      List<Object> partialTimed = new ArrayList<>();
      for (Object o : tokens) {
        Map<String, Object> t = obj(o);
        String piece = s(t, "text");
        if (piece.equals("<fin>") || piece.equals("<end>"))
          continue;
        spoke = spoke || !piece.isBlank();
        Object c = t.get("confidence");
        Words.Token token = new Words.Token(piece, c instanceof Number ? ((Number) c).doubleValue() : 0, c instanceof Number);
        // Where it was said and by which voice, as the relay's records carry it (voice.TimedTokens).
        Map<String, Object> at = map("t", piece);
        if (t.get("start_ms") instanceof Number && t.get("end_ms") instanceof Number) {
          at.put("s", t.get("start_ms"));
          at.put("e", t.get("end_ms"));
          timed = true;
        }
        if (!s(t, "speaker").isEmpty())
          at.put("k", s(t, "speaker"));
        if (yes(t.get("is_final"))) {
          finalText.append(piece);
          finalTokens.add(token);
          finalTimed.add(at);
        } else {
          partial.append(piece);
          partialTokens.add(token);
          partialTimed.add(at);
        }
      }
      if (!tokens.isEmpty()) {
        List<Words.Token> all = new ArrayList<>(finalTokens);
        all.addAll(partialTokens);
        Map<String, Object> words = map("type", "text", "final", finalText.toString(), "partial", partial.toString());
        if (heardSeconds > 0) words.put("heard_ms", Math.round(heardSeconds * 1000));
        // How much of the audio the final words cover (the relay says the same): a link that
        // takes over is sent only what follows (MendedLink).
        if (r.get("final_audio_proc_ms") instanceof Number covered && covered.doubleValue() > 0)
          words.put("final_ms", Math.round(covered.doubleValue()));
        List<Object> doubts = new ArrayList<>(Words.doubts(all));
        if (!doubts.isEmpty())
          words.put("doubts", doubts);
        if (timed || progress) {
          words.put("tokens_from", told);
          words.put("tokens_final", new ArrayList<>(finalTimed.subList(told, finalTimed.size())));
          words.put("tokens_partial", partialTimed);
          told = finalTimed.size();
        }
        out.add(words);
      } else if ((progress || (waited && finalText.length() == 0)) && r.get("total_audio_proc_ms") instanceof Number heard) {
        // Listened to, and no words so far: a hands-free wait goes on after a noise (WaitingLink).
        out.add(map("type", "heard", "seconds", heard.doubleValue() / 1000));
      }
      if (yes(r.get("finished"))) {
        if (stopping) {
          Map<String, Object> words = map("type", "text", "final", finalText.toString(), "partial", "");
          if (timed || progress) words.put("tokens_from", told);
          out.add(words);
          out.add(end("stopped", true, "", bytesSent));
        } else {
          out.add(end("error", false, "Soniox ended the dictation early", bytesSent));
        }
      }
      return out;
    }

    private Map<String, Object> end(String reason, boolean complete, String message, long bytesSent) {
      Map<String, Object> m = map("type", "end", "reason", reason, "complete", complete,
          "seconds", bytesSent / (double) (2 * HostedSpeech.SAMPLE_RATE));
      if (!message.isEmpty())
        m.put("message", message);
      List<Object> doubts = new ArrayList<>(Words.doubts(finalTokens));
      if (!doubts.isEmpty())
        m.put("doubts", doubts);
      return m;
    }

    static boolean permanentRefusal(int code, String type) {
      return unavailable(code) && !"temp_api_key_session_expired".equals(type) && !"reconnect_failed".equals(type);
    }

    static boolean unavailable(int code) {
      return code == 401 || code == 402 || code == 403;
    }

    /** Soniox's refusal in the owner's words; its own message is the service's, kept out. */
    String refusal(int code, String type) {
      if ("temp_api_key_session_expired".equals(type))
        return "Dictation reached its " + Math.max(1, maxSeconds / 60) + "-minute limit. Review the draft.";
      if (code == 401 || code == 403)
        return "Soniox refused the dictation credential (" + code + ")";
      if (code == 429)
        return "Soniox is busy (429). Try again shortly.";
      return "Soniox stopped the dictation (" + code + ")";
    }
  }
}
