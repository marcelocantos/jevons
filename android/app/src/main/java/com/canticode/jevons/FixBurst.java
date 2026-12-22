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

/** Separate lifetime from sharing. No action, sound or place data. */
public final class FixBurst extends Service {
  private static final String CHANNEL = "jevons-sampling";
  private static final int NOTICE = 7410;

  @Override
  public int onStartCommand(Intent intent, int flags, int id) {
    RegionWatch watch = ((JevonsApp) getApplication()).acquire().regions;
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
