// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

/**
 * Recognises one fast, long, sideways swipe over a node that asks for it ({@code on_swipe}). It
 * is the low-level half of a gesture whose meaning is the module's: the module says how far,
 * how fast and how level (so it can be tuned in Luau, and never mistaken for placing a caret or
 * selecting words), and the host only says when one has happened and which way.
 *
 * <p>A swipe is one finger that, within {@code maxMs} of touching down, has gone at least
 * {@code minPx} sideways with no more than {@code 1/ratio} of that up or down. The touch is not
 * taken from what it lands on until the swipe is complete, so a tap, a long press, a drag of the
 * caret handle and a scroll are all as they were.
 */
final class SwipeWatch {
  /** What a touch is, so far. */
  enum Verdict { PENDING, LEFT, RIGHT, NEVER }

  final float minPx;
  final long maxMs;
  final float ratio;
  final boolean left, right;

  private float downX, downY;
  private boolean dead = true;

  /** Where the swipe that was recognised went, for the report. */
  float dx, dy;
  long ms;

  SwipeWatch(float minPx, long maxMs, float ratio, boolean left, boolean right) {
    this.minPx = minPx;
    this.maxMs = maxMs;
    this.ratio = ratio;
    this.left = left;
    this.right = right;
  }

  void down(float x, float y) {
    downX = x;
    downY = y;
    dead = false;
  }

  /** A second finger, or anything else that makes this not one finger's swipe. */
  void abandon() {
    dead = true;
  }

  /** This sample of the touch (device pixels, ms since it went down). */
  Verdict move(float x, float y, long elapsedMs) {
    if (dead)
      return Verdict.NEVER;
    Verdict v = decide(x - downX, y - downY, elapsedMs, minPx, maxMs, ratio, left, right);
    if (v == Verdict.NEVER)
      dead = true;
    else if (v != Verdict.PENDING) {
      dead = true;
      dx = x - downX;
      dy = y - downY;
      ms = elapsedMs;
    }
    return v;
  }

  /**
   * What a touch that has gone dx across and dy up or down in ms is. Never, once it has taken
   * too long; a swipe as soon as it has gone far enough, level enough, in a direction that is
   * asked for; pending otherwise.
   */
  static Verdict decide(float dx, float dy, long ms, float minPx, long maxMs, float ratio, boolean left, boolean right) {
    if (ms > maxMs)
      return Verdict.NEVER;
    float across = Math.abs(dx), along = Math.abs(dy);
    if (across < minPx || across < ratio * along)
      return Verdict.PENDING;
    if (dx > 0)
      return right ? Verdict.RIGHT : Verdict.NEVER;
    return left ? Verdict.LEFT : Verdict.NEVER;
  }
}
