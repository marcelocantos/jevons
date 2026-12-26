// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import java.util.*;

/**
 * Foreground hosted recognition. Each listen reads the app's one microphone ({@link Mic}) and owns
 * two in-memory pipes.

 * <p>The listen reads the microphone only between listen and the end of the session: stop() (the
 * module's), the daemon ending it, the app leaving the foreground ({@link #close}), a new
 * module replacing the one that asked, or a failure all close it. Each ends the listen with
 * exactly one final (or one error), except the app leaving and a module swap, which close it
 * silently as {@link Speech#close} does: the module's own handlers for both (on_lifecycle,
 * reset) take it from there.
 */
final class HostedSpeech {
  /** What the daemon is sent: signed 16-bit little-endian PCM, 16 kHz, mono. */
  static final int SAMPLE_RATE = 16000;
  /** 100 ms of it: short enough for words to come back as they are said. */
  static final int FRAME_BYTES = SAMPLE_RATE / 10 * 2;
  /** How long a stop waits for the daemon's last words before ending without them. */
  static final long STOP_GRACE_MILLIS = 8000;
  /**
   * How much audio a stop still sends. A stop is the end of the audio, never a drop of it: the
   * owner's last word is still in the recorder's buffer and in the frame being filled when they
   * tap (2026-12-18, a dictation ended "…for it to not" and lost "happen."). Half a second
   * covers both (a 400 ms buffer, a 100 ms frame), then the part-filled frame is sent whole.
   */
  static final int STOP_TAIL_BYTES = SAMPLE_RATE / 2 * 2;
  /** The longest a stop waits for its tail before telling the link anyway (a stalled microphone). */
  static final long STOP_TAIL_MAX_MILLIS = 1500;

  final PadSession session;
  /** The direct dictation credential kept ready while dictation is likely (host.prepare_listen). */
  final DirectVoice.Ahead ahead;
  /** Counts listens and ends, so callbacks of an older one do nothing. */
  int generation;
  private VoiceLink pipes;
  private Capture capture;
  boolean live, stopping;
  private boolean recoverable;
  /** Start field: this listen takes up where the turn's last one stopped. */
  static final String CARRIED = "carried";
  /** How long the microphone is kept for the listen that takes up a stopped one, after its end. */
  static final long CARRY_MILLIS = 1000;
  /** A stop that may be taken back (hold): the microphone goes on, and is kept here unsent. */
  private boolean hold;
  private Mic.Tap spare;

  int recordingSession() {
    return Mic.session;
  }
  String[] heard = {""};

  HostedSpeech(PadSession session) {
    this.session = session;
    ahead = new DirectVoice.Ahead(session);
  }

  /** Whether this device can capture audio for the daemon (it needs only a microphone). */
  static boolean available(android.content.Context context) {
    return AudioHost.canRecord(context);
  }

  /**
   * One listen's reading of the microphone: whether it is still wanted and its reader. Each listen
   * has its own, so a reader thread that is still inside {@code read} after Stop can only ever
   * switch off its own listen's capture, never the next one's.
   */
  static final class Capture {
    volatile boolean on = true;
    /** The owner stopped: the tail is being sent, then the link is told (stop). */
    volatile boolean ending;
    /** The tail is sent and nothing reads the microphone any more: it may be kept for the next listen. */
    volatile boolean drained;
    Mic.Tap tap;
    PowerMeter.Capture measurement;
  }

  /** The words so far: what the daemon calls final, then its provisional tail. */
  static String words(Map<String, Object> message) {
    return (s(message, "final") + s(message, "partial")).trim();
  }

  /** What one message from the daemon means to the module: an event or nothing, and whether it ends the listen. */
  record Outcome(Map<String, Object> event, boolean ended) {}

  /** heard[0] is the latest words, updated by a text message. */
  static Outcome handle(Map<String, Object> message, String[] heard) {
    switch (s(message, "type")) {
      case "text":
        heard[0] = words(message);
        return new Outcome(withLink(withDoubts(map("text", heard[0], "final", false), message), message), false);
      case "end":
        switch (s(message, "reason")) {
          case "stopped":
          case "quiet":
          case "limit":
          case "replaced":
            // The session is over, not the failure of one: what was heard is the final words.
            // confirmed: the daemon says the provider itself finished (complete). Without
            // that (its deadline passed, the provider went away, another listen replaced
            // this one) the last words are not known, and the module does not send them.
            return new Outcome(withLink(withDoubts(map("text", heard[0], "final", true, "confirmed",
                Boolean.TRUE.equals(message.get("complete"))), message), message), true);
          default:
            String why = s(message, "message");
            Map<String, Object> failed =
                map("error", "hosted: " + (why.isEmpty() ? "hosted recognition stopped" : why));
            if (!s(message, "failure").isEmpty())
              failed.put("failure", s(message, "failure"));
            // A relayed failure says nothing more, as before; a direct one names its link and
            // the seconds already sent.
            return new Outcome(s(message, "engine").isEmpty() ? failed : withLink(failed, message), true);
        }
      default:
        return new Outcome(null, false);
    }
  }

  /**
   * The words the recogniser was unsure of, when the daemon said so: lower-case words, in the
   * order they were said, for the module to mark in the transcript.
   */
  static Map<String, Object> withDoubts(Map<String, Object> event, Map<String, Object> message) {
    List<Object> doubts = new ArrayList<>();
    for (Object word : list(message.get("doubts")))
      if (word instanceof String && !((String) word).isEmpty())
        doubts.add(word);
    if (!doubts.isEmpty())
      event.put("doubts", doubts);
    return event;
  }

  /**
   * Which way the words came (engine: "hosted" through the Mac, "direct" from the provider) and,
   * for a direct dictation, its session id and at the end the seconds of audio sent, which the
   * module reports for the day's allowance.
   */
  static Map<String, Object> withLink(Map<String, Object> event, Map<String, Object> message) {
    String engine = s(message, "engine");
    event.put("engine", engine.isEmpty() ? "hosted" : engine);
    if (!s(message, "session").isEmpty())
      event.put("session", s(message, "session"));
    if (message.get("seconds") instanceof Number)
      event.put("seconds", message.get("seconds"));
    return event;
  }

  /** Loudness of 16-bit little-endian samples, 0..1: the RMS lifted so quiet speech shows. */
  static double level(byte[] pcm, int length) {
    int n = length / 2;
    if (n <= 0)
      return 0;
    double sum = 0;
    for (int i = 0; i < n; i++) {
      int low = pcm[2 * i] & 0xFF, high = pcm[2 * i + 1];
      double sample = (short) ((high << 8) | low) / 32768.0;
      sum += sample * sample;
    }
    return Math.min(1, Math.sqrt(Math.sqrt(sum / n)));
  }

  // A check can outlive the settings screen and even the next listen. Its events must
  // never be interpreted as conversation, even a permission refusal or a late final.
  private String check = "";
  static Map<String, Object> tagged(String id, Map<String, Object> event) {
    if (!id.isEmpty()) event.put("check", id);
    return event;
  }

  void listen(Map<String, Object> options) {
    // carry: the owner was speaking as the last listen's pause ran out. What the microphone has
    // heard since is this listen's beginning.
    Mic.Tap carried = null;
    boolean carry = yes(options.get("carry"));
    if (carry) {
      carried = spare;
      spare = null;
    }
    close();
    String checkId = s(options, "check");
    check = checkId;
    Mic.Tap from = carried;
    int mine = generation;
    String topic = s(options, "topic");
    // The thread the chat is bound to: the daemon puts the conversation into the brief only
    // for the thread it is bound to.
    String thread = s(options, "thread");
    // direct: the module asks for the direct link (owner, 2026-12-14); session is the
    // dictation's own id, which the service's credential and the usage report carry.
    boolean direct = yes(options.get("direct"));
    String dictation = s(options, "session");
    // wait: a hands-free turn nobody has spoken in yet. Nothing is sent until someone does.
    boolean wait = yes(options.get("wait"));
    // preroll_ms: the owner was already speaking when the module asked (over a reply, or as one
    // ended): what the microphone heard in that long before now is sent first (Mic's ring).
    int preroll = (int) Math.max(0, n(options, "preroll_ms", 0));
    // mend: the module holds a turn's pause while the relay is mended (MendedLink), so the relay
    // may outlive a restart of the service. A module that does not say so gets the plain relay.
    boolean mend = yes(options.get("mend"));
    session.requests.permissions(new String[] {Manifest.permission.RECORD_AUDIO}, granted -> {
      // The owner stopped, the app left the foreground, or another listen was asked for while
      // the permission prompt was up: this one does not start.
      // A refusal is a fact whatever has happened to this listen meanwhile: it is always reported.
      if (!granted.contains(Manifest.permission.RECORD_AUDIO)) {
        letGo(from);
        session.emit("on_speech", tagged(checkId, map("error", PadSession.DENIED)));
        return;
      }
      if (mine != generation || !session.active || !session.audioAllowed()) {
        letGo(from);
        return;
      }
      begin(topic, thread, direct, dictation, wait, preroll, mend, carry, from);
    });
  }

  private void begin(String topic, String thread, boolean direct, String dictation, boolean wait,
      int preroll, boolean mend, boolean carry, Mic.Tap carried) {
    int mine = ++generation;
    live = true;
    recoverable = mend;
    hold = false;
    stopping = false;
    linkStopped = false;
    heard = new String[] {""};
    // The pitch of what is sent, against the words' times: the module judges whose they are.
    VoicePitch.Timeline timeline = new VoicePitch.Timeline();
    times = timeline;
    asked = System.nanoTime();
    firstWords = 0;
    java.util.function.Consumer<String> receive = text -> step(mine, () -> message(mine, text));
    Runnable gone = () -> step(mine, () -> lost(mine));
    String id = dictation.isEmpty() ? UUID.randomUUID().toString() : dictation;
    // A link to the provider, or through the Mac. Either is made again when it goes, with the audio
    // kept, when the module asked (mend).
    var cut = new java.util.concurrent.atomic.AtomicBoolean(!check.isEmpty());
    MendedLink.Maker plain = (r, f) -> {
      if (!direct)
        return new VoicePipes(session, r, f);
      DirectRecognition d = new DirectRecognition(session, ahead, id, r, why -> {
        HostLog.i("Jevons", "voice: the direct link ended: " + why);
        f.run();
      }, () -> new VoicePipes(session, r, f));
      d.kept = mend;
      d.checkDrop = cut.getAndSet(false);
      current = d;
      // A resumed stream retains its time base, unlike a replacement stream.
      d.resuming = on -> step(mine, () -> {
        if (mine == generation && live && current == d && (on || !pipes.mending())) {
          if (on) stopHoldingMic();
          session.emit("on_speech", tagged(check, map("mending", on, "test_cut", d.cut)));
        }
      });
      return d;
    };
    java.util.function.Function<java.util.function.Consumer<String>, VoiceLink> make = got -> timeline.measured(mend
        ? new MendedLink(plain, got, gone,
            on -> step(mine, () -> mending(mine, on)), (task, delay) -> session.main.postDelayed(task, delay),
            android.os.SystemClock::elapsedRealtime)
        : plain.make(got, gone));
    pipes = wait ? new WaitingLink(room, make, receive, open -> opening(mine, open)) : make.apply(receive);
    if (wait)
      HostLog.i("Jevons", "voice: hands-free waits for a voice; nothing is sent");
    Map<String, Object> fields = startFields(topic, thread);
    if (carried != null && carried.drained()) {
      letGo(carried);
      carried = null;
    } // An ended tap with queued audio drains before readFailed opens the new input.
    if (carry)
      fields.put(CARRIED, true);
    if (carried != null) {
      // Its first audio is already past, so it goes faster, as after a wait.
      fields.put(WaitingLink.WAITED, true);
    }
    pipes.start(fields);
    startCapture(mine, pipes, preroll, carried);
  }
  /** This listen's pitch and word times; null before the first listen. */
  private VoicePitch.Timeline times;

  /** What the waits have learnt of the noise around, from one listen to the next. */
  private final WaitingLink.Room room = new WaitingLink.Room();

  /** A voice (or a noise like one) began, or was a noise after all: for the log and the timings. */
  private void opening(int mine, boolean open) {
    long now = System.nanoTime();
    session.main.post(() -> {
      if (mine != generation)
        return;
      HostLog.i("Jevons", open
          ? "voice: hands-free heard a voice after waiting ms=" + DirectVoice.ms(asked, now)
          : "voice: hands-free heard a noise, no words; waits again, sent for ms=" + DirectVoice.ms(asked, now));
      // The time to the first words is counted from the voice, not from the start of the wait.
      asked = now;
    });
  }

  /** The direct link in use, or null: relayed, or nobody has spoken yet. */
  private volatile DirectRecognition current;

  /** Still waiting for a voice: an end now has no words to time. */
  private boolean unspoken() {
    return pipes instanceof WaitingLink w && w.link() == null;
  }

  private void step(int mine, Runnable work) {
    session.main.post(guarded(work, problem -> failed(mine, problem)));
  }

  /** work, with a failure in it handed to failed, not thrown at whoever runs it. */
  static Runnable guarded(Runnable work, java.util.function.Consumer<RuntimeException> failed) {
    return () -> {
      try {
        work.run();
      } catch (RuntimeException problem) {
        failed.accept(problem);
      }
    };
  }
  private void failed(int mine, RuntimeException problem) {
    if (mine == generation)
      finish(mine, map("error", FAILED));
  }
  /** What the module is told when the host's own handling of a listen fails. */
  static final String FAILED = "hosted: listening failed on this device";

  /** The start message's fields: the open topic and the bound thread, when there are any. */
  static Map<String, Object> startFields(String topic, String thread) {
    Map<String, Object> m = map("type", "start");
    if (topic != null && !topic.isEmpty())
      m.put("topic", topic);
    if (thread != null && !thread.isEmpty())
      m.put("thread", thread);
    return m;
  }
  static boolean mayOpenMicrophone(int mine, int generation, boolean live, boolean stopping) {
    return mine == generation && live && !stopping;
  }

  private static void letGo(Mic.Tap tap) {
    if (tap != null)
      tap.close();
  }

  /** The microphone kept for a listen that takes up the last one: nobody took it, or nobody will. */
  private void dropSpare() {
    Mic.Tap tap = spare;
    spare = null;
    letGo(tap);
  }

  private void startCapture(int mine, VoiceLink out, int preroll, Mic.Tap carried) {
    if (!mayOpenMicrophone(mine, generation, live, stopping)) {
      letGo(carried);
      return;
    }
    // A lab build: a listen hears the test's file from its start, unless it takes up what the
    // microphone was already hearing (the lab's file of an interruption, Mic.Lab).
    byte[] injected = carried != null || preroll > 0 && session.mic.labPlaying() ? null : labAudio();
    Mic.Tap tap = carried;
    if (injected == null && tap == null) {
      tap = session.mic.open(preroll);
      if (tap == null) {
        finish(mine, map("error", session.mic.problem));
        return;
      }
    }
    Capture mineCapture = new Capture();
    mineCapture.tap = tap;
    if (BuildConfig.LAB && session.backgroundAudio())
      mineCapture.measurement = PowerMeter.Capture.start(tap != null && tap.real);
    capture = mineCapture;
    session.busyState.capturing(true);
    // The listen has the microphone: only now is the owner being listened to.
    // preroll_ms: how much of what was heard before it this listen sends first (the module logs it).
    int before = tap == null ? 0 : tap.prerollMs;
    if (before > 0)
      HostLog.i("Jevons", "voice: the listen begins with ms=" + before + " of what the microphone had heard");
    session.emit("on_speech", tagged(check, before > 0 ? map("started", true, "preroll_ms", before) : map("started", true)));
    Source source = injected != null ? new Replay(injected, () -> mineCapture.on) : tap;
    if (BuildConfig.LAB && injected != null) {
      // A long locked listen takes new fixture sound without reopening the mic.
      java.io.File next = new java.io.File(session.context.getFilesDir(), "lab-next.pcm");
      ((Replay) source).next = next;
    }
    Thread reader = new Thread(() -> {
      boolean failed = capture(source, () -> mineCapture.on, () -> mineCapture.ending, frame -> {
        // Once stop has been requested (or the listen replaced) nothing is sent: the capture's
        // flag is switched off before the stop message goes, and checked again here, right
        // before the send, as the read that produced this frame may have straddled it.
        if (!mineCapture.on)
          return;
        try {
          out.audio(frame);
        } catch (IllegalStateException behind) {
          // A capacity event can still be queued behind a blocked UI. The
          // recording is intact. Never close a full keeper as a failed link.
          mineCapture.on = false;
          step(mine, () -> {
            if (mine != generation || !live) return;
            if (!recoverable) finish(mine, map("error", FELL_BEHIND));
            else if (stopping) stopLink(mine);
            else {
              stop();
              session.emit("on_speech", tagged(check, map("capacity", true)));
            }
          });
          return;
        }
        double level = level(frame, frame.length);
        step(mine, () -> levelHeard(mine, level));
      });
      if (failed) {
        mineCapture.on = false;
        step(mine, () -> readFailed(mine));
      } else if (mineCapture.ending && mineCapture.on) {
        // The tail is sent: only now does the link hear the stop.
        mineCapture.drained = true;
        step(mine, () -> stopLink(mine));
      }
    }, "hosted-recognition-capture");
    reader.start();
  }

  /**
   * A lab build only: the microphone's audio as a file the test put in the app's files
   * (lab-mic.pcm: 16 kHz, 16-bit, mono), played at the speed it was spoken, so a test sends the
   * app known audio and the room is never listened to. Null in every other build, and when there
   * is no such file.
   */
  private byte[] labAudio() {
    if (!BuildConfig.LAB)
      return null;
    java.io.File file = new java.io.File(session.context.getFilesDir(), "lab-mic.pcm");
    if (!file.isFile())
      return null;
    try (java.io.FileInputStream in = new java.io.FileInputStream(file)) {
      return in.readAllBytes();
    } catch (java.io.IOException problem) {
      return null;
    }
  }

  /** The lab's injected audio as a capture source: real time, then silence. */
  static final class Replay implements Source {
    private byte[] audio;
    private java.io.File next;
    private final java.util.function.BooleanSupplier on;
    private int at;
    Replay(byte[] audio, java.util.function.BooleanSupplier on) {
      this.audio = audio;
      this.on = on;
    }
    @Override public int read(byte[] buffer, int offset, int length) {
      try {
        Thread.sleep(Math.max(1, length / 2 * 1000L / SAMPLE_RATE));
      } catch (InterruptedException problem) {
        return -1;
      }
      if (!on.getAsBoolean())
        return -1;
      if (BuildConfig.LAB && at == audio.length && next != null && next.isFile()) {
        try (java.io.FileInputStream in = new java.io.FileInputStream(next)) {
          audio = in.readAllBytes();
          at = 0;
          if (!next.delete()) return -1;
        } catch (java.io.IOException problem) {
          return -1;
        }
      }
      int count = Math.min(length, Math.max(0, audio.length - at));
      System.arraycopy(audio, at, buffer, offset, count);
      Arrays.fill(buffer, offset + count, offset + length, (byte) 0);
      at += count;
      return length;
    }
  }

  /** Where a capture thread reads audio from: as AudioRecord.read. */
  interface Source {
    int read(byte[] buffer, int offset, int length);
  }

  /**
   * Reads whole frames from the source and gives each to frames, while capturing is true.
   * Returns true if the source failed (a read that returned nothing) while it still was:
   * the microphone is gone and the listen must end. A read that ends because capturing was
   * switched off (stop, close) is not a failure.
   */
  static boolean pump(Source source, java.util.function.BooleanSupplier capturing,
      java.util.function.Consumer<byte[]> frames) {
    return pump(source, capturing, () -> false, frames);
  }

  /**
   * {@link #pump}, and a stop: once ending is true, STOP_TAIL_BYTES more are read and handed on,
   * the last frame as far as it was filled, and the pump returns false. Switching capture off
   * (close, another listen) still drops at once: that is a cancel, not a stop.
   */
  static boolean pump(Source source, java.util.function.BooleanSupplier capturing,
      java.util.function.BooleanSupplier ending, java.util.function.Consumer<byte[]> frames) {
    byte[] frame = new byte[FRAME_BYTES];
    int tail = -1; // what the stop still reads; -1 until the stop
    while (capturing.getAsBoolean()) {
      int filled = 0;
      while (capturing.getAsBoolean() && filled < FRAME_BYTES) {
        if (tail < 0 && ending.getAsBoolean())
          tail = STOP_TAIL_BYTES;
        if (tail == 0)
          break;
        int want = tail > 0 ? Math.min(FRAME_BYTES - filled, tail) : FRAME_BYTES - filled;
        int got = source.read(frame, filled, want);
        if (got <= 0) {
          if (!capturing.getAsBoolean()) return false;
          // A Bluetooth route change can end the old input mid-frame. Keep every
          // complete sample it already gave us before the replacement opens.
          if (filled > 1) frames.accept(Arrays.copyOf(frame, filled & ~1));
          return tail < 0;
        }
        // A read that was already under way when capture was switched off (close, another
        // listen) returns audio nobody may send any more: it is dropped.
        if (!capturing.getAsBoolean())
          return false;
        filled += got;
        if (tail > 0)
          tail -= Math.min(tail, got);
      }
      if (filled == FRAME_BYTES)
        frames.accept(frame);
      else if (filled > 1 && tail == 0 && capturing.getAsBoolean())
        // Whole 16-bit samples only: an odd byte would shift every sample the recogniser reads
        // after it. The odd byte is half of one sample, after the tail: nothing anyone said.
        frames.accept(Arrays.copyOf(frame, filled & ~1));
      if (tail == 0)
        return false;
    }
    return false;
  }

  /**
   * {@link #pump}, on the capture thread: a read or a frame that throws (a recorder released
   * under the read, a full audio queue) is the microphone failing, not the
   * end of the app. An exception that left this thread uncaught would end the process.
   */
  static boolean capture(Source source, java.util.function.BooleanSupplier capturing,
      java.util.function.Consumer<byte[]> frames) {
    return capture(source, capturing, () -> false, frames);
  }

  static boolean capture(Source source, java.util.function.BooleanSupplier capturing,
      java.util.function.BooleanSupplier ending, java.util.function.Consumer<byte[]> frames) {
    try {
      return pump(source, capturing, ending, frames);
    } catch (RuntimeException problem) {
      HostLog.e("Jevons", "hosted capture failed", problem);
      return true;
    }
  }

  /** How often, and how many times, a microphone that went is opened again before the listen fails. */
  private static final long REOPEN_MILLIS = 300;
  private static final int REOPENS = 15;

  /**
   * The microphone went under the listen (the sound moved to or from the car): it is opened again,
   * and the listen goes on over the same link.
   */
  private void readFailed(int mine) {
    if (mine != generation || !live)
      return;
    if (stopping) {
      stopLink(mine);
      return;
    }
    HostLog.i("Jevons", "voice: the microphone went mid-dictation; opened again");
    stopCapture();
    reopen(mine, REOPENS);
  }

  private void reopen(int mine, int tries) {
    if (mine != generation || !live)
      return;
    if (stopping) {
      stopLink(mine);
      return;
    }
    Mic.Tap tap = session.mic.open(0);
    if (tap != null)
      startCapture(mine, pipes, 0, tap);
    else if (tries > 0)
      session.main.postDelayed(guarded(() -> reopen(mine, tries - 1), problem -> failed(mine, problem)), REOPEN_MILLIS);
    else if (recoverable) {
      // A sustained route loss must not throw away the recording. Seal it
      // before hands-free asks for the next microphone.
      stop();
      session.emit("on_speech", tagged(check, map("input_ended", true)));
    } else
      finish(mine, map("error", READ_FAILED));
  }

  /** What the module is told when the microphone fails mid-listen. */
  static final String READ_FAILED = "hosted: the microphone stopped working";
  /** What the module is told when the voice link could not keep up with the microphone. */
  static final String FELL_BEHIND = "hosted: the voice connection fell behind, so the dictation stopped";

  private void levelHeard(int mine, double level) {
    if (mine != generation || !live || stopping)
      return;
    session.loudness.heard(level, android.os.SystemClock.uptimeMillis());
    if (BuildConfig.LAB)
      HostLog.i("Jevons", "lab level=" + level);
    if (session.vm == null || !session.vm.defines("on_level"))
      return;
    session.call("on_level", map("level", level));
  }

  private void message(int mine, String text) {
    if (mine != generation || !live)
      return;
    Outcome outcome;
    VoicePitch.Timeline timeline = times;
    try {
      Map<String, Object> m = obj(decode(text));
      if ("local_quiet".equals(s(m, "type"))) {
        session.emit("on_speech", tagged(check, map("local_quiet", m.get("seconds"))));
        return;
      }
      if ("capacity".equals(s(m, "type"))) {
        stop();
        session.emit("on_speech", tagged(check, map("capacity", true)));
        return;
      }
      if (timeline != null && "text".equals(s(m, "type")))
        timeline.take(m);
      outcome = handle(m, heard);
    } catch (Exception problem) {
      lost(mine);
      return;
    }
    Map<String, Object> event = outcome.event();
    // The words as spans of speech with the pitch heard in each (VoicePitch): the module keeps
    // only the owner's (owner.luau).
    if (event != null && event.containsKey("text") && timeline != null && timeline.any())
      event.put("spans", timeline.spans());
    if (event != null) {
      // The direct link was not made and the relay stood in: the module shows why.
      DirectRecognition direct = unspoken() ? null : current;
      String relayed = direct != null ? direct.problem() : null;
      if (relayed != null)
        event.put("relayed", relayed);
      if (event.containsKey("text") && firstWords == 0 && !unspoken()) {
        firstWords = System.nanoTime();
        long ms = DirectVoice.ms(asked, firstWords);
        HostLog.i("Jevons", "voice timing: dictation " + s(event, "engine") + " first_words_ms=" + ms);
        // For the dictation's state (the module writes it); never shown to the owner.
        event.put("first_words_ms", ms);
        Boolean warm = direct != null ? direct.warm() : null;
        if (warm != null)
          event.put("warm", warm);
      }
    }
    if (outcome.ended()) {
      if (stoppedAt != 0)
        HostLog.i("Jevons", "voice timing: dictation " + s(event, "engine") + " stop_to_final_ms=" + DirectVoice.ms(stoppedAt, System.nanoTime()));
      pipes.ended();
      finish(mine, event);
      return;
    }
    if (event != null)
      session.emit("on_speech", tagged(check, event));
  }

  /** The relay went and is being dialled again (on), or is back (off): the module holds its pause meanwhile. */
  private void mending(int mine, boolean on) {
    if (mine != generation || !live)
      return;
    if (on) stopHoldingMic();
    HostLog.i("Jevons", on ? "voice: link lost mid-dictation, mending" : "voice: link mended");
    session.emit("on_speech", tagged(check, map("mending", on)));
  }

  /** A paused turn can still drain its held samples after releasing the recorder. */
  private void stopHoldingMic() {
    hold = false;
    if (spare != null) spare.close();
  }

  private void lost(int mine) {
    if (mine != generation || !live)
      return;
    finish(mine, map("error", stopping ? UNFINISHED : "hosted: the Mac could not be reached for hosted recognition"));
  }

  /** When the listen was asked for, its first words came, and the owner stopped: for the timing log. */
  private long asked, firstWords, stoppedAt;

  /** What the module is told when a stopped listen ends without the daemon's last words. */
  static final String UNFINISHED = "hosted: the last words did not arrive";

  /** The owner is done: no more audio, and the daemon sends the rest. */
  void stop() {
    stop(false);
  }

  /**
   * keep: the pause ended it, not the owner, so it may be taken back (listen {carry}). The
   * microphone goes on after the tail, and what it hears is kept here, sent to nobody, until
   * the next listen takes it or the turn is over.
   */
  void stop(boolean keep) {
    hold = keep && live && !stopping && !pipes.mending();
    if (!live) {
      generation++; // a listen still asking for the microphone does not start
      return;
    }
    if (stopping) return;
    stopping = true;
    stoppedAt = System.nanoTime();
    int mine = generation;
    Capture c = capture;
    if (c == null || !c.on) {
      stopLink(mine);
      return;
    }
    // The microphone sends its tail first (STOP_TAIL_BYTES); the capture thread then tells the
    // link. A microphone that stalls does not hold the stop up for longer than this.
    c.ending = true;
    session.main.postDelayed(guarded(() -> stopLink(mine), problem -> failed(mine, problem)),
        STOP_TAIL_MAX_MILLIS);
  }

  /** The stop reaches the link once the tail is sent: no more audio, and the daemon sends the rest. */
  private boolean linkStopped;

  private void stopLink(int mine) {
    if (mine != generation || !live || !stopping || linkStopped)
      return;
    linkStopped = true;
    Capture c = capture;
    if (hold && c != null && c.tap != null && c.drained) {
      dropSpare();
      c.tap.holdForContinuation();
      spare = c.tap;
      c.tap = null;
    }
    stopCapture();
    pipes.stop();
    // A recovering link already monitors its own stop, including time to play
    // the outstanding audio. A second deadline could destroy a healthy replay.
    if (!recoverable) awaitEnd(mine, STOP_GRACE_MILLIS
        + DirectRecognition.MAX_REPLAY * 2 * DirectRecognition.FRAME_DELAY_MS);
  }

  /**
   * No end from the daemon in time: the last words are not known, so this is no final. While the
   * relay is being mended (MendedLink) the stop is still on its way: the wait starts again.
   */
  private void awaitEnd(int mine, long delay) {
    session.main.postDelayed(guarded(() -> {
      if (mine != generation || !live || !stopping)
        return;
      if (pipes != null && pipes.mending())
        awaitEnd(mine, STOP_GRACE_MILLIS);
      else
        finish(mine, map("error", UNFINISHED));
    }, problem -> failed(mine, problem)), delay);
  }

  /** Ends the listen and tells the module once. */
  private void finish(int mine, Map<String, Object> event) {
    if (mine != generation)
      return;
    boolean wasLive = live;
    Mic.Tap kept = spare;
    spare = null;
    close();
    spare = kept;
    if (wasLive && event != null) {
      session.emit("on_speech", tagged(check, event));
    }
    if (kept != null)
      // The module says at once whether it listens on; the listen itself comes in a later step.
      session.main.postDelayed(() -> {
        if (spare == kept)
          dropSpare();
      }, CARRY_MILLIS);
  }

  private void stopCapture() {
    Capture c = capture;
    capture = null;
    if (c == null)
      return;
    session.busyState.capturing(false);
    session.loudness.ended();
    if (c.measurement != null) c.measurement.finish();
    c.on = false;
    Mic.Tap tap = c.tap;
    c.tap = null;
    if (tap != null)
      tap.close();
  }

  /**
   * Closes everything now and says nothing: the app is leaving the foreground, a new module
   * is replacing the one that asked, or another listen is being asked for.
   */
  void close() {
    generation++;
    live = false;
    stopping = false;
    linkStopped = false;
    hold = false;
    stopCapture();
    dropSpare();
    if (pipes != null)
      pipes.close();
    pipes = null;
    current = null;
  }
}
