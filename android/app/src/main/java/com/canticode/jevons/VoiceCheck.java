// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Base64;
import java.util.List;
import java.util.Map;

/**
 * A small yes-or-no check on how a phrase sounds, fitted on this device from the owner's own
 * takes (host.takes "fit" and "score"). The sound reaches it as the speech-embedding model's
 * numbers ({@link VoiceModel}): one row of {@link #DIM} for each 80 ms, each covering 775 ms.
 * The check looks at {@link #SPAN} rows in a row (about 1.2 s, the length of a short phrase) and
 * is a logistic regression over them. A clip's score is its best window's.
 *
 * <p>Pure arithmetic, so the JVM tests hold it to account. It says nothing of what the phrase
 * is: a module names the takes that are the phrase and the takes that are not.
 */
final class VoiceCheck {
  /** Numbers in one row of the embedding, and rows in one window. */
  static final int DIM = 96, SPAN = 6;
  /** Samples a second, samples a row, and samples one row covers. */
  static final int RATE = 16_000, ROW_STEP = 1280, ROW_COVER = 12_400;
  /** How the fit descends: steps, their size, and the pull towards small weights. */
  static final int STEPS = 300;
  static final double STEP = 0.05, PULL = 1.0;
  /** Parts the takes are split into to find where yes and no part, and the bounds of that line. */
  static final int FOLDS = 5;
  static final double LOWEST = 0.2, HIGHEST = 0.95;
  /** The most windows of what is not the phrase that a fit takes. */
  static final int MOST_NO = 4000;

  private VoiceCheck() {}

  /** One take's embedding, and where in it the phrase ends (rows from..to end the phrase). */
  static final class Clip {
    final float[][] windows;
    final int from, to;
    /** A take that is not the phrase: every window counts against it. */
    Clip(float[][] windows) {
      this(windows, 0, windows.length);
    }
    Clip(float[][] windows, int from, int to) {
      this.windows = windows;
      this.from = Math.max(0, Math.min(from, windows.length));
      this.to = Math.max(this.from, Math.min(to, windows.length));
    }
  }

  /** Every run of SPAN rows, flattened; none when the clip is shorter than one. */
  static float[][] windows(float[][] rows) {
    int count = Math.max(0, rows.length - SPAN + 1);
    float[][] out = new float[count][SPAN * DIM];
    for (int i = 0; i < count; i++)
      for (int k = 0; k < SPAN; k++)
        System.arraycopy(rows[i + k], 0, out[i], k * DIM, DIM);
    return out;
  }

  /**
   * The sample at which the voice ends: the end of the last 20 ms louder than the clip's own
   * quiet. The whole clip when nothing in it is.
   */
  static int voiceEnd(short[] pcm) {
    int frame = RATE / 50, frames = pcm.length / frame;
    if (frames == 0)
      return pcm.length;
    double[] levels = new double[frames];
    for (int f = 0; f < frames; f++) {
      double sum = 0;
      for (int i = f * frame; i < (f + 1) * frame; i++)
        sum += (double) pcm[i] * pcm[i];
      levels[f] = Math.sqrt(sum / frame);
    }
    double[] sorted = levels.clone();
    Arrays.sort(sorted);
    double floor = Math.max(WakeEars.Gate.FLOOR, sorted[frames / 2] * WakeEars.Gate.RATIO);
    for (int f = frames - 1; f >= 0; f--)
      if (levels[f] > floor)
        return (f + 1) * frame;
    return pcm.length;
  }

  /**
   * A take of the phrase: its windows, and those that end where the voice ends (one row early to
   * two late), which are what the phrase sounds like. The rest of the take is not taught either
   * way.
   */
  static Clip spoken(float[][] rows, int voiceEnd) {
    float[][] all = windows(rows);
    // The row whose 775 ms end at the voice's end, and the window it closes.
    int last = (int) Math.round((voiceEnd - ROW_COVER) / (double) ROW_STEP);
    int window = last - SPAN + 1;
    if (all.length == 0)
      return new Clip(all, 0, 0);
    int from = Math.max(0, Math.min(window - 1, all.length - 1));
    int to = Math.max(from + 1, Math.min(window + 3, all.length));
    return new Clip(all, from, to);
  }

  /** The fitted check: a weight for each number of a window, an offset, and the line to pass. */
  static final class Model {
    final float[] weights;
    final double offset, threshold;
    Model(float[] weights, double offset, double threshold) {
      this.weights = weights;
      this.offset = offset;
      this.threshold = threshold;
    }
    /** How like the phrase the clip's best window is, 0 to 1; 0 for a clip too short to hold it. */
    double score(float[][] windows) {
      double best = Double.NEGATIVE_INFINITY;
      for (float[] w : windows) {
        double z = offset;
        for (int i = 0; i < weights.length; i++)
          z += weights[i] * w[i];
        best = Math.max(best, z);
      }
      return windows.length == 0 ? 0 : 1 / (1 + Math.exp(-best));
    }
    boolean passes(float[][] windows) {
      return score(windows) >= threshold;
    }
    /** As a module keeps it: {span, dim, offset, threshold, weights = base64 of float32s}. */
    Map<String, Object> table() {
      ByteBuffer raw = ByteBuffer.allocate(weights.length * 4).order(ByteOrder.LITTLE_ENDIAN);
      for (float w : weights)
        raw.putFloat(w);
      return map("span", (double) SPAN, "dim", (double) DIM, "offset", offset, "threshold", threshold,
          "weights", Base64.getEncoder().encodeToString(raw.array()));
    }
    /** The model a module kept, or null when it is not one this host can use. */
    static Model from(Map<String, Object> table) {
      if ((int) n(table, "span", 0) != SPAN || (int) n(table, "dim", 0) != DIM)
        return null;
      byte[] raw;
      try {
        raw = Base64.getDecoder().decode(s(table, "weights"));
      } catch (IllegalArgumentException notBase64) {
        return null;
      }
      if (raw.length != SPAN * DIM * 4)
        return null;
      float[] weights = new float[SPAN * DIM];
      ByteBuffer.wrap(raw).order(ByteOrder.LITTLE_ENDIAN).asFloatBuffer().get(weights);
      double offset = n(table, "offset", Double.NaN), threshold = n(table, "threshold", Double.NaN);
      if (Double.isNaN(offset) || Double.isNaN(threshold))
        return null;
      for (float w : weights)
        if (Float.isNaN(w) || Float.isInfinite(w))
          return null;
      return new Model(weights, offset, threshold);
    }
  }

  /** A fit, and what it says of itself on takes it was not shown (each fold fitted without them). */
  static final class Fit {
    Model model;
    /** Takes of the phrase that would not have passed, and takes of the rest that would have. */
    int missed, passed;
  }

  /**
   * Fits the check. The line to pass is drawn from the takes themselves: each fifth is scored by
   * a fit that never saw it, and the line goes midway between the lowest-scoring phrase (but
   * one: a single spoilt take does not move it) and the highest-scoring other take. When they
   * overlap the line stays under the phrase, so the check errs towards waking.
   *
   * @throws IllegalArgumentException when there is too little of either to fit.
   */
  static Fit fit(List<Clip> yes, List<Clip> no) {
    List<Clip> phrase = new ArrayList<>();
    for (Clip c : yes)
      if (c.to > c.from)
        phrase.add(c);
    List<Clip> other = new ArrayList<>();
    for (Clip c : no)
      if (c.windows.length > 0)
        other.add(c);
    if (phrase.size() < 3)
      throw new IllegalArgumentException("fewer than three takes of the phrase");
    if (other.isEmpty())
      throw new IllegalArgumentException("no takes of anything else");
    Fit fit = new Fit();
    int folds = Math.min(FOLDS, phrase.size());
    double[] yesScores = new double[phrase.size()];
    double[] noScores = new double[other.size()];
    for (int fold = 0; fold < folds; fold++) {
      List<Clip> y = new ArrayList<>(), n = new ArrayList<>();
      for (int i = 0; i < phrase.size(); i++)
        if (i % folds != fold)
          y.add(phrase.get(i));
      for (int i = 0; i < other.size(); i++)
        if (i % folds != fold || other.size() < folds)
          n.add(other.get(i));
      Model part = descend(y, n, 0.5);
      for (int i = fold; i < phrase.size(); i += folds)
        yesScores[i] = part.score(phrase.get(i).windows);
      if (other.size() >= folds)
        for (int i = fold; i < other.size(); i += folds)
          noScores[i] = part.score(other.get(i).windows);
    }
    double[] sorted = yesScores.clone();
    Arrays.sort(sorted);
    double low = sorted[sorted.length >= 10 ? 1 : 0], high = 0;
    for (double s : noScores)
      high = Math.max(high, s);
    double line = low > high ? (low + high) / 2 : low * 0.9;
    line = Math.max(LOWEST, Math.min(HIGHEST, line));
    for (double s : yesScores)
      fit.missed += s < line ? 1 : 0;
    for (double s : noScores)
      fit.passed += s >= line ? 1 : 0;
    fit.model = descend(phrase, other, line);
    return fit;
  }

  /** Logistic regression by gradient descent on standardised windows, the two kinds weighed alike. */
  private static Model descend(List<Clip> yes, List<Clip> no, double threshold) {
    List<float[]> rows = new ArrayList<>();
    for (Clip c : yes)
      for (int i = c.from; i < c.to; i++)
        rows.add(c.windows[i]);
    int positives = rows.size(), total = 0;
    for (Clip c : no)
      total += c.windows.length;
    // A long recording gives more windows than the fit needs: every stride-th is taken.
    int stride = Math.max(1, (total + MOST_NO - 1) / MOST_NO);
    for (Clip c : no)
      for (int i = 0; i < c.windows.length; i += c.windows.length > 40 ? stride : 1)
        rows.add(c.windows[i]);
    int count = rows.size(), negatives = count - positives, size = SPAN * DIM;
    double[] mean = new double[size], spread = new double[size];
    for (float[] r : rows)
      for (int i = 0; i < size; i++)
        mean[i] += r[i];
    for (int i = 0; i < size; i++)
      mean[i] /= count;
    for (float[] r : rows)
      for (int i = 0; i < size; i++)
        spread[i] += (r[i] - mean[i]) * (r[i] - mean[i]);
    for (int i = 0; i < size; i++)
      spread[i] = Math.sqrt(spread[i] / count) + 1e-6;
    float[][] z = new float[count][size];
    for (int r = 0; r < count; r++)
      for (int i = 0; i < size; i++)
        z[r][i] = (float) ((rows.get(r)[i] - mean[i]) / spread[i]);
    double[] w = new double[size], gradient = new double[size];
    double b = 0;
    double yesWeight = count / (2.0 * positives), noWeight = count / (2.0 * negatives);
    for (int step = 0; step < STEPS; step++) {
      Arrays.fill(gradient, 0);
      double lean = 0;
      for (int r = 0; r < count; r++) {
        float[] row = z[r];
        double sum = b;
        for (int i = 0; i < size; i++)
          sum += w[i] * row[i];
        boolean is = r < positives;
        double off = (is ? yesWeight : noWeight) * (1 / (1 + Math.exp(-sum)) - (is ? 1 : 0));
        for (int i = 0; i < size; i++)
          gradient[i] += off * row[i];
        lean += off;
      }
      for (int i = 0; i < size; i++)
        w[i] -= STEP * (gradient[i] + PULL * w[i]) / count;
      b -= STEP * lean / count;
    }
    // Folded back onto the windows as they come: no mean or spread to carry.
    float[] weights = new float[size];
    double offset = b;
    for (int i = 0; i < size; i++) {
      weights[i] = (float) (w[i] / spread[i]);
      offset -= w[i] * mean[i] / spread[i];
    }
    return new Model(weights, offset, threshold);
  }
}
