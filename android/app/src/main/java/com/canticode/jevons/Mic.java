// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.media.audiofx.AcousticEchoCanceler;
import android.media.audiofx.NoiseSuppressor;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;

/**
 * The app's one microphone for dictation (docs/design/voice-simplification.md, step 3). It records
 * through the platform's echo canceller and noise suppressor, so it may stay open while Jevons
 * speaks: the device's own voice is taken out of what it hears.
 *
 * <p>It runs while the module wants it (host.mic(true): hands-free) or a listen reads from it
 * ({@link #open}), and is one recorder for both, so nothing is handed from one recorder to another.
 * It keeps the last {@link #RING_FRAMES} of audio: a listen may begin with them (host.listen
 * {preroll_ms}), so words said just before the module knew someone was speaking are not lost.
 * The ears that wait for a phrase ({@link WakeEars}) hear through it too while it is open
 * ({@link #alongside}), so the app never holds two recorders.
 * While the module wants it and no listen reads from it, it tells the module how loud each 100 ms
 * was (on_mic {level}); the module decides whether that is the owner. A listen reports its own
 * levels (on_level).
 *
 * <p>It sends nothing anywhere itself and keeps nothing once it stops: the ring is in memory only.
 */
final class Mic {
  private static final int FRAME_BYTES = HostedSpeech.FRAME_BYTES;
  /** How much a listen may take from before it began: 1.5 s. */
  static final int RING_FRAMES = 15;
  /** The most a reader may fall behind before its listen ends: 10 s. */
  static final int TAP_FRAMES = 100;
  /**
   * How long the module's wish holds without being said again. The module says it every second;
   * one that has stopped (it failed, or hangs) does not leave the microphone open behind it.
   */
  static final long LEASE_MS = 5000;

  /**
   * The recorder's audio session while it runs, else -1: the recorder is this app's own, and
   * nobody else's, to the checks of who else is recording (WakeEars.otherRecorder).
   */
  static volatile int session = -1;

  /** The microphone that is open now, for the ears to hear through, else null. */
  private static volatile Mic open;

  private final PadSession pad;
  /** Readers that are no listen: they neither open the microphone nor keep it open. */
  private final List<Tap> alongside = new ArrayList<>();
  private final ArrayDeque<byte[]> ring = new ArrayDeque<>();
  private final List<Tap> taps = new ArrayList<>();
  private AudioRecord record;
  private AcousticEchoCanceler echo;
  private NoiseSuppressor noise;
  private Lab lab;
  private final Choice choice = new Choice();
  private boolean on, runningRaw;
  /** Counts runs, so the reader of an older one reports nothing. */
  private int generation;
  /** What the module was last told of the microphone, so it is told of a change and not each second. */
  private String told = "";

  Mic(PadSession pad) {
    this.pad = pad;
  }

  static boolean available(android.content.Context context) {
    return AudioHost.canRecord(context);
  }

  /**
   * host.mic(on, {raw?}): the module wants the microphone open (hands-free), or no longer does.
   * raw: without the echo canceller and noise suppressor (the plain recognition source), for a
   * module that would rather have the sound as it is. Said again and again: only a change does
   * anything.
   */
  synchronized void ask(boolean want, boolean plain) {
    choice.say(want, plain);
    pad.main.removeCallbacks(lapse);
    if (want)
      pad.main.postDelayed(lapse, LEASE_MS);
    settle();
  }

  /**
   * What the module last asked of the microphone: whether to hold it open, and which source.
   * The source is kept when the module asks for no open microphone as well: with
   * jevonsVoiceMicRaw the module never asks for one (each listen opens it), and until
   * 2026-12-24 the choice came only with an open one, so those listens were echo-cancelled all
   * the same and the setting did nothing but close the microphone for replies.
   */
  static final class Choice {
    boolean wanted, raw;

    void say(boolean want, boolean plain) {
      wanted = want;
      raw = plain;
    }

    /** The module is gone or may not record: nothing is held open. The source stays as chosen. */
    void drop() {
      wanted = false;
    }

    /** The recorder's source: the plain recognition one, or the call one the canceller works on. */
    int source() {
      return raw ? MediaRecorder.AudioSource.VOICE_RECOGNITION : MediaRecorder.AudioSource.VOICE_COMMUNICATION;
    }
  }

  /** The app may no longer record (it went behind, a call, a new module): nothing is wanted. */
  synchronized void drop() {
    choice.drop();
    pad.main.removeCallbacks(lapse);
    settle();
  }

  private final Runnable lapse = this::lapsed;

  private synchronized void lapsed() {
    if (!choice.wanted)
      return;
    HostLog.w("Jevons", "voice: the module stopped asking for the microphone; closed");
    choice.drop();
    settle();
  }

  /** Why the microphone could not be opened for a listen: {@link PadSession#DENIED} or UNAVAILABLE. */
  String problem = PadSession.UNAVAILABLE;

  /**
   * A listen's reader, starting with the last prerollMs of what was heard (none of it when the
   * microphone was not open). Null when the microphone cannot be opened ({@link #problem}).
   */
  synchronized Tap open(int prerollMs) {
    Tap tap = new Tap(this::closed);
    if (on && prerollMs > 0) {
      int frames = Math.min(ring.size(), prerollMs / 100);
      int skip = ring.size() - frames;
      for (byte[] frame : ring)
        if (skip-- <= 0)
          tap.give(frame);
      tap.prerollMs = frames * 100;
    }
    taps.add(tap);
    settle();
    if (!on) {
      taps.remove(tap);
      return null;
    }
    tap.real = lab == null;
    return tap;
  }

  /** Whether the app's microphone is open: nothing else of the app's need record then. */
  static boolean running() {
    return open != null;
  }

  /**
   * A reader of the app's open microphone that is no listen, or null when it is not open. It ends
   * (read answers -1) when the microphone closes; close it when it is no longer read.
   */
  static Tap alongside() {
    Mic mic = open;
    return mic == null ? null : mic.join();
  }

  private synchronized Tap join() {
    if (!on)
      return null;
    Tap tap = new Tap(this::left);
    alongside.add(tap);
    return tap;
  }

  private synchronized void left(Tap tap) {
    alongside.remove(tap);
  }

  /** Starts or stops the recorder to match who wants it. */
  private void settle() {
    boolean need = choice.wanted || !taps.isEmpty();
    boolean raw = choice.raw;
    // A change of raw waits for a listen under way: its sound does not change in the middle.
    if (on && need && runningRaw != raw && taps.isEmpty())
      stop();
    if (need && !on)
      start();
    else if (!need && on)
      stop();
  }

  private void start() {
    if (!pad.active || !pad.audioAllowed()) {
      problem = PadSession.UNAVAILABLE;
      tell("error", "the app is not allowed audio now");
      return;
    }
    Lab injected = Lab.from(pad);
    if (injected != null) {
      lab = injected;
      begin(injected, "lab audio");
      return;
    }
    int minimum = AudioRecord.getMinBufferSize(HostedSpeech.SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO,
        AudioFormat.ENCODING_PCM_16BIT);
    AudioRecord r;
    try {
      r = new AudioRecord(choice.source(), HostedSpeech.SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
          Math.max(minimum, FRAME_BYTES * 4));
    } catch (SecurityException | IllegalArgumentException refused) {
      HostLog.w("Mic", "microphone", refused);
      problem = PadSession.DENIED;
      tell("error", "the microphone was refused: " + refused);
      return;
    }
    if (r.getState() != AudioRecord.STATE_INITIALIZED) {
      r.release();
      problem = PadSession.UNAVAILABLE;
      tell("error", "the recorder did not initialise");
      return;
    }
    boolean raw = choice.raw;
    try {
      if (!raw) {
        echo = AcousticEchoCanceler.isAvailable() ? AcousticEchoCanceler.create(r.getAudioSessionId()) : null;
        if (echo != null)
          echo.setEnabled(true);
        noise = NoiseSuppressor.isAvailable() ? NoiseSuppressor.create(r.getAudioSessionId()) : null;
        if (noise != null)
          noise.setEnabled(true);
      }
      r.startRecording();
    } catch (IllegalStateException | UnsupportedOperationException busy) {
      // Another app holds the microphone.
      release(r);
      problem = PadSession.UNAVAILABLE;
      tell("error", "the microphone could not start: " + busy);
      return;
    }
    if (r.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) {
      release(r);
      problem = PadSession.UNAVAILABLE;
      tell("error", "the microphone did not record");
      return;
    }
    record = r;
    session = r.getAudioSessionId();
    String effects = raw ? "plain: no echo canceller"
        : "echo canceller " + (echo != null && echo.getEnabled() ? "on" : AcousticEchoCanceler.isAvailable() ? "off" : "missing")
            + ", noise suppressor " + (noise != null && noise.getEnabled() ? "on" : "missing");
    begin(r::read, effects);
  }

  private void begin(HostedSpeech.Source source, String effects) {
    ring.clear();
    on = true;
    open = this;
    runningRaw = choice.raw;
    int mine = ++generation;
    HostLog.i("Jevons", "voice: microphone open; " + effects);
    // (A lab's file stands for a microphone behind a canceller: it is what one would leave.)
    boolean cancels = lab != null || (echo != null && echo.getEnabled());
    told = "";
    tell("info", effects, "echo_cancelled", cancels);
    Thread reader = new Thread(() -> read(source, mine), "mic");
    reader.start();
  }

  /** Tells the module how the microphone is, once for each change (on_mic {info} or {error}). */
  private void tell(String key, String words, Object... more) {
    String now = key + ":" + words;
    if (now.equals(told))
      return;
    told = now;
    java.util.Map<String, Object> event = map(key, words);
    for (int i = 0; i + 1 < more.length; i += 2)
      event.put((String) more[i], more[i + 1]);
    pad.main.post(() -> {
      if (pad.vm != null && pad.vm.defines("on_mic"))
        pad.call("on_mic", event);
    });
  }

  private void read(HostedSpeech.Source source, int mine) {
    byte[] frame = new byte[FRAME_BYTES];
    int filled = 0;
    boolean failed = false;
    while (running(mine)) {
      int got;
      try {
        got = source.read(frame, filled, FRAME_BYTES - filled);
      } catch (RuntimeException gone) {
        // The recorder was released under the read.
        got = -1;
      }
      if (got <= 0) {
        failed = running(mine);
        break;
      }
      filled += got;
      if (filled < FRAME_BYTES)
        continue;
      filled = 0;
      byte[] copy = frame.clone();
      boolean report;
      synchronized (this) {
        if (!on || mine != generation)
          return;
        ring.addLast(copy);
        while (ring.size() > RING_FRAMES)
          ring.removeFirst();
        for (Tap tap : taps)
          tap.give(copy);
        for (Tap tap : alongside)
          tap.give(copy);
        report = choice.wanted && taps.isEmpty();
      }
      if (report) {
        double level = HostedSpeech.level(copy, copy.length);
        pad.main.post(() -> {
          if (running(mine) && pad.vm != null && pad.vm.defines("on_mic"))
            pad.call("on_mic", map("level", level));
        });
      }
    }
    if (failed)
      lost(mine);
  }

  private synchronized boolean running(int mine) {
    return on && mine == generation;
  }

  /** The recorder stopped giving audio: the listens reading it end, and the module is told. */
  private synchronized void lost(int mine) {
    if (!on || mine != generation)
      return;
    stop();
    tell("error", "the microphone stopped working");
  }

  private void stop() {
    if (!on)
      return;
    on = false;
    if (open == this)
      open = null;
    generation++;
    ring.clear();
    for (Tap tap : taps)
      tap.end();
    taps.clear();
    for (Tap tap : alongside)
      tap.end();
    alongside.clear();
    lab = null;
    release(record);
    record = null;
    session = -1;
    told = "";
    HostLog.i("Jevons", "voice: microphone closed");
  }

  private void release(AudioRecord r) {
    try {
      if (echo != null)
        echo.release();
      if (noise != null)
        noise.release();
    } catch (RuntimeException ignored) {
      // The effects go with the recorder.
    }
    echo = null;
    noise = null;
    if (r == null)
      return;
    try {
      r.stop();
    } catch (IllegalStateException ignored) {
      // Already stopped.
    }
    r.release();
  }

  private synchronized void closed(Tap tap) {
    if (taps.remove(tap))
      settle();
  }

  /** A lab build only: a reply begins to sound, so the lab's file of the room through it begins. */
  synchronized void labCue() {
    if (lab != null)
      lab.cue();
  }

  /** A lab build only: whether the microphone is the lab's file, and it has begun. */
  synchronized boolean labPlaying() {
    return lab != null && lab.begun();
  }

  /** One listen's reader of the microphone: what was kept before it, then everything as it comes. */
  static final class Tap implements HostedSpeech.Source {
    private final java.util.function.Consumer<Tap> closed;
    private final ArrayDeque<byte[]> queue = new ArrayDeque<>();
    private byte[] head;
    private int at;
    private boolean ended;
    /** How much of what was heard before the listen it began with. */
    int prerollMs;
    /** Whether a physical microphone is behind it (not the lab's file). */
    boolean real;

    Tap(java.util.function.Consumer<Tap> closed) {
      this.closed = closed;
    }

    private int limit = TAP_FRAMES;

    // A paused listen deliberately has no reader while its last words settle. An ordinary
    // abandoned tap keeps its short limit. The paused one can wait through a link outage.
    synchronized void holdForContinuation() {
      limit = MendedLink.MAX_KEPT_BYTES / FRAME_BYTES;
    }

    synchronized boolean drained() {
      return ended && head == null && queue.isEmpty();
    }

    synchronized void give(byte[] frame) {
      if (ended)
        return;
      if (queue.size() >= limit) {
        // Nobody is reading: the listen ends as a failed microphone, not with a gap in its words.
        ended = true;
      } else {
        queue.addLast(frame);
      }
      notifyAll();
    }

    synchronized void end() {
      ended = true;
      notifyAll();
    }

    /** Whether it gives nothing more: closed, or its microphone went. */
    synchronized boolean ended() {
      return ended;
    }

    /** As AudioRecord.read: blocks for audio; -1 once the listen or the microphone is closed. */
    @Override public synchronized int read(byte[] buffer, int offset, int length) {
      while (head == null && queue.isEmpty() && !ended) {
        try {
          wait();
        } catch (InterruptedException stopped) {
          return -1;
        }
      }
      if (head == null) {
        if (queue.isEmpty())
          return -1;
        head = queue.removeFirst();
        at = 0;
      }
      int count = Math.min(length, head.length - at);
      System.arraycopy(head, at, buffer, offset, count);
      at += count;
      if (at == head.length)
        head = null;
      return count;
    }

    void close() {
      end();
      closed.accept(this);
    }
  }

  /**
   * A lab build only: the microphone is silence, and then a file the test put in the app's files
   * (lab-barge.pcm: 16 kHz, 16-bit, mono), played at the speed it was spoken from the moment a
   * reply begins to sound ({@link #labCue}), so a test can say the room through a reply and then
   * the owner's words with no sound in the room. Used when the test gave the app that file;
   * without it a lab build opens the device's own microphone, as any build does, which is how a
   * lab device shows the real recorder and its echo canceller. A listen with no pre-roll hears
   * lab-mic.pcm from its start whenever the test gave one (HostedSpeech), so nothing a lab
   * device's room says is ever sent.
   */
  static final class Lab implements HostedSpeech.Source {
    private final java.io.File file;
    private byte[] audio = new byte[0];
    private int at;
    private boolean cued, begun;

    private Lab(java.io.File file) {
      this.file = file;
    }

    static Lab from(PadSession pad) {
      if (!BuildConfig.LAB)
        return null;
      java.io.File files = pad.context.getFilesDir();
      java.io.File barge = new java.io.File(files, "lab-barge.pcm");
      if (!barge.isFile())
        return null;
      return new Lab(barge);
    }

    synchronized void cue() {
      // One already playing goes on: a reply said in parts cues each part.
      if (at < audio.length)
        return;
      cued = true;
    }

    synchronized boolean begun() {
      return begun;
    }

    @Override public int read(byte[] buffer, int offset, int length) {
      try {
        Thread.sleep(Math.max(1, length / 2 * 1000L / HostedSpeech.SAMPLE_RATE));
      } catch (InterruptedException stopped) {
        return -1;
      }
      synchronized (this) {
        if (cued) {
          cued = false;
          if (file.isFile()) {
            try (java.io.FileInputStream in = new java.io.FileInputStream(file)) {
              audio = in.readAllBytes();
              at = 0;
              begun = true;
            } catch (java.io.IOException unread) {
              audio = new byte[0];
            }
          }
        }
        int count = Math.min(length, Math.max(0, audio.length - at));
        System.arraycopy(audio, at, buffer, offset, count);
        java.util.Arrays.fill(buffer, offset + count, offset + length, (byte) 0);
        at += count;
        return length;
      }
    }
  }
}
