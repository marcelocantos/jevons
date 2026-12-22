// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.view.KeyEvent;
import java.util.Collection;

/**
 * The one rule for keys while a secret_field has them, in the activity's window or a sheet's
 * (docs/design/secret-cards.md): no module is given any key but one that types nothing. Every
 * way a key reaches a module asks it where the module is reached, not where the key arrives:
 * captured keys (HardwareKeys), raw keys (HostSurface.key) and text (PadViews.key, typed).
 */
final class SecretKeys {
  private SecretKeys() {}

  /**
   * Whether this key types nothing: volume, mute, the headset's button and the media keys.
   * A list of what passes, so a key nobody thought of (Delete, a modifier, a characters event
   * with no code) is held back.
   */
  static boolean typesNothing(int code) {
    switch (code) {
      case KeyEvent.KEYCODE_VOLUME_UP:
      case KeyEvent.KEYCODE_VOLUME_DOWN:
      case KeyEvent.KEYCODE_VOLUME_MUTE:
      case KeyEvent.KEYCODE_MUTE:
      case KeyEvent.KEYCODE_HEADSETHOOK:
      case KeyEvent.KEYCODE_MEDIA_PLAY:
      case KeyEvent.KEYCODE_MEDIA_PAUSE:
      case KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE:
      case KeyEvent.KEYCODE_MEDIA_STOP:
      case KeyEvent.KEYCODE_MEDIA_NEXT:
      case KeyEvent.KEYCODE_MEDIA_PREVIOUS:
      case KeyEvent.KEYCODE_MEDIA_REWIND:
      case KeyEvent.KEYCODE_MEDIA_FAST_FORWARD:
      case KeyEvent.KEYCODE_MEDIA_RECORD:
      case KeyEvent.KEYCODE_MEDIA_SKIP_FORWARD:
      case KeyEvent.KEYCODE_MEDIA_SKIP_BACKWARD:
      case KeyEvent.KEYCODE_MEDIA_STEP_FORWARD:
      case KeyEvent.KEYCODE_MEDIA_STEP_BACKWARD:
      case KeyEvent.KEYCODE_MEDIA_CLOSE:
      case KeyEvent.KEYCODE_MEDIA_EJECT:
      case KeyEvent.KEYCODE_MEDIA_AUDIO_TRACK:
        return true;
      default:
        return false;
    }
  }

  /** Whether the focused view of any window (null: none) is one of the secret fields. */
  static boolean inField(Collection<?> secretFields, Object... focused) {
    for (Object view : focused)
      if (view != null && secretFields.contains(view))
        return true;
    return false;
  }

  /**
   * The id of the secret field step places on in the same card ("secrets.field.<card>.<n>",
   * secrets.luau), or null when step is 0 or the id names no place.
   */
  static String neighbour(String id, int step) {
    int dot = id.lastIndexOf('.');
    if (step == 0 || dot < 0)
      return null;
    try {
      return id.substring(0, dot + 1) + (Integer.parseInt(id.substring(dot + 1)) + step);
    } catch (NumberFormatException unnumbered) {
      return null;
    }
  }

  /** Whether a module may be given this key, when a secret field has the keys or has not. */
  static boolean moduleMayHave(int code, boolean typingSecret) {
    return !typingSecret || typesNothing(code);
  }
}
