// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.IBinder;

/** Keeps host.fix_watch's fixes coming with the screen off. No action, sound or place data. */
public final class FixWatching extends Service {
  private static final String CHANNEL = "jevons-sampling";
  private static final int NOTICE = 7411;

  @Override
  public int onStartCommand(Intent intent, int flags, int id) {
    FixWatch watch = ((JevonsApp) getApplication()).acquire().fixes;
    try {
      getSystemService(NotificationManager.class)
          .createNotificationChannel(
              new NotificationChannel(CHANNEL, "Location sampling", NotificationManager.IMPORTANCE_LOW));
      startForeground(NOTICE,
          new Notification.Builder(this, CHANNEL)
              .setSmallIcon(android.R.drawable.ic_menu_mylocation)
              .setContentTitle("Checking location")
              .setOnlyAlertOnce(true)
              .setOngoing(true)
              .build(),
          ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION);
      watch.ready();
    } catch (RuntimeException denied) {
      watch.finish("Android blocked sampling");
      stopSelf();
    }
    return START_NOT_STICKY;
  }

  @Override
  public IBinder onBind(Intent intent) {
    return null;
  }
}
