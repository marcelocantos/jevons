// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

/**
 * What the two system registrations add up to: the Play circles and the activity transitions.
 * Plain Java, so a late or reordered callback is tested without Android. A circle that did not
 * register is a failure that no motion result may overwrite, and a failure is retried a few
 * times before it waits for the owner.
 */
final class RegionHealth {
  static final String FAILED = "Region registration failed";
  /** Retries after a failure: soon, then later. After these the card keeps saying so. */
  static final long[] RETRY_MS = {30_000, 120_000, 600_000};

  private enum Step { PENDING, DONE, FAILED }

  private Step fence = Step.PENDING, motion = Step.PENDING;
  private int retries, removalTries;

  /** A new attempt. New circles start the retries again; the same circles keep counting. */
  void begin(boolean wantMotion, boolean newCircles) {
    fence = Step.PENDING;
    motion = wantMotion ? Step.PENDING : Step.FAILED;
    if (newCircles)
      retries = 0;
    removalTries = 0;
  }

  /** A removal Play refused is tried once more. The next refusal is said, not spun. */
  boolean retryRemoval() {
    return removalTries++ == 0;
  }

  void fence(boolean ok) {
    fence = ok ? Step.DONE : Step.FAILED;
    if (ok)
      retries = 0;
  }

  void motion(boolean ok) {
    motion = ok ? Step.DONE : Step.FAILED;
  }

  /** Nothing answered in time. An unconfirmed circle is a failure; unconfirmed motion is only missing. */
  void timedOut() {
    if (fence == Step.PENDING)
      fence = Step.FAILED;
    if (motion == Step.PENDING)
      motion = Step.FAILED;
  }

  /** "registering" until both have answered, and never "watching" without the circles. */
  String status() {
    if (fence == Step.FAILED)
      return FAILED;
    if (fence == Step.PENDING || motion == Step.PENDING)
      return "registering";
    return motion == Step.DONE ? "watching" : "regions only";
  }

  /** Milliseconds until the next automatic retry of a failed registration, or -1 when they are used. */
  long nextRetry() {
    return retries < RETRY_MS.length ? RETRY_MS[retries++] : -1;
  }
}
