// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.speech.RecognitionListener;
import android.speech.SpeechRecognizer;
import android.speech.tts.TextToSpeech;
import android.speech.tts.UtteranceProgressListener;
import android.speech.tts.Voice;
import android.system.ErrnoException;
import android.system.Os;
import java.io.ByteArrayOutputStream;
import java.io.FileDescriptor;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.regex.Pattern;

/**
 * host.takes(op, arg, cb): short recordings a module asks for and names, held in memory, the
 * numbers a speech model makes of them, and a check fitted to those ({@link VoiceCheck}). The
 * host gives the takes no meaning: a module says which are a phrase and which are not, and
 * decides what the answers are for.
 *
 * <pre>
 *   record  {name, mode = "take"}             waits for a voice and holds that one stretch of
 *                                             speech, cut as the always-open microphone cuts
 *                                             it: {name, seconds, voiced}
 *           {name, mode = "stream", seconds,  holds everything for that long, in parts named
 *            part}                            name-000, name-001…: {parts, seconds}
 *   stop                                      ends the recording under way; its call answers
 *                                             {stopped = true}, with what a stream had heard
 *   list    {prefix?}                         the recordings held: {takes = {{name, seconds,
 *                                             at}}, bytes}
 *   delete  {names} | {prefix} | {all},       drops recordings; with numbers = true their
 *           numbers?                          numbers too: {deleted}
 *   synth   {name, text, voice?}              the device's own voice says the text into a take;
 *                                             no sound is made: {name, seconds, voice}
 *   hear    {name}                            the take through the device's recogniser and the
 *                                             registered phrases, as a stretch of speech heard
 *                                             with the app behind: {heard = id | false}
 *   embed   {name}                            the take's numbers, for a module to keep:
 *                                             {rows = base64 of float32s, voice_end}
 *   recall  {name, rows, voice_end}           numbers a module kept are a take again, without
 *                                             its sound: {name}
 *   fit     {yes = names, no = names}         {model, yes, no, missed, passed, ms}
 *   score   {model, names}                    {scores = {name = 0..1}}
 *   check   {on, phrase, model}               a heard `phrase` must also pass the model;
 *           | {off = true} | nothing          answers how it stands
 *   counted                                   what the check did since last asked: {rejected,
 *                                             passed, rejected_at?}; app.on_takes says when
 * </pre>
 *
 * <p>No sound is written anywhere: a recording is in this process's memory until a module drops
 * it or the app ends. What leaves this class is numbers: a take's rows from the speech model, a
 * fit's weights, a score. No call here reaches the network.
 */
final class Takes {
  static final String TAG = "Takes";
  static final Pattern NAME = Pattern.compile("[a-z0-9][a-z0-9._-]{0,63}");
  /** How long the microphone stays open after a recording, for the next to follow without a gap. */
  static final long GRACE_MS = 3000;
  /** Frames at the start of a recording before the room's loudness is known (0.4 s). */
  static final int SETTLE_FRAMES = 20;
  /** The most kept of a voice that began between takes, in frames (5 s). */
  static final int BETWEEN_FRAMES = 250;

  /** How loud the room is: the quietest frame of the last three seconds. */
  static final class Room {
    private final double[] levels = new double[150];
    private int count, at;

    double take(double level) {
      levels[at] = level;
      at = (at + 1) % levels.length;
      count = Math.min(count + 1, levels.length);
      double low = level;
      for (int i = 0; i < count; i++)
        low = Math.min(low, levels[i]);
      return low;
    }
  }
  /** The most a stream keeps, and its usual part, in seconds. */
  static final int MOST_STREAM = 1800, PART = 10;
  /** The most sound held at once (about fifty minutes): past it a recording is refused. */
  static final long MOST_BYTES = 96L << 20;
  /** How long a check may take before the phrase is let through unchecked. */
  static final long CHECK_MS = 2500;

  // MARK: The store

  private static final class Kept {
    final byte[] pcm;
    final long at = System.currentTimeMillis();
    Kept(byte[] pcm) {
      this.pcm = pcm;
    }
  }
  /** A take's numbers: the speech model's rows, and the sample where its voice ends. */
  static final class Numbers {
    final float[][] rows;
    final int voiceEnd;
    Numbers(float[][] rows, int voiceEnd) {
      this.rows = rows;
      this.voiceEnd = voiceEnd;
    }
  }
  /** The recordings and the numbers, by name. Memory only: neither outlives the process. */
  private static final Map<String, Kept> SOUND = new java.util.concurrent.ConcurrentSkipListMap<>();
  private static final Map<String, Numbers> NUMBERS = new java.util.concurrent.ConcurrentHashMap<>();

  static boolean named(String name) {
    return NAME.matcher(name).matches();
  }

  private static void mustBeNamed(String name) {
    if (!named(name))
      throw new IllegalArgumentException("a take's name is lower-case letters, digits, '.', '_' and '-'");
  }

  private static long held() {
    long bytes = 0;
    for (Kept k : SOUND.values())
      bytes += k.pcm.length;
    return bytes;
  }

  /** Holds the samples under the name. Numbers made of an earlier take of that name go. */
  static void save(String name, byte[] pcm, int length) throws IOException {
    mustBeNamed(name);
    if (held() + length > MOST_BYTES)
      throw new IOException("too many recordings are held: finish or delete some");
    SOUND.put(name, new Kept(Arrays.copyOf(pcm, length)));
    NUMBERS.remove(name);
  }

  /** The take's sound as it was recorded, or null when none of that name is held. */
  static byte[] sound(String name) {
    mustBeNamed(name);
    Kept k = SOUND.get(name);
    return k == null ? null : k.pcm;
  }

  /** The take's samples, or null when no sound of that name is held. */
  static short[] read(String name) {
    byte[] raw = sound(name);
    return raw == null ? null : samples(raw);
  }

  static short[] samples(byte[] raw) {
    short[] out = new short[raw.length / 2];
    ByteBuffer.wrap(raw).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer().get(out);
    return out;
  }

  /** {takes = {{name, seconds, at}}, bytes}: every recording, or those whose names begin with prefix. */
  static Map<String, Object> listing(String prefix) {
    List<Object> takes = new ArrayList<>();
    long bytes = 0;
    for (Map.Entry<String, Kept> e : SOUND.entrySet()) {
      bytes += e.getValue().pcm.length;
      if (e.getKey().startsWith(prefix))
        takes.add(map("name", e.getKey(), "seconds", e.getValue().pcm.length / (2.0 * VoiceCheck.RATE), "at",
            (double) e.getValue().at));
    }
    return map("takes", takes, "bytes", (double) bytes);
  }

  /**
   * Drops the recordings named, those with the prefix, or all, and with `numbers` their numbers
   * too; answers how many recordings went.
   */
  static int delete(List<Object> names, String prefix, boolean all, boolean numbers) {
    List<String> going = new ArrayList<>();
    for (Object raw : names)
      going.add(str(raw));
    if (all || !prefix.isEmpty()) {
      for (Map<String, ?> held : Arrays.asList(SOUND, NUMBERS))
        for (String name : held.keySet())
          if (all || name.startsWith(prefix))
            going.add(name);
    }
    int gone = 0;
    for (String name : going) {
      gone += SOUND.remove(name) != null ? 1 : 0;
      if (numbers)
        NUMBERS.remove(name);
    }
    return gone;
  }

  /** The rows as the bytes of little-endian float32s, row after row. */
  static byte[] packed(float[][] rows) {
    ByteBuffer b = ByteBuffer.allocate(rows.length * VoiceCheck.DIM * 4).order(ByteOrder.LITTLE_ENDIAN);
    for (float[] row : rows)
      for (float v : row)
        b.putFloat(v);
    return b.array();
  }

  /** {@link #packed} undone, or null when the bytes are not whole rows. */
  static float[][] unpacked(byte[] raw) {
    if (raw.length % (VoiceCheck.DIM * 4) != 0)
      return null;
    ByteBuffer b = ByteBuffer.wrap(raw).order(ByteOrder.LITTLE_ENDIAN);
    float[][] rows = new float[raw.length / (VoiceCheck.DIM * 4)][VoiceCheck.DIM];
    for (float[] row : rows)
      for (int i = 0; i < row.length; i++)
        row[i] = b.getFloat();
    return rows;
  }

  /**
   * A WAV file's samples as 16 kHz mono (the device voice writes 22 or 24 kHz), or null when it
   * is not 16-bit PCM.
   */
  static short[] wav16k(byte[] wav) {
    if (wav.length < 12 || wav[0] != 'R' || wav[1] != 'I' || wav[8] != 'W')
      return null;
    ByteBuffer b = ByteBuffer.wrap(wav).order(ByteOrder.LITTLE_ENDIAN);
    int channels = 0, rate = 0, bits = 0, at = 12;
    while (at + 8 <= wav.length) {
      int size = b.getInt(at + 4);
      String id = new String(wav, at, 4, java.nio.charset.StandardCharsets.US_ASCII);
      if (id.equals("fmt ") && at + 24 <= wav.length) {
        channels = b.getShort(at + 10);
        rate = b.getInt(at + 12);
        bits = b.getShort(at + 22);
      } else if (id.equals("data")) {
        if (channels < 1 || rate < 8000 || bits != 16)
          return null;
        // Some writers leave the size 0 or -1 until closed: what is there is the data.
        int bytes = size <= 0 || at + 8 + size > wav.length ? wav.length - at - 8 : size;
        int frames = bytes / (2 * channels);
        int count = (int) ((long) frames * VoiceCheck.RATE / rate);
        short[] out = new short[count];
        for (int i = 0; i < count; i++) {
          double where = (double) i * rate / VoiceCheck.RATE;
          int k = Math.min((int) where, frames - 1), next = Math.min(k + 1, frames - 1);
          double part = where - k;
          int a = b.getShort(at + 8 + k * 2 * channels), c = b.getShort(at + 8 + next * 2 * channels);
          out[i] = (short) Math.round(a + (c - a) * part);
        }
        return out;
      }
      at += 8 + Math.max(0, size) + (size & 1);
    }
    return null;
  }

  // MARK: What the always-open microphone is asked (the wake path's hook)

  /** A module's standing wish; null until one asks, and then nothing here runs. */
  private static final class Check {
    String phrase = "";
    VoiceCheck.Model model;
  }
  private static volatile Check check;
  private static volatile String problem = "";
  private static final Handler main = new Handler(Looper.getMainLooper());
  /** Embedding, fitting and scoring, one at a time, never on the main thread. */
  private static final ExecutorService WORK = Executors.newSingleThreadExecutor(r -> {
    Thread t = new Thread(r, "takes");
    t.setDaemon(true);
    return t;
  });
  private static VoiceModel voice;

  /** Whether the always-open microphone should keep each stretch's sound for {@link #stretch}. */
  static boolean listens() {
    return check != null;
  }

  /** On the takes thread only. */
  private static VoiceModel voice(Context context) throws IOException {
    if (voice == null) {
      try {
        voice = new VoiceModel(context.getApplicationContext());
      } catch (LinkageError | RuntimeException broken) {
        throw new IOException("the voice model could not be loaded: " + broken.getMessage());
      }
    }
    return voice;
  }

  /**
   * What has happened since a module last asked (host.takes "counted"): wakes the check turned
   * away and let through. Memory only: the module keeps the totals as facts of the device. Main
   * thread.
   */
  private static long rejected, passed, rejectedAt;
  /** Told when a count changed, so a module that is there can take it at once. */
  private static volatile Runnable counted;

  private static void changed() {
    Runnable tell = counted;
    if (tell != null)
      tell.run();
  }

  /** host.takes("counted"): the counts since the last asking, which are then the module's. */
  static Map<String, Object> counted() {
    Map<String, Object> m = map("rejected", (double) rejected, "passed", (double) passed);
    if (rejectedAt > 0)
      m.put("rejected_at", (double) rejectedAt);
    rejected = passed = rejectedAt = 0;
    return m;
  }

  /**
   * One stretch of speech that carried a phrase: the phrase, the stretch's sound (or null), and
   * what to do if the phrase stands. Called by the always-open microphone's service on the main
   * thread, only while {@link #listens}. The sound is scored and let go; it is kept nowhere. A
   * check that cannot be made lets the phrase through and says why (state().problem): a broken
   * check must never be why the phrase stops working.
   */
  static void stretch(Context context, String phrase, byte[] audio, Runnable go) {
    Check c = check;
    Context app = context.getApplicationContext();
    if (phrase == null)
      return;
    if (c == null || !phrase.equals(c.phrase)) {
      go.run();
      return;
    }
    if (audio == null || audio.length < VoiceCheck.ROW_COVER * 2) {
      problem = "a phrase came with no sound to check";
      go.run();
      return;
    }
    boolean[] settled = {false};
    Runnable late = () -> {
      if (!settled[0]) {
        settled[0] = true;
        problem = "the check took too long";
        HostLog.w(TAG, "check: too slow, the phrase is let through");
        go.run();
      }
    };
    main.postDelayed(late, CHECK_MS);
    WORK.execute(() -> {
      boolean pass = true;
      String why = "";
      try {
        pass = c.model.passes(VoiceCheck.windows(voice(app).embed(samples(audio))));
      } catch (IOException | RuntimeException failed) {
        why = String.valueOf(failed.getMessage());
      }
      boolean passes = pass;
      String trouble = why;
      main.post(() -> {
        if (settled[0])
          return;
        settled[0] = true;
        main.removeCallbacks(late);
        problem = trouble;
        if (!trouble.isEmpty())
          HostLog.w(TAG, "check: could not be made, the phrase is let through: " + trouble);
        if (passes) {
          passed++;
        } else {
          rejected++;
          rejectedAt = System.currentTimeMillis();
        }
        changed();
        HostLog.i(TAG, passes ? "check: the phrase passed" : "check: the phrase was rejected");
        if (passes)
          go.run();
      });
    });
  }

  /** How the standing check is: {on, problem?}. */
  static Map<String, Object> state() {
    Map<String, Object> m = map("on", check != null);
    if (!problem.isEmpty())
      m.put("problem", problem);
    return m;
  }

  /** host.takes("check", spec): sets the standing check, or (no spec) says how it stands. */
  static Map<String, Object> standing(Object raw) {
    if (!(raw instanceof Map))
      return state();
    Map<String, Object> spec = obj(raw);
    Check wanted = null;
    if (!yes(spec.get("off")) && yes(spec.get("on"))) {
      wanted = new Check();
      wanted.phrase = s(spec, "phrase");
      wanted.model = spec.get("model") instanceof Map ? VoiceCheck.Model.from(obj(spec.get("model"))) : null;
      if (wanted.model == null)
        return map("error", "this app cannot use that model");
      if (wanted.phrase.isEmpty())
        return map("error", "a check needs a model and a phrase");
    }
    check = wanted;
    problem = "";
    return state();
  }

  // MARK: A session's calls

  private final PadSession session;
  private final Context context;
  /** Why the app's own always-open microphone is held: a recording, a replay. */
  private final java.util.Set<String> holding = new java.util.HashSet<>();
  private final Runnable release = this::released;
  private void released() {
    if (holding.isEmpty())
      session.busyState.teaching(false);
  }

  Takes(PadSession session) {
    this.session = session;
    context = session.context.getApplicationContext();
    counted = told;
  }
  /** A count changed: the module, if one is running, hears of it (app.on_takes). */
  private final Runnable told = this::tell;
  private void tell() {
    if (session.vm != null && session.vm.defines("on_takes"))
      session.emit("on_takes", state());
  }

  static boolean available(Context context) {
    return context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_MICROPHONE);
  }

  /** Main thread. The always-open microphone gives way at once, and comes back a moment after. */
  private void hold(String why, boolean on) {
    main.removeCallbacks(release);
    if (on) {
      holding.add(why);
      session.busyState.teaching(true);
    } else {
      holding.remove(why);
      main.postDelayed(release, 600);
    }
  }

  Object call(Object op, Object arg, Object callback) {
    Map<String, Object> spec = obj(arg);
    switch (str(op)) {
      case "check":
        return standing(arg);
      case "counted":
        return counted();
      case "stop":
        stop();
        return null;
      case "record":
        record(spec, session.new Answer(callback));
        return null;
      case "hear":
        hear(s(spec, "name"), session.new Answer(callback));
        return null;
      case "synth":
        synth(spec, session.new Answer(callback));
        return null;
      case "list":
        work(callback, () -> listing(s(spec, "prefix")));
        return null;
      case "delete":
        work(callback, () -> {
          int gone = delete(list(spec.get("names")), s(spec, "prefix"), yes(spec.get("all")), yes(spec.get("numbers")));
          return map("deleted", (double) gone);
        });
        return null;
      case "embed":
        work(callback, () -> {
          Numbers n = numbers(s(spec, "name"));
          if (n == null)
            return map("error", "no such take");
          return map("name", s(spec, "name"), "rows", android.util.Base64.encodeToString(packed(n.rows),
              android.util.Base64.NO_WRAP), "voice_end", (double) n.voiceEnd);
        });
        return null;
      case "recall":
        work(callback, () -> {
          mustBeNamed(s(spec, "name"));
          float[][] rows;
          try {
            rows = unpacked(android.util.Base64.decode(s(spec, "rows"), android.util.Base64.DEFAULT));
          } catch (IllegalArgumentException notBase64) {
            rows = null;
          }
          if (rows == null)
            return map("error", "those are not a take's numbers");
          NUMBERS.put(s(spec, "name"), new Numbers(rows, (int) n(spec, "voice_end", 0)));
          return map("name", s(spec, "name"));
        });
        return null;
      case "fit":
        work(callback, () -> fit(spec));
        return null;
      case "score":
        work(callback, () -> score(spec));
        return null;
      default:
        throw new IllegalArgumentException("Unknown takes op " + str(op));
    }
  }

  private interface Work {
    Map<String, Object> get() throws IOException;
  }
  private void work(Object callback, Work work) {
    PadSession.Answer answer = session.new Answer(callback);
    WORK.execute(() -> {
      Map<String, Object> result;
      try {
        result = work.get();
      } catch (IOException | RuntimeException failed) {
        HostLog.w(TAG, "takes: " + failed);
        result = map("error", str(failed.getMessage()));
      }
      answer.send(result);
    });
  }

  void close() {
    if (counted == told)
      counted = null;
    stop();
    if (engine != null)
      engine.shutdown();
    engine = null;
    if (speaking != null)
      ended(speaking, false);
    dropRecogniser();
  }

  // MARK: Fit and score (the takes thread)

  /** The take's numbers: those held, or made now of its sound. Null when there is neither. */
  private Numbers numbers(String name) throws IOException {
    mustBeNamed(name);
    Numbers n = NUMBERS.get(name);
    if (n == null) {
      short[] pcm = read(name);
      if (pcm == null)
        return null;
      n = new Numbers(voice(context).embed(pcm), VoiceCheck.voiceEnd(pcm));
      NUMBERS.put(name, n);
    }
    return n;
  }

  private Map<String, Object> fit(Map<String, Object> spec) throws IOException {
    long began = SystemClock.elapsedRealtime();
    List<VoiceCheck.Clip> yes = new ArrayList<>(), no = new ArrayList<>();
    for (Object raw : list(spec.get("yes"))) {
      Numbers n = numbers(str(raw));
      if (n != null)
        yes.add(VoiceCheck.spoken(n.rows, n.voiceEnd));
    }
    for (Object raw : list(spec.get("no"))) {
      Numbers n = numbers(str(raw));
      if (n != null)
        no.add(new VoiceCheck.Clip(VoiceCheck.windows(n.rows)));
    }
    VoiceCheck.Fit fit = VoiceCheck.fit(yes, no);
    return map("model", fit.model.table(), "yes", (double) yes.size(), "no", (double) no.size(),
        "missed", (double) fit.missed, "passed", (double) fit.passed, "ms",
        (double) (SystemClock.elapsedRealtime() - began));
  }

  private Map<String, Object> score(Map<String, Object> spec) throws IOException {
    VoiceCheck.Model model = VoiceCheck.Model.from(obj(spec.get("model")));
    if (model == null)
      return map("error", "this app cannot use that model");
    Map<String, Object> scores = new LinkedHashMap<>();
    for (Object raw : list(spec.get("names"))) {
      Numbers n = numbers(str(raw));
      if (n != null)
        scores.put(str(raw), model.score(VoiceCheck.windows(n.rows)));
    }
    return map("scores", scores, "threshold", model.threshold);
  }

  // MARK: Recording

  private static final class Request {
    String name;
    boolean stream;
    int frames, part;
    /** How long a take waits for a voice, in frames; 0 for as long as it takes. */
    int wait;
    PadSession.Answer answer;
  }
  private final Object lock = new Object();
  private Request pending, active;
  private Thread recorder;
  private volatile boolean halt;

  private void record(Map<String, Object> spec, PadSession.Answer answer) {
    Request r = new Request();
    r.name = s(spec, "name");
    r.stream = "stream".equals(s(spec, "mode"));
    r.frames = (int) Math.max(1, Math.min(MOST_STREAM, n(spec, "seconds", 120))) * 50;
    r.part = (int) Math.max(1, Math.min(30, n(spec, "part", PART))) * 50;
    r.wait = (int) Math.max(0, n(spec, "wait", 0)) * 50;
    r.answer = answer;
    if (!named(r.name) || (r.stream && r.name.length() > 56)) {
      answer.error("a take's name is lower-case letters, digits, '.', '_' and '-'");
      return;
    }
    if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
      answer.error(PadSession.DENIED);
      return;
    }
    if (!session.audioAllowed()) {
      answer.error(PadSession.UNAVAILABLE);
      return;
    }
    synchronized (lock) {
      if (pending != null || active != null) {
        answer.error("a recording is under way");
        return;
      }
      pending = r;
      halt = false;
      if (recorder == null) {
        recorder = new Thread(this::capture, "takes-microphone");
        recorder.setDaemon(true);
        recorder.start();
      }
    }
    main.post(() -> hold("recording", true));
  }

  /** Ends the recording under way, and the wait for one. */
  void stop() {
    synchronized (lock) {
      if (recorder != null)
        halt = true;
    }
  }

  private AudioRecord microphone() {
    // As the always-open microphone opens it (WakeEars.openRecord): a take is what that hears.
    int minimum = AudioRecord.getMinBufferSize(
        WakeEars.SAMPLE_RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
    AudioRecord r;
    try {
      r = new AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, WakeEars.SAMPLE_RATE,
          AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT,
          Math.max(minimum, WakeEars.FRAME_BYTES * 25));
    } catch (SecurityException | IllegalArgumentException refused) {
      return null;
    }
    if (r.getState() != AudioRecord.STATE_INITIALIZED) {
      r.release();
      return null;
    }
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

  private void capture() {
    byte[] frame = new byte[WakeEars.FRAME_BYTES];
    ArrayDeque<byte[]> preroll = new ArrayDeque<>();
    WakeEars.Gate gate = new WakeEars.Gate();
    ByteArrayOutputStream kept = new ByteArrayOutputStream();
    AudioRecord record = null;
    Request mine = null;
    Map<String, Object> done = null;
    boolean begun = false;
    int length = 0, parts = 0, waited = 0, settling = SETTLE_FRAMES, since = 0;
    Room room = new Room();
    long idleSince = SystemClock.elapsedRealtime();
    String failed = null;
    try {
      // The always-open microphone lets go first (hold), on the main thread.
      Thread.sleep(150);
      // A lab build's microphone is a file of its own (lab-take.pcm), so what a test says into a
      // take is not also heard by the always-open microphone.
      WakeEars.Source source = WakeEars.labSource(context, "lab-take");
      if (source == null) {
        record = microphone();
        if (record == null)
          throw new IOException("the microphone could not be opened");
        source = record::read;
      }
      while (!halt) {
        int got = 0;
        while (got < frame.length) {
          int n = source.read(frame, got, frame.length - got);
          if (n <= 0)
            throw new IOException("the microphone stopped");
          got += n;
        }
        if (mine == null) {
          synchronized (lock) {
            mine = active = pending;
            pending = null;
          }
          if (mine != null) {
            begun = false;
            length = parts = waited = 0;
            kept.reset();
          }
        }
        double level = WakeEars.Gate.level(frame, frame.length);
        // The gate expects a quiet room and learns a louder one too slowly to cut takes in a
        // car or by a television, where the room itself would pass for a voice that never
        // ends. The room is told to it: the quietest moment of the last few seconds.
        gate.room = room.take(level);
        if (settling > 0) {
          // Until the room is known nothing is cut; what is heard is kept as preroll, so a word
          // begun in these moments is not lost.
          settling--;
          preroll.add(frame.clone());
          if (preroll.size() > WakeEars.PREROLL_FRAMES)
            preroll.remove();
          continue;
        }
        boolean voiced = gate.take(level);
        // How long the voice now speaking has gone on, asked for or not.
        since = voiced ? since + 1 : 0;
        if (mine == null) {
          // Between takes: a voice that began before the next take was asked for is that take,
          // so all of it is still there (to a limit), not only its last moment.
          preroll.add(frame.clone());
          if (preroll.size() > (voiced ? BETWEEN_FRAMES : WakeEars.PREROLL_FRAMES))
            preroll.remove();
          if (voiced && gate.quietFrames() >= WakeEars.QUIET_FRAMES) {
            gate.rest();
            since = 0;
          }
          if (SystemClock.elapsedRealtime() - idleSince > GRACE_MS) {
            // Nothing more was asked for: the microphone is given up, unless a recording was
            // asked for this very moment.
            synchronized (lock) {
              if (pending == null && recorder == Thread.currentThread())
                recorder = null;
            }
            if (recorder != Thread.currentThread())
              break;
          }
          continue;
        }
        if (mine.stream) {
          kept.write(frame, 0, frame.length);
          length++;
          if (length % mine.part == 0 || length >= mine.frames) {
            save(String.format(Locale.ROOT, "%s-%03d", mine.name, parts++), kept.toByteArray(), kept.size());
            kept.reset();
          }
          if (length >= mine.frames) {
            done = map("parts", (double) parts, "seconds", length / 50.0);
          }
        } else if (!begun) {
          preroll.add(frame.clone());
          if (preroll.size() > (voiced ? BETWEEN_FRAMES : WakeEars.PREROLL_FRAMES))
            preroll.remove();
          if (voiced) {
            begun = true;
            length = since;
            for (byte[] earlier : preroll)
              kept.write(earlier, 0, earlier.length);
            preroll.clear();
          } else if (mine.wait > 0 && ++waited >= mine.wait) {
            done = map("silent", true);
          }
        } else {
          kept.write(frame, 0, frame.length);
          length++;
          if (gate.quietFrames() >= WakeEars.QUIET_FRAMES || length >= WakeEars.MOST_FRAMES) {
            save(mine.name, kept.toByteArray(), kept.size());
            done = map("name", mine.name, "seconds", kept.size() / (2.0 * VoiceCheck.RATE),
                "voiced", Math.max(0, length - gate.quietFrames()) / 50.0);
            gate.rest();
            since = 0;
          }
        }
        if (done != null) {
          // The recorder is free before the answer is given: the next take may be asked for at
          // once.
          synchronized (lock) {
            active = null;
          }
          if (BuildConfig.LAB)
            HostLog.d(TAG, "lab take " + mine.name + ": " + done);
          mine.answer.send(done);
          mine = null;
          done = null;
          idleSince = SystemClock.elapsedRealtime();
        }
      }
    } catch (InterruptedException stopping) {
      // Ended below.
    } catch (IOException | RuntimeException problem) {
      HostLog.e(TAG, "recording ended", problem);
      failed = String.valueOf(problem.getMessage());
    } finally {
      if (record != null) {
        try {
          record.stop();
        } catch (IllegalStateException alreadyStopped) {
          // Released either way.
        }
        record.release();
      }
      Request waiting = null;
      synchronized (lock) {
        // A thread that gave the microphone up may already have a successor: its are not ours.
        if (recorder == Thread.currentThread()) {
          waiting = pending;
          pending = null;
          recorder = null;
          halt = false;
        }
        if (mine != null)
          active = null;
      }
      Map<String, Object> ended = failed != null ? map("error", failed) : map("stopped", true);
      if (mine != null) {
        Map<String, Object> last = new LinkedHashMap<>(ended);
        if (mine.stream && failed == null) {
          // What a stopped stream had heard is kept: the owner said it.
          try {
            if (kept.size() >= WakeEars.FRAME_BYTES * 50)
              save(String.format(Locale.ROOT, "%s-%03d", mine.name, parts++), kept.toByteArray(), kept.size());
          } catch (IOException | RuntimeException unsaved) {
            last = map("error", str(unsaved.getMessage()));
          }
          last.put("parts", (double) parts);
          last.put("seconds", length / 50.0);
        }
        mine.answer.send(last);
      }
      if (waiting != null)
        waiting.answer.send(ended);
      main.post(() -> {
        synchronized (lock) {
          if (recorder != null)
            return;
        }
        hold("recording", false);
      });
    }
  }

  // MARK: A take through the recogniser

  private SpeechRecognizer recognizer;
  private boolean hearing;

  private void dropRecogniser() {
    if (recognizer != null) {
      try {
        recognizer.destroy();
      } catch (RuntimeException gone) {
        // Its service died first.
      }
    }
    recognizer = null;
  }

  /**
   * The take is given to the device's recogniser as the always-open microphone gives it a
   * stretch (the same request, the same leaning), and what it writes is matched against the
   * registered phrases as words heard with the app behind are.
   */
  private void hear(String name, PadSession.Answer answer) {
    main.post(() -> {
      WakeService.Config config = WakeService.registered();
      if (config == null) {
        answer.error("not listening");
        return;
      }
      if (hearing) {
        answer.error("a take is being heard");
        return;
      }
      if (!named(name)) {
        answer.error("no such take");
        return;
      }
      hearing = true;
      hold("hearing", true);
      WORK.execute(() -> {
        byte[] pcm = sound(name);
        // A moment for the always-open microphone's own recogniser to let go.
        main.postDelayed(() -> listen(config, pcm, 0, answer), 250);
      });
    });
  }

  private void heard(PadSession.Answer answer, Map<String, Object> result) {
    hearing = false;
    hold("hearing", false);
    answer.send(result);
  }

  private void listen(WakeService.Config config, byte[] pcm, int attempt, PadSession.Answer answer) {
    if (pcm == null) {
      heard(answer, map("error", "no such take"));
      return;
    }
    ParcelFileDescriptor[] pipe;
    try {
      pipe = ParcelFileDescriptor.createPipe();
    } catch (IOException noPipe) {
      heard(answer, map("error", "the take could not be heard"));
      return;
    }
    boolean[] settled = {false};
    Segments said = new Segments(r -> PhraseMatch.first(config.phrases, r, false) != null);
    java.util.function.BiConsumer<String, String> settle = (readings, failure) -> {
      if (settled[0])
        return;
      settled[0] = true;
      try {
        pipe[0].close();
      } catch (IOException ignored) {
        // Closed already.
      }
      if (failure != null) {
        dropRecogniser();
        heard(answer, map("error", failure));
        return;
      }
      PhraseMatch.Hit hit = readings.isEmpty() ? null : PhraseMatch.first(config.phrases, readings, false);
      Map<String, Object> result = map("heard", hit == null ? (Object) false : hit.id);
      if (BuildConfig.LAB) {
        HostLog.d(TAG, "lab hearing: " + readings.replace('\n', '|'));
        result.put("text", readings);
      }
      heard(answer, result);
    };
    try {
      if (recognizer == null)
        recognizer = SpeechRecognizer.createOnDeviceSpeechRecognizer(context);
      Intent intent = WakeEars.request(context, pipe[0], config.language,
          PhraseMatch.forms(config.phrases, false, 100));
      recognizer.setRecognitionListener(new RecognitionListener() {
        private String readings(Bundle results) {
          return WakeEars.readings(results);
        }
        @Override
        public void onResults(Bundle results) {
          settle.accept(said.result(readings(results)), null);
        }
        @Override
        public void onError(int error) {
          if (settled[0])
            return;
          boolean busy = error == SpeechRecognizer.ERROR_RECOGNIZER_BUSY || error == SpeechRecognizer.ERROR_CLIENT;
          if (busy && said.result("").isEmpty() && attempt < 2) {
            // The always-open microphone's recogniser had not yet let go: once more.
            settled[0] = true;
            try {
              pipe[0].close();
            } catch (IOException ignored) {
              // Closed already.
            }
            dropRecogniser();
            main.postDelayed(() -> listen(config, pcm, attempt + 1, answer), 500);
            return;
          }
          // No match is a completed recognition. A broken session, even
          // one that sent partial words, is not a vote against the phrase.
          if (error == SpeechRecognizer.ERROR_NO_MATCH) {
            settle.accept(said.result(""), null);
          } else {
            HostLog.w(TAG, "recogniser error " + error);
            settle.accept("", "the recogniser failed (" + error + "). Try again");
          }
        }
        @Override
        public void onPartialResults(Bundle partial) {
          String now = readings(partial);
          if (!now.isEmpty())
            said.partial(now);
        }
        @Override public void onReadyForSpeech(Bundle params) {}
        @Override public void onBeginningOfSpeech() {}
        @Override public void onRmsChanged(float rms) {}
        @Override public void onBufferReceived(byte[] buffer) {}
        @Override public void onEndOfSpeech() {}
        @Override public void onEvent(int type, Bundle params) {}
      });
      recognizer.startListening(intent);
    } catch (RuntimeException refused) {
      HostLog.e(TAG, "the recogniser would not start", refused);
      try {
        pipe[1].close(); // No writer was started.
      } catch (IOException closed) {
        HostLog.e(TAG, "closing the take pipe", closed);
      }
      settle.accept("", "the recogniser would not start. Try again");
      return;
    }
    Thread writer = new Thread(() -> {
      // At the speed it was spoken, as a stretch arrives: the recogniser's sense of a pause is
      // the clock's.
      long next = SystemClock.elapsedRealtime();
      try (OutputStream out = new ParcelFileDescriptor.AutoCloseOutputStream(pipe[1])) {
        for (int at = 0; at < pcm.length && !settled[0]; at += WakeEars.FRAME_BYTES) {
          out.write(pcm, at, Math.min(WakeEars.FRAME_BYTES, pcm.length - at));
          next += 20;
          long wait = next - SystemClock.elapsedRealtime();
          if (wait > 0)
            Thread.sleep(wait);
        }
      } catch (IOException | InterruptedException closed) {
        // The recogniser shut its end.
      }
    }, "takes-hearing");
    // A service that never reads can block the writer before it reaches EOF.
    long playbackMs = pcm.length * 1000L / (VoiceCheck.RATE * 2);
    main.postDelayed(() -> settle.accept("", "the recogniser did not answer. Try again"),
        playbackMs + WakeEars.ANSWER_MS);
    writer.setDaemon(true);
    writer.start();
  }

  // MARK: The device's own voice into a take

  private TextToSpeech engine;
  private boolean engineReady;
  private Runnable whenReady;
  private String speaking;
  private Runnable spoken, unspoken;

  private void synth(Map<String, Object> spec, PadSession.Answer answer) {
    String name = s(spec, "name"), text = s(spec, "text").trim(), wanted = s(spec, "voice");
    main.post(() -> {
      if (!named(name) || text.isEmpty() || text.length() > 200) {
        answer.error("a name and a few words to say");
        return;
      }
      if (!Speaker.available(context)) {
        answer.error(PadSession.UNAVAILABLE);
        return;
      }
      if (speaking != null || whenReady != null) {
        answer.error("a take is being spoken");
        return;
      }
      Runnable start = () -> say(name, text, wanted, answer);
      if (engine == null) {
        whenReady = start;
        engine = new TextToSpeech(context, status -> main.post(() -> {
          Runnable next = whenReady;
          whenReady = null;
          if (status != TextToSpeech.SUCCESS || engine == null) {
            if (engine != null)
              engine.shutdown();
            engine = null;
            answer.error(PadSession.UNAVAILABLE);
            return;
          }
          engineReady = true;
          engine.setOnUtteranceProgressListener(new UtteranceProgressListener() {
            @Override public void onStart(String id) {}
            @Override
            public void onDone(String id) {
              main.post(() -> ended(id, true));
            }
            @Override
            public void onError(String id) {
              main.post(() -> ended(id, false));
            }
          });
          if (next != null)
            next.run();
        }));
      } else if (engineReady) {
        start.run();
      } else {
        answer.error("a take is being spoken");
      }
    });
  }

  private void ended(String id, boolean done) {
    if (!id.equals(speaking))
      return;
    speaking = null;
    Runnable next = done ? spoken : unspoken;
    spoken = unspoken = null;
    if (next != null)
      next.run();
  }

  private void say(String name, String text, String wanted, PadSession.Answer answer) {
    String voice = "";
    try {
      if (!wanted.isEmpty())
        for (Voice v : engine.getVoices())
          if (v.getName().equals(wanted) && !v.isNetworkConnectionRequired())
            engine.setVoice(v);
      Voice v = engine.getVoice();
      // On this device or not at all: the words are never sent anywhere.
      if (v == null || v.isNetworkConnectionRequired() || (!wanted.isEmpty() && !v.getName().equals(wanted))) {
        answer.error(Speaker.NO_LOCAL_VOICE);
        return;
      }
      voice = v.getName();
    } catch (RuntimeException problem) {
      answer.error(Speaker.NO_LOCAL_VOICE);
      return;
    }
    // TTS seeks back to write the WAV header. Use a seekable memory file:
    // no cache path, even if the engine fails or the process dies mid-word.
    ParcelFileDescriptor wav;
    try {
      FileDescriptor fd = Os.memfd_create("speech", 0);
      try {
        wav = ParcelFileDescriptor.dup(fd);
      } finally {
        Os.close(fd);
      }
    } catch (IOException | ErrnoException failed) {
      HostLog.e(TAG, "opening speech memory", failed);
      answer.error("the words could not be spoken");
      return;
    }
    String used = voice;
    speaking = "take-" + SystemClock.elapsedRealtime();
    unspoken = () -> {
      try {
        wav.close();
      } catch (IOException failed) {
        HostLog.e(TAG, "closing speech memory", failed);
      }
      answer.error("the words could not be spoken");
    };
    spoken = () -> WORK.execute(() -> {
      Map<String, Object> result;
      try (ParcelFileDescriptor.AutoCloseInputStream in = new ParcelFileDescriptor.AutoCloseInputStream(wav)) {
        in.getChannel().position(0);
        short[] said = wav16k(in.readAllBytes());
        if (said == null || said.length < VoiceCheck.RATE / 10)
          throw new IOException("the device's voice wrote nothing that can be used");
        // Quiet either side, as a stretch has: 0.8 s before the voice and 0.9 s after.
        int before = WakeEars.PREROLL_FRAMES * 320, after = WakeEars.QUIET_FRAMES * 320;
        ByteBuffer pcm = ByteBuffer.allocate((before + said.length + after) * 2).order(ByteOrder.LITTLE_ENDIAN);
        pcm.position(before * 2);
        for (short sample : said)
          pcm.putShort(sample);
        save(name, pcm.array(), pcm.capacity());
        result = map("name", name, "seconds", pcm.capacity() / (2.0 * VoiceCheck.RATE), "voice", used);
      } catch (IOException | RuntimeException failed) {
        result = map("error", str(failed.getMessage()));
      }
      answer.send(result);
    });
    try (ParcelFileDescriptor output = wav.dup()) {
      if (engine.synthesizeToFile(text, new Bundle(), output, speaking) != TextToSpeech.SUCCESS)
        ended(speaking, false);
    } catch (IOException | RuntimeException failed) {
      HostLog.e(TAG, "starting speech synthesis", failed);
      if (speaking != null)
        ended(speaking, false);
    }
  }
}
