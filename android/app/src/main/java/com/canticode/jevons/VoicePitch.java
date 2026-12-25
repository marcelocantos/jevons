// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;

/**
 * How high a voice is: the pitch (fundamental frequency) of the audio a dictation sends, measured
 * here on the device as it goes, and the recogniser's words grouped into spans of speech with
 * the pitch heard in each. The host only measures; the bundle decides from it, and from the
 * recogniser's speaker labels, whether the owner said a span (owner.luau): someone else in the
 * room never lands in the owner's draft (the owner, 2026-12-23).
 *
 * <p>Pitch is YIN (de Cheveigné and Kawahara, 2002) on the audio halved to 8 kHz, a 25 ms window
 * every 20 ms: plain arithmetic, offline, nothing kept but the numbers, and the audio itself is
 * never stored. The times are those of the audio the recogniser was sent, so they line up with
 * the start and end it gives each word.
 */
final class VoicePitch {
  private VoicePitch() {}

  /** One estimate every HOP_MS of audio. */
  static final int HOP_MS = 20;
  /** The audio is halved to this rate before it is measured. */
  static final int RATE = HostedSpeech.SAMPLE_RATE / 2;
  static final int HOP = RATE * HOP_MS / 1000;
  /** The window: 25 ms. */
  static final int WINDOW = RATE / 40;
  /** The range of a speaking voice, low man to high woman or child. */
  static final int MIN_HZ = 60, MAX_HZ = 400;
  static final int MAX_LAG = RATE / MIN_HZ, MIN_LAG = RATE / MAX_HZ;
  /** YIN's threshold on the normalised difference: below it, the window is voiced. */
  static final double THRESHOLD = 0.15;
  /** Above this the window is not voiced at all (noise, breath, a hiss). */
  static final double UNVOICED = 0.3;
  /** Quieter than this (RMS, of 32768) is no voice: silence and the room. */
  static final double QUIET = 120;

  /**
   * The pitch of x[at, at + WINDOW + MAX_LAG) in Hz, or 0 when it is not a voice: too quiet, or
   * no period in it.
   */
  static double estimate(short[] x, int at) {
    double energy = 0;
    for (int j = 0; j < WINDOW; j++)
      energy += (double) x[at + j] * x[at + j];
    if (Math.sqrt(energy / WINDOW) < QUIET)
      return 0;
    double[] d = new double[MAX_LAG + 2];
    for (int lag = 1; lag <= MAX_LAG + 1; lag++) {
      double sum = 0;
      for (int j = 0; j < WINDOW; j++) {
        double diff = x[at + j] - x[at + j + lag];
        sum += diff * diff;
      }
      d[lag] = sum;
    }
    // Cumulative mean normalised difference.
    double running = 0;
    double[] n = new double[MAX_LAG + 2];
    n[0] = 1;
    for (int lag = 1; lag <= MAX_LAG + 1; lag++) {
      running += d[lag];
      n[lag] = running == 0 ? 1 : d[lag] * lag / running;
    }
    int best = -1;
    for (int lag = MIN_LAG; lag <= MAX_LAG; lag++) {
      if (n[lag] < THRESHOLD) {
        while (lag + 1 <= MAX_LAG && n[lag + 1] < n[lag])
          lag++;
        best = lag;
        break;
      }
    }
    if (best < 0) {
      // No dip under the threshold: the deepest one, if it is deep enough to be a voice.
      for (int lag = MIN_LAG; lag <= MAX_LAG; lag++)
        if (best < 0 || n[lag] < n[best])
          best = lag;
      if (n[best] > UNVOICED)
        return 0;
    }
    // The dip's bottom between samples.
    double shift = 0;
    if (best > MIN_LAG && best < MAX_LAG) {
      double a = n[best - 1], b = n[best], c = n[best + 1];
      double bend = a - 2 * b + c;
      if (bend > 0)
        shift = 0.5 * (a - c) / bend;
    }
    return RATE / (best + shift);
  }

  /**
   * The pitch of one stream of audio, as it is sent: an estimate every HOP_MS, 0 where it was
   * not a voice. Written by the capture thread, read by the main one.
   */
  static final class Track {
    private short[] audio = new short[RATE * 4];
    private int length;
    /** Samples dropped from the front of audio, already measured past. */
    private long dropped;
    private float[] hz = new float[512];
    private int count;
    private int odd;
    private boolean half;

    /** One frame of 16 kHz, 16-bit little-endian mono audio, in the order it was sent. */
    synchronized void add(byte[] pcm) {
      for (int i = 0; i + 1 < pcm.length; i += 2) {
        int sample = (short) ((pcm[i] & 0xff) | (pcm[i + 1] << 8));
        if (!half) {
          odd = sample;
          half = true;
          continue;
        }
        // Two samples become one: their mean, a gentle low-pass before the halving.
        if (length == audio.length)
          audio = Arrays.copyOf(audio, audio.length * 2);
        audio[length++] = (short) ((odd + sample) / 2);
        half = false;
      }
      // Measure every window that is whole.
      while (true) {
        long start = (long) count * HOP;
        int at = (int) (start - dropped);
        if (at + WINDOW + MAX_LAG + 1 > length)
          break;
        if (count == hz.length)
          hz = Arrays.copyOf(hz, hz.length * 2);
        hz[count++] = (float) estimate(audio, at);
      }
      // Keep only what the next window needs.
      int keep = (int) ((long) count * HOP - dropped);
      if (keep > RATE) {
        System.arraycopy(audio, keep, audio, 0, length - keep);
        length -= keep;
        dropped += keep;
      }
    }

    /** The audio measured so far, in milliseconds. */
    synchronized double measuredMs() {
      return (double) count * HOP_MS;
    }

    /**
     * The voice in [fromMs, toMs): {median Hz of the voiced windows, seconds voiced}. A window is
     * placed at its centre.
     */
    synchronized double[] span(double fromMs, double toMs) {
      double centre = WINDOW * 500.0 / RATE;
      int first = (int) Math.max(0, Math.ceil((fromMs - centre) / HOP_MS));
      int last = (int) Math.min(count - 1, Math.floor((toMs - centre) / HOP_MS));
      float[] voiced = new float[Math.max(0, last - first + 1)];
      int n = 0;
      for (int i = first; i <= last; i++)
        if (hz[i] > 0)
          voiced[n++] = hz[i];
      if (n == 0)
        return new double[] {0, 0};
      Arrays.sort(voiced, 0, n);
      double median = n % 2 == 1 ? voiced[n / 2] : (voiced[n / 2 - 1] + voiced[n / 2]) / 2.0;
      return new double[] {median, n * HOP_MS / 1000.0};
    }
  }

  /** A pause this long between words starts a new span. */
  static final double PAUSE_MS = 450;

  /**
   * One listen's words with their times: the recogniser's final tokens, kept as records bring
   * them (tokens_from, tokens_final), and its provisional tail (tokens_partial), against the
   * pitch of the stream they came from. A new stream (a hands-free wait that opens again) starts
   * a new timeline.
   */
  static final class Timeline {
    private Track track = new Track();
    private final List<Map<String, Object>> finals = new ArrayList<>();
    private List<Map<String, Object>> partial = new ArrayList<>();
    /** The times can no longer be trusted (a relay mended mid-dictation): no pitch from here. */
    private boolean untimed;

    /** The link that carries the audio to a recogniser, its pitch measured on the way. */
    VoiceLink measured(VoiceLink link) {
      Track mine = new Track();
      synchronized (this) {
        track = mine;
        finals.clear();
        partial = new ArrayList<>();
      }
      return new VoiceLink() {
        @Override public void start(Map<String, Object> start) {
          link.start(start);
        }
        @Override public void audio(byte[] frame) {
          link.audio(frame);
          mine.add(frame);
        }
        @Override public void stop() {
          link.stop();
        }
        @Override public void ended() {
          link.ended();
        }
        @Override public boolean mending() {
          return link.mending();
        }
        @Override public void close() {
          link.close();
        }
      };
    }

    synchronized void untimed() {
      untimed = true;
    }

    /** Takes a text record's tokens. False when it carried none. */
    synchronized boolean take(Map<String, Object> message) {
      if (!message.containsKey("tokens_from") && !message.containsKey("tokens_partial"))
        return false;
      int from = (int) num(message.get("tokens_from"), finals.size());
      // A recogniser that started again (the relay's retry) says so by counting from fewer.
      while (finals.size() > from)
        finals.remove(finals.size() - 1);
      for (Object o : list(message.get("tokens_final")))
        if (o instanceof Map)
          finals.add(obj(o));
      partial = new ArrayList<>();
      for (Object o : list(message.get("tokens_partial")))
        if (o instanceof Map)
          partial.add(obj(o));
      return true;
    }

    /** Whether there are words with times at all. */
    synchronized boolean any() {
      return !finals.isEmpty() || !partial.isEmpty();
    }

    /**
     * The words as spans of speech: a span ends at a pause of PAUSE_MS or where the recogniser's
     * speaker label changes, always between words. Each is {text, final, from, to, speaker?,
     * hz?, voiced}: its words exactly as written (their concatenation is the whole text), where
     * it was said, the median pitch of its voiced audio and how many seconds were voiced.
     */
    synchronized List<Object> spans() {
      List<Object> out = new ArrayList<>();
      List<Map<String, Object>> all = new ArrayList<>(finals);
      all.addAll(partial);
      int finalCount = finals.size();
      StringBuilder text = null;
      double from = -1, to = -1;
      String speaker = "";
      boolean isFinal = true;
      for (int i = 0; i < all.size(); i++) {
        Map<String, Object> t = all.get(i);
        String piece = s(t, "t");
        boolean timed = t.get("s") instanceof Number && t.get("e") instanceof Number;
        double s = timed ? num(t.get("s"), 0) : -1, e = timed ? num(t.get("e"), 0) : -1;
        String k = s(t, "k");
        boolean word = text == null || piece.isEmpty() || Character.isWhitespace(piece.charAt(0));
        boolean apart = text != null && word && ((timed && to >= 0 && s - to >= PAUSE_MS)
            || (!k.isEmpty() && !speaker.isEmpty() && !k.equals(speaker)));
        if (apart) {
          out.add(span(text.toString(), isFinal, from, to, speaker));
          text = null;
        }
        if (text == null) {
          text = new StringBuilder();
          from = -1;
          to = -1;
          speaker = "";
          isFinal = true;
        }
        text.append(piece);
        if (timed) {
          if (from < 0)
            from = s;
          to = Math.max(to, e);
        }
        if (speaker.isEmpty())
          speaker = k;
        isFinal &= i < finalCount;
      }
      if (text != null)
        out.add(span(text.toString(), isFinal, from, to, speaker));
      return out;
    }

    private Map<String, Object> span(String text, boolean isFinal, double from, double to, String speaker) {
      Map<String, Object> m = map("text", text, "final", isFinal);
      if (!speaker.isEmpty())
        m.put("speaker", speaker);
      if (from >= 0 && to > from) {
        m.put("from", (long) from);
        m.put("to", (long) to);
        if (!untimed && to <= track.measuredMs() + HOP_MS * 3) {
          double[] v = track.span(from, to);
          m.put("voiced", Math.round(v[1] * 100) / 100.0);
          if (v[0] > 0)
            m.put("hz", Math.round(v[0] * 10) / 10.0);
        }
      }
      return m;
    }
  }

  /** The pitch of a stretch of 16 kHz audio (a wake phrase's): {median Hz, seconds voiced}. */
  static double[] of(byte[] pcm) {
    Track t = new Track();
    t.add(pcm);
    return t.span(0, t.measuredMs() + 1000);
  }
}
