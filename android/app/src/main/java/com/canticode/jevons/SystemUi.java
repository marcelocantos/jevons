// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.content.pm.ActivityInfo;
import android.content.res.Configuration;
import android.graphics.Insets;
import android.graphics.Rect;
import android.util.DisplayMetrics;
import android.view.*;
import androidx.core.util.Consumer;
import androidx.window.java.layout.WindowInfoTrackerCallbackAdapter;
import androidx.window.layout.DisplayFeature;
import androidx.window.layout.FoldingFeature;
import androidx.window.layout.WindowInfoTracker;
import androidx.window.layout.WindowLayoutInfo;
import java.util.*;

/**
 * The window as the module sees and sets it: host.screen(), app.on_screen and
 * host.system_ui. The host reports what the platform reports (insets, cutouts, the keyboard, the
 * fold) and applies what it is asked; where the chrome goes is the module's.
 *
 * <p>Unless the module asks for edge_to_edge the window is padded past the bars, the cutout and
 * the keyboard as it always was, so a bundle that knows nothing of this is laid out as before.
 */
final class SystemUi {
  static final String LIGHT = "light", DARK = "dark", HIDDEN = "hidden", VISIBLE = "visible";
  /** Window size classes, in dp (the platform's breakpoints). */
  static final int WIDTH_MEDIUM = 600, WIDTH_EXPANDED = 840, HEIGHT_MEDIUM = 480,
                   HEIGHT_EXPANDED = 900;
  static final float BRIGHTNESS_SYSTEM = WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE;
  private final PadSession session;
  private Activity activity;
  private WindowInfoTrackerCallbackAdapter tracker;
  private final Consumer<WindowLayoutInfo> foldListener = this::layoutChanged;

  // What the module asked for (host.system_ui); the defaults are the app as it was.
  boolean edgeToEdge, keyboardAvoid = true, keepAwake, secure, showWhenLocked, turnScreenOn;
  String statusBar = LIGHT, navigation = VISIBLE, orientation = "any";
  Double brightness;

  // What the platform last reported.
  private Insets bars = Insets.NONE, ime = Insets.NONE;
  private List<Object> cutouts = new ArrayList<>();
  private Map<String, Object> fold;
  private String lastScreen = "";

  SystemUi(PadSession session) {
    this.session = session;
  }

  void attach(Activity activity) {
    this.activity = activity;
    View decor = activity.getWindow().getDecorView();
    decor.setOnApplyWindowInsetsListener((view, insets) -> {
      bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
      ime = insets.getInsets(WindowInsets.Type.ime());
      cutouts = new ArrayList<>();
      DisplayCutout cutout = insets.getDisplayCutout();
      if (cutout != null)
        for (Rect r : cutout.getBoundingRects())
          cutouts.add(rect(r));
      pad(view);
      // A sheet is a window of its own and hears nothing of this: tell it.
      if (activity instanceof MainActivity && ((MainActivity) activity).views != null)
        ((MainActivity) activity).views.insetsChanged(ime.bottom);
      changed();
      return insets;
    });
    try {
      tracker = new WindowInfoTrackerCallbackAdapter(WindowInfoTracker.getOrCreate(activity));
      tracker.addWindowLayoutInfoListener(activity, activity.getMainExecutor(), foldListener);
    } catch (RuntimeException unavailable) {
      HostLog.w("SystemUi", "no window layout tracking", unavailable);
    }
    // Before the first layout, not with the rest of apply(): a phone held sideways as the app
    // opens is not drawn that way first.
    orient();
    decor.post(this::apply);
  }
  void detach(Activity gone) {
    if (activity != gone)
      return;
    if (tracker != null)
      tracker.removeWindowLayoutInfoListener(foldListener);
    tracker = null;
    activity = null;
  }

  /**
   * The window's own padding. Edge to edge, the module draws under the bars and reads the insets;
   * the keyboard still pushes the window up unless the module said it follows it too.
   */
  private void pad(View decor) {
    if (!edgeToEdge)
      // The union is the larger inset a side: a window that targets Android 15 or later is
      // drawn edge to edge, and without this the keyboard covers what is being typed.
      decor.setPadding(Math.max(bars.left, ime.left), Math.max(bars.top, ime.top),
          Math.max(bars.right, ime.right), Math.max(bars.bottom, ime.bottom));
    else
      decor.setPadding(0, 0, 0, keyboardAvoid ? ime.bottom : 0);
  }

  private void layoutChanged(WindowLayoutInfo info) {
    Map<String, Object> found = null;
    for (DisplayFeature feature : info.getDisplayFeatures())
      if (feature instanceof FoldingFeature) {
        FoldingFeature f = (FoldingFeature) feature;
        // The platform's own words: FLAT, HALF_OPENED; HORIZONTAL, VERTICAL; NONE, FULL.
        found = map("state", lower(f.getState()), "orientation", lower(f.getOrientation()),
            "occlusion", lower(f.getOcclusionType()), "separating", f.isSeparating(), "bounds",
            rect(f.getBounds()));
      }
    fold = found;
    changed();
  }
  private static String lower(Object platformName) {
    return String.valueOf(platformName).toLowerCase(Locale.ROOT);
  }
  private double density() {
    return activity == null ? session.context.getResources().getDisplayMetrics().density
                            : activity.getResources().getDisplayMetrics().density;
  }
  private Map<String, Object> rect(Rect r) {
    double d = density();
    return map("x", r.left / d, "y", r.top / d, "width", r.width() / d, "height", r.height() / d);
  }
  private Map<String, Object> edges(Insets i) {
    double d = density();
    // Leading and trailing are left and right: the app's chrome is not mirrored.
    return map("top", i.top / d, "bottom", i.bottom / d, "leading", i.left / d, "trailing",
        i.right / d);
  }

  /**
   * host.screen(): {width, height, safe, insets, keyboard, cutouts, fold?, orientation, density,
   * refresh_hz, window}. `safe` is what the module must keep clear of: zero while the window is
   * padded for it, the real insets once it draws edge to edge. `insets` is always the real ones.
   */
  Map<String, Object> screen() {
    Map<String, Object> s = map("width", session.width, "height", session.height, "safe",
        edges(edgeToEdge ? bars : Insets.NONE), "insets", edges(bars), "keyboard",
        map("height", ime.bottom / density(), "visible", ime.bottom > 0), "cutouts", cutouts,
        "density", density(), "edge_to_edge", edgeToEdge);
    if (fold != null)
      s.put("fold", fold);
    Configuration config = (activity == null ? session.context : activity).getResources().getConfiguration();
    s.put("orientation",
        config.orientation == Configuration.ORIENTATION_LANDSCAPE ? "landscape" : "portrait");
    int w = config.screenWidthDp, h = config.screenHeightDp;
    Map<String, Object> window = map("width", (double) w, "height", (double) h, "width_class",
        w < WIDTH_MEDIUM ? "compact" : w < WIDTH_EXPANDED ? "medium" : "expanded", "height_class",
        h < HEIGHT_MEDIUM ? "compact" : h < HEIGHT_EXPANDED ? "medium" : "expanded");
    if (activity != null) {
      window.put("mode", activity.isInPictureInPictureMode() ? "pip"
              : activity.isInMultiWindowMode()               ? "split"
                                                             : "full");
      Display display = activity.getDisplay();
      if (display != null) {
        s.put("refresh_hz", (double) display.getRefreshRate());
        DisplayMetrics real = new DisplayMetrics();
        display.getRealMetrics(real);
        s.put("display", map("width", real.widthPixels / density(), "height",
            real.heightPixels / density(), "id", (double) display.getDisplayId(), "name",
            display.getName()));
      }
    }
    s.put("window", window);
    return s;
  }

  /** The screen may have changed: the module hears app.on_screen once per real change. */
  void changed() {
    Map<String, Object> now = screen();
    String encoded = json(now);
    if (encoded.equals(lastScreen))
      return;
    lastScreen = encoded;
    session.main.post(() -> {
      session.emit("on_screen", now);
      session.surface.system("window", "changed", now);
    });
  }

  Map<String, Object> current() {
    Map<String, Object> m = map("edge_to_edge", edgeToEdge, "keyboard_avoid", keyboardAvoid,
        "keep_awake", keepAwake, "secure", secure, "show_when_locked", showWhenLocked,
        "turn_screen_on", turnScreenOn, "status_bar", statusBar, "navigation", navigation,
        "orientation", orientation);
    if (brightness != null)
      m.put("brightness", brightness);
    return m;
  }

  /** host.system_ui(table): sets the fields given, leaves the rest, and answers the whole state. */
  Map<String, Object> set(Map<String, Object> wanted) {
    if (wanted.containsKey("edge_to_edge"))
      edgeToEdge = yes(wanted.get("edge_to_edge"));
    if (wanted.containsKey("keyboard_avoid"))
      keyboardAvoid = yes(wanted.get("keyboard_avoid"));
    if (wanted.containsKey("keep_awake"))
      keepAwake = yes(wanted.get("keep_awake"));
    if (wanted.containsKey("secure"))
      secure = yes(wanted.get("secure"));
    if (wanted.containsKey("show_when_locked"))
      showWhenLocked = yes(wanted.get("show_when_locked"));
    if (wanted.containsKey("turn_screen_on"))
      turnScreenOn = yes(wanted.get("turn_screen_on"));
    if (wanted.get("status_bar") instanceof String)
      statusBar = s(wanted, "status_bar");
    if (wanted.get("navigation") instanceof String)
      navigation = s(wanted, "navigation");
    if (wanted.get("orientation") instanceof String)
      orientation = s(wanted, "orientation");
    if (wanted.containsKey("brightness"))
      brightness = wanted.get("brightness") instanceof Number
          ? Math.max(0, Math.min(1, num(wanted.get("brightness"), 1)))
          : null;
    apply();
    return current();
  }
  /** A new bundle starts from the app as it was; it asks again for what it wants. */
  void reset() {
    edgeToEdge = keepAwake = secure = showWhenLocked = turnScreenOn = false;
    keyboardAvoid = true;
    statusBar = LIGHT;
    navigation = VISIBLE;
    orientation = "any";
    brightness = null;
    apply();
  }

  /**
   * The orientation asked of the platform. A bundle's own ask wins. With none ("any"), a
   * display whose smallest width is compact (a phone, a folding phone's outer screen) stays in
   * portrait, and any larger one follows the device. The breakpoint is the one above which
   * Android 16 ignores an app's orientation lock.
   */
  static int requested(String orientation, double smallestWidthDp) {
    switch (orientation) {
      case "portrait":
        return ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT;
      case "landscape":
        return ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE;
      case "locked":
        return ActivityInfo.SCREEN_ORIENTATION_LOCKED;
      default:
        return smallestWidthDp < WIDTH_MEDIUM ? ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
                                              : ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED;
    }
  }
  /**
   * Judged on the display the window is on, whole, so neither rotation nor a split changes the
   * answer. Folding and unfolding rebuild the activity, which attaches and asks again.
   */
  private void orient() {
    Rect display = activity.getWindowManager().getMaximumWindowMetrics().getBounds();
    int wanted = requested(orientation, Math.min(display.width(), display.height()) / density());
    if (activity.getRequestedOrientation() != wanted)
      activity.setRequestedOrientation(wanted);
  }

  private void flag(Window window, int flag, boolean on) {
    if (on)
      window.addFlags(flag);
    else
      window.clearFlags(flag);
  }
  void apply() {
    if (activity == null)
      return;
    Window window = activity.getWindow();
    flag(window, WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON, keepAwake);
    flag(window, WindowManager.LayoutParams.FLAG_SECURE, secure);
    activity.setShowWhenLocked(showWhenLocked);
    activity.setTurnScreenOn(turnScreenOn);
    WindowManager.LayoutParams params = window.getAttributes();
    float wanted = brightness == null ? BRIGHTNESS_SYSTEM : brightness.floatValue();
    if (params.screenBrightness != wanted) {
      params.screenBrightness = wanted;
      window.setAttributes(params);
    }
    orient();
    WindowInsetsController controller = window.getInsetsController();
    if (controller != null) {
      // "light" bars are light behind dark icons, as the app always had them.
      int lightBars = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
          | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
      controller.setSystemBarsAppearance(DARK.equals(statusBar) ? 0 : lightBars, lightBars);
      controller.setSystemBarsBehavior(
          WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
      if (HIDDEN.equals(statusBar))
        controller.hide(WindowInsets.Type.statusBars());
      else
        controller.show(WindowInsets.Type.statusBars());
      if (HIDDEN.equals(navigation))
        controller.hide(WindowInsets.Type.navigationBars());
      else
        controller.show(WindowInsets.Type.navigationBars());
    }
    View decor = window.getDecorView();
    pad(decor);
    decor.requestApplyInsets();
    changed();
  }
}
