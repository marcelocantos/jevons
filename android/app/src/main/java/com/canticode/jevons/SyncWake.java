// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import com.google.firebase.FirebaseApp;
import com.google.firebase.messaging.FirebaseMessaging;
import com.google.firebase.messaging.FirebaseMessagingService;
import com.google.firebase.messaging.RemoteMessage;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * Closed-app wake (docs/design/wake.md). The service sends {"sync":"1"} and nothing else: no
 * words reach Google. This host primitive starts the same background session a reboot does,
 * syncs the chat replica once, and lets the bundle raise its own notifications from the rows,
 * exactly as it does while the app runs. The push is only ever a reason to look.
 */
public final class SyncWake extends FirebaseMessagingService {
  /** FCM ends a message's handling after about twenty seconds; a sync settles well inside. */
  static final long SETTLE_SECONDS = 18;

  /** Whether this build has a Firebase client (a shipping build with the keychain's config). */
  static boolean available(Context context) {
    return !FirebaseApp.getApps(context).isEmpty();
  }

  /** The message carries nothing but the request to sync. Anything else is ignored. */
  static boolean isSync(Map<String, String> data, boolean hasNotification) {
    return !hasNotification && data != null && data.size() == 1 && "1".equals(data.get("sync"));
  }

  @Override
  public void onMessageReceived(RemoteMessage message) {
    if (!isSync(message.getData(), message.getNotification() != null)) {
      HostLog.w("SyncWake", "a push that is not a sync wake was ignored");
      return;
    }
    // Runs on Firebase's worker thread: wait here, so the process is kept until the bundle has
    // seen the replica. The session is the main thread's.
    CountDownLatch settled = new CountDownLatch(1);
    long started = android.os.SystemClock.elapsedRealtime();
    new Handler(Looper.getMainLooper()).post(() -> ((JevonsApp) getApplicationContext()).syncOnce(settled::countDown));
    try {
      boolean done = settled.await(SETTLE_SECONDS, TimeUnit.SECONDS);
      long took = android.os.SystemClock.elapsedRealtime() - started;
      if (done) HostLog.i("SyncWake", "woken; chat settled in " + took + " ms");
      else HostLog.e("SyncWake", "woken; chat did not settle within " + SETTLE_SECONDS + " s");
    } catch (InterruptedException stopped) {
      Thread.currentThread().interrupt();
    }
  }

  /** A new address replaces the old one as this device's own fact, if a session is there to
   * write it; otherwise the next time the app connects registers it. */
  @Override
  public void onNewToken(String token) {
    new Handler(Looper.getMainLooper()).post(() -> {
      PadSession pad = ((JevonsApp) getApplicationContext()).current();
      if (pad != null && !pad.closed && pad.wakeWanted) publish(pad, token);
    });
  }

  /** The service says it can wake this device: give it the address. Never at launch, never
   * to a service without a sender (it would keep an address for nothing). */
  static void register(PadSession pad) {
    if (!available(pad.context)) return;
    pad.wakeWanted = true;
    FirebaseMessaging.getInstance().getToken().addOnCompleteListener(task -> {
      if (!task.isSuccessful()) {
        HostLog.e("SyncWake", "FCM registration failed");
        return;
      }
      if (!pad.closed) publish(pad, task.getResult());
    });
  }

  private static void publish(PadSession pad, String token) {
    if (token == null || token.isEmpty()) return;
    // The token is an address, not a secret, but it is this device's: it never reaches the log.
    pad.device.state("push", map("platform", "android", "token", token));
  }
}
