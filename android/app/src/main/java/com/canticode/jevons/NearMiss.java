// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

/**
 * The one near-miss that may be heard again. Its audio is offered while the module is being told
 * of it, can be taken once, and the words that come back count only for it, only while they are
 * fresh, and only until something else happens (a phrase heard, a listen of the app's own, the
 * listening stopped). One is heard again at a time. Main thread only; pure, for tests.
 */
final class NearMiss {
  /** Past this a second hearing is too late to act on: the owner has moved on. */
  static final long LIFE_MS = 10_000;

  static final class Miss {
    final PhraseMatch.Hit hit;
    /** What the device's recogniser wrote for the whole stretch: the words a wake carries. */
    final String readings;
    /** The stretch's sound for a module's own check (Takes), or null. */
    final byte[] sound;
    private byte[] clip;
    private boolean taken;
    private long at;

    Miss(PhraseMatch.Hit hit, String readings, byte[] clip, byte[] sound) {
      this.hit = hit;
      this.readings = readings;
      this.clip = clip;
      this.sound = sound;
    }
  }

  private Miss current;

  /** A new near-miss. False, and nothing of it is held, while another is being heard again. */
  boolean offer(Miss miss, long now) {
    if (current != null && current.taken && now - current.at <= LIFE_MS)
      return false;
    miss.at = now;
    current = miss;
    return true;
  }

  /** Whether one is on its way to be heard again, so that no other is taken up. */
  boolean beingHeard() {
    return current != null && current.taken;
  }

  /** The module was told. If it did not ask for the audio, the audio is let go. */
  void told(Miss miss) {
    if (current == miss && !miss.taken)
      drop();
  }

  /** The near-miss now offered, once; null when there is none or it was already taken. */
  Miss take() {
    if (current == null || current.taken)
      return null;
    current.taken = true;
    return current;
  }

  /** The audio of a taken near-miss, once. */
  static byte[] audio(Miss miss) {
    byte[] clip = miss.clip;
    miss.clip = null;
    return clip;
  }

  /** The near-miss a second hearing is about, once; null when it is stale or was dropped. */
  Miss confirm(Miss miss, long now) {
    if (miss == null || miss != current || !miss.taken || now - miss.at > LIFE_MS)
      return null;
    current = null;
    return miss;
  }

  /** The second hearing has been answered, whatever it said. */
  void done(Miss miss) {
    if (current == miss)
      current = null;
  }

  /** Something else happened: nothing that comes back counts, and the audio is let go. */
  void drop() {
    if (current != null)
      current.clip = null;
    current = null;
  }
}
