// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.content.Intent;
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
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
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
 * <p>The microphone is given up while the app itself listens or speaks ({@link #hold}): a
 * dictation has the microphone to itself, and a spoken reply is never written down. When the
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
  /** Quiet after a voice that ends the stretch, and the longest stretch, in frames. */
  static final int QUIET_FRAMES = 45, MOST_FRAMES = 50 * 12;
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
  /** What a stretch of speech was written down as; called on the main thread. */
  private final Consumer<String> heard;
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
      judge();
    }
  };
  private volatile boolean open, held, alone;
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

  WakeEars(Context context, Consumer<String> heard, Consumer<String> trouble, Consumer<Boolean> elsewhere) {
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
   * whether nothing is to be heard while another app records.
   */
  void expect(ArrayList<String> forms, String language, boolean alone) {
    this.alone = alone;
    bias = new ArrayList<>(forms);
    this.language = language == null ? "" : language;
    main.post(this::judge);
  }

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
  void hold(boolean on) {
    held = on;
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
    return session != own && source != MediaRecorder.AudioSource.REMOTE_SUBMIX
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
    boolean now = open && shared();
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
    ArrayDeque<byte[]> preroll = new ArrayDeque<>();
    Gate gate = new Gate();
    Takes.Room room = new Takes.Room();
    AudioRecord record = null;
    Source source = null;
    Stretch mine = null;
    int length = 0, opened = 0;
    long began = 0;
    try {
      while (open && !Thread.currentThread().isInterrupted()) {
        if (held) {
          // The microphone is the app's own listen's, or a reply is being spoken.
          if (record != null) {
            release(record);
            record = null;
            own = -1;
            source = null;
          }
          if (mine != null) {
            abandon(mine);
            mine = null;
          }
          gate.rest();
          room = new Takes.Room();
          preroll.clear();
          Thread.sleep(100);
          continue;
        }
        if (source == null) {
          source = labSource(context, "lab-wake");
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
          }
          say("");
        }
        int got = 0;
        while (got < FRAME_BYTES) {
          int n = source.read(frame, got, FRAME_BYTES - got);
          if (n <= 0)
            throw new IOException("the microphone stopped (" + n + ")");
          got += n;
        }
        double level = Gate.level(frame, FRAME_BYTES);
        gate.room = room.take(level);
        boolean voiced = gate.take(level);
        // A second after the microphone opens, once: the log then shows whether this device
        // counts anything besides our own microphone as another app's.
        if (record != null && ++opened == 50)
          HostLog.i(TAG, "microphone open; another app recording: " + shared());
        if (mine == null) {
          preroll.add(frame.clone());
          if (preroll.size() > PREROLL_FRAMES)
            preroll.remove();
          if (voiced && !answering) {
            if (shared()) {
              gate.rest();
              preroll.clear();
              continue;
            }
            mine = begin();
            if (mine != null) {
              for (byte[] earlier : preroll) {
                mine.frames.offer(earlier);
                keep(mine, earlier);
                keepHead(mine, earlier);
              }
              preroll.clear();
              length = 0;
              began = SystemClock.elapsedRealtime();
            } else {
              gate.rest();
            }
          } else if (voiced) {
            gate.rest(); // the recogniser is still on the last stretch
          }
          continue;
        }
        if (!mine.frames.offer(frame.clone()))
          HostLog.w(TAG, "the recogniser fell behind; audio dropped");
        keep(mine, frame);
        keepHead(mine, frame);
        length++;
        if (mine.ended || gate.quietFrames() >= QUIET_FRAMES || length >= MOST_FRAMES) {
          // Another app may have begun recording during the stretch.
          if (shared())
            abandon(mine);
          else
            finish(mine);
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
      if (mine != null)
        abandon(mine);
    }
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
          Math.max(minimum, FRAME_BYTES * 25));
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
  private void finish(Stretch s) {
    s.ended = true;
    // The tail still waiting to be written is kept: only a full queue is emptied for the end.
    if (!s.frames.offer(END)) {
      s.frames.clear();
      s.frames.offer(END);
    }
    main.postDelayed(() -> {
      if (current == s && answering) {
        HostLog.w(TAG, "the recogniser did not answer");
        dropRecogniser();
        settle(s, null);
      }
    }, ANSWER_MS);
  }

  private void abandon(Stretch s) {
    s.ended = true;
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
    sound = s.kept == null ? null : s.kept.toByteArray();
    if (text != null && !text.isEmpty() && open && !held) {
      // The clip is there only while these words are being heard: a near-miss takes it, and
      // anything else lets it go.
      clip = s.headCount > 0 ? s.head.toByteArray() : null;
      try {
        heard.accept(text);
      } finally {
        clip = null;
      }
    }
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
    /** The latest words written before the final. */
    String soFar = "";
    Answers(Stretch s) {
      this.s = s;
    }
    @Override
    public void onResults(Bundle results) {
      String last = readings(results);
      settle(s, last.isEmpty() ? soFar : last);
    }
    @Override
    public void onError(int error) {
      if (BuildConfig.LAB)
        HostLog.d(TAG, "stretch " + s.id + " error " + error);
      if (current != s)
        return;
      if (error != SpeechRecognizer.ERROR_NO_MATCH && error != SpeechRecognizer.ERROR_SPEECH_TIMEOUT) {
        HostLog.w(TAG, "recogniser error " + error);
        // A recogniser that refused or broke is made anew for the next stretch.
        dropRecogniser();
        if (error == SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE
            || error == SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED
            || error == SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS
            || error == SpeechRecognizer.ERROR_CANNOT_LISTEN_TO_DOWNLOAD_EVENTS)
          say("speech recognition is not available on this device (" + error + ")");
      }
      settle(s, soFar);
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
      if (!now.isEmpty())
        soFar = now;
    }
    @Override
    public void onEvent(int type, Bundle params) {}
  }
}
