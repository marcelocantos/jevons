// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;

/**
 * Stands between the loudness gate and the device's recogniser while only a phrase with a sound
 * model can be heard ({@link PhraseEar}): a television or a kitchen passes the gate for hours, and
 * the recogniser is by far the dearest part of the listening. Only a stretch in which the phrase
 * may have been said goes on to it, from before the phrase began. The recogniser still decides.
 *
 * <p>Pure, for tests: the sound model is behind {@link Ear}.
 */
final class PhraseWatch {
  /** Hears frame by frame how likely it is that the phrase has just ended. */
  interface Ear {
    void reset();
    /** Whether the phrase may have ended in what this frame completed. */
    boolean take(byte[] frame);
  }

  /** Sound the ear is given from before the gate opened, in frames (1.7 s): it judges 1.5 s at once. */
  static final int LOOK_BACK = 85;
  /**
   * The most sound the recogniser is given from before the phrase was noticed, in frames (2.6 s).
   * Never from earlier than a stretch without the ear would begin, just before the voice: given
   * two seconds of quiet first, the device's recogniser gave up in the middle of the phrase, and a
   * third of the phrases it had known were lost (468 clips on a lab tablet, 2026-12-25).
   */
  static final int REPLAY = 130;
  /** The most kept for a recogniser still busy with the stretch before, in frames (6 s). */
  static final int MOST_WAITING = 300;

  private static final byte[] SILENCE = new byte[WakeEars.FRAME_BYTES];

  private final Ear ear;
  private final ArrayDeque<byte[]> frames = new ArrayDeque<>();
  private boolean listening, noticed;
  /** How many of the last frames belong to this voice, with the sound from just before it. */
  private int voice;

  PhraseWatch(Ear ear) {
    this.ear = ear;
  }

  /** Whether a voice is being listened to, or a noticed phrase waits for the recogniser. */
  boolean active() {
    return listening || noticed;
  }

  /**
   * Takes one frame (kept: the caller must not reuse it). voiced: the gate is open. ended: the
   * voice has been quiet long enough to end a stretch. free: the recogniser can take a stretch.
   * Answers the sound to give the recogniser first, or null.
   */
  List<byte[]> take(byte[] frame, boolean voiced, boolean ended, boolean free) {
    frames.add(frame);
    while (frames.size() > (noticed ? MOST_WAITING : REPLAY))
      frames.remove();
    voice++;
    if (voiced && !listening) {
      listening = true;
      if (!noticed)
        voice = WakeEars.PREROLL_FRAMES;
      ear.reset();
      // It says nothing until it has 1.5 s: with less behind it (the ears just opened, a stretch
      // just ended), silence stands for the rest, or a phrase said now would pass unheard.
      for (int i = frames.size(); i < LOOK_BACK; i++)
        noticed |= ear.take(SILENCE);
      int skip = Math.max(0, frames.size() - LOOK_BACK);
      for (byte[] earlier : frames)
        if (skip-- <= 0)
          noticed |= ear.take(earlier);
    } else if (listening && !noticed) {
      noticed = ear.take(frame);
    }
    if (noticed && free) {
      List<byte[]> out = last(voice);
      clear();
      return out;
    }
    if (ended)
      listening = false;
    return null;
  }

  /** The sound of the last most frames: what a stretch begun without the ear is given first. */
  List<byte[]> last(int most) {
    List<byte[]> all = new ArrayList<>(frames);
    return new ArrayList<>(all.subList(Math.max(0, all.size() - most), all.size()));
  }

  /** Stops listening for the phrase, and keeps the sound. */
  void rest() {
    listening = noticed = false;
  }

  void clear() {
    frames.clear();
    rest();
  }
}
