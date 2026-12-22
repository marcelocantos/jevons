// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.media.AudioManager;
import android.os.SystemClock;
import android.view.KeyEvent;
import java.util.*;
import java.util.function.IntPredicate;
import java.util.function.Predicate;

/**
 * Hardware keys for the module (host.capture_keys, app.on_hardware_key, host.adjust_volume).
 * The host holds no meaning for any key: it takes the presses of the keys the module named and
 * hands them over as they are, and every other key, and every key when none is named, does what
 * the system does with it. What a press means, the volume step of a short one included, is the
 * module's.
 *
 * <p>A key is never lost to a module that cannot answer: when the handler is missing or throws,
 * nothing is captured any more and that event goes to the system.
 */
final class HardwareKeys {
  /** The contract's names for the keys a module may capture. */
  static String name(int code) {
    switch (code) {
      case KeyEvent.KEYCODE_VOLUME_DOWN:
        return "volume_down";
      case KeyEvent.KEYCODE_VOLUME_UP:
        return "volume_up";
      default:
        // Every other key by the platform's own name (KEYCODE_HEADSETHOOK as "headsethook"),
        // so a key the host has never heard of is a module publish, not a build.
        return HostSurface.keyName(code);
    }
  }

  /** Gives the module one event; false when it has no handler or the handler failed. */
  private final Predicate<Map<String, Object>> deliver;
  /** Whether the module may be given a key of this code now (SecretKeys). */
  private final IntPredicate open;
  private final Set<String> captured = new HashSet<>();
  /** Keys whose press the module was given: their repeats and release are its too. */
  private final Set<String> held = new LinkedHashSet<>();

  HardwareKeys(Predicate<Map<String, Object>> deliver, IntPredicate open) {
    this.deliver = deliver;
    this.open = open;
  }

  /** host.capture_keys(names): these keys and no others, from their next press. */
  void capture(List<Object> names) {
    captured.clear();
    for (Object n : names)
      captured.add(str(n));
  }
  /** The keys captured now. */
  Set<String> captured() {
    return new HashSet<>(captured);
  }
  /** A new bundle, or a module that failed: nothing is captured until it is asked for again. */
  void clear() {
    captured.clear();
    held.clear();
  }
  /**
   * The window lost the keys (focus went elsewhere, the app left the foreground): the module is
   * told each key it holds is up, cancelled, since the real release will not arrive here.
   */
  void release(double now) {
    for (String key : new ArrayList<>(held))
      event(key, false, 0, now, true);
  }
  /** True when the event was the module's and the system must not act on it. */
  boolean event(KeyEvent e) {
    String key = name(e.getKeyCode());
    int action = e.getAction();
    if (key == null || (action != KeyEvent.ACTION_DOWN && action != KeyEvent.ACTION_UP))
      return false;
    // The event's own time, on the clock host.now() reads.
    double t = (SystemClock.elapsedRealtime() - (SystemClock.uptimeMillis() - e.getEventTime()))
        / 1000.0;
    return press(e.getKeyCode(), key, action == KeyEvent.ACTION_DOWN, e.getRepeatCount(), t,
        e.isCanceled(), HostSurface.keyData(e));
  }
  /**
   * A platform key event of this code. A code held back now (a secret field has the keys) is not
   * the module's; one whose press it already has is told up, cancelled, so it is not left down.
   */
  boolean press(int code, String key, boolean down, int repeat, double t, boolean canceled,
      Map<String, Object> raw) {
    if (!open.test(code)) {
      if (held.contains(key))
        event(key, false, 0, t, true);
      return false;
    }
    return event(key, down, repeat, t, canceled, raw);
  }
  boolean event(String key, boolean down, int repeat, double t, boolean canceled) {
    return event(key, down, repeat, t, canceled, null);
  }
  /** raw: everything the platform says of the event (code, scan code, device, modifiers). */
  boolean event(
      String key, boolean down, int repeat, double t, boolean canceled, Map<String, Object> raw) {
    if (down && repeat == 0) {
      // A press belongs to whoever had the key when it went down, to its release.
      if (!captured.contains(key)) {
        held.remove(key);
        return false;
      }
      held.add(key);
    } else if (!held.contains(key)) {
      return false;
    }
    if (!down)
      held.remove(key);
    Map<String, Object> ev =
        map("key", key, "phase", down ? "down" : "up", "repeat", (double) repeat, "t", t);
    if (canceled)
      ev.put("canceled", true);
    if (raw != null)
      ev.put("raw", raw);
    if (deliver.test(ev))
      return true;
    clear();
    return false;
  }

  /** host.adjust_volume(steps): what the volume keys do, one step a call, with the system's panel. */
  static void adjustVolume(Context context, double steps) {
    AudioManager audio = context.getSystemService(AudioManager.class);
    if (audio == null || steps == 0)
      return;
    audio.adjustSuggestedStreamVolume(steps > 0 ? AudioManager.ADJUST_RAISE : AudioManager.ADJUST_LOWER,
        AudioManager.USE_DEFAULT_STREAM_TYPE, AudioManager.FLAG_SHOW_UI);
  }
}
