// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.FloatBuffer;
import org.tensorflow.lite.Interpreter;

/**
 * Google's speech-embedding model, as openWakeWord packages it: sound in, one row of 96 numbers
 * out for each 80 ms of it. Two TensorFlow Lite files in the APK's assets (assets/voice, whose
 * NOTICE says where they came from): the first turns 16 kHz samples into a mel spectrogram, the
 * second turns each 76 frames of that into a row. Everything runs on this device, on the CPU.
 *
 * <p>One at a time: the callers share one thread ({@link Takes}).
 */
final class VoiceModel implements AutoCloseable {
  static final String MEL = "voice/melspectrogram.tflite", EMBEDDING = "voice/embedding_model.tflite";
  /** Mel frames one row is made from, how far apart rows start, and bands a frame. */
  static final int FRAMES = 76, STEP = 8, BANDS = 32;
  /** Rows embedded in one run of the second model. */
  static final int BATCH = 64;
  /** The longest clip embedded whole, in samples (30 s): more is the caller's to cut. */
  static final int MOST = VoiceCheck.RATE * 30;

  private final Interpreter mel, embedding;

  VoiceModel(Context context) throws IOException {
    Interpreter.Options options = new Interpreter.Options().setNumThreads(2);
    mel = new Interpreter(asset(context, MEL), options);
    embedding = new Interpreter(asset(context, EMBEDDING), options);
  }

  private static ByteBuffer asset(Context context, String name) throws IOException {
    try (InputStream in = context.getAssets().open(name)) {
      ByteArrayOutputStream all = new ByteArrayOutputStream();
      byte[] chunk = new byte[65536];
      for (int n; (n = in.read(chunk)) > 0;)
        all.write(chunk, 0, n);
      ByteBuffer direct = ByteBuffer.allocateDirect(all.size()).order(ByteOrder.nativeOrder());
      direct.put(all.toByteArray());
      direct.rewind();
      return direct;
    }
  }

  /** The clip's rows, {@link VoiceCheck#DIM} numbers each; none for a clip under 775 ms. */
  float[][] embed(short[] pcm) {
    int length = Math.min(pcm.length, MOST);
    if (length < VoiceCheck.ROW_COVER)
      return new float[0][];
    // The first model takes the samples as they are, as floats: it was made for 16-bit values.
    FloatBuffer samples = ByteBuffer.allocateDirect(length * 4).order(ByteOrder.nativeOrder()).asFloatBuffer();
    for (int i = 0; i < length; i++)
      samples.put(pcm[i]);
    samples.rewind();
    mel.resizeInput(0, new int[] {1, length});
    mel.allocateTensors();
    int[] shape = mel.getOutputTensor(0).shape(); // {1, 1, frames, 32}
    int frames = shape[shape.length - 2];
    FloatBuffer spectrum = ByteBuffer.allocateDirect(frames * BANDS * 4).order(ByteOrder.nativeOrder()).asFloatBuffer();
    mel.run(samples, spectrum);
    int rows = frames < FRAMES ? 0 : (frames - FRAMES) / STEP + 1;
    float[][] out = new float[rows][VoiceCheck.DIM];
    float[] frame = new float[FRAMES * BANDS];
    for (int done = 0; done < rows; done += BATCH) {
      int batch = Math.min(BATCH, rows - done);
      FloatBuffer in = ByteBuffer.allocateDirect(batch * FRAMES * BANDS * 4).order(ByteOrder.nativeOrder()).asFloatBuffer();
      for (int r = 0; r < batch; r++) {
        spectrum.position((done + r) * STEP * BANDS);
        spectrum.get(frame);
        // As openWakeWord scales the spectrogram for this model.
        for (int i = 0; i < frame.length; i++)
          frame[i] = frame[i] / 10f + 2f;
        in.put(frame);
      }
      in.rewind();
      FloatBuffer result = ByteBuffer.allocateDirect(batch * VoiceCheck.DIM * 4).order(ByteOrder.nativeOrder()).asFloatBuffer();
      embedding.resizeInput(0, new int[] {batch, FRAMES, BANDS, 1});
      embedding.allocateTensors();
      embedding.run(in, result);
      result.rewind();
      for (int r = 0; r < batch; r++)
        result.get(out[done + r]);
    }
    return out;
  }

  @Override
  public void close() {
    mel.close();
    embedding.close();
  }
}
