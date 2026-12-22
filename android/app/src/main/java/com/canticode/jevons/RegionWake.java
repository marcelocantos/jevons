// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.map;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.os.SystemClock;
import com.google.android.gms.location.*;
import java.util.Map;

/** Never forward or print a triggering location or the Intent. */
public final class RegionWake extends BroadcastReceiver {
  /** Enter and exit only. Dwell and any other code are ignored. No position is read.
   * A Play refusal names accuracy or a generic failure; the card's words are in the bundle. */
  static String fenceStatus(int code) {
    return code == GeofenceStatusCodes.GEOFENCE_NOT_AVAILABLE ? "location_accuracy" : RegionHealth.FAILED;
  }

  static String edge(int transition) {
    if (transition == Geofence.GEOFENCE_TRANSITION_ENTER)
      return "enter";
    if (transition == Geofence.GEOFENCE_TRANSITION_EXIT)
      return "exit";
    return null;
  }
  static final int[] TYPES = {DetectedActivity.IN_VEHICLE, DetectedActivity.ON_BICYCLE,
      DetectedActivity.WALKING, DetectedActivity.STILL};
  private static final String[] MODES = {"car", "bike", "foot", "still"};

  @Override
  public void onReceive(Context context, Intent intent) {
    Map<String, Object> event = null;
    if ("motion".equals(intent.getAction())) {
      ActivityTransitionResult result = ActivityTransitionResult.extractResult(intent);
      if (result == null)
        return;
      for (ActivityTransitionEvent e : result.getTransitionEvents())
        for (int i = 0; i < TYPES.length; i++)
          if (e.getActivityType() == TYPES[i])
            event = map("motion",
                e.getTransitionType() == ActivityTransition.ACTIVITY_TRANSITION_ENTER ? MODES[i] : "", "age",
                (SystemClock.elapsedRealtimeNanos() - e.getElapsedRealTimeNanos()) / 1e9);
    } else {
      // The parsed event can carry a fix. Read the transition only.
      GeofencingEvent parsed = GeofencingEvent.fromIntent(intent);
      if (parsed == null)
        return;
      if (parsed.hasError()) {
        // The words are in the bundle. This is only which failure it was.
        event = map("status", fenceStatus(parsed.getErrorCode()));
      } else {
        String edge = edge(parsed.getGeofenceTransition());
        if (edge == null)
          return;
        event = map("edge", edge);
      }
    }
    if (event == null)
      return;
    JevonsApp app = (JevonsApp) context.getApplicationContext();
    PadSession session = app.acquire();
    session.recoverReplica();
    session.regions.wake(event);
  }
}
