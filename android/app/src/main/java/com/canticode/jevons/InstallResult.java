// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Only PackageInstaller receives the explicit, mutable PendingIntent. */
public final class InstallResult extends BroadcastReceiver {
  static final String ACTION = "com.canticode.jevons.INSTALL_RESULT";
  @Override
  public void onReceive(Context context, Intent intent) {
    if (!ACTION.equals(intent.getAction()))
      return;
    JevonsApp app = (JevonsApp) context.getApplicationContext();
    if (intent.getIntExtra(android.content.pm.PackageInstaller.EXTRA_STATUS, -1)
        != android.content.pm.PackageInstaller.STATUS_SUCCESS) {
      app.acquire().apk.result(intent);
    } else if (intent.getLongExtra("handsFreeVersion", -1) == BuildConfig.VERSION_CODE) {
      app.resumeHandsFree(intent.getLongExtra("handsFreeUntil", 0));
    }
  }
}
