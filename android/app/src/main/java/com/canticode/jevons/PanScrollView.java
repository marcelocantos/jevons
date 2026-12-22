// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewConfiguration;
import android.widget.ScrollView;

/**
 * A vertical scroll view that also reports a clearly horizontal drag to the left (a scroll node
 * with {@code on_pan}). What the drag means is the module's; the host only says how far the
 * finger has gone and in which phase. A drag that is not clearly sideways stays the scroll
 * view's own, so scrolling, taps and long presses on its rows are as they were.
 */
final class PanScrollView extends ScrollView {
  /** The phases are "began", "moved" and "ended"; {@code leftPx} is how far the finger is left of where it went down. */
  interface Listener {
    void pan(String phase, float leftPx);
  }

  /** A drag is sideways when it travels this many times further across than up or down. */
  static final float SIDEWAYS_RATIO = 2f;

  Listener listener;
  private final int slop;
  private float downX, downY;
  /** Set for the rest of the touch once it is known to be vertical (or not leftwards). */
  private boolean vertical;
  private boolean panning;

  PanScrollView(Context context) {
    super(context);
    slop = ViewConfiguration.get(context).getScaledTouchSlop();
  }

  /**
   * Looks at this move of a drag: begins the pan when it has become a clearly sideways one to the
   * left; settles it as the scroll's when it is clearly not. Until then it is neither, and the
   * scroll is held back (see {@link #held}), so a swipe that wobbles up on its first samples is
   * not lost to the scroll.
   */
  private boolean claims(MotionEvent ev) {
    if (panning)
      return true;
    if (vertical)
      return false;
    switch (decide(ev.getX() - downX, ev.getY() - downY, slop)) {
      case SIDEWAYS:
        panning = true;
        listener.pan("began", downX - ev.getX());
        return true;
      case VERTICAL:
        vertical = true;
        return false;
      default:
        return false;
    }
  }

  /** Whether the touch is still a leftward drag that may yet become sideways, so the scroll waits. */
  private boolean held() {
    return !panning && !vertical;
  }

  /** What a drag so far is. */
  enum Drag { UNDECIDED, SIDEWAYS, VERTICAL }

  /** A leftward drag that is further up or down than this many slops is the scroll's. */
  static final float VERTICAL_SLOPS = 3f;

  /**
   * What a drag that has gone dx across and dy up or down is, given the touch slop. A drag that is
   * mostly vertical, or goes right, is the scroll's at once. A leftward one that has passed the
   * slop but is not yet clearly sideways waits (a finger rarely starts straight), until it is, or
   * has gone clearly up or down.
   */
  static Drag decide(float dx, float dy, float slop) {
    float across = Math.abs(dx), along = Math.abs(dy);
    if (across <= slop && along <= slop)
      return Drag.UNDECIDED;
    if (dx < 0 && across > slop) {
      if (sideways(dx, dy))
        return Drag.SIDEWAYS;
      if (along <= VERTICAL_SLOPS * slop)
        return Drag.UNDECIDED;
    }
    return Drag.VERTICAL;
  }

  /** Whether a move of dx across and dy up or down is clearly sideways. */
  static boolean sideways(float dx, float dy) {
    return Math.abs(dx) > SIDEWAYS_RATIO * Math.abs(dy);
  }

  /**
   * When the reader last had a finger on this view or anything in it (uptime, ms): a change of
   * layout just after one is theirs (a fold they opened), not one that arrived.
   */
  long touchedAt = Long.MIN_VALUE / 2;

  @Override
  public boolean dispatchTouchEvent(MotionEvent ev) {
    touchedAt = android.os.SystemClock.uptimeMillis();
    return super.dispatchTouchEvent(ev);
  }

  /**
   * Set for a transcript (a scroll anchored to its end): where it stands is its reader's and its
   * rule's (PadViews.settleTarget), never a row's. A row of selectable text that is given the
   * focus asks to be scrolled to, animated, and when the row that had the focus is rebuilt (a
   * reply long pressed, then given a reaction) the focus passes to the first row there is: the
   * transcript ran to its top "as if I had swiped hard" (the owner, 19 Dec). Such a request is
   * not followed. One that is to be met at once is: that is how a screen reader shows the row it
   * has moved to.
   */
  boolean holdsPlace;

  @Override
  public boolean requestChildRectangleOnScreen(View child, android.graphics.Rect rectangle, boolean immediate) {
    if (holdsPlace && !immediate)
      return false;
    return super.requestChildRectangleOnScreen(child, rectangle, immediate);
  }

  @Override
  public boolean onInterceptTouchEvent(MotionEvent ev) {
    if (listener == null)
      return super.onInterceptTouchEvent(ev);
    switch (ev.getActionMasked()) {
      case MotionEvent.ACTION_DOWN:
        downX = ev.getX();
        downY = ev.getY();
        vertical = false;
        panning = false;
        break;
      case MotionEvent.ACTION_MOVE:
        // The rows' own touch ends (a long press that has not fired, a tap); the drag is ours.
        if (claims(ev))
          return true;
        // The scroll would take a drag it has not been told is sideways; it waits for the answer.
        if (held() && Math.abs(ev.getY() - downY) > slop)
          return false;
        break;
      default:
        break;
    }
    return super.onInterceptTouchEvent(ev);
  }

  @Override
  public boolean onTouchEvent(MotionEvent ev) {
    // A touch no row took comes here without being offered to onInterceptTouchEvent.
    if (listener != null && !panning && ev.getActionMasked() == MotionEvent.ACTION_MOVE && claims(ev))
      return true;
    if (listener != null && held() && ev.getActionMasked() == MotionEvent.ACTION_MOVE && Math.abs(ev.getY() - downY) > slop
        && decide(ev.getX() - downX, ev.getY() - downY, slop) == Drag.UNDECIDED)
      return true;
    if (!panning)
      return super.onTouchEvent(ev);
    switch (ev.getActionMasked()) {
      case MotionEvent.ACTION_MOVE:
        listener.pan("moved", downX - ev.getX());
        break;
      case MotionEvent.ACTION_UP:
      case MotionEvent.ACTION_CANCEL:
        panning = false;
        listener.pan("ended", downX - ev.getX());
        break;
      default:
        break;
    }
    return true;
  }
}
