// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.content.Intent;
import android.media.AudioDeviceInfo;
import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecordingConfiguration;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.speech.RecognitionListener;
import android.speech.RecognizerIntent;
import android.speech.SpeechRecognizer;
import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.BlockingQueue;
import java.util.function.Consumer;

/**
 * The always-open microphone behind host.phrases: it waits for a voice, and hands each stretch
 * of speech to the device's own recogniser to be written down. The recogniser is the on-device
 * one. What it writes is given to {@link #heard}, and while it is, the first few seconds of
 * that stretch, from before the voice began, can be taken once ({@link #takeClip}): a near-miss
 * to be heard again. Nothing of the audio is written to disk, and nothing is sent on unless it
 * is taken and asked for.
 *
 * <p>Waiting is cheap: each 20 ms of audio is measured for loudness against the room's own
 * level, and nothing else runs until a voice rises above it. The room is the quietest moment
 * of the last three seconds ({@link Takes.Room}), the same measure the recorder uses. Without
 * it a steady noise is one voice that never ends: the gate stops learning the room once it has
 * called the noise a voice, so a phrase said later is buried in that stretch and the clip kept
 * for a near-miss is the start of the noise, not the phrase. The audio from just before the
 * voice began goes to the recogniser first, so the first word is not clipped.
 *
 * <p>Voices are not rare: beside a television the gate is open nearly all the time, and the
 * recogniser is the dearest part of the listening. Behind the app, where only a phrase with a
 * sound model is heard, that model listens first ({@link PhraseWatch}), and the recogniser is
 * given only a stretch in which the phrase may have been said, from before it began.
 *
 * <p>The microphone is given up while the app itself listens or speaks ({@link #hold}): a
 * dictation has the microphone to itself, and a spoken reply is never written down. The
 * exception is a module that registered a phrase to be heard then (PhraseMatch busy, "Jevons,
 * mic off"). While the app's own microphone is open ({@link Mic}) the ears hear through it and
 * open no recorder of their own, and what is heard while the app
 * listens or speaks is matched against those phrases only, on the recogniser's partial words as
 * well as its last. When the
 * module asks to be alone, nothing is written down while another app is recording either: what
 * is said then is meant for that app. The system tells of each recording as it starts and stops,
 * so that the module can say the listening is paused before anything is said to it.
 */
final class WakeEars {
  static final int SAMPLE_RATE = 16_000;
  /** 20 ms of signed 16-bit mono. */
  static final int FRAME_BYTES = SAMPLE_RATE / 50 * 2;
  /** Audio kept from before a voice began, in frames (0.8 s). */
  static final int PREROLL_FRAMES = 40;
  /**
   * The start of a stretch held for a near-miss, in frames (3.0 s), preroll included. The wake
   * words are at the start: the recogniser answers at the end of the stretch. A phrase whose
   * wake words come after this window is not in the clip.
   */
  static final int CLIP_FRAMES = 150;
  /**
   * Sound the system holds for us, in frames (2 s): the ear's first look at a voice took up to
   * 0.2 s on an idle lab tablet, and none may be lost on a busy phone.
   */
  static final int BUFFER_FRAMES = 100;
  /** Quiet after a voice that ends the stretch, and the longest stretch, in frames. */
  static final int QUIET_FRAMES = 45, MOST_FRAMES = 50 * 12;
  /**
   * The longest stretch while the app listens or speaks: a dictation is long, and each cut leaves
   * the ears deaf while the recogniser answers.
   */
  static final int MOST_BUSY_FRAMES = 50 * 30;
  /**
   * How long words are still taken after a phrase whose segment has ended, when the room does not
   * go quiet: long enough for a short command in the same breath, short enough that the owner,
   * with a radio on, sees the phrase was heard.
   */
  static final long FOLLOW_MS = 2000;
  /** How many stretches in a row the recogniser may leave unanswered before that is said. */
  static final int MOST_UNANSWERED = 3;
  /** How long the recogniser has to answer once the stretch's audio has ended. */
  static final long ANSWER_MS = 4000;
  /** How soon a microphone that could not be opened is tried again. */
  static final long RETRY_MS = 5000;
  static final String TAG = "WakeEars";

  /** The loudness gate: whether a voice is present, frame by frame. Pure, for tests. */
  static final class Gate {
    /** The quietest level counted as a voice, and how far above the room it must be. */
    static final double FLOOR = 180, RATIO = 2.6;
    /** Frames looked back over, and how many of them must be loud for a voice to have begun. */
    static final int WINDOW = 6, NEEDED = 4;
    double room = 120;
    private final boolean[] recent = new boolean[WINDOW];
    private int at;
    boolean voiced;
    private int quiet;

    /** Root mean square of a frame of little-endian 16-bit samples. */
    static double level(byte[] frame, int length) {
      long sum = 0;
      int count = length / 2;
      for (int i = 0; i + 1 < length; i += 2) {
        int sample = (short) ((frame[i] & 0xff) | (frame[i + 1] << 8));
        sum += (long) sample * sample;
      }
      return count == 0 ? 0 : Math.sqrt((double) sum / count);
    }
    /** Takes one frame's level; answers whether a voice is under way after it. */
    boolean take(double level) {
      boolean loud = level > Math.max(FLOOR, room * RATIO);
      recent[at] = loud;
      at = (at + 1) % WINDOW;
      if (!voiced) {
        // The room's level follows quiet frames only: quickly down, slowly up.
        if (!loud)
          room += (level - room) * (level < room ? 0.2 : 0.02);
        else
          room += (level - room) * 0.002; // a room that has become louder is learned in time
        int count = 0;
        for (boolean r : recent)
          count += r ? 1 : 0;
        if (count >= NEEDED) {
          voiced = true;
          quiet = 0;
        }
      } else {
        quiet = loud ? 0 : quiet + 1;
      }
      return voiced;
    }
    int quietFrames() {
      return quiet;
    }
    void rest() {
      voiced = false;
      quiet = 0;
      java.util.Arrays.fill(recent, false);
    }
  }

  /** Where audio comes from: AudioRecord.read, or the lab's file. */
  interface Source {
    int read(byte[] into, int offset, int length);
  }

  private final Context context;
  private final Handler main = new Handler(Looper.getMainLooper());
  /** What a stretch of speech was written down as, or is so far; called on the main thread. */
  interface Words {
    /**
     * readings: one a line, best first. busy: the app listened or spoke during the stretch.
     * partial: the recogniser's words so far, not its last.
     */
    void heard(String readings, boolean busy, boolean partial);
    /**
     * Whether these readings, of a segment of speech that has ended, are something to act on.
     * first: the stretch's first segment, whose sound is the clip kept for a near-miss.
     */
    boolean carries(String readings, boolean first);

    /** A recognised phrase with following words, never a near miss or a stand-alone command. */
    boolean continuing(String readings);

    /** The account of a stretch that is over, after its words were heard: only while asked for (note). */
    void noted(Map<String, Object> account);
  }
  private final Words heard;
  /** Told, on the main thread, when the ears cannot hear and why ("" when they can again). */
  private final Consumer<String> trouble;
  /** Told, on the main thread, when another app begins (true) or stops (false) recording. */
  private final Consumer<Boolean> elsewhere;
  /** Our own microphone's audio session while it is open, or -1. */
  volatile int own = -1;
  /** What elsewhere was last told; main thread writes it. */
  private volatile boolean crowded;
  private final AudioManager.AudioRecordingCallback recordings = new AudioManager.AudioRecordingCallback() {
    @Override
    public void onRecordingConfigChanged(List<AudioRecordingConfiguration> configs) {
      // Whether the system gives our own microphone the audio while the app's own listen or
      // voice records too: a silenced one hears nothing, and "mic off" with it.
      boolean now = false;
      for (AudioRecordingConfiguration c : configs)
        if (c.getClientAudioSessionId() == own && c.isClientSilenced())
          now = true;
      if (now != silenced) {
        silenced = now;
        HostLog.i(TAG, now ? "the system silenced the ears' microphone" + (held ? " while the app records" : "")
                           : "the ears' microphone hears again");
      }
      judge();
    }
  };
  private volatile boolean open, held, alone;
  /** Whether only phrases with a sound model can be heard now, so the ear stands before the recogniser. */
  private volatile boolean sounded;
  /** Whether the microphone stays open while held: a module registered a busy phrase. */
  private volatile boolean keep;
  /**
   * Whether what holds the audio is this process's own. The system silences another process's
   * recording (the platform recogniser) while ours records, so the ears give way to that.
   */
  private volatile boolean shareable = true;
  /** Whether the system silences our own recording (another capture has the audio). */
  private boolean silenced;
  private volatile ArrayList<String> bias = new ArrayList<>();
  private volatile String language = "";
  private Thread capture;
  private SpeechRecognizer recognizer;
  /** Counts stretches, so a late answer to an old one does nothing. */
  private int stretch;
  private volatile boolean answering;
  private volatile Stretch current;
  private String lastTrouble = "";
  /** How many stretches went to the recogniser, and how long it ran, for the cost report. */
  volatile long stretches, recogniserMs;

  WakeEars(Context context, Words heard, Consumer<String> trouble, Consumer<Boolean> elsewhere) {
    this.context = context.getApplicationContext();
    this.heard = heard;
    this.trouble = trouble;
    this.elsewhere = elsewhere;
  }

  static boolean available(Context context) {
    return SpeechRecognizer.isOnDeviceRecognitionAvailable(context);
  }

  /**
   * The words the recogniser should lean towards, its language ("" for the device's), and
   * whether nothing is to be heard while another app records. sounded: every phrase heard now
   * has a sound model.
   */
  void expect(ArrayList<String> forms, String language, boolean alone, boolean keep, boolean sounded) {
    this.sounded = sounded;
    this.alone = alone;
    this.keep = keep;
    bias = new ArrayList<>(forms);
    this.language = language == null ? "" : language;
    main.post(this::judge);
  }

  /** Whether an account is kept of each stretch that begins from now (StretchNote). */
  void note(boolean on) {
    noting = on;
  }
  private volatile boolean noting;

  void start() {
    if (open)
      return;
    open = true;
    context.getSystemService(AudioManager.class).registerAudioRecordingCallback(recordings, main);
    capture = new Thread(this::run, "wake-ears");
    capture.setDaemon(true);
    capture.start();
    // A recording already under way makes no call of its own.
    main.post(this::judge);
  }

  void stop() {
    if (open)
      context.getSystemService(AudioManager.class).unregisterAudioRecordingCallback(recordings);
    open = false;
    if (capture != null)
      capture.interrupt();
    capture = null;
    main.post(this::dropRecogniser);
    // Nothing is paused once nothing listens.
    main.post(this::judge);
  }

  /** The app itself is listening or speaking (on), or has finished (off). */
  void hold(boolean on, boolean shareable) {
    held = on;
    this.shareable = shareable;
    main.post(this::judge);
  }

  // MARK: Another app's recording

  /** MediaRecorder.AudioSource.HOTWORD, which the platform does not publish. */
  private static final int HOTWORD_SOURCE = 1999;

  /**
   * Whether one recording is somebody else taking down what is said: not this app's own
   * microphone, not the sound the device plays (a screen recording), not the system's own
   * wake word.
   */
  static boolean otherRecorder(int session, int source, int own) {
    // (Nor the app's own dictation microphone, open through hands-free: Mic.)
    return session != own && session != Mic.session && source != MediaRecorder.AudioSource.REMOTE_SUBMIX
        && source != HOTWORD_SOURCE;
  }

  /**
   * Whether another app is recording now; false when the module does not mind, and while the
   * app's own listen or voice has the audio (the recogniser that serves it records in another
   * process).
   */
  private boolean shared() {
    return alone && !held && othersRecording(context, own);
  }

  static boolean othersRecording(Context context, int mine) {
    try {
      AudioManager audio = context.getSystemService(AudioManager.class);
      for (AudioRecordingConfiguration c : audio.getActiveRecordingConfigurations())
        if (otherRecorder(c.getClientAudioSessionId(), c.getClientAudioSource(), mine))
          return true;
    } catch (RuntimeException unknown) {
      // Not knowing is not another app: the phrase is still heard.
      HostLog.w(TAG, "could not ask who is recording: " + unknown);
    }
    return false;
  }

  /** Main thread: tells of a change in whether another app is recording. */
  private void judge() {
    // A microphone the system has silenced hears nothing, whoever has the sound: said too.
    boolean now = open && (shared() || (silenced && !held));
    if (now == crowded)
      return;
    crowded = now;
    HostLog.i(TAG, now ? "another app is recording: no phrase is heard" : "phrases are heard again");
    elsewhere.accept(now);
  }

  // MARK: Capture thread

  /** One stretch of speech on its way to the recogniser. */
  private static final class Stretch {
    final int id;
    final BlockingQueue<byte[]> frames = new ArrayBlockingQueue<>(400);
    final ParcelFileDescriptor read, write;
    /** The stretch's sound, kept only while a module asked for it (Takes.listens). */
    final java.io.ByteArrayOutputStream kept = Takes.listens() ? new java.io.ByteArrayOutputStream() : null;
    /** The first {@link #CLIP_FRAMES} of this stretch, preroll included. Memory only. */
    final java.io.ByteArrayOutputStream head = new java.io.ByteArrayOutputStream();
    volatile int headCount;
    volatile boolean ended;
    /** The app listened or spoke during this stretch: only busy phrases are heard in it. */
    volatile boolean busy;
    /** What is told of this stretch once it is over, or null when nobody asked. */
    volatile StretchNote note;
    /** Where the segment that carries a phrase begins and ends in kept, in bytes (0, 0: all of it). */
    int from, to;
    Stretch(int id) throws IOException {
      this.id = id;
      ParcelFileDescriptor[] pipe = ParcelFileDescriptor.createPipe();
      read = pipe[0];
      write = pipe[1];
    }
  }
  private static final byte[] END = new byte[0];

  private void run() {
    byte[] frame = new byte[FRAME_BYTES];
    PhraseEar ear = null;
    boolean deaf = false; // the ear could not be made: the recogniser hears every voice, as before
    PhraseWatch watch = new PhraseWatch(new PhraseWatch.Ear() {
      @Override
      public void reset() {}
      @Override
      public boolean take(byte[] frame) {
        return true;
      }
    });
    Gate gate = new Gate();
    Takes.Room room = new Takes.Room();
    AudioRecord record = null;
    Source source = null;
    Stretch mine = null;
    // The reader of the app's own microphone, while the ears hear through it.
    Mic.Tap app = null;
    int length = 0, opened = 0;
    long began = 0;
    try {
      while (open && !Thread.currentThread().isInterrupted()) {
        if (held && !(keep && shareable)) {
          // The microphone is the app's own listen's, or a reply is being spoken.
          if (record != null) {
            release(record);
            record = null;
            own = -1;
            HostLog.i(TAG, "the ears' own microphone closed");
          }
          if (app != null) {
            app.close();
            app = null;
            HostLog.i(TAG, "the ears left the app's microphone");
          }
          source = null;
          if (mine != null) {
            abandon(mine, "the app began to listen or speak");
            mine = null;
          }
          gate.rest();
          room = new Takes.Room();
          watch.clear();
          heardAt = SystemClock.elapsedRealtime(); // resting on purpose is not a dead microphone
          Thread.sleep(100);
          continue;
        }
        // The app's microphone opened: ours goes, so there is never a second recorder.
        // (A lab's file stands for that microphone, and gives way the same.)
        if (source != null && app == null && Mic.running()) {
          if (record != null) {
            release(record);
            record = null;
            own = -1;
            HostLog.i(TAG, "the ears' own microphone closed");
          }
          source = null;
        }
        if (source == null) {
          app = Mic.alongside();
          if (app != null) {
            source = app::read;
            HostLog.i(TAG, "the ears hear through the app's microphone");
          } else {
            source = labSource(context, "lab-wake");
          }
          if (source == null) {
            record = openRecord();
            if (record == null) {
              say("the microphone could not be opened");
              Thread.sleep(RETRY_MS);
              continue;
            }
            PowerMeter.microphone.start();
            source = record::read;
            opened = 0;
            HostLog.i(TAG, "the ears' own microphone open");
          }
          say("");
        }
        int got = 0;
        boolean closed = false;
        while (got < FRAME_BYTES) {
          int n = source.read(frame, got, FRAME_BYTES - got);
          if (n <= 0) {
            if (app == null)
              throw new IOException("the microphone stopped (" + n + ")");
            closed = true;
            break;
          }
          got += n;
        }
        if (closed) {
          // The app's microphone closed: the ears open their own again.
          app.close();
          app = null;
          source = null;
          continue;
        }
        heardAt = SystemClock.elapsedRealtime();
        double level = Gate.level(frame, FRAME_BYTES);
        gate.room = room.take(level);
        boolean voiced = gate.take(level);
        // A second after the microphone opens, once: the log then shows whether this device
        // counts anything besides our own microphone as another app's.
        if (record != null && ++opened == 50)
          HostLog.i(TAG, "microphone open; another app recording: " + shared());
        if (mine == null) {
          // Behind the app only a phrase with a sound model is heard: its ear goes first.
          boolean alongside = app != null || held;
          boolean eared = sounded && !alongside && !deaf;
          if (eared && ear == null) {
            try {
              ear = new PhraseEar(context);
              watch = new PhraseWatch(ear);
              HostLog.i(TAG, "a phrase is listened for by its sound first");
            } catch (IOException | RuntimeException | LinkageError none) {
              HostLog.e(TAG, "no sound model: every voice goes to the recogniser", none);
              deaf = true;
              eared = false;
            }
          }
          if (!eared)
            watch.rest(); // the app came to the front mid-voice: the recogniser hears it from here
          boolean over = gate.quietFrames() >= QUIET_FRAMES;
          List<byte[]> first = watch.take(frame.clone(), eared && voiced, over, !answering);
          if (eared) {
            if (first == null) {
              if (over && !watch.active())
                gate.rest();
              continue;
            }
          } else {
            if (!voiced)
              continue;
            if (answering) {
              gate.rest(); // the recogniser is still on the last stretch
              continue;
            }
            first = watch.last(PREROLL_FRAMES);
          }
          watch.clear();
          if (shared()) {
            gate.rest();
            continue;
          }
          mine = begin();
          if (mine == null) {
            gate.rest();
            continue;
          }
          mine.busy = held;
          if (mine.note != null)
            mine.note.mic(microphone(record, app != null));
          for (byte[] earlier : first) {
            mine.frames.offer(earlier);
            keep(mine, earlier);
            keepHead(mine, earlier);
          }
          // Behind an ear the replay counts, or a noisy room's false notices would each cost more.
          length = eared ? first.size() : 0;
          began = SystemClock.elapsedRealtime();
          continue;
        }
        heardAt = SystemClock.elapsedRealtime();
        if (held) {
          mine.busy = true;
        } else if (mine.busy) {
          // The app has finished: this stretch hears only the busy phrases, and in a noisy place
          // it would last half a minute, deaf to the others. The next one hears them all.
          abandon(mine, "the app finished listening or speaking");
          mine = null;
          gate.rest();
          continue;
        }
        if (!mine.frames.offer(frame.clone()))
          HostLog.w(TAG, "the recogniser fell behind; audio dropped");
        keep(mine, frame);
        keepHead(mine, frame);
        if (mine.note != null)
          mine.note.sound(level, gate.room);
        length++;
        if (mine.ended || gate.quietFrames() >= QUIET_FRAMES || length >= (mine.busy ? MOST_BUSY_FRAMES : MOST_FRAMES)) {
          // Another app may have begun recording during the stretch.
          if (shared())
            abandon(mine, "another app began to record");
          else
            finish(mine, gate.quietFrames() >= QUIET_FRAMES ? "quiet" : mine.ended ? "the recogniser had enough" : "at its longest");
          recogniserMs += SystemClock.elapsedRealtime() - began;
          mine = null;
          gate.rest();
        }
      }
    } catch (InterruptedException stopping) {
      // stop()
    } catch (IOException | RuntimeException problem) {
      HostLog.e(TAG, "capture ended", problem);
      say(String.valueOf(problem.getMessage()));
      if (open) {
        // The microphone went away (another app took it, the route changed): try again.
        main.postDelayed(() -> {
          if (open && capture != null && !capture.isAlive()) {
            capture = new Thread(this::run, "wake-ears");
            capture.setDaemon(true);
            capture.start();
          }
        }, RETRY_MS);
      }
    } finally {
      if (record != null) {
        release(record);
        own = -1;
      }
      if (app != null)
        app.close();
      if (ear != null)
        ear.close();
      if (mine != null)
        abandon(mine, "the listening stopped");
    }
  }

  /** Which microphone is heard through now, in words, for a stretch's account. */
  private String microphone(AudioRecord record, boolean app) {
    if (app)
      return "the app's dictation microphone";
    if (record == null)
      return "a lab file";
    AudioDeviceInfo from = record.getRoutedDevice();
    String device = from == null ? "unknown" : switch (from.getType()) {
      case AudioDeviceInfo.TYPE_BUILTIN_MIC -> "the phone's microphones";
      case AudioDeviceInfo.TYPE_BLUETOOTH_SCO, AudioDeviceInfo.TYPE_BLE_HEADSET -> "a Bluetooth microphone";
      default -> "device type " + from.getType();
    };
    return "VOICE_RECOGNITION (unprocessed), " + device + (silenced ? ", silenced by the system" : "");
  }

  private static void keep(Stretch s, byte[] frame) {
    if (s.kept != null)
      s.kept.write(frame, 0, frame.length);
  }

  /** Copies one frame into the clip until it is full. The caller's buffer is reused. */
  private static void keepHead(Stretch s, byte[] frame) {
    if (s.headCount >= CLIP_FRAMES)
      return;
    s.head.write(frame, 0, frame.length);
    s.headCount++;
  }

  /** The sound of the stretch last written down, or null when none was asked to be kept. */
  byte[] sound() {
    return sound;
  }
  private volatile byte[] sound;

  /**
   * The start of the stretch whose words are being heard now, or null. One ask takes it: a
   * second ask, any later one, or a stretch another app interrupted, has nothing. Memory only.
   */
  byte[] takeClip() {
    byte[] held = clip;
    clip = null;
    return held == null || held.length == 0 ? null : held;
  }
  private byte[] clip;

  private void say(String what) {
    main.post(() -> {
      if (what.equals(lastTrouble))
        return;
      lastTrouble = what;
      trouble.accept(what);
    });
  }

  private AudioRecord openRecord() {
    int minimum = AudioRecord.getMinBufferSize(
        SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
    AudioRecord r;
    try {
      r = new AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, SAMPLE_RATE,
          AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
          Math.max(minimum, FRAME_BYTES * BUFFER_FRAMES));
    } catch (SecurityException | IllegalArgumentException problem) {
      return null;
    }
    if (r.getState() != AudioRecord.STATE_INITIALIZED) {
      r.release();
      return null;
    }
    // Known before it starts: the system tells of this recording too.
    own = r.getAudioSessionId();
    try {
      r.startRecording();
    } catch (IllegalStateException taken) {
      r.release();
      return null;
    }
    if (r.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) {
      r.release();
      return null;
    }
    return r;
  }

  private static void release(AudioRecord record) {
    PowerMeter.microphone.stop();
    try {
      record.stop();
    } catch (IllegalStateException alreadyStopped) {
      // Released either way.
    }
    record.release();
  }

  /**
   * A lab build only: the microphone as a file the test put in the app's files (name.pcm, for
   * this microphone lab-wake.pcm; 16 kHz 16-bit mono), played at the speed it was spoken each time the file changes, with
   * silence between, so a test says a phrase without a sound being made.
   */
  static Source labSource(Context context, String name) {
    if (!BuildConfig.LAB)
      return null;
    File file = new File(context.getFilesDir(), name + ".pcm");
    File marker = new File(context.getFilesDir(), name);
    if (!file.isFile() && !marker.exists())
      return null;
    return new Source() {
      byte[] audio = new byte[0];
      int at;
      long stamp, next = SystemClock.elapsedRealtime();
      @Override
      public int read(byte[] into, int offset, int length) {
        long wait = next - SystemClock.elapsedRealtime();
        if (wait > 0) {
          try {
            Thread.sleep(wait);
          } catch (InterruptedException stopping) {
            Thread.currentThread().interrupt();
            return -1;
          }
        }
        next += length * 1000L / (SAMPLE_RATE * 2);
        if (at >= audio.length && file.isFile() && file.lastModified() != stamp) {
          try {
            stamp = file.lastModified();
            audio = Files.readAllBytes(file.toPath());
            at = 0;
            // (A lab journey measures how soon a phrase is heard from here.)
            HostLog.d(TAG, "lab audio began: " + audio.length + " bytes");
          } catch (IOException unreadable) {
            audio = new byte[0];
          }
        }
        int n = Math.min(length, audio.length - at);
        if (n > 0)
          System.arraycopy(audio, at, into, offset, n);
        java.util.Arrays.fill(into, offset + Math.max(n, 0), offset + length, (byte) 0);
        at += Math.max(n, 0);
        return length;
      }
    };
  }

  // MARK: Stretches and the recogniser

  private Stretch begin() {
    Stretch s;
    try {
      s = new Stretch(++stretch);
    } catch (IOException noPipe) {
      HostLog.e(TAG, "no pipe for the recogniser", noPipe);
      return null;
    }
    if (noting)
      s.note = new StretchNote(System.currentTimeMillis(), SystemClock.elapsedRealtime());
    current = s;
    answering = true;
    stretches++;
    if (BuildConfig.LAB)
      HostLog.d(TAG, "stretch " + s.id + " began");
    Thread writer = new Thread(() -> {
      try (OutputStream out = new ParcelFileDescriptor.AutoCloseOutputStream(s.write)) {
        while (true) {
          byte[] frame = s.frames.take();
          if (frame == END)
            break;
          out.write(frame);
        }
      } catch (IOException | InterruptedException closed) {
        // The recogniser shut its end: the stretch is over.
        s.ended = true;
      }
    }, "wake-ears-audio");
    writer.setDaemon(true);
    writer.start();
    main.post(() -> listen(s));
    return s;
  }

  /** The stretch's audio has ended: the recogniser is given a moment to answer. */
  private void finish(Stretch s, String how) {
    s.ended = true;
    over(s, how);
    // The tail still waiting to be written is kept: only a full queue is emptied for the end.
    if (!s.frames.offer(END)) {
      s.frames.clear();
      s.frames.offer(END);
    }
    main.postDelayed(() -> {
      if (current == s && answering) {
        HostLog.w(TAG, "the recogniser did not answer");
        dropRecogniser();
        unanswered();
        trouble(s, "the recogniser did not answer");
        settle(s, null);
      }
    }, ANSWER_MS);
  }

  /**
   * Main thread: a busy phrase was heard in the partial words of the stretch now being heard. Its
   * last words are not wanted (the phrase is not heard twice), so the stretch is given up.
   */
  void cut() {
    Stretch s = current;
    if (s == null)
      return;
    // At once, not posted: the recogniser's last answer may already be on its way.
    if (recognizer != null)
      recognizer.cancel();
    abandon(s, "a phrase was taken from the words on the way");
    settle(s, null);
  }

  /** Main thread: the stretch has said enough, whatever sound goes on. */
  private void conclude(Stretch s, String text) {
    over(s, "a phrase was taken");
    if (recognizer != null)
      recognizer.cancel();
    settle(s, text);
    s.frames.clear();
    s.frames.offer(END);
  }

  private static void over(Stretch s, String how) {
    if (s.note != null)
      s.note.over(how, SystemClock.elapsedRealtime());
  }

  private static void trouble(Stretch s, String why) {
    if (s.note != null)
      s.note.trouble(why);
  }

  private void abandon(Stretch s, String why) {
    s.ended = true;
    over(s, why);
    // Another app's audio, or a stretch given up, is not a clip to send on.
    s.headCount = 0;
    s.frames.clear();
    s.frames.offer(END);
    main.post(() -> {
      if (current == s && answering) {
        if (recognizer != null)
          recognizer.cancel();
        settle(s, null);
      }
    });
  }

  private void settle(Stretch s, String text) {
    if (BuildConfig.LAB)
      HostLog.d(TAG, "stretch " + s.id + " settled, current " + (current == s) + ", words "
          + (text != null && !text.isEmpty()) + ", open " + open + ", held " + held);
    if (current != s)
      return;
    PowerMeter.recogniser.stop();
    current = null;
    answering = false;
    s.ended = true;
    try {
      s.read.close();
    } catch (IOException ignored) {
      // Closed already.
    }
    // Whose voice said the phrase is judged by its own segment, not by the talk after it.
    byte[] kept = s.kept == null ? null : s.kept.toByteArray();
    sound = kept == null || s.to <= s.from ? kept
        : java.util.Arrays.copyOfRange(kept, s.from, Math.min(s.to, kept.length));
    boolean busy = s.busy || held;
    boolean heardNow = text != null && !text.isEmpty() && open && (!busy || (keep && shareable));
    if (heardNow) {
      // The clip is there only while these words are being heard: a near-miss takes it, and
      // anything else lets it go.
      clip = s.headCount > 0 ? s.head.toByteArray() : null;
      try {
        heard.heard(text, busy, false);
      } finally {
        clip = null;
      }
    } else if (text != null && !text.isEmpty()) {
      trouble(s, "not looked at: the app was listening or speaking");
    }
    if (s.note != null) {
      Map<String, Object> account = s.note.account(heardNow ? text : null, SystemClock.elapsedRealtime());
      account.put("busy", busy);
      heard.noted(account);
    }
  }

  /** When sound last reached the ears (elapsedRealtime), 0 before any: whether they truly hear. */
  volatile long heardAt;
  private int left;

  private void unanswered() {
    if (++left == MOST_UNANSWERED)
      say("speech recognition is not answering");
  }

  private void answered() {
    if (left >= MOST_UNANSWERED)
      say("");
    left = 0;
  }

  private void dropRecogniser() {
    PowerMeter.recogniser.stop();
    if (recognizer != null) {
      try {
        recognizer.destroy();
      } catch (RuntimeException gone) {
        // Its service died first.
      }
    }
    recognizer = null;
  }

  private void listen(Stretch s) {
    if (current != s || !open)
      return;
    try {
      if (recognizer == null)
        recognizer = SpeechRecognizer.createOnDeviceSpeechRecognizer(context);
      recognizer.setRecognitionListener(new Answers(s));
      recognizer.startListening(request(context, s.read, language, bias));
      PowerMeter.recogniser.start();
    } catch (RuntimeException problem) {
      HostLog.e(TAG, "the recogniser would not start", problem);
      dropRecogniser();
      trouble(s, "the recogniser would not start");
      settle(s, null);
      say("speech recognition is not available on this device");
    }
  }

  /**
   * What the recogniser is asked for one stretch of 16 kHz speech read from a pipe. A module's
   * take is heard through the same request (Takes), so a test of a take is a test of this.
   */
  static Intent request(Context context, ParcelFileDescriptor read, String language, ArrayList<String> lean) {
    Intent intent = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH);
    intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM);
    intent.putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, context.getPackageName());
    // The device's recogniser often closes a stretch fed from a pipe with an empty final: what
    // it wrote on the way is then all there is, so the partials are asked for and kept.
    intent.putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true);
    intent.putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 3);
    if (!language.isEmpty())
      intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, language);
    intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE, read);
    intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_CHANNEL_COUNT, 1);
    intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_ENCODING, AudioFormat.ENCODING_PCM_16BIT);
    intent.putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_SAMPLING_RATE, SAMPLE_RATE);
    if (!lean.isEmpty())
      intent.putStringArrayListExtra(RecognizerIntent.EXTRA_BIASING_STRINGS, lean);
    return intent;
  }

  /**
   * The readings the recogniser offers, one a line, its best first. PhraseMatch.first hears the
   * first, and another when the first is a confirm spelling. "" when it has no best one.
   */
  static String readings(Bundle results) {
    ArrayList<String> texts =
        results == null ? null : results.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
    if (texts == null || texts.isEmpty() || texts.get(0) == null || texts.get(0).trim().isEmpty())
      return "";
    StringBuilder all = new StringBuilder(texts.get(0).replace('\n', ' '));
    for (String other : texts.subList(1, texts.size()))
      all.append('\n').append(other == null ? "" : other.replace('\n', ' '));
    return all.toString();
  }

  private final class Answers implements RecognitionListener {
    final Stretch s;
    /** What was written before the final, past the recogniser's own pauses. */
    final Segments said;
    private int mark;
    Answers(Stretch s) {
      this.s = s;
      said = new Segments(r -> !s.busy && !held && heard.carries(r, first()));
    }
    private boolean first() {
      return said.finished() <= 1;
    }
    @Override
    public void onResults(Bundle results) {
      answered();
      String last = readings(results);
      if (s.note != null)
        s.note.written(last);
      settle(s, said.result(last));
    }
    @Override
    public void onError(int error) {
      if (BuildConfig.LAB)
        HostLog.d(TAG, "stretch " + s.id + " error " + error);
      if (current != s)
        return;
      trouble(s, error == SpeechRecognizer.ERROR_NO_MATCH ? "the recogniser made out no words"
          : error == SpeechRecognizer.ERROR_SPEECH_TIMEOUT ? "the recogniser heard no speech" : "recogniser error " + error);
      if (error != SpeechRecognizer.ERROR_NO_MATCH && error != SpeechRecognizer.ERROR_SPEECH_TIMEOUT) {
        HostLog.w(TAG, "recogniser error " + error);
        // A recogniser that refused or broke is made anew for the next stretch.
        dropRecogniser();
        if (error == SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE
            || error == SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED
            || error == SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS
            || error == SpeechRecognizer.ERROR_CANNOT_LISTEN_TO_DOWNLOAD_EVENTS)
          say("speech recognition is not available on this device (" + error + ")");
      } else {
        answered();
      }
      settle(s, said.result(""));
    }
    @Override
    public void onReadyForSpeech(Bundle params) {}
    @Override
    public void onBeginningOfSpeech() {}
    @Override
    public void onRmsChanged(float rms) {}
    @Override
    public void onBufferReceived(byte[] buffer) {}
    @Override
    public void onEndOfSpeech() {}
    @Override
    public void onPartialResults(Bundle partial) {
      String now = readings(partial);
      if (now.isEmpty() || current != s)
        return;
      if (BuildConfig.LAB)
        HostLog.d(TAG, "stretch " + s.id + " partial: " + now.replace('\n', '|'));
      answered();
      if (s.note != null)
        s.note.partial(now, SystemClock.elapsedRealtime());
      int ends = s.kept == null ? 0 : s.kept.size(), segments = said.finished();
      boolean phrase = said.partial(now);
      if (phrase) {
        s.from = mark;
        s.to = ends;
      }
      if (said.finished() != segments)
        mark = ends;
      if (open && keep)
        heard.heard(now, s.busy || held, true);
      // Talk or noise may go on for as long as the stretch may last. What follows the phrase is
      // taken for a moment, and then the phrase is acted on.
      if (current != s || s.ended || s.busy || held) return;
      boolean continuing = !said.found() && heard.continuing(now);
      int timer = said.follow(continuing);
      if (timer != 0) {
        if (!said.found()) {
          s.from = mark;
          s.to = ends;
        }
        main.postDelayed(() -> {
          if (current != s || s.ended || s.busy || held) return;
          String words = said.due(timer);
          if (!words.isEmpty()) conclude(s, words);
        }, FOLLOW_MS);
      } else if (!said.found() && !continuing) {
        s.from = s.to = 0;
      }
    }
    @Override
    public void onEvent(int type, Bundle params) {}
  }
}
