// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.FloatBuffer;
import org.tensorflow.lite.Interpreter;

/**
 * Hears one phrase by its sound, as it is said: the speech-embedding model of {@link VoiceModel}
 * run a step at a time, and a small network over its last {@link Head#SPAN} rows (1.5 s). It is
 * set to miss next to nothing and is wrong often, a few times a minute beside a television: it
 * says when the recogniser is worth asking, never that the phrase was said.
 *
 * <p>assets/voice/NOTICE.txt says what the network was fitted on. One thread's.
 */
final class PhraseEar implements PhraseWatch.Ear, AutoCloseable {
  /** The phrases with a sound model, by the name a module gives them (host.phrases sound). */
  static boolean knows(String name) {
    return "hey_jevons".equals(name);
  }

  /** The network's own arithmetic. Pure, for tests. */
  static final class Head {
    static final int SPAN = 10, DIM = VoiceCheck.DIM;
    final int hidden;
    /** The score from which the phrase may have been said, in the network's own units (a logit). */
    final float line;
    private final float[] w1, b1, w2;
    private final float b2;
    private final float[][] rows = new float[SPAN][];
    private int count;

    /** little-endian: hidden (int32), line, then w1 [SPAN*DIM][hidden], b1, w2, b2 as float32. */
    Head(ByteBuffer weights) {
      ByteBuffer in = weights.order(ByteOrder.LITTLE_ENDIAN);
      hidden = in.getInt();
      line = in.getFloat();
      if (hidden <= 0 || in.remaining() != 4 * (SPAN * DIM * hidden + 2 * hidden + 1))
        throw new IllegalArgumentException("not a phrase network");
      FloatBuffer f = in.asFloatBuffer();
      f.get(w1 = new float[SPAN * DIM * hidden]).get(b1 = new float[hidden]).get(w2 = new float[hidden]);
      b2 = f.get();
    }

    void reset() {
      count = 0;
    }

    /** Takes the next row; answers its score, or negative infinity until SPAN rows are in. */
    float take(float[] row) {
      rows[count++ % SPAN] = row.clone();
      if (count < SPAN)
        return Float.NEGATIVE_INFINITY;
      float[] sum = b1.clone();
      for (int k = 0; k < SPAN; k++) {
        float[] r = rows[(count + k) % SPAN];
        for (int i = 0; i < DIM; i++) {
          float v = r[i];
          int at = (k * DIM + i) * hidden;
          for (int j = 0; j < hidden; j++)
            sum[j] += v * w1[at + j];
        }
      }
      float out = b2;
      for (int j = 0; j < hidden; j++)
        if (sum[j] > 0)
          out += sum[j] * w2[j];
      return out;
    }
  }

  /** Rows found at once (160 ms), the samples that takes, and those the spectrogram looks back. */
  private static final int ROWS = 2, STEP = VoiceCheck.ROW_STEP * ROWS, BACK = 480;
  private static final int FRAMES = VoiceModel.FRAMES, BANDS = VoiceModel.BANDS, HOP = VoiceModel.STEP;

  private final Interpreter mel, embedding;
  private final Head head;
  private final FloatBuffer sound = floats(BACK + STEP), spectrum = floats(HOP * ROWS * BANDS);
  private final FloatBuffer windows = floats(ROWS * FRAMES * BANDS), found = floats(ROWS * VoiceCheck.DIM);
  private final float[] samples = new float[BACK + STEP];
  /** The spectrogram so far: what the next rows still need, then the newest. */
  private final float[] mels = new float[(FRAMES - HOP + HOP * ROWS) * BANDS];
  private final float[] row = new float[VoiceCheck.DIM];
  private int have, frames;

  PhraseEar(Context context) throws IOException {
    Interpreter.Options options = new Interpreter.Options().setNumThreads(1);
    head = new Head(VoiceModel.asset(context, "voice/hey_jevons.bin"));
    mel = new Interpreter(VoiceModel.asset(context, VoiceModel.MEL), options);
    embedding = new Interpreter(VoiceModel.asset(context, VoiceModel.EMBEDDING), options);
    mel.resizeInput(0, new int[] {1, BACK + STEP});
    mel.allocateTensors();
    embedding.resizeInput(0, new int[] {ROWS, FRAMES, BANDS, 1});
    embedding.allocateTensors();
  }

  private static FloatBuffer floats(int count) {
    return ByteBuffer.allocateDirect(count * 4).order(ByteOrder.nativeOrder()).asFloatBuffer();
  }

  @Override
  public void reset() {
    java.util.Arrays.fill(samples, 0);
    have = frames = 0;
    head.reset();
  }

  @Override
  public boolean take(byte[] frame) {
    boolean may = false;
    for (int i = 0; i + 1 < frame.length; i += 2) {
      samples[BACK + have++] = (short) ((frame[i] & 0xff) | (frame[i + 1] << 8));
      if (have == STEP)
        may |= step() >= head.line;
    }
    return may;
  }

  /** The best score of the rows the last STEP samples completed. */
  private float step() {
    sound.rewind();
    sound.put(samples).rewind();
    spectrum.rewind();
    mel.run(sound, spectrum);
    System.arraycopy(samples, STEP, samples, 0, BACK);
    have = 0;
    int fresh = HOP * ROWS, kept = Math.min(frames, FRAMES - HOP);
    System.arraycopy(mels, (frames - kept) * BANDS, mels, 0, kept * BANDS);
    spectrum.rewind();
    spectrum.get(mels, kept * BANDS, fresh * BANDS);
    // As openWakeWord scales the spectrogram for this model.
    for (int i = kept * BANDS; i < (kept + fresh) * BANDS; i++)
      mels[i] = mels[i] / 10f + 2f;
    frames = kept + fresh;
    if (frames < FRAMES - HOP + fresh)
      return Float.NEGATIVE_INFINITY;
    windows.rewind();
    for (int r = 0; r < ROWS; r++)
      windows.put(mels, r * HOP * BANDS, FRAMES * BANDS);
    windows.rewind();
    found.rewind();
    embedding.run(windows, found);
    found.rewind();
    float best = Float.NEGATIVE_INFINITY;
    for (int r = 0; r < ROWS; r++) {
      found.get(row);
      best = Math.max(best, head.take(row));
    }
    return best;
  }

  @Override
  public void close() {
    mel.close();
    embedding.close();
  }
}
