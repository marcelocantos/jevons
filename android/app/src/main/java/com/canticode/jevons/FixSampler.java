// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.location.LocationListener;
import android.location.LocationManager;
import android.location.LocationRequest;

/**
 * One provider request at the faster consumer's rate. No cached position.
 * Each consumer can detach without stopping the others. Main thread only.
 */
final class FixSampler {
  private final Context context;
  private final LocationManager lm;
  private double sharing, sampling, watching, current;
  private LocationListener publisher, observer, watcher;
  private final LocationListener listener = fix -> {
    if (publisher != null)
      publisher.onLocationChanged(fix);
    if (observer != null)
      observer.onLocationChanged(fix);
    if (watcher != null)
      watcher.onLocationChanged(fix);
  };

  FixSampler(Context context) {
    this.context = context;
    lm = context.getSystemService(LocationManager.class);
  }

  boolean share(double seconds, LocationListener sink) {
    publisher = sink;
    sharing = seconds;
    return reconcile();
  }

  boolean burst(double seconds, LocationListener sink) {
    observer = sink;
    sampling = seconds;
    return reconcile();
  }

  boolean watch(double seconds, LocationListener sink) {
    watcher = sink;
    watching = seconds;
    return reconcile();
  }

  private boolean reconcile() {
    double next = 0;
    for (double wanted : new double[] {sharing, sampling, watching})
      if (wanted != 0 && (next == 0 || wanted < next))
        next = wanted;
    if (lm == null)
      return false;
    if (next == current)
      return true;
    try {
      if (current != 0)
        lm.removeUpdates(listener);
      current = 0;
      if (next == 0)
        return true;
      if (!request(next))
        return false;
      current = next;
      return true;
    } catch (RuntimeException denied) {
      current = 0;
      return false;
    }
  }

  private boolean request(double seconds) {
    // At rest a fix from Wi-Fi and masts will do; on the move it takes GPS. Fused chooses
    // the source, so a phone indoors, where GPS never answers, still has a position.
    boolean rest = seconds >= LocationRate.SAMPLE_MAX_S;
    long interval = (long) (seconds * 1000);
    LocationRequest ask = new LocationRequest.Builder(interval)
                              .setMinUpdateIntervalMillis(interval * 4 / 5)
                              .setQuality(rest ? LocationRequest.QUALITY_BALANCED_POWER_ACCURACY
                                               : LocationRequest.QUALITY_HIGH_ACCURACY)
                              .build();
    String[] providers = {LocationManager.FUSED_PROVIDER,
        rest ? LocationManager.NETWORK_PROVIDER : LocationManager.GPS_PROVIDER,
        LocationManager.NETWORK_PROVIDER, LocationManager.GPS_PROVIDER};
    for (String provider : providers) {
      if (!lm.hasProvider(provider) || !lm.isProviderEnabled(provider))
        continue;
      try {
        lm.requestLocationUpdates(provider, ask, context.getMainExecutor(), listener);
        return true;
      } catch (RuntimeException refused) {
        HostLog.w("FixSampler", provider + " fixes refused: " + refused.getClass().getSimpleName());
      }
    }
    // Location may be off for now. The share tick can ask again.
    return false;
  }
}
