// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.Uri;
import android.os.IBinder;
import android.os.ResultReceiver;
import android.provider.Settings;
import java.io.File;

/**
 * A location foreground service so a share continues with the screen off.
 * Android shows its own notification. The host gives the notice no meaning
 * beyond what the owner needs to see that sharing is on.
 */
public final class LocationService extends Service {
  static final String CHANNEL = "jevons-location";
  static final int NOTICE = 7404;
  static final String RESULT = "promotion";
  static final int READY = 1, REFUSED = 2;

  private static final int PERMISSION = 7405;

  static final int OPEN_NOTICE = 7406;

  /**
   * A requested share is waiting on the owner's first location answer and the app is behind.
   * Android only asks from a window, so the notice opens Jevons, which asks. No position or
   * recipient is named.
   */
  static void askToOpen(Context app) {
    NotificationManager notes = app.getSystemService(NotificationManager.class);
    notes.createNotificationChannel(new NotificationChannel(CHANNEL, "Live location",
        NotificationManager.IMPORTANCE_LOW));
    PendingIntent tap = PendingIntent.getActivity(app, 0, new Intent(app, MainActivity.class),
        PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
    String text = "Tap here to open Jevons. Android will ask to allow location: choose "
        + "Precise, then While using the app.";
    notes.notify(OPEN_NOTICE, new Notification.Builder(app, CHANNEL)
        .setSmallIcon(android.R.drawable.ic_menu_mylocation)
        .setContentTitle("Jevons needs location access")
        .setContentText(text)
        .setStyle(new Notification.BigTextStyle().bigText(text))
        .setContentIntent(tap)
        .setAutoCancel(true)
        .setOnlyAlertOnce(true)
        .build());
  }

  static void clearOpenNotice(Context app) {
    NotificationManager notes = app.getSystemService(NotificationManager.class);
    if (notes != null)
      notes.cancel(OPEN_NOTICE);
  }

  static void askForLocation(Context app) {
    NotificationManager notes = app.getSystemService(NotificationManager.class);
    notes.createNotificationChannel(new NotificationChannel(CHANNEL, "Live location",
        NotificationManager.IMPORTANCE_LOW));
    Intent settings = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
        Uri.fromParts("package", app.getPackageName(), null));
    PendingIntent tap = PendingIntent.getActivity(app, 0, settings, PendingIntent.FLAG_IMMUTABLE);
    String text = "To start a share while locked, tap here and choose Permissions > Location > "
        + "Allow all the time. Then request the share again.";
    notes.notify(PERMISSION, new Notification.Builder(app, CHANNEL)
        .setSmallIcon(android.R.drawable.ic_menu_mylocation)
        .setContentTitle("Location sharing didn’t start")
        .setContentText(text)
        .setStyle(new Notification.BigTextStyle().bigText(text))
        .setContentIntent(tap)
        .setAutoCancel(true)
        .setOnlyAlertOnce(true)
        .build());
  }

  @Override
  public int onStartCommand(Intent intent, int flags, int startId) {
    NotificationManager notes = getSystemService(NotificationManager.class);
    notes.createNotificationChannel(new NotificationChannel(CHANNEL, "Live location",
        NotificationManager.IMPORTANCE_LOW));
    Intent open = new Intent(this, MainActivity.class);
    PendingIntent tap = PendingIntent.getActivity(this, 0, open,
        PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
    Notification notice = new Notification.Builder(this, CHANNEL)
        .setContentTitle("Jevons")
        .setContentText("Sharing location")
        .setSmallIcon(android.R.drawable.ic_menu_mylocation)
        .setContentIntent(tap)
        .setOngoing(true)
        .build();
    ResultReceiver result = intent == null ? null : intent.getParcelableExtra(RESULT, ResultReceiver.class);
    try {
      startForeground(NOTICE, notice, ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION);
      if (BuildConfig.LAB && new File(getFilesDir(), "lab-refuse-location").exists())
        throw new SecurityException("lab: refused location promotion");
    } catch (RuntimeException refused) {
      HostLog.w("LocationService", "location promotion refused: " + refused.getClass().getSimpleName());
      stopForeground(STOP_FOREGROUND_REMOVE);
      stopSelf(startId);
      if (result != null)
        result.send(REFUSED, null);
      return START_NOT_STICKY;
    }
    notes.cancel(PERMISSION);
    if (result == null)
      stopSelf(startId);
    else
      result.send(READY, null);
    return START_NOT_STICKY;
  }

  @Override
  public void onDestroy() {
    stopForeground(STOP_FOREGROUND_REMOVE);
    super.onDestroy();
  }

  @Override
  public IBinder onBind(Intent intent) {
    return null;
  }
}
