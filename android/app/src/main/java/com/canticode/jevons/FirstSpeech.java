// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.*;

/**
 * Finds where someone begins to speak in a hands-free listen's microphone, and keeps the sound
 * from just before it, so nothing is sent while nobody speaks and no opening word is lost. Pure:
 * bytes in, frames to send out. The same rules are in FirstSpeech.swift.
 *
 * <p>It measures loudness every 20 ms against the room's own, as {@link WakeEars} does: a voice
 * has begun when four of six measures stand above the quietest moment of the last three seconds
 * ({@link Takes.Room}). It leans further towards a voice than WakeEars. What is below 300 Hz (a
 * road, an engine) is taken out before measuring, and it takes far less above the room to count:
 * a false alarm costs a short connection, a miss costs the owner's words. Measured on 40 spoken
 * lines, from 14 dB over a car's noise to equal with it: none missed.
 *
 * <p>The room is not known when the microphone opens, and the owner may speak at once. So for
 * the first three seconds every measure so far is judged again as the room becomes known.
 */
final class FirstSpeech {
  /** 20 ms of signed 16-bit mono, the unit of loudness. */
  static final int UNIT = HostedSpeech.SAMPLE_RATE / 50 * 2;
  /** The quietest level counted as a voice, and how far above the room it must be. */
  static final double FLOOR = 30, RATIO = 1.8;
  static final int WINDOW = 6, NEEDED = 4;
  /** Units looked back over while the room is not known: as long as Room remembers. */
  static final int LEARNING = 150;
  /** Units the microphone takes to settle: they say nothing about the room. */
  static final int SETTLE = 5;
  /** Units sent from before the first loud one (1 s): a word often begins under the noise. */
  static final int LEAD = 50;
  /** Frames kept: everything LEARNING and LEAD can reach back to. */
  static final int KEPT = (LEARNING + LEAD) * UNIT / HostedSpeech.FRAME_BYTES + 1;

  /** 2nd-order Butterworth high-pass, 300 Hz at 16 kHz. */
  private static final double B = 0.9200661584, A1 = -1.8337326589, A2 = 0.8465319748;
  private double x1, x2, y1, y2;

  private final Takes.Room rooms = new Takes.Room();
  private double room;
  /** The latest levels, by unit number modulo its length. */
  private final double[] levels = new double[LEARNING];
  /** Units measured; the first one that may count (after a noise, only what follows it). */
  private long units, from;
  /** The unit at which a voice was last under way, or -1. */
  private long voiced = -1;

  /** One frame kept, and the number of its first unit. */
  private record Kept(long unit, byte[] frame) {}
  private final ArrayDeque<Kept> kept = new ArrayDeque<>();

  /** Takes a frame; answers whether a voice is under way in it. */
  boolean take(byte[] frame) {
    kept.add(new Kept(units, frame.clone()));
    if (kept.size() > KEPT)
      kept.remove();
    boolean heard = false;
    for (int at = 0; at + UNIT <= frame.length; at += UNIT) {
      double level = level(frame, at);
      if (units >= SETTLE)
        room = rooms.take(level);
      levels[(int) (units % LEARNING)] = level;
      units++;
      if (units > SETTLE && firstLoud(Math.max(from, units - WINDOW)) >= 0) {
        voiced = units;
        heard = true;
      }
    }
    return heard;
  }

  /** The unit that begins the first window of a voice from start on, or -1. */
  private long firstLoud(long start) {
    double least = Math.max(FLOOR, room * RATIO);
    int count = 0;
    for (long u = start; u < units; u++) {
      if (u - WINDOW >= start && levels[(int) ((u - WINDOW) % LEARNING)] > least)
        count--;
      if (levels[(int) (u % LEARNING)] > least && ++count >= NEEDED)
        return Math.max(start, u - WINDOW + 1);
    }
    return -1;
  }

  /**
   * After {@link #take}: the frames to send if a voice has begun, from a second before it, the
   * latest included; null while there is none.
   */
  List<byte[]> begun() {
    if (units <= SETTLE)
      return null;
    long first = firstLoud(units <= LEARNING ? from : Math.max(from, units - WINDOW));
    // (A voice in the middle of the latest frame, over by its end.)
    if (first < 0 && voiced > units - HostedSpeech.FRAME_BYTES / UNIT)
      first = Math.max(from, voiced - WINDOW);
    if (first < 0)
      return null;
    List<byte[]> out = new ArrayList<>();
    for (Kept k : kept)
      if (k.unit + k.frame.length / UNIT > first - LEAD)
        out.add(k.frame);
    return out;
  }

  /** Seconds since a voice was last under way. */
  double quiet() {
    return (units - Math.max(voiced, 0)) / 50.0;
  }

  /** What was heard was a noise: only what comes after now can be a voice beginning. */
  void again() {
    from = units;
    voiced = -1;
  }

  private double level(byte[] pcm, int at) {
    double sum = 0;
    for (int i = at; i < at + UNIT; i += 2) {
      double x = (short) ((pcm[i] & 0xff) | (pcm[i + 1] << 8));
      double y = B * (x - 2 * x1 + x2) - A1 * y1 - A2 * y2;
      x2 = x1;
      x1 = x;
      y2 = y1;
      y1 = y;
      sum += y * y;
    }
    return Math.sqrt(sum / (UNIT / 2));
  }
}
