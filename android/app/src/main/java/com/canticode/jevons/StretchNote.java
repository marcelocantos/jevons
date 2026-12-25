// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.LinkedHashMap;
import java.util.Map;

/**
 * An account of one stretch of speech the ears took down, for a module that asked for one
 * (host.phrases {account = true}): when and how long, how loud against the room, every reading
 * the recogniser gave on the way and at the end, and how the stretch ended. It holds words, so
 * one is made only while the module asks, it is handed to that module and to nothing else, and
 * it is never logged. Written by the capture thread (sound) and the main thread (words).
 */
final class StretchNote {
  /** The most of the recogniser's words on the way that is kept, in characters. */
  static final int MOST_PARTIALS = 6000;

  private final long at, began;
  private long over;
  private String mic = "", end = "", trouble = "", last = "", written = "";
  private final StringBuilder partials = new StringBuilder();
  private double sum, peak, roomFirst = -1, room;
  private int frames;

  /** at: the wall clock, in ms. now: the clock that only goes forward, as every other now here. */
  StretchNote(long at, long now) {
    this.at = at;
    this.began = now;
  }

  synchronized void mic(String what) {
    mic = what;
  }

  /** One frame's level and the room's, both root mean square of 16-bit samples. */
  synchronized void sound(double level, double roomNow) {
    sum += level * level;
    frames++;
    peak = Math.max(peak, level);
    if (roomFirst < 0)
      roomFirst = roomNow;
    room = roomNow;
  }

  /** The recogniser's words so far, one reading a line. */
  synchronized void partial(String readings, long now) {
    if (readings.equals(last))
      return;
    last = readings;
    String line = (now - began) + " " + readings.replace('\n', '|');
    if (partials.length() + line.length() < MOST_PARTIALS)
      partials.append(partials.length() == 0 ? "" : "\n").append(line);
  }

  /** The recogniser's last words, as it gave them: one reading a line, or "". */
  synchronized void written(String readings) {
    written = readings;
  }

  /** The sound given to the recogniser has ended, and how; the first word on it stands. */
  synchronized void over(String how, long now) {
    if (over != 0)
      return;
    over = now;
    end = how;
  }

  /** Why the recogniser wrote nothing to look at; the first reason stands. */
  synchronized void trouble(String why) {
    if (trouble.isEmpty())
      trouble = why;
  }

  /**
   * The account. text: the readings the phrases were looked for in, or null when nothing was
   * looked at. answer_ms: how long the ears were deaf to the next voice, waiting for the words.
   */
  synchronized Map<String, Object> account(String text, long now) {
    long stopped = over == 0 ? now : over;
    Map<String, Object> m = new LinkedHashMap<>();
    m.put("at", (double) at);
    m.put("ms", (double) (stopped - began));
    m.put("answer_ms", (double) (now - stopped));
    m.put("readings", text == null ? "" : text);
    m.put("written", written);
    m.put("partials", partials.toString());
    m.put("ended", end);
    m.put("trouble", trouble);
    m.put("mic", mic);
    m.put("level", frames == 0 ? 0.0 : (double) Math.round(Math.sqrt(sum / frames)));
    m.put("peak", (double) Math.round(peak));
    m.put("room", (double) Math.round(Math.max(roomFirst, 0)));
    m.put("room_after", (double) Math.round(room));
    return m;
  }
}
