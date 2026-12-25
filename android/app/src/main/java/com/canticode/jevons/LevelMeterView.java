// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.graphics.*;
import android.os.SystemClock;
import android.provider.Settings;
import android.view.View;

/**
 * A level_meter node: {bars, inner, dot, reach, tint, over, full, period, counting}, a ring drawn
 * about the middle of the node (Orbit). A bar enters at 12 o'clock and glides clockwise round in
 * period seconds: a dot when silent, else a spike that starts inner from the middle, is dot across
 * and grows outwards only, up to reach long by the square root of its height. It draws itself each
 * frame while there is a bar or one may enter, and nothing around it. With animations turned off it
 * moves only as levels arrive.
 */
final class LevelMeterView extends View implements Loudness.Watcher {
  private final Loudness loudness;
  private final int bars;
  private final double over, full;
  /** The ring's measures, as shares of the node's width. */
  private final float inner, dot, reach;
  private final long period;
  private final boolean counting;
  private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
  private final RectF bar = new RectF();

  LevelMeterView(Context context, Loudness loudness, int bars, int tint, double over, double full,
      float inner, float dot, float reach, long period, boolean counting) {
    super(context);
    this.loudness = loudness;
    this.bars = Math.max(1, bars);
    this.over = over;
    this.full = full;
    this.inner = inner;
    this.dot = dot;
    this.reach = reach;
    this.period = Math.max(500, period);
    this.counting = counting;
    paint.setColor(tint);
    // What it shows is said by the microphone button under it.
    setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
  }

  private boolean still() {
    return Settings.Global.getFloat(
        getContext().getContentResolver(), Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f;
  }

  @Override
  public void loudnessChanged() { invalidate(); }

  @Override
  protected void onAttachedToWindow() {
    super.onAttachedToWindow();
    loudness.watch(this);
  }
  @Override
  protected void onDetachedFromWindow() {
    loudness.unwatch(this);
    super.onDetachedFromWindow();
  }

  @Override
  protected void onDraw(Canvas canvas) {
    float size = getWidth(), wide = dot * size, start = inner * size;
    float x = size / 2f, y = getHeight() / 2f;
    long now = SystemClock.uptimeMillis();
    java.util.Collection<Orbit.Bar> ring =
        loudness.orbit.at(now, period, bars, counting, loudness.quiet(over), full);
    for (Orbit.Bar b : ring) {
      // The square root lifts quiet speech clear of the dot.
      float length = wide + (float) Math.sqrt(b.height) * (reach * size - wide);
      canvas.save();
      canvas.rotate((now - b.born) * 360f / period, x, y);
      bar.set(x - wide / 2, y - start - length, x + wide / 2, y - start);
      canvas.drawRoundRect(bar, wide / 2, wide / 2, paint);
      canvas.restore();
    }
    // Only this view is drawn again. An emptied ring waits for a sound.
    if ((!ring.isEmpty() || !counting) && !still())
      postInvalidateOnAnimation();
  }
}
