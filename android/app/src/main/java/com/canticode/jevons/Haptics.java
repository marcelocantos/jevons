// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.os.Build;
import android.os.VibratorManager;
import android.view.HapticFeedbackConstants;
import android.view.View;

/**
 * host.haptic(kind): the contract's kinds as Android's haptic feedback constants. These follow
 * the owner's touch-feedback setting and need no vibration permission.
 */
final class Haptics {
  static final int NONE = -1;
  private Haptics() {}

  static boolean available(Context context) {
    VibratorManager vibrators = context.getSystemService(VibratorManager.class);
    return vibrators != null && vibrators.getDefaultVibrator().hasVibrator();
  }
  /** The feedback constant for kind on this SDK level, or NONE for an unknown kind. */
  static int constant(String kind, int sdk) {
    boolean u = sdk >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE;
    switch (kind == null ? "" : kind) {
      case "selection":
        return u ? HapticFeedbackConstants.SEGMENT_TICK : HapticFeedbackConstants.CLOCK_TICK;
      case "alignment":
        return u ? HapticFeedbackConstants.SEGMENT_FREQUENT_TICK
                 : HapticFeedbackConstants.CLOCK_TICK;
      case "light":
        return HapticFeedbackConstants.KEYBOARD_TAP;
      case "medium":
        return HapticFeedbackConstants.VIRTUAL_KEY;
      case "heavy":
        return HapticFeedbackConstants.LONG_PRESS;
      case "success":
      case "path_complete":
        return HapticFeedbackConstants.CONFIRM;
      case "warning":
        return u ? HapticFeedbackConstants.GESTURE_THRESHOLD_ACTIVATE
                 : HapticFeedbackConstants.LONG_PRESS;
      case "error":
        return HapticFeedbackConstants.REJECT;
      default:
        return NONE;
    }
  }
  static void play(View view, String kind) {
    int feedback = constant(kind, Build.VERSION.SDK_INT);
    if (view != null && feedback != NONE)
      view.performHapticFeedback(feedback);
  }
}
