// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Always-on work must recover or name the action that will restore it. */
public final class HubRecovery extends BroadcastReceiver {
  @Override
  public void onReceive(Context context, Intent intent) {
    String action = intent.getAction();
    if (Intent.ACTION_MY_PACKAGE_REPLACED.equals(action) || Intent.ACTION_BOOT_COMPLETED.equals(action)) {
      HostLog.i("HubRecovery", "restoring after " + action);
      ((JevonsApp) context.getApplicationContext()).recover(Intent.ACTION_MY_PACKAGE_REPLACED.equals(action));
    }
  }
}
