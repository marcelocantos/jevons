// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.Map;
import java.util.function.Function;

/**
 * System back, asked of the module before the platform has it (host.watch("back")). The module
 * decides what back closes (overlay.luau: the topmost layer on that window); the host only says
 * which window it was pressed in, a sheet by its id or the canvas, and runs the platform's own back
 * (close the sheet, leave the app) when the module did not take it. A module that fails to answer
 * has not taken it: back always does something.
 */
final class SystemBack {
  private SystemBack() {}

  /** The event's data: {sheet = id} for a sheet's window, empty for the canvas. */
  static Map<String, Object> data(String sheet) {
    return sheet == null || sheet.isEmpty() ? map() : map("sheet", sheet);
  }

  /** Back pressed: the module first, then, unless it answered true, the platform. */
  static boolean press(Function<Map<String, Object>, Object> module, String sheet, Runnable platform) {
    Object answer;
    try {
      answer = module.apply(data(sheet));
    } catch (RuntimeException failed) {
      answer = null;
    }
    boolean taken = yes(answer);
    if (!taken)
      platform.run();
    return taken;
  }
}
