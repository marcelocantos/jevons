// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.view.*;

public final class MainActivity extends Activity {
  static final String PAIRING_CODE_ENV = "JEVONS_PAIRING_CODE";
  /** The owner's cars, as Bluetooth addresses separated by commas (car.luau keeps them). */
  static final String CARS_ENV = "JEVONS_CARS";
  // Lab aid, debug builds only: launched with JEVONS_WINDOW_DP=443x760, the window is that
  // many dp wide and tall, so a tablet can stand in for a phone's or a folding phone's screens.
  // The app lays itself out by its window, as it would on that screen.
  static final String WINDOW_ENV = "JEVONS_WINDOW_DP";
  PadSession session;
  PadViews views;
  @Override
  public void onCreate(Bundle saved) {
    super.onCreate(saved);
    // The bars, the window's padding and the keyboard are SystemUi's (session.attachActivity):
    // the module says how the window is to be, and it is padded as before until it does.
    Object retained = getLastNonConfigurationInstance();
    session = retained instanceof PadSession ? (PadSession) retained : ((JevonsApp) getApplication()).acquire();
    views = new PadViews(this, session);
    session.attach(views);
    session.attachActivity(this);
    acceptLaunch(getIntent(), saved == null && !(retained instanceof PadSession));
  }
  @Override
  public Object onRetainNonConfigurationInstance() {
    return session;
  }
  @Override
  protected void onStart() {
    super.onStart();
    SecretShots.SHARED.visible(true);
    session.start();
    session.surface.lifecycle("started");
  }
  @Override
  protected void onResume() {
    super.onResume();
    session.lifecycle(PadSession.ACTIVE);
    session.surface.lifecycle("resumed");
    // Whatever the platform took away while the activity was out of sight comes back.
    views.reconcile();
  }
  @Override
  protected void onPause() {
    session.keys.release(session.now());
    session.lifecycle(PadSession.INACTIVE);
    session.surface.lifecycle("paused");
    super.onPause();
  }
  @Override
  protected void onStop() {
    session.lifecycle(PadSession.BACKGROUND);
    session.surface.lifecycle("stopped");
    session.stop();
    SecretShots.SHARED.visible(false);
    super.onStop();
  }
  @Override
  protected void onActivityResult(int request, int result, Intent data) {
    super.onActivityResult(request, result, data);
    session.requests.activityResult(request, result, data);
  }
  @Override
  public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
    super.onRequestPermissionsResult(request, permissions, results);
    session.requests.permissionResult(request, permissions, results);
  }
  @Override
  protected void onDestroy() {
    session.detachActivity(this);
    session.ui = null;
    if (isChangingConfigurations())
      views.keepState();
    views.dismiss();
    // A configuration change hands the session to the next activity (onRetain...). An
    // activity the owner swiped away, or the system ended, leaves it running behind with no
    // window, as after a boot or replacement (PadSession.recover): the replica keeps syncing
    // and topic and notice alerts keep posting for as long as Android lets the process live.
    // The next launch adopts it (JevonsApp.acquire), so no second copy syncs beside it.
    // A conversation holds the same session; when that audio ends with no window,
    // PadSession.backgroundAudioEnded releases it.
    super.onDestroy();
  }
  @Override
  protected void onNewIntent(Intent intent) {
    super.onNewIntent(intent);
    setIntent(intent);
    acceptLaunch(intent, false);
  }
  @Override
  protected void onUserLeaveHint() {
    super.onUserLeaveHint();
    session.surface.lifecycle("user_leave_hint");
  }
  private void acceptLaunch(Intent intent, boolean cold) {
    // A pairing code is taken off the intent before anything else sees it, so it never
    // reaches app.on_intent or a log.
    String code = intent.getStringExtra(PAIRING_CODE_ENV);
    intent.removeExtra(PAIRING_CODE_ENV);
    // Recents keeps the launch intent as it arrived; a code replayed from there
    // is long spent and must not be tried again.
    if ((intent.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0)
      code = null;
    // Every launch and hand-off, whole, for app.on_intent; the older events below
    // still fire, so a bundle that knows only them is told what it always was.
    session.surface.received(intent, cold);
    // Spyder maps its deployment env map to Android intent extras.
    String notification = intent.getStringExtra(Notifications.EXTRA_ID);
    if (notification != null) {
      // Consumed once, like the pairing code, so recreation does not report it again.
      String action = intent.getStringExtra(Notifications.EXTRA_ACTION);
      intent.removeExtra(Notifications.EXTRA_ID);
      intent.removeExtra(Notifications.EXTRA_ACTION);
      java.util.Map<String, Object> ev = Values.map("id", notification);
      if (action != null) {
        ev.put("action", action);
        getSystemService(android.app.NotificationManager.class)
            .cancel(notification, Notifications.NOTIFICATION_NUMBER);
      }
      Bundle input = android.app.RemoteInput.getResultsFromIntent(intent);
      if (input != null && input.getCharSequence(Notifications.EXTRA_INPUT) != null)
        ev.put("text", input.getCharSequence(Notifications.EXTRA_INPUT).toString());
      session.notificationOpened(notification, ev);
    }
    // A phrase heard with the screen locked (host.phrases): the owner is asked to unlock, and
    // the module hears the phrase once the app is in front. Nothing is shown over the lock.
    if (intent.getBooleanExtra(WakeService.EXTRA_WAKE, false)
        || intent.getBooleanExtra(WakeService.EXTRA_RESUME, false)) {
      intent.removeExtra(WakeService.EXTRA_WAKE);
      if (intent.getBooleanExtra(WakeService.EXTRA_RESUME, false))
        session.retryListen();
      intent.removeExtra(WakeService.EXTRA_RESUME);
      android.app.KeyguardManager keyguard = getSystemService(android.app.KeyguardManager.class);
      if (keyguard != null && keyguard.isKeyguardLocked())
        keyguard.requestDismissKeyguard(this, null);
    }
    String window = intent.getStringExtra(WINDOW_ENV);
    boolean debuggable = BuildConfig.LAB;
    if (window != null && debuggable) {
      try {
        String[] size = window.split("x");
        float density = getResources().getDisplayMetrics().density;
        getWindow().setLayout(Math.round(Integer.parseInt(size[0]) * density),
            Math.round(Integer.parseInt(size[1]) * density));
      } catch (RuntimeException malformed) {
        HostLog.w("MainActivity", WINDOW_ENV + " is not WIDTHxHEIGHT: " + window);
      }
    }
    // A code in an extra is how Spyder delivers a pairing code (its launch environment arrives
    // as extras), and it pairs at once with nothing for the owner to do. It reaches Luau under
    // jevons-env://, which only the host hands over. Any app could send the extra, but a code
    // pairs only with the service this build was made for, and only the owner's Mac issues
    // codes for it, so a forged one fails.
    // Lab aid: a phrase list as JSON starts host.phrases with no module asking.
    // The file is the reliable path: an --es extra is split by the device shell
    // at the first space, and a truncated object is not JSON.
    if (BuildConfig.LAB) {
      String raw = intent.hasExtra("lab_phrases") ? intent.getStringExtra("lab_phrases") : null;
      java.io.File file = new java.io.File(getFilesDir(), "lab-phrases.json");
      if (raw == null && file.isFile()) {
        try {
          raw = new String(java.nio.file.Files.readAllBytes(file.toPath()), java.nio.charset.StandardCharsets.UTF_8);
        } catch (java.io.IOException unreadable) {
          HostLog.w("MainActivity", "lab-phrases.json could not be read");
        }
      }
      if (raw != null) {
        try {
          HostLog.i("WakeService", "lab phrases: " + WakeService.apply(this, Values.decode(raw)));
        } catch (org.json.JSONException malformed) {
          HostLog.w("MainActivity", "lab_phrases is not JSON");
        }
      }
    }
    if (BuildConfig.LAB && intent.hasExtra("lab_hold"))
      session.labHold(intent.getStringExtra("lab_hold"));
    if (code != null && !code.isBlank()) {
      session.openURL(new Uri.Builder()
              .scheme("jevons-env")
              .authority("pair")
              .appendQueryParameter("code", code.trim())
              .build()
              .toString());
    } else if (intent.hasExtra(CARS_ENV)) {
      // The owner's cars, from the owner's Mac as a pairing code comes. They go to the module,
      // which keeps them in the Keystore; each is blanked from every log line from here on.
      // Any app could send the extra: the worst a forged list does is car mode beside a
      // device of the sender's choosing while charging wirelessly, which shows and sends
      // nothing the app would not otherwise.
      String cars = intent.getStringExtra(CARS_ENV);
      intent.removeExtra(CARS_ENV);
      if (cars != null && !cars.isBlank()) {
        for (String car : cars.split(","))
          HostLog.secret(car.trim());
        session.openURL(new Uri.Builder()
                .scheme("jevons-env")
                .authority("cars")
                .appendQueryParameter("addresses", cars.trim())
                .build()
                .toString());
      }
    } else if (intent.getData() != null
        && "jevons".equals(intent.getData().getScheme())) {
      session.openURL(intent.getDataString());
    }
  }
  @Override
  public boolean dispatchKeyEvent(KeyEvent event) {
    // A hardware key the module captured is its own, before any view sees it. While a secret
    // field has the keys both take only what types nothing (SecretKeys).
    return session.keys.event(event) || session.surface.key(event) || super.dispatchKeyEvent(event);
  }
  @Override
  public boolean dispatchTouchEvent(MotionEvent event) {
    // Observed, never consumed. The chat sheet is a separate window and
    // watches its own touches; this covers whatever is not in that window.
    if (session.blockTouch()) return true;
    session.surface.observePointer(event,
        getWindow() == null ? null : getWindow().getDecorView());
    return super.dispatchTouchEvent(event);
  }
  @Override
  public void onWindowFocusChanged(boolean focused) {
    super.onWindowFocusChanged(focused);
    session.surface.lifecycle(focused ? "focus_gained" : "focus_lost");
    if (focused)
      session.retryListen();
    // A key held as the window loses the keys is released somewhere else: the module is told.
    if (!focused)
      session.keys.release(session.now());
  }
  @Override
  public boolean onKeyDown(int code, KeyEvent event) {
    // A hardware keyboard with no text field focused: text for the module, or a shortcut.
    return views.key(event) || super.onKeyDown(code, event);
  }
}
