// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.app.ActivityManager;
import android.app.Dialog;
import android.app.KeyguardManager;
import android.bluetooth.BluetoothClass;
import android.bluetooth.BluetoothDevice;
import android.content.*;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.drawable.Drawable;
import android.hardware.Sensor;
import android.hardware.SensorEvent;
import android.hardware.SensorEventListener;
import android.hardware.SensorManager;
import android.net.ConnectivityManager;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.text.format.DateFormat;
import android.util.Base64;
import android.view.Choreographer;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.accessibility.AccessibilityManager;
import android.widget.AbsSeekBar;
import android.widget.EditText;
import android.widget.HorizontalScrollView;
import android.widget.ScrollView;
import android.widget.TextView;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.Array;
import java.nio.file.Files;
import java.nio.file.StandardCopyOption;
import java.util.*;
import java.util.concurrent.TimeUnit;

/**
 * The generic host surface.
 *
 * <p>The rule: the host carries the platform's facts and verbs to Luau under the platform's own
 * names. It chooses none of them and gives none of them meaning. A broadcast is watched by its
 * action string, a permission asked by its manifest name, an
 * activity started from a table that maps straight onto an Intent. The test for any change here:
 * if the next feature in this family arrives, does this file need editing? If so, the primitive
 * is too narrow.
 *
 * <p>Portable names live in the bundle's system.luau, which maps each platform's names onto them.
 */
final class HostSurface {
  static final String[] NAMES = {"watch", "facts", "setting", "permission", "open", "can_open",
      "system_ui", "field", "cancel_notification", "notifications", "set_badge",
      "notification_categories", "audio_session", "set_volume", "tone", "media_session",
      "file_stat", "file_read", "file_release", "logs",
      "next_frame", "measure", "frame", "wake_lock", "phrases", "takes", "rehear", "confirm_phrase",
      "packages", "app_icon"};
  /** What each of these adds to env.capabilities, so a bundle can tell an older host. */
  static final String[] CAPABILITIES = {"watch", "facts", "permission", "open", "intent",
      "system_ui", "screen_events", "field", "notification_actions", "audio_session",
      "media_session", "file_handles", "haptic_patterns", "logs",
      "next_frame", "key_events", "hover", "scroll", "measure", "pointer", "bluetooth",
      "facts_callback", "wake_lock", "phrases", "rehear", "packages"};
  static final String PERMISSION_PREFIX = "android.permission.";
  /** Where earlier builds kept "the owner has been asked" (AskedFlags takes it up once). */
  static final String ASKED = "permission.asked.";
  static final String GRANTED = "granted", DENIED = "denied", BLOCKED = "blocked",
                      UNDECLARED = "undeclared";
  static final String CONSUMED = "com.canticode.jevons.intent.consumed";
  static final String WAKE_LOCK_TAG = "Jevons:module";

  final PadSession session;
  /** Main thread only, while this surface answers the rehear callback. */
  private NearMiss.Miss answeringMiss;
  final Context context;
  final HostFiles files;
  final Takes takes;
  final SystemUi ui;
  final AudioSession audio;
  final Bluetooth bluetooth;
  /** host.wake_lock: a partial wake lock, held only while the current bundle asks for it. */
  private final PowerManager.WakeLock wakeLock;
  /** What each Luau state asked to hold. What the platform holds is worked out from it. */
  private final StateHolds<Luau> holds = new StateHolds<>();
  /** The curated sources the platform is watching now (the current state's, after reconcile). */
  private final Set<String> watching = new HashSet<>();
  /** The system_ui fields applied now; null until the first reconcile resets the window. */
  private Map<String, Object> appliedUi;
  /** The audio settings and media session applied now (the current state's). */
  private Map<String, Object> appliedAudio = new LinkedHashMap<>(), appliedMedia;
  private boolean closed;
  // Ids for fingers that are down. Installed for the life of the activity, so a long press can
  // name the gesture that started it before the module asks to be told about pointers.
  private final PointerGesture pointers = new PointerGesture();
  private final Map<String, BroadcastReceiver> broadcasts = new HashMap<>();
  private final List<Map<String, Object>> pendingIntents = new ArrayList<>();
  private ConnectivityManager.NetworkCallback networkCallback;
  private ClipboardManager.OnPrimaryClipChangedListener clipboardListener;
  private OnBackInvokedCallback backCallback;
  // The sheet window in front (PadViews) and back's callback on it: a sheet is a window of its own,
  // whose back the activity's callback never sees.
  private Dialog sheet;
  private String sheetId = "";
  private OnBackInvokedCallback sheetBackCallback;
  private Activity.ScreenCaptureCallback screenshotCallback;
  private Activity activity;
  private final ComponentCallbacks2 callbacks = new ComponentCallbacks2() {
    @Override
    public void onConfigurationChanged(Configuration changed) {
      system("config", "changed", config(changed));
      ui.changed();
    }
    @Override
    @SuppressWarnings("deprecation")
    public void onLowMemory() {
      system("memory", "low", map());
    }
    @Override
    public void onTrimMemory(int level) {
      system("memory", "trim",
          map("level",
              AudioSession.names(ComponentCallbacks2.class, "TRIM_MEMORY_")
                  .getOrDefault(level, String.valueOf(level)),
              "value", (double) level));
    }
  };

  HostSurface(PadSession session) {
    this.session = session;
    context = session.context;
    files = new HostFiles(context);
    takes = new Takes(session);
    ui = new SystemUi(session);
    audio = new AudioSession(session);
    bluetooth = new Bluetooth(context);
    wakeLock = context.getSystemService(PowerManager.class)
                   .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, WAKE_LOCK_TAG);
    wakeLock.setReferenceCounted(false);
    context.registerComponentCallbacks(callbacks);
  }

  static void capabilities(Map<String, Object> c) {
    for (String name : CAPABILITIES)
      c.put(name, true);
  }

  void attach(Activity activity) {
    this.activity = activity;
    ui.attach(activity);
    if (watching.contains("back"))
      back(true);
    if (watching.contains("screenshot"))
      screenshot(true);
  }
  void detach(Activity gone) {
    if (activity != gone)
      return;
    back(false);
    screenshot(false);
    ui.detach(gone);
    activity = null;
  }
  /**
   * A new state is current (PadSession.load): it starts with nothing watched, the window as the
   * app has it and no wake lock. If its load fails, closing it brings back the survivor's.
   */
  void bundleChanged() {
    adopt(session.vm);
    reconcile();
    // Launches and shares that arrived before any bundle ran are this one's to hear.
    List<Map<String, Object>> held = new ArrayList<>(pendingIntents);
    pendingIntents.clear();
    for (Map<String, Object> ev : held)
      session.main.post(() -> deliverIntent(ev));
  }
  void close() {
    context.unregisterComponentCallbacks(callbacks);
    takes.close();
    for (String source : new ArrayList<>(watching))
      apply(source, false);
    watching.clear();
    for (BroadcastReceiver receiver : broadcasts.values())
      context.unregisterReceiver(receiver);
    broadcasts.clear();
    audio.reset();
    if (wakeLock.isHeld())
      wakeLock.release();
    closed = true;
    bluetooth.close();
  }

  // MARK: What the current state holds (StateHolds)

  /** Tracks a state once it is current, so closing it, committed or rolled back, reconciles. */
  private void adopt(Luau state) {
    if (state == null || holds.known(state))
      return;
    holds.of(state);
    state.onClose(() -> {
      holds.forget(state);
      // Its tones end with it; the survivor's play on.
      audio.releaseOwnedBy(state);
      reconcile();
    });
  }
  /** The asks of the state calling the host now: always the current one. */
  private StateHolds.Asks asks() {
    Luau state = session.vm;
    if (state == null || closed)
      return new StateHolds.Asks(); // No state to own it: held by nobody.
    adopt(state);
    return holds.of(state);
  }
  /**
   * Makes the platform hold exactly what the current state asked for: its watched sources and
   * broadcasts, its system_ui fields, its wake lock. Called whenever the current state changes
   * or closes, and after each ask; it only changes what differs.
   */
  void reconcile() {
    if (closed)
      return;
    StateHolds.Asks want = holds.wanted(session.closed ? null : session.vm);
    for (String source : new ArrayList<>(watching))
      if (!want.sources.contains(source)) {
        watching.remove(source);
        apply(source, false);
      }
    for (String source : want.sources)
      if (watching.add(source))
        apply(source, true);
    for (String action : new ArrayList<>(broadcasts.keySet()))
      if (!want.broadcasts.contains(action))
        context.unregisterReceiver(broadcasts.remove(action));
    for (String action : want.broadcasts)
      if (!broadcasts.containsKey(action))
        register(action);
    if (!want.ui.equals(appliedUi)) {
      ui.reset();
      if (!want.ui.isEmpty())
        ui.set(new LinkedHashMap<>(want.ui));
      appliedUi = new LinkedHashMap<>(want.ui);
    }
    if (want.wakeLock && !wakeLock.isHeld())
      wakeLock.acquire();
    else if (!want.wakeLock && wakeLock.isHeld())
      wakeLock.release();
    if (!want.audio.equals(appliedAudio)) {
      audio.hold(appliedAudio, want.audio);
      appliedAudio = new LinkedHashMap<>(want.audio);
    }
    if (!Objects.equals(want.media, appliedMedia)) {
      audio.mediaSession(want.media);
      appliedMedia = want.media == null ? null : new LinkedHashMap<>(want.media);
    }
    // Against what is captured now, not a record of it: a module that fails loses its capture
    // inside HardwareKeys, and the survivor must still get its own back.
    if (!new HashSet<>(want.keys).equals(session.keys.captured())) {
      if (want.keys.isEmpty())
        session.keys.clear();
      else
        session.keys.capture(new ArrayList<>(want.keys));
    }
  }
  /**
   * host.audio_session(table): applied now and kept as the current state's own settings. A
   * setting put back to the system's own (focus "none", mode "normal", route false, mic_muted
   * false) is no longer asked for.
   */
  Map<String, Object> audioSession(Map<String, Object> wanted) {
    Map<String, Object> answer = audio.configure(wanted);
    Map<String, Object> mine = asks().audio;
    mine.putAll(wanted);
    Object focus = mine.get("focus");
    if (focus == null || str(focus).isEmpty() || str(focus).equals("none")) {
      mine.remove("focus");
      mine.remove("usage");
      mine.remove("content_type");
    }
    if ("normal".equals(mine.get("mode")))
      mine.remove("mode");
    if (mine.containsKey("route") && !(mine.get("route") instanceof String) && !(mine.get("route") instanceof Number))
      mine.remove("route");
    if (mine.containsKey("mic_muted") && !yes(mine.get("mic_muted")))
      mine.remove("mic_muted");
    appliedAudio = new LinkedHashMap<>(holds.wanted(session.vm).audio);
    return answer;
  }
  /**
   * The app stopped all audio (it left the foreground, or a module failed): the media session
   * and audio focus ended, so the current state no longer holds them; it asks again.
   */
  void outputReleased() {
    Luau state = session.vm;
    if (state != null && holds.known(state)) {
      StateHolds.Asks mine = holds.of(state);
      mine.media = null;
      mine.audio.remove("focus");
      mine.audio.remove("usage");
      mine.audio.remove("content_type");
      appliedAudio = new LinkedHashMap<>(mine.audio);
    }
    appliedMedia = null;
  }
  /** host.media_session(spec | nil): begun or ended now, and the current state's own. */
  void mediaSession(Object wanted) {
    audio.mediaSession(wanted);
    asks().media = wanted instanceof Map ? new LinkedHashMap<>(obj(wanted)) : null;
    Map<String, Object> now = holds.wanted(session.vm).media;
    appliedMedia = now == null ? null : new LinkedHashMap<>(now);
  }
  /** host.capture_keys(names): these keys from their next press, the current state's own. */
  void captureKeys(List<Object> names) {
    session.keys.capture(names);
    List<String> mine = asks().keys;
    mine.clear();
    for (Object n : names)
      mine.add(str(n));
  }
  /** host.wake_lock(on?): the current state asks to hold the CPU awake, or not. Answers whether held. */
  boolean wakeLock(Object on) {
    if (on != null) {
      asks().wakeLock = yes(on);
      reconcile();
    }
    return wakeLock.isHeld();
  }
  /** host.system_ui(table): the current state's window asks, applied now and kept as its own. */
  Map<String, Object> systemUi(Map<String, Object> wanted) {
    asks().ui.putAll(wanted);
    Map<String, Object> now = ui.set(wanted);
    appliedUi = new LinkedHashMap<>(holds.wanted(session.vm).ui);
    return now;
  }

  // MARK: Events: host.watch and app.on_system

  /**
   * One event for the module: app.on_system({source, name, t, data}). Returns what the handler
   * returned (true means "mine": a key is consumed, back does not leave the app). Nothing is
   * logged here: a payload may hold personal data.
   */
  Object system(String source, String name, Object data) {
    if (Looper.myLooper() != session.main.getLooper()) {
      session.main.post(() -> system(source, name, data));
      return null;
    }
    if (!source.equals("broadcast") && !watching.contains(source))
      return null;
    if (session.vm == null || session.closed || !session.vm.defines("on_system"))
      return null;
    Object answer =
        session.call("on_system", map("source", source, "name", name, "t", session.now(), "data", data));
    session.update();
    return answer;
  }

  /** The gesture of the finger that is down, or 0. A long press reports this with its action. */
  int pointerGesture() {
    return pointers.current();
  }

  boolean watching(String source) {
    return watching.contains(source);
  }

  /**
   * A touch on a window, observed and never consumed. Down, up and cancel are reported only
   * while the module is watching {@code pointer}; the gesture id is tracked either way. Moves
   * are not reported: a report rebuilds, and a rebuild during a drag drops the selection.
   */
  void observePointer(MotionEvent event, View root) {
    if (event == null)
      return;
    // Whether another app's window covers this touch, for the button click it may make (StepUp.touched).
    StepUp.touched(event);
    int action = event.getActionMasked();
    int index = event.getActionIndex();
    int pointerId = event.getPointerId(index);
    String phase = null;
    int gesture = 0;
    float x = event.getRawX(index);
    float y = event.getRawY(index);
    if (action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN) {
      gesture = pointers.down(pointerId);
      phase = "down";
    } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_POINTER_UP) {
      gesture = pointers.id(pointerId);
      pointers.up(pointerId);
      phase = "up";
    } else if (action == MotionEvent.ACTION_CANCEL) {
      gesture = pointers.current();
      pointers.clear();
      phase = "cancel";
    } else {
      return;
    }
    if (!watching.contains("pointer"))
      return;
    system("pointer", phase, map("phase", phase, "gesture", gesture, "id", hitID(root, x, y)));
  }

  /** The reader scrolled a view. Ignored unless {@code pointer} is being watched. */
  void reportScroll(String id) {
    if (!watching.contains("pointer"))
      return;
    system("pointer", "scroll", map("phase", "scroll", "gesture", pointers.current(), "id", id == null ? "" : id));
  }

  /**
   * The id of the view the touch reaches, walking up until a view carries a string tag. Empty
   * when none does.
   *
   * <p>The rule: the reported view is the one Android dispatches the touch to, never merely the
   * top-most view under the finger. A view that takes no touches (an empty, transparent or
   * disabled layer kept in the tree, such as the topic card's scrim slot) lets the touch through
   * to what is under it, so it is not what was touched. Before 19 Dec the top-most view was
   * reported: every tap on the reaction rail read as a tap on the empty scrim slot, the rail
   * closed before its button's click, and the owner's 👍 did nothing. iOS reports
   * {@code UIWindow.hitTest}, which already follows the touch.
   */
  static String hitID(View root, float rawX, float rawY) {
    View hit = reached(root, rawX, rawY);
    if (hit == null)
      hit = deepest(root, rawX, rawY);
    for (View at = hit; at != null; at = at.getParent() instanceof View ? (View) at.getParent() : null) {
      Object tag = at.getTag();
      if (tag instanceof String && !((String) tag).isEmpty())
        return (String) tag;
    }
    return "";
  }

  /**
   * The view a touch at this point is dispatched to: the top-most child under it that takes the
   * touch, depth first, as ViewGroup.dispatchTouchEvent tries them. Null when nothing there takes
   * touches (bare background).
   */
  static View reached(View view, float rawX, float rawY) {
    if (!under(view, rawX, rawY))
      return null;
    if (view instanceof ViewGroup) {
      ViewGroup group = (ViewGroup) view;
      for (int i = group.getChildCount() - 1; i >= 0; i--) {
        View child = reached(group.getChildAt(i), rawX, rawY);
        if (child != null)
          return child;
      }
    }
    return takesTouches(view) ? view : null;
  }

  /**
   * Whether a touch that starts on this view is kept: by View.onTouchEvent, by a slider's drag,
   * or by a touch listener of ours that consumes it (a drawing that follows the pointer, a panel
   * that covers what it paints over). A disabled view's listener is not called.
   */
  static boolean takesTouches(View view) {
    if (view.isClickable() || view.isLongClickable() || view.isContextClickable())
      return true;
    if (view instanceof ScrollView || view instanceof HorizontalScrollView)
      return true;
    if (view.isEnabled() && (view instanceof AbsSeekBar
        || Boolean.TRUE.equals(view.getTag(R.id.consumes_touch))))
      return true;
    return view instanceof TextView && (((TextView) view).isTextSelectable() || view instanceof EditText);
  }

  private static boolean under(View view, float rawX, float rawY) {
    if (view == null || view.getVisibility() != View.VISIBLE || view.getWidth() <= 0 || view.getHeight() <= 0)
      return false;
    int[] loc = new int[2];
    view.getLocationOnScreen(loc);
    float x = rawX - loc[0];
    float y = rawY - loc[1];
    return x >= 0 && y >= 0 && x < view.getWidth() && y < view.getHeight();
  }

  /** The deepest view under the point, whatever it takes: the fallback for bare background. */
  private static View deepest(View view, float rawX, float rawY) {
    if (!under(view, rawX, rawY))
      return null;
    if (view instanceof ViewGroup) {
      ViewGroup group = (ViewGroup) view;
      for (int i = group.getChildCount() - 1; i >= 0; i--) {
        View child = deepest(group.getChildAt(i), rawX, rawY);
        if (child != null)
          return child;
      }
    }
    return view;
  }

  /** host.watch(source, on) or host.watch(source, name, on): false for a source unknown here. */
  boolean watch(Object[] args) {
    String source = args.length > 0 ? str(args[0]) : "";
    boolean named = args.length > 2 || (args.length > 1 && args[1] instanceof String);
    String name = named ? str(args[1]) : "";
    boolean on = yes(named ? (args.length > 2 ? args[2] : Boolean.TRUE) : (args.length > 1 ? args[1] : Boolean.TRUE));
    switch (source) {
      case "broadcast":
        if (!name.isEmpty()) {
          if (on)
            asks().broadcasts.add(name);
          else
            asks().broadcasts.remove(name);
          reconcile();
        }
        return true;
      case "key":
      case "config":
      case "window":
      case "memory":
      case "lifecycle":
      case "media":
      case "audio":
      case "network":
      case "clipboard":
      case "back":
      case "screenshot":
      case "pointer":
        if (on)
          asks().sources.add(source);
        else
          asks().sources.remove(source);
        reconcile();
        return true;
      default:
        return false;
    }
  }
  private void apply(String source, boolean on) {
    switch (source) {
      case "audio":
        audio.watch(on);
        break;
      case "network":
        network(on);
        break;
      case "clipboard":
        clipboard(on);
        break;
      case "back":
        back(on);
        break;
      case "screenshot":
        screenshot(on);
        break;
      default:
        break;
    }
  }

  /**
   * host.packages(names): what of these is installed, by package: {version, code, installer,
   * updated}. Only what the manifest lets this app see; a name not here is not installed.
   */
  private Map<String, Object> installedPackages(List<Object> names) {
    PackageManager pm = context.getPackageManager();
    Map<String, Object> out = new LinkedHashMap<>();
    for (Object o : names) {
      String name = str(o);
      try {
        PackageInfo info = pm.getPackageInfo(name, 0);
        String installer = null;
        try {
          installer = pm.getInstallSourceInfo(name).getInstallingPackageName();
        } catch (PackageManager.NameNotFoundException | IllegalArgumentException unknown) {
          // No record of who installed it.
        }
        out.put(name, map("version", str(info.versionName), "code", (double) info.getLongVersionCode(),
            "installer", str(installer), "updated", (double) info.lastUpdateTime));
      } catch (PackageManager.NameNotFoundException | IllegalArgumentException absent) {
        // Not installed (or not visible to this app, or no Android package name): the
        // others are still read.
      }
    }
    return out;
  }

  /** host.app_icon(name): the installed app's icon as a base64 PNG, or nil. */
  private String appIcon(String name) {
    final int size = 192;
    try {
      Drawable icon = context.getPackageManager().getApplicationIcon(name);
      Bitmap bitmap = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888);
      icon.setBounds(0, 0, size, size);
      icon.draw(new Canvas(bitmap));
      ByteArrayOutputStream png = new ByteArrayOutputStream();
      bitmap.compress(Bitmap.CompressFormat.PNG, 100, png);
      bitmap.recycle();
      return Base64.encodeToString(png.toByteArray(), Base64.NO_WRAP);
    } catch (PackageManager.NameNotFoundException absent) {
      return null;
    }
  }

  /** Any broadcast action, by its string. Its extras reach the module as a table. */
  private void register(String action) {
    BroadcastReceiver receiver = new BroadcastReceiver() {
      @Override
      public void onReceive(Context c, Intent intent) {
        // Reading an extra can wait on another process (a BluetoothDevice's name waits on the
        // Bluetooth stack), so the table is made off the main thread, in arrival order, and
        // the event then goes to the module on the main thread (🎯T1461).
        bluetooth.later(() -> system("broadcast", action, intentTable(intent)));
      }
    };
    IntentFilter filter = new IntentFilter(action);
    // A package broadcast (added, removed, replaced) names its package in a "package:" address,
    // and reaches only a filter that takes that scheme.
    if (action.startsWith("android.intent.action.PACKAGE_"))
      filter.addDataScheme("package");
    broadcasts.put(action, receiver);
    // Exported: system broadcasts come from other processes. A module must not treat a
    // broadcast as proof of who sent it.
    context.registerReceiver(receiver, filter, Context.RECEIVER_EXPORTED);
  }
  private void network(boolean on) {
    ConnectivityManager cm = context.getSystemService(ConnectivityManager.class);
    if (networkCallback != null) {
      cm.unregisterNetworkCallback(networkCallback);
      networkCallback = null;
    }
    if (!on)
      return;
    networkCallback = new ConnectivityManager.NetworkCallback() {
      private void tell(String name) {
        session.main.post(() -> system("network", name, network()));
      }
      @Override
      public void onAvailable(Network network) {
        tell("available");
      }
      @Override
      public void onLost(Network network) {
        tell("lost");
      }
      @Override
      public void onCapabilitiesChanged(Network network, NetworkCapabilities caps) {
        tell("capabilities_changed");
      }
    };
    cm.registerDefaultNetworkCallback(networkCallback);
  }
  private void clipboard(boolean on) {
    ClipboardManager manager = context.getSystemService(ClipboardManager.class);
    if (clipboardListener != null) {
      manager.removePrimaryClipChangedListener(clipboardListener);
      clipboardListener = null;
    }
    if (!on)
      return;
    clipboardListener = () -> {
      List<Object> types = new ArrayList<>();
      ClipDescription description = manager.getPrimaryClipDescription();
      if (description != null)
        for (int i = 0; i < description.getMimeTypeCount(); i++)
          types.add(description.getMimeType(i));
      system("clipboard", "changed", map("types", types));
    };
    manager.addPrimaryClipChangedListener(clipboardListener);
  }
  /**
   * System back, with a veto, in the activity's window and in the sheet's: the module hears
   * {sheet = id} from a sheet and nothing from the canvas, and a handler that does not return true
   * lets the platform's back go ahead (the sheet closes, the app leaves). A bundle watches back only
   * while it has something to close, so with nothing registered the platform keeps its own
   * predictive back animation.
   */
  private void back(boolean on) {
    sheetBack(on);
    if (activity == null)
      return;
    OnBackInvokedDispatcher dispatcher = activity.getOnBackInvokedDispatcher();
    if (backCallback != null) {
      dispatcher.unregisterOnBackInvokedCallback(backCallback);
      backCallback = null;
    }
    if (!on)
      return;
    Activity owner = activity;
    backCallback = () -> {
      boolean taken = SystemBack.press(data -> system("back", "back", data), null,
          () -> owner.moveTaskToBack(true));
      if (taken && session.ui != null)
        session.ui.endTextSelection();
    };
    // Above a text-selection action mode. That mode takes a default-priority
    // back to clear the selection and would leave a transient layer up.
    dispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_OVERLAY, backCallback);
  }
  /**
   * The sheet window now in front, once it shows (null when none): back pressed in it is the
   * module's to veto too. Registered after the dialog's own default callback (Dialog.onStart), so
   * it is the one back reaches.
   */
  void sheet(Dialog dialog, String id) {
    sheetBack(false);
    sheet = dialog;
    sheetId = id == null ? "" : id;
    if (watching.contains("back"))
      sheetBack(true);
  }
  /** A window's sheet is going: only its own record is cleared, never a newer window's sheet. */
  void sheetGone(Dialog gone) {
    if (sheet == gone)
      sheet(null, "");
  }
  @SuppressWarnings("deprecation")
  private void sheetBack(boolean on) {
    if (sheet == null)
      return;
    OnBackInvokedDispatcher dispatcher = sheet.getOnBackInvokedDispatcher();
    if (sheetBackCallback != null) {
      dispatcher.unregisterOnBackInvokedCallback(sheetBackCallback);
      sheetBackCallback = null;
    }
    if (!on)
      return;
    Dialog owner = sheet;
    String id = sheetId;
    // Not taken: the dialog's own back, which cancels it when it is cancelable.
    sheetBackCallback = () -> {
      boolean taken = SystemBack.press(data -> system("back", "back", data), id, owner::onBackPressed);
      if (taken && session.ui != null)
        session.ui.endTextSelection();
    };
    dispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_OVERLAY, sheetBackCallback);
  }
  private void screenshot(boolean on) {
    if (activity == null || Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE)
      return;
    if (screenshotCallback != null) {
      activity.unregisterScreenCaptureCallback(screenshotCallback);
      screenshotCallback = null;
    }
    if (!on)
      return;
    screenshotCallback = () -> system("screenshot", "captured", map());
    try {
      activity.registerScreenCaptureCallback(activity.getMainExecutor(), screenshotCallback);
    } catch (RuntimeException undeclared) {
      screenshotCallback = null;
    }
  }
  /** An activity lifecycle callback, by the platform's name for it. */
  void lifecycle(String name) {
    system("lifecycle", name, map());
  }

  /**
   * A key event, raw, before anything else sees it (host.watch("key", true)). True when the
   * module's handler returned true: the key is its own and the system does nothing with it.
   */
  boolean key(KeyEvent e) {
    if (!watching.contains("key") || !session.moduleMayHave(e.getKeyCode()))
      return false;
    return yes(system("key", keyName(e.getKeyCode()), keyData(e)));
  }
  /** KEYCODE_VOLUME_DOWN as "volume_down"; a code with no name as "key_<code>". */
  static String keyName(int code) {
    String name = KeyEvent.keyCodeToString(code);
    if (name == null)
      return null;
    return name.startsWith("KEYCODE_") ? name.substring("KEYCODE_".length()).toLowerCase(Locale.ROOT)
                                       : "key_" + code;
  }
  static Map<String, Object> keyData(KeyEvent e) {
    int action = e.getAction();
    Map<String, Object> data = map("key", keyName(e.getKeyCode()), "code", (double) e.getKeyCode(),
        "scan", (double) e.getScanCode(), "phase",
        action == KeyEvent.ACTION_DOWN ? "down" : action == KeyEvent.ACTION_UP ? "up" : "multiple",
        "repeat", (double) e.getRepeatCount(), "shift", e.isShiftPressed(), "ctrl",
        e.isCtrlPressed(), "alt", e.isAltPressed(), "meta", e.isMetaPressed(), "meta_state",
        (double) e.getMetaState(), "device", (double) e.getDeviceId(), "source",
        (double) e.getSource(), "flags", (double) e.getFlags(), "canceled", e.isCanceled(),
        "long_press", e.isLongPress());
    int character = e.getUnicodeChar();
    if (character != 0)
      data.put("text", new String(Character.toChars(character)));
    return data;
  }

  /** Any value a Bundle or an Intent holds, as something Luau can hold. */
  static Object plain(Object v) {
    if (v == null || v instanceof String || v instanceof Boolean)
      return v;
    if (v instanceof Number)
      return ((Number) v).doubleValue();
    if (v instanceof CharSequence || v instanceof Uri || v instanceof Character)
      return v.toString();
    // Platform objects whose toString hides what a module needs (a device's address).
    if (v instanceof BluetoothDevice)
      return Bluetooth.device((BluetoothDevice) v);
    if (v instanceof BluetoothClass)
      return Bluetooth.bluetoothClass((BluetoothClass) v);
    if (v instanceof Bundle) {
      Map<String, Object> m = new LinkedHashMap<>();
      for (String key : ((Bundle) v).keySet())
        try {
          m.put(key, plain(((Bundle) v).get(key)));
        } catch (RuntimeException unreadable) {
          // A value of a class this app does not have.
        }
      return m;
    }
    if (v.getClass().isArray()) {
      List<Object> out = new ArrayList<>();
      for (int i = 0; i < Array.getLength(v); i++)
        out.add(plain(Array.get(v, i)));
      return out;
    }
    if (v instanceof Collection) {
      List<Object> out = new ArrayList<>();
      for (Object item : (Collection<?>) v)
        out.add(plain(item));
      return out;
    }
    return v.toString();
  }
  static Map<String, Object> intentTable(Intent intent) {
    Map<String, Object> t = map("action", str(intent.getAction()));
    if (intent.getDataString() != null)
      t.put("data", intent.getDataString());
    if (intent.getType() != null)
      t.put("type", intent.getType());
    if (intent.getCategories() != null)
      t.put("categories", new ArrayList<Object>(intent.getCategories()));
    if (intent.getExtras() != null)
      try {
        t.put("extras", plain(intent.getExtras()));
      } catch (RuntimeException unreadable) {
        // Extras of a class this app does not have.
      }
    t.put("flags", (double) intent.getFlags());
    return t;
  }

  // MARK: Facts: host.facts and host.setting

  static Map<String, Object> config(Configuration c) {
    List<Object> locales = new ArrayList<>();
    for (int i = 0; i < c.getLocales().size(); i++)
      locales.add(c.getLocales().get(i).toLanguageTag());
    return map("orientation", (double) c.orientation, "ui_mode", (double) c.uiMode, "font_scale",
        (double) c.fontScale, "font_weight_adjustment", (double) c.fontWeightAdjustment,
        "screen_width_dp", (double) c.screenWidthDp, "screen_height_dp",
        (double) c.screenHeightDp, "smallest_screen_width_dp", (double) c.smallestScreenWidthDp,
        "density_dpi", (double) c.densityDpi, "keyboard", (double) c.keyboard,
        "hard_keyboard_hidden", (double) c.hardKeyboardHidden, "navigation",
        (double) c.navigation, "locales", locales);
  }
  Map<String, Object> network() {
    ConnectivityManager cm = context.getSystemService(ConnectivityManager.class);
    NetworkCapabilities caps = cm.getNetworkCapabilities(cm.getActiveNetwork());
    if (caps == null)
      return map("online", false, "transports", new ArrayList<>());
    List<Object> transports = new ArrayList<>();
    for (Map.Entry<Integer, String> e :
        AudioSession.names(NetworkCapabilities.class, "TRANSPORT_").entrySet())
      if (caps.hasTransport(e.getKey()))
        transports.add(e.getValue());
    return map("online",
        caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            && caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED),
        "transports", transports, "metered", cm.isActiveNetworkMetered(), "constrained",
        cm.getRestrictBackgroundStatus() == ConnectivityManager.RESTRICT_BACKGROUND_STATUS_ENABLED,
        "vpn", caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN), "down_kbps",
        (double) caps.getLinkDownstreamBandwidthKbps(), "up_kbps",
        (double) caps.getLinkUpstreamBandwidthKbps());
  }
  private Map<String, Object> accessibility() {
    Configuration c = context.getResources().getConfiguration();
    AccessibilityManager a = context.getSystemService(AccessibilityManager.class);
    ContentResolver r = context.getContentResolver();
    return map("font_scale", (double) c.fontScale, "bold_text", c.fontWeightAdjustment > 0,
        "reduce_motion",
        Settings.Global.getFloat(r, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f,
        "high_contrast", "1".equals(Settings.Secure.getString(r, "high_text_contrast_enabled")),
        "screen_reader", a != null && a.isTouchExplorationEnabled(), "enabled",
        a != null && a.isEnabled());
  }
  private Map<String, Object> locale() {
    Locale l = context.getResources().getConfiguration().getLocales().get(0);
    return map("tag", l.toLanguageTag(), "language", l.getLanguage(), "region", l.getCountry(),
        "time_24h", DateFormat.is24HourFormat(context), "timezone", TimeZone.getDefault().getID(),
        "utc_offset", TimeZone.getDefault().getOffset(System.currentTimeMillis()) / 1000.0);
  }
  private List<Object> sensorList() {
    List<Object> out = new ArrayList<>();
    SensorManager manager = context.getSystemService(SensorManager.class);
    if (manager != null)
      for (Sensor s : manager.getSensorList(Sensor.TYPE_ALL))
        out.add(map("type", s.getStringType(), "name", s.getName(), "vendor", s.getVendor(),
            "max_range", (double) s.getMaximumRange(), "resolution", (double) s.getResolution(),
            "wake_up", s.isWakeUpSensor()));
    return out;
  }
  /**
   * The permissions the manifest declares, read from the package manager once: they cannot
   * change while the process runs (an update restarts it), and the read is an IPC that a
   * busy package manager (just after an install) can stretch past a module's time limit.
   */
  private Set<String> declared;
  private Set<String> declaredPermissions() {
    if (declared == null) {
      PackageInfo info = packageInfo();
      declared = info == null || info.requestedPermissions == null
          ? new HashSet<>()
          : new HashSet<>(Arrays.asList(info.requestedPermissions));
    }
    return declared;
  }
  private PackageInfo packageInfo() {
    try {
      return context.getPackageManager().getPackageInfo(
          context.getPackageName(), PackageManager.GET_PERMISSIONS);
    } catch (PackageManager.NameNotFoundException impossible) {
      return null;
    }
  }
  private Map<String, Object> permissions() {
    Map<String, Object> out = new LinkedHashMap<>();
    PackageInfo info = packageInfo();
    if (info != null && info.requestedPermissions != null)
      for (String name : info.requestedPermissions)
        out.put(name, permissionState(name));
    return out;
  }
  private Map<String, Object> memory() {
    ActivityManager am = context.getSystemService(ActivityManager.class);
    ActivityManager.MemoryInfo info = new ActivityManager.MemoryInfo();
    am.getMemoryInfo(info);
    Runtime rt = Runtime.getRuntime();
    return map("used", (double) (rt.totalMemory() - rt.freeMemory()), "limit",
        (double) rt.maxMemory(), "native", (double) Debug.getNativeHeapAllocatedSize(), "available",
        (double) info.availMem, "total", (double) info.totalMem, "low", info.lowMemory, "class_mb",
        (double) am.getMemoryClass());
  }
  private Map<String, Object> power() {
    Map<String, Object> p = new LinkedHashMap<>(session.power.snapshot());
    PowerManager pm = context.getSystemService(PowerManager.class);
    BatteryManager bm = context.getSystemService(BatteryManager.class);
    if (pm != null) {
      p.put("idle", pm.isDeviceIdleMode());
      p.put("interactive", pm.isInteractive());
      p.put("battery_optimisation_exempt", pm.isIgnoringBatteryOptimizations(context.getPackageName()));
    }
    p.put("wake_lock", wakeLock.isHeld());
    if (bm != null) {
      long toFull = bm.computeChargeTimeRemaining();
      if (toFull >= 0)
        p.put("seconds_to_full", toFull / 1000.0);
    }
    Intent battery = context.registerReceiver(null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED));
    if (battery != null)
      p.put("battery_changed", plain(battery.getExtras()));
    return p;
  }
  private Map<String, Object> app() {
    Map<String, Object> a = new LinkedHashMap<>(session.exits.app());
    a.put("package", context.getPackageName());
    a.put("host_version", "android-0.1");
    a.put("debuggable", (context.getApplicationInfo().flags & ApplicationInfo.FLAG_DEBUGGABLE) != 0);
    a.put("uptime", SystemClock.elapsedRealtime() / 1000.0 - android.os.Process.getStartElapsedRealtime() / 1000.0);
    return a;
  }

  static final String[] SECTIONS = {"screen", "system_ui", "audio", "network", "power",
      "keyguard", "bluetooth", "accessibility", "locale", "config", "sensors", "permissions",
      "app", "os", "device", "memory", "storage"};

  /**
   * host.facts(name?, cb?): everything the host can read without a prompt, as one table, or one
   * section of it by name (SECTIONS). Nothing here waits: a section whose source can block
   * (bluetooth) answers with its last reading at once. Given a callback, cb(section) hears a
   * fresh reading once it is taken: the reading is made off the main thread, where it can
   * block, and cb runs on the main thread like any handler (🎯T1461).
   */
  Object facts(Object name, Object callback) {
    if (callback instanceof Luau.Fn && name instanceof String) {
      Luau owner = session.vm;
      Luau.Fn fn = (Luau.Fn) callback;
      if (name.equals("bluetooth"))
        bluetooth.read(fresh -> session.answer(owner, fn, fresh));
      else
        session.main.post(() -> session.answer(owner, fn, section((String) name)));
      return null;
    }
    if (name instanceof String)
      return section((String) name);
    Map<String, Object> all = new LinkedHashMap<>();
    for (String section : SECTIONS)
      all.put(section, section(section));
    return all;
  }
  private Map<String, Object> keyguard() {
    KeyguardManager km = context.getSystemService(KeyguardManager.class);
    return map("locked", km.isKeyguardLocked(), "device_locked", km.isDeviceLocked(), "secure",
        km.isKeyguardSecure(), "device_secure", km.isDeviceSecure());
  }
  private Object section(String name) {
    try {
      switch (name) {
        case "screen":
          return ui.screen();
        case "system_ui":
          return ui.current();
        case "audio":
          return audio.facts();
        case "network":
          return network();
        case "power":
          return power();
        case "keyguard":
          return keyguard();
        case "bluetooth":
          return bluetooth.cached();
        case "accessibility":
          return accessibility();
        case "locale":
          return locale();
        case "config":
          return config(context.getResources().getConfiguration());
        case "sensors":
          return sensorList();
        case "permissions":
          return permissions();
        case "app":
          return app();
        case "os":
          return map("name", "android", "version", Build.VERSION.RELEASE, "sdk",
              (double) Build.VERSION.SDK_INT, "security_patch", Build.VERSION.SECURITY_PATCH,
              "build", Build.DISPLAY);
        case "device":
          return map("model", Build.MODEL, "manufacturer", Build.MANUFACTURER, "brand",
              Build.BRAND, "product", Build.PRODUCT, "device", Build.DEVICE);
        case "memory":
          return memory();
        case "storage":
          return files.space();
        default:
          return null;
      }
    } catch (RuntimeException unreadable) {
      return map("error", str(unreadable.getMessage()));
    }
  }
  /** host.setting(namespace, key): any readable system setting, by its name. */
  Object setting(String namespace, String key) {
    try {
      ContentResolver r = context.getContentResolver();
      switch (namespace) {
        case "system":
          return Settings.System.getString(r, key);
        case "secure":
          return Settings.Secure.getString(r, key);
        case "global":
          return Settings.Global.getString(r, key);
        default:
          return null;
      }
    } catch (RuntimeException refused) {
      return null;
    }
  }

  // MARK: Permissions: host.permission

  static String permissionName(String name) {
    if (name.equals("notifications"))
      return android.Manifest.permission.POST_NOTIFICATIONS;
    return name.contains(".") ? name : PERMISSION_PREFIX + name;
  }
  /**
   * What one request asks the system for. Fine location always travels with coarse, as
   * Android's location guidance requires (the owner may choose Approximate), and either one
   * granted counts as "location granted".
   */
  static String[] requestSet(String name) {
    return name.equals(android.Manifest.permission.ACCESS_FINE_LOCATION)
        ? new String[] {android.Manifest.permission.ACCESS_FINE_LOCATION,
            android.Manifest.permission.ACCESS_COARSE_LOCATION}
        : new String[] {name};
  }
  private boolean holds(String name) {
    for (String each : requestSet(name))
      if (context.checkSelfPermission(each) == PackageManager.PERMISSION_GRANTED)
        return true;
    return false;
  }
  /** "granted", "denied", "blocked" (the system will not ask again) or "undeclared". */
  String permissionState(String name) {
    if (!declaredPermissions().contains(name))
      return UNDECLARED;
    if (holds(name))
      return GRANTED;
    boolean asked = session.asked.asked(name, ASKED + name);
    return asked && activity != null && !activity.shouldShowRequestPermissionRationale(name)
        ? BLOCKED
        : DENIED;
  }
  /** host.permission(name, {request?}, cb?): returns the state now; cb hears it after a prompt. */
  Object permission(String given, Map<String, Object> options, PadSession.Answer answer) {
    String name = permissionName(given);
    String state = permissionState(name);
    if (!yes(options.get("request")) || !state.equals(DENIED)) {
      answer.send(map("state", state));
      return state;
    }
    session.asked.mark(name);
    session.main.post(()
        -> session.requests.permissions(requestSet(name),
            granted -> answer.send(map("state", permissionState(name)))));
    return state;
  }

  // MARK: Out and in: host.open, host.can_open, app.on_intent

  /**
   * The Intent a module's table describes: {action, data, type, package, component, categories,
   * extras, flags}, each the platform's own; a string is a URL to view; {file = handle} is a
   * file to view, granted to whoever opens it.
   */
  Intent intent(Object target) {
    if (target instanceof String)
      return new Intent(Intent.ACTION_VIEW, Uri.parse((String) target));
    Map<String, Object> t = obj(target);
    Intent intent = new Intent(t.get("action") instanceof String ? s(t, "action") : Intent.ACTION_VIEW);
    File file = files.file(t.get("file"));
    Uri data = file != null ? SharedFiles.uri(context, file)
        : t.get("data") instanceof String ? Uri.parse(s(t, "data"))
        : t.get("url") instanceof String  ? Uri.parse(s(t, "url"))
                                          : null;
    String type = t.get("type") instanceof String ? s(t, "type") : file != null ? HostFiles.mime(file) : null;
    if (data != null && type != null)
      intent.setDataAndType(data, type);
    else if (data != null)
      intent.setData(data);
    else if (type != null)
      intent.setType(type);
    if (file != null)
      intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
    if (t.get("package") instanceof String)
      intent.setPackage(s(t, "package"));
    if (t.get("component") instanceof String) {
      ComponentName component = ComponentName.unflattenFromString(s(t, "component"));
      if (component != null)
        intent.setComponent(component);
    }
    for (Object category : list(t.get("categories")))
      intent.addCategory(str(category));
    // What a launcher sends for a package (MAIN, LAUNCHER, no activity named) is aimed at that
    // package's launcher activity. Left as it is it finds nothing: Android resolves an intent
    // that names no activity only against filters with the DEFAULT category, which a launcher
    // activity's filter does not have (seen on a lab S24, 2026-12-25: an installed game was
    // "not installed").
    boolean startsApp =
        Intent.ACTION_MAIN.equals(intent.getAction()) && intent.hasCategory(Intent.CATEGORY_LAUNCHER);
    if (startsApp && intent.getComponent() == null && intent.getPackage() != null) {
      Intent launcher = context.getPackageManager().getLaunchIntentForPackage(intent.getPackage());
      if (launcher != null)
        intent.setComponent(launcher.getComponent());
    }
    // The app that is started can ask who started it (Activity.getReferrer). Android leaves that
    // empty when package visibility hides this app from that one (seen on a lab S24, 2026-12-25),
    // so this app names itself; getReferrer reads this extra first.
    if (startsApp)
      intent.putExtra(Intent.EXTRA_REFERRER_NAME, "android-app://" + context.getPackageName());
    Map<Integer, String> flagNames = AudioSession.names(Intent.class, "FLAG_");
    for (Object flag : list(t.get("flags"))) {
      Integer value = AudioSession.value(flagNames, flag);
      if (value != null)
        intent.addFlags(value);
    }
    for (Map.Entry<String, Object> e : obj(t.get("extras")).entrySet()) {
      Object v = e.getValue();
      if (v instanceof String)
        intent.putExtra(e.getKey(), (String) v);
      else if (v instanceof Boolean)
        intent.putExtra(e.getKey(), (Boolean) v);
      else if (v instanceof Number) {
        double d = ((Number) v).doubleValue();
        if (d == Math.rint(d) && Math.abs(d) <= Integer.MAX_VALUE)
          intent.putExtra(e.getKey(), (int) d);
        else
          intent.putExtra(e.getKey(), d);
      } else if (v instanceof List || v instanceof Map) {
        ArrayList<String> strings = new ArrayList<>();
        for (Object item : list(v))
          strings.add(str(item));
        intent.putStringArrayListExtra(e.getKey(), strings);
      }
    }
    return intent;
  }
  /** host.open(target, cb?): cb({ok = true}), for_result {result_code, intent}, or {error}. */
  void open(Object target, PadSession.Answer answer) {
    // Nothing is opened over an approval's screen, before its prompt or under it: what the
    // fingerprint approves stays what is in front (StepUp.showing).
    if (StepUp.showing()) {
      answer.error(StepUp.APPROVING);
      return;
    }
    Intent intent;
    try {
      intent = intent(target);
    } catch (RuntimeException malformed) {
      answer.error(str(malformed.getMessage()));
      return;
    }
    try {
      if (yes(obj(target).get("for_result"))) {
        String refused = session.requests.start(intent, (code, data) -> {
          Map<String, Object> result = map("result_code", (double) code);
          if (data != null)
            result.put("intent", intentTable(data));
          answer.send(result);
        });
        if (refused != null)
          answer.error(refused);
        return;
      }
      if (activity != null)
        activity.startActivity(intent);
      else
        context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
      answer.send(map("ok", true));
    } catch (ActivityNotFoundException | SecurityException problem) {
      answer.error(ActivityRequests.failure(problem));
    }
  }
  boolean canOpen(Object target) {
    try {
      return intent(target).resolveActivity(context.getPackageManager()) != null;
    } catch (RuntimeException malformed) {
      return false;
    }
  }

  /**
   * A launch or a hand-off, as app.on_intent({kind, action, items?, url?, intent}): a share from
   * another app, a file opened with this one, a link, a cold start. Shared files are copied into
   * handles off the main thread, so the event arrives once they are readable. Held until a
   * bundle runs.
   */
  void received(Intent intent, boolean cold) {
    if (intent == null || intent.getBooleanExtra(CONSUMED, false))
      return;
    intent.putExtra(CONSUMED, true);
    String action = str(intent.getAction());
    boolean share = action.equals(Intent.ACTION_SEND) || action.equals(Intent.ACTION_SEND_MULTIPLE);
    Uri data = intent.getData();
    String kind = share ? "share"
        : action.equals(Intent.ACTION_VIEW) && data != null
            ? ("jevons".equals(data.getScheme()) || "https".equals(data.getScheme()) || "http".equals(data.getScheme()) ? "url" : "view")
        : intent.hasExtra(Notifications.EXTRA_ID) ? "notification"
                                                  : "launch";
    Map<String, Object> ev = map("kind", kind, "action", action, "cold", cold, "intent", intentTable(intent));
    List<Uri> streams = new ArrayList<>();
    if (share) {
      if (action.equals(Intent.ACTION_SEND_MULTIPLE)) {
        List<Uri> many = intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri.class);
        if (many != null)
          streams.addAll(many);
      } else {
        Uri one = intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri.class);
        if (one != null)
          streams.add(one);
      }
    } else if (kind.equals("view"))
      streams.add(data);
    else if (kind.equals("url"))
      ev.put("url", data.toString());
    List<Object> items = new ArrayList<>();
    CharSequence text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT);
    if (share && text != null) {
      String t = text.toString();
      items.add(t.matches("^[a-zA-Z][a-zA-Z0-9+.-]*://\\S+$") ? map("url", t) : map("text", t));
    }
    if (streams.isEmpty()) {
      if (!items.isEmpty())
        ev.put("items", items);
      deliverIntent(ev);
      return;
    }
    session.media.execute(() -> {
      for (Uri uri : streams)
        try {
          items.add(files.copy(uri));
        } catch (IOException | RuntimeException unreadable) {
          items.add(map("error", str(unreadable.getMessage()), "uri", uri.toString()));
        }
      ev.put("items", items);
      session.main.post(() -> deliverIntent(ev));
    });
  }
  private void deliverIntent(Map<String, Object> ev) {
    if (session.vm == null) {
      pendingIntents.add(ev);
      return;
    }
    session.emit("on_intent", ev);
  }

  /**
   * host.haptic(table): {pattern = {{at, duration, intensity}, ...}} (seconds, 0..1), {primitives
   * = {{name, scale?, delay?}}} (VibrationEffect.Composition.PRIMITIVE_* names) or {effect = name}
   * (VibrationEffect.EFFECT_* names). The nine kinds stay, as strings.
   */
  void haptic(Map<String, Object> spec) {
    VibratorManager vibrators = context.getSystemService(VibratorManager.class);
    if (vibrators == null || !vibrators.getDefaultVibrator().hasVibrator())
      return;
    Vibrator vibrator = vibrators.getDefaultVibrator();
    try {
      if (spec.get("effect") instanceof String) {
        Integer effect = AudioSession.value(AudioSession.names(VibrationEffect.class, "EFFECT_"), spec.get("effect"));
        if (effect != null)
          vibrator.vibrate(VibrationEffect.createPredefined(effect));
        return;
      }
      List<Object> primitives = list(spec.get("primitives"));
      if (!primitives.isEmpty()) {
        Map<Integer, String> known = AudioSession.names(VibrationEffect.Composition.class, "PRIMITIVE_");
        VibrationEffect.Composition composition = VibrationEffect.startComposition();
        boolean any = false;
        for (Object raw : primitives) {
          Map<String, Object> p = raw instanceof String ? map("name", raw) : obj(raw);
          Integer id = AudioSession.value(known, p.get("name"));
          if (id == null || !vibrator.areAllPrimitivesSupported(id))
            continue;
          composition.addPrimitive(id, (float) Math.max(0, Math.min(1, n(p, "scale", 1))),
              (int) (n(p, "delay", 0) * 1000));
          any = true;
        }
        if (any)
          vibrator.vibrate(composition.compose());
        return;
      }
      List<Object> pattern = list(spec.get("pattern"));
      if (pattern.isEmpty())
        return;
      // {at, duration, intensity} steps become the waveform's alternating gaps and pulses.
      List<Long> timings = new ArrayList<>();
      List<Integer> amplitudes = new ArrayList<>();
      double clock = 0;
      for (Object raw : pattern) {
        Map<String, Object> step = obj(raw);
        double at = Math.max(clock, n(step, "at", clock)), duration = Math.max(0.001, n(step, "duration", 0.02));
        if (at > clock) {
          timings.add((long) ((at - clock) * 1000));
          amplitudes.add(0);
        }
        timings.add((long) (duration * 1000));
        amplitudes.add((int) Math.max(1, Math.min(255, Math.round(n(step, "intensity", 1) * 255))));
        clock = at + duration;
      }
      long[] t = new long[timings.size()];
      int[] a = new int[timings.size()];
      for (int i = 0; i < t.length; i++) {
        t[i] = timings.get(i);
        a[i] = vibrator.hasAmplitudeControl() || amplitudes.get(i) == 0 ? amplitudes.get(i) : 255;
      }
      vibrator.vibrate(VibrationEffect.createWaveform(t, a, -1));
    } catch (RuntimeException refused) {
      HostLog.w("HostSurface", "haptic", refused);
    }
  }

  // MARK: The calls

  /**
   * host.rehear(cb), from app.on_phrase for a near-miss: the start of that stretch, sent once to
   * be written down again. The callback runs after this call returns, with {text, ms} or
   * {error}, and only inside it does host.confirm_phrase count. Nothing is sent when there is no
   * near-miss to hear. The credential stays in the host.
   */
  private Object rehear(Luau.Fn cb) {
    if (cb == null)
      throw new IllegalArgumentException("rehear(cb)");
    NearMiss.Miss miss = WakeService.takeNear();
    byte[] clip = miss == null ? null : NearMiss.audio(miss);
    Luau owner = session.vm;
    if (clip == null) {
      session.main.post(() -> session.answer(owner, cb, map("error", "nothing was heard")));
      return null;
    }
    try {
      session.network.execute(() -> {
        Map<String, Object> heard = ClipHear.transcribe(session, clip);
        session.main.post(() -> {
          NearMiss.Miss previous = answeringMiss;
          answeringMiss = miss;
          try {
            session.answer(owner, cb, heard);
          } finally {
            answeringMiss = previous;
            WakeService.reheard(miss);
          }
        });
      });
    } catch (java.util.concurrent.RejectedExecutionException closing) {
      WakeService.reheard(miss);
      session.main.post(() -> session.answer(owner, cb, map("error", "the app is closing")));
    }
    return null;
  }

  /** A host call this surface answers. PadSession sends it every name it does not know. */
  /** Runs work on the media thread and answers the module's callback with what it returns. */
  private Object onMediaThread(Object callback, java.util.function.Supplier<Object> work) {
    Luau owner = session.vm;
    Luau.Fn fn = (Luau.Fn) callback;
    session.media.execute(() -> {
      Object result;
      try {
        result = work.get();
      } catch (RuntimeException failed) {
        result = map("error", str(failed.getMessage()));
      }
      session.answer(owner, fn, result);
    });
    return null;
  }
  Object call(String name, Object[] args) {
    Object a = args.length > 0 ? args[0] : null, b = args.length > 1 ? args[1] : null,
           c = args.length > 2 ? args[2] : null, d = args.length > 3 ? args[3] : null;
    switch (name) {
      case "watch":
        return watch(args);
      case "facts":
        return facts(a, b);
      case "wake_lock":
        return wakeLock(a);
      case "phrases":
        // host.phrases(spec) sets what is listened for; host.phrases() says how it stands.
        return args.length == 0 ? WakeService.state() : WakeService.apply(context, a);
      case "rehear":
        return rehear(a instanceof Luau.Fn ? (Luau.Fn) a : null);
      case "confirm_phrase":
        return WakeService.confirm(answeringMiss, str(a));
      case "takes":
        // Recordings a module names, and a check fitted to them (Takes).
        return takes.call(a, b, c instanceof Luau.Fn ? c : b);
      case "setting":
        return setting(str(a), str(b));
      case "permission":
        return permission(str(a), obj(b), session.new Answer(c instanceof Luau.Fn ? c : b));
      case "open": {
        PadSession.Answer answer = session.new Answer(b);
        session.main.post(() -> open(a, answer));
        return null;
      }
      case "can_open":
        return canOpen(a);
      case "packages":
        return installedPackages(list(a));
      case "app_icon":
        return appIcon(str(a));
      case "system_ui":
        return a instanceof Map ? systemUi(obj(a)) : ui.current();
      case "field":
        return session.ui instanceof PadViews ? ((PadViews) session.ui).fieldCommand(str(a), obj(b)) : null;
      case "cancel_notification":
        session.notifications.cancel(str(a));
        return null;
      case "notifications":
        return session.notifications.showing();
      case "set_badge":
        // Android has no badge of its own: a notification's `badge` is its number.
        return false;
      case "notification_categories":
        // Android attaches actions to each notification; nothing to register ahead of time.
        return true;
      case "audio_session":
        return session.audioAllowed() ? audioSession(obj(a)) : map("error", PadSession.UNAVAILABLE);
      case "set_volume":
        return audio.setVolume(obj(a));
      case "tone":
        if (session.audioAllowed())
          audio.tone(a);
        return null;
      case "media_session":
        if (a == null || session.audioAllowed())
          mediaSession(a);
        return null;
      // The calls that touch the disk take a callback as their last argument: they then run on
      // the media thread and answer through it, so a slow disk never costs a handler its
      // 250 ms (🎯T1461). Without one they answer at once, for modules written before.
      case "file_stat":
        if (args.length > 1 && b instanceof Luau.Fn)
          return onMediaThread(b, () -> files.stat(a));
        return files.stat(a);
      case "file_read":
        if (args.length > 2 && args[2] instanceof Luau.Fn)
          return onMediaThread(args[2], () -> files.read(a, obj(b)));
        return files.read(a, obj(b));
      case "file_release":
        files.release(a);
        return null;
      case "logs": {
        Map<String, Object> options = obj(a);
        return session.device.hostLines((long) n(options, "since", 0), (int) n(options, "limit", 200));
      }
      case "next_frame": {
        if (!(a instanceof Luau.Fn))
          throw new IllegalArgumentException("next_frame(cb)");
        Luau owner = session.vm;
        Luau.Fn fn = (Luau.Fn) a;
        Choreographer.getInstance().postFrameCallback(nanos
            -> session.answer(owner, fn, session.now() - (System.nanoTime() - nanos) / 1e9, map()));
        return null;
      }
      case "measure":
        return session.ui instanceof PadViews ? ((PadViews) session.ui).measure(a, obj(b)) : null;
      case "frame":
        return session.ui instanceof PadViews ? ((PadViews) session.ui).frame(str(a)) : null;
      default:
        throw new IllegalArgumentException("Unknown host call " + name);
    }
  }
}
