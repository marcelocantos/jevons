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
  // Two windows can overlap. A foreground self-update reopens the app (ApkUpdate.replaced) while
  // Android's own package-update screen opens it again, clearing the task: the first window is
  // stopped and destroyed after the second has started. Only the window holding the session
  // (session.ui is its views) may stop it, background it or take its views away; a superseded
  // window's late stop once left the window in front drawing nothing new and the microphone
  // refused until the owner swiped the app away (2026-12-24). A window in front that finds it
  // has lost the session takes it back.
  private boolean resumed;
  private boolean holds() {
    return session.ui == views;
  }
  private void superseded(String what) {
    HostLog.i("MainActivity", "a newer window holds the session: this one's " + what + " is its own");
  }
  /** The window the owner is using holds the session; returns whether it had to take it. */
  private boolean reclaim(String why) {
    if (holds() || isFinishing() || isDestroyed())
      return false;
    HostLog.w("MainActivity", "the window in front had lost the session (" + why + "): it takes it back");
    session.attach(views);
    session.attachActivity(this);
    session.start();
    if (session.shown < PadSession.SHOWN_STARTED) {
      session.shown = PadSession.SHOWN_STARTED;
      session.surface.lifecycle("started");
    }
    if (resumed) {
      session.lifecycle(PadSession.ACTIVE);
      if (session.shown < PadSession.SHOWN_RESUMED) {
        session.shown = PadSession.SHOWN_RESUMED;
        session.surface.lifecycle("resumed");
      }
    }
    views.reconcile();
    return true;
  }
  // An activity Android destroys for a change of configuration (rotation, fold, window size,
  // light or dark, font size) is the host rebuilding its window, not the owner leaving and
  // returning: the module is told nothing of it but the new size. The old activity says no
  // pause or stop (isChangingConfigurations), the next finds the session as far along as it
  // was left (PadSession.shown) and says no start or resume, and the session, with any
  // microphone it has open, is never stopped in between.
  @Override
  public void onCreate(Bundle saved) {
    super.onCreate(saved);
    // The bars, the window's padding and the keyboard are SystemUi's (session.attachActivity):
    // the module says how the window is to be, and it is padded as before until it does.
    Object retained = getLastNonConfigurationInstance();
    boolean tookOver = retained instanceof PadSession;
    session = tookOver ? (PadSession) retained : ((JevonsApp) getApplication()).acquire();
    if (tookOver)
      HostLog.i("MainActivity", "configuration changed: the window is rebuilt, the session goes on ("
          + (session.shown == PadSession.SHOWN_RESUMED ? "in front" : "not in front") + ")");
    views = new PadViews(this, session);
    session.attach(views);
    session.attachActivity(this);
    acceptLaunch(getIntent(), saved == null && !tookOver, saved != null || tookOver);
  }
  @Override
  public Object onRetainNonConfigurationInstance() {
    return session;
  }
  @Override
  protected void onStart() {
    super.onStart();
    reclaim("start");
    SecretShots.SHARED.visible(true);
    session.start();
    if (session.shown < PadSession.SHOWN_STARTED) {
      session.shown = PadSession.SHOWN_STARTED;
      session.surface.lifecycle("started");
    }
  }
  @Override
  protected void onResume() {
    super.onResume();
    resumed = true;
    reclaim("resume");
    session.lifecycle(PadSession.ACTIVE);
    if (session.shown < PadSession.SHOWN_RESUMED) {
      session.shown = PadSession.SHOWN_RESUMED;
      session.surface.lifecycle("resumed");
    }
    // Whatever the platform took away while the activity was out of sight comes back.
    views.reconcile();
  }
  @Override
  protected void onPause() {
    resumed = false;
    if (!holds()) {
      superseded("pause");
      super.onPause();
      return;
    }
    session.keys.release(session.now());
    if (isChangingConfigurations()) {
      // The window is being rebuilt, not left. What it says of its fields from here on is
      // its own taking apart, not the owner's.
      views.handingOver();
    } else {
      session.lifecycle(PadSession.INACTIVE);
      session.shown = PadSession.SHOWN_STARTED;
      session.surface.lifecycle("paused");
    }
    super.onPause();
  }
  @Override
  protected void onStop() {
    if (isChangingConfigurations()) {
      super.onStop();
      return;
    }
    if (!holds()) {
      superseded("stop");
      super.onStop();
      return;
    }
    // The app is no longer what the owner sees: an approval that was up is cancelled, its
    // screen and any prompt over it. Nothing is asked of a fingerprint from behind.
    StepUp.dismiss();
    session.lifecycle(PadSession.BACKGROUND);
    session.shown = PadSession.SHOWN_STOPPED;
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
    // The window is going, for a rotation or a fold as for an end: an approval's screen is in
    // it, so the approval is cancelled now, while its window can still be taken down, and so
    // is the key's window. Neither is left to leak or to be closed after it has gone.
    StepUp.dismiss();
    StepUpConfirm.hideKey();
    views.closeMenu();
    session.detachActivity(this);
    if (holds())
      session.ui = null;
    else
      superseded("end");
    if (isChangingConfigurations()) {
      views.handingOver();
      views.keepState();
    }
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
    acceptLaunch(intent, false, false);
  }
  @Override
  protected void onUserLeaveHint() {
    super.onUserLeaveHint();
    if (holds())
      session.surface.lifecycle("user_leave_hint");
  }
  /**
   * Acts on what a launch brought: a pairing code or link, a place in the app, a notification.
   * replayed is an intent an earlier activity has had: Android gives it again to the one it
   * rebuilds for a fold, a rotation or dark, and to one it restores after ending the process,
   * then in the system's own copy, with everything this process took off its own. Recents gives
   * that copy again too. What an intent asks for once (to pair, to go to a place) is not done
   * from one of those: a fold would end the pairing under way or re-pair a paired device.
   */
  private void acceptLaunch(Intent intent, boolean cold, boolean replayed) {
    // A pairing code is taken off the intent before anything else sees it, so it never
    // reaches app.on_intent or a log.
    String code = intent.getStringExtra(PAIRING_CODE_ENV);
    intent.removeExtra(PAIRING_CODE_ENV);
    if ((intent.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0)
      replayed = true;
    // The same for a pairing link: what goes on is that one was opened, without its code.
    String link = Pairing.link(intent.getDataString()) ? intent.getDataString() : null;
    if (link != null)
      intent.setData(replayed ? null : Uri.parse("jevons://pair"));
    if (replayed)
      code = link = null;
    // Every launch and hand-off, whole, for app.on_intent; the older events below
    // still fire, so a bundle that knows only them is told what it always was.
    session.surface.received(intent, cold);
    if (link != null)
      intent.setData(null); // Consumed, like the code.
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
    // as extras), and it pairs at once with nothing for the owner to do. The module hears only
    // that one came (Pairing). Any app could send the extra, but a code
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
      session.offerPairing(Pairing.DELIVERED, code);
    } else if (link != null) {
      session.offerPairing(Pairing.LINK, Pairing.linkCode(link));
    } else if (intent.hasExtra(CARS_ENV)) {
      // The owner's cars, from the owner's Mac as a pairing code comes. They go to the module,
      // which keeps them in the device's facts as hashes, never as addresses; each is blanked
      // from every log line from here on.
      // Any app could send the extra: the worst a forged list does is car mode beside a
      // device of the sender's choosing while charging wirelessly, which shows and sends
      // nothing the app would not otherwise.
      String cars = intent.getStringExtra(CARS_ENV);
      intent.removeExtra(CARS_ENV);
      if (cars != null && !cars.isBlank()) {
        session.namedCars(cars);
      }
    } else if (!replayed && intent.getData() != null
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
    if (event.getActionMasked() == MotionEvent.ACTION_DOWN)
      reclaim("touch");
    if (session.blockTouch() && !views.showingCall()) return true;
    session.surface.observePointer(event,
        getWindow() == null ? null : getWindow().getDecorView());
    return super.dispatchTouchEvent(event);
  }
  @Override
  public void onWindowFocusChanged(boolean focused) {
    super.onWindowFocusChanged(focused);
    if (focused)
      reclaim("focus");
    else if (!holds())
      return;
    session.surface.lifecycle(focused ? "focus_gained" : "focus_lost");
    if (focused) {
      if (views.callExitPending()) views.reconcile();
      session.retryListen();
    }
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
