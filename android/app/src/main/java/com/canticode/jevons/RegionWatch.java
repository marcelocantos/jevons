// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.location.LocationManager;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import com.google.android.gms.common.api.ApiException;
import com.google.android.gms.location.*;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/** System subscriptions only. The VM chooses circles, when to sample and what a fix means. */
final class RegionWatch {
  private final PadSession session;
  private final Context app;
  private final Handler main = new Handler(Looper.getMainLooper());
  private static final int MAX_SECONDS = 600;
  private static final int SAMPLE_SECONDS = 10;
  private static final long MIN_SAMPLE_MS = SAMPLE_SECONDS * 1000L;
  private static final long REGISTRATION_TIMEOUT_MS = 60_000;
  /** Play geofences, not proximity alerts. Proximity checks while asleep
   * follow the background throttle (this emulator: 30 minutes). */
  private static final int RESPONSIVENESS_MS = 120_000;
  private long deadline, last;
  private final Runnable timeout = () -> finish("ended");
  private int generation;
  private boolean motionRequested;
  private List<Object> requested;
  private String status = "off";
  private Map<String, Object> pending;
  private final GeofencingClient fences;
  private final RegionHealth health = new RegionHealth();
  private boolean retrying;
  /** Set when Play's last refusal was GEOFENCE_NOT_AVAILABLE. The card names accuracy. */
  private boolean accuracy;
  private final BroadcastReceiver locationMode = new BroadcastReceiver() {
    @Override
    public void onReceive(Context context, Intent intent) {
      main.post(() -> {
        if (requested == null)
          return;
        String before = status;
        String after = watch(requested);
        if (!after.equals(before))
          session.emit("on_region", map("status", after));
      });
    }
  };

  RegionWatch(PadSession session) {
    this.session = session;
    app = session.context;
    fences = LocationServices.getGeofencingClient(app);
    IntentFilter modes = new IntentFilter(LocationManager.MODE_CHANGED_ACTION);
    modes.addAction(LocationManager.PROVIDERS_CHANGED_ACTION);
    app.registerReceiver(locationMode, modes, Context.RECEIVER_NOT_EXPORTED);
  }

  /**
   * The window and this session end; the watch does not. The circles stay with Play services so a
   * crossing can start the app again (RegionWake). They are removed only when the owner pauses
   * the rules, forgets, removes a place or unpairs: watch() with fewer circles.
   */
  void close() {
    generation++;
    try {
      app.unregisterReceiver(locationMode);
    } catch (IllegalArgumentException ignored) {
    }
    stop();
  }

  private PendingIntent delivery(String action) {
    return PendingIntent.getBroadcast(app, 0, new Intent(app, RegionWake.class).setAction(action),
        PendingIntent.FLAG_MUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
  }

  private boolean allowed(String permission) {
    return app.checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED;
  }

  private String problem() {
    if (!allowed(Manifest.permission.ACCESS_FINE_LOCATION))
      return "Allow precise location";
    if (!allowed(Manifest.permission.ACCESS_BACKGROUND_LOCATION))
      return "Allow location all the time";
    if (!app.getSystemService(LocationManager.class).isLocationEnabled())
      return "Turn on location";
    if (!app.getSystemService(NotificationManager.class).areNotificationsEnabled())
      return "Allow notifications";
    return "";
  }

  void wake(Map<String, Object> event) {
    if (event.containsKey("status")) {
      // Play says the circles are gone or refused. They are not registered, and that is retried.
      status = str(event.get("status"));
      health.fence(false);
      if (RegionHealth.FAILED.equals(status) || "location_accuracy".equals(status)) {
        int gen = generation;
        long delay = health.nextRetry();
        if (delay >= 0)
          main.postDelayed(() -> retry(gen), delay);
      }
    }
    if (requested == null)
      pending = event;
    else if (!requested.isEmpty())
      session.emit("on_region", event);
  }

  String watch(List<Object> circles) {
    String why = circles.isEmpty() ? "off" : problem();
    boolean canMove = allowed(Manifest.permission.ACTIVITY_RECOGNITION);
    if (circles.equals(requested) && motionRequested == canMove
        && (why.equals(status)
            || why.isEmpty()
                && ("watching".equals(status) || "registering".equals(status)
                    || !canMove && "regions only".equals(status))))
      return "registering".equals(status) ? "motion pending" : status;
    // The owner's Retry, or a changed circle list, starts the automatic retries again.
    // location_accuracy is the same failure, with plainer words on the card.
    boolean failed = RegionHealth.FAILED.equals(status) || "location_accuracy".equals(status);
    health.begin(canMove, !circles.equals(requested) || !retrying && failed);
    requested = circles;
    motionRequested = canMove;
    int gen = ++generation;
    status = why.isEmpty() ? "registering" : why;
    if (!why.isEmpty())
      stop();
    else
      main.postDelayed(() -> {
        if (gen == generation && "registering".equals(status)) {
          health.timedOut();
          settle(gen);
        }
      }, REGISTRATION_TIMEOUT_MS);
    // One PendingIntent groups the circles for removal. Request ids are
    // ordinals, never place names. No initial trigger: the first samples
    // are a burst, and entering is not invented from registration.
    PendingIntent regions = delivery("regions"), movement = delivery("motion");
    if (why.isEmpty())
      replaceFences(gen, circles, regions);
    else
      removeFences(regions);
    try {
      ActivityRecognitionClient motion = ActivityRecognition.getClient(app);
      if (!why.isEmpty() || !canMove) {
        if (canMove)
          motion.removeActivityTransitionUpdates(movement);
        movement.cancel();
      } else {
        List<ActivityTransition> transitions = new ArrayList<>();
        for (int type : RegionWake.TYPES)
          for (int edge : new int[] {
                   ActivityTransition.ACTIVITY_TRANSITION_ENTER, ActivityTransition.ACTIVITY_TRANSITION_EXIT})
            transitions.add(
                new ActivityTransition.Builder().setActivityType(type).setActivityTransition(edge).build());
        motion.requestActivityTransitionUpdates(new ActivityTransitionRequest(transitions), movement)
            .addOnCompleteListener(t -> {
              if (gen == generation) {
                health.motion(t.isSuccessful());
                settle(gen);
              }
            });
      }
    } catch (RuntimeException unavailable) {
      health.motion(false);
    }
    Map<String, Object> event = pending;
    pending = null;
    if (event != null && why.isEmpty())
      main.post(() -> wake(event));
    // Both registrations finish on their own callbacks, and settle() says so. Until then the
    // rules may sample, and a failure arrives as a status event.
    return "registering".equals(status) ? "motion pending" : status;
  }

  /** Remove every circle. A removal Play refused is tried again once, then said. */
  private void removeFences(PendingIntent regions) {
    int gen = generation;
    try {
      fences.removeGeofences(regions).addOnCompleteListener(done -> removalFinished(gen, regions, done.isSuccessful(), done.getException(), true));
    } catch (RuntimeException ignored) {
      regions.cancel();
      removalFinished(gen, regions, false, ignored, true);
    }
  }

  /** One retry, then the card says the circles are still there. Adding on a failed removal would keep the old ones. */
  private void removalFinished(int gen, PendingIntent regions, boolean ok, Exception problem, boolean emptying) {
    if (gen != generation)
      return;
    if (ok)
      return;
    if (health.retryRemoval()) {
      main.postDelayed(() -> {
        if (gen == generation)
          removeFences(regions);
      }, RegionHealth.RETRY_MS[0]);
      return;
    }
    if (!emptying)
      return;
    accuracy = problem != null && reason(problem).equals("GEOFENCE_NOT_AVAILABLE");
    health.fence(false);
    String shown = accuracy ? "location_accuracy" : RegionHealth.FAILED;
    if (session.closed || shown.equals(status))
      return;
    status = shown;
    main.post(() -> {
      if (gen == generation && !session.closed)
        session.emit("on_region", map("status", status));
    });
  }

  private void replaceFences(int gen, List<Object> circles, PendingIntent regions) {
    try {
      fences.removeGeofences(regions).addOnCompleteListener(removed -> {
        if (gen != generation)
          return;
        if (!removed.isSuccessful()) {
          if (health.retryRemoval())
            main.postDelayed(() -> {
              if (gen == generation)
                replaceFences(gen, circles, regions);
            }, RegionHealth.RETRY_MS[0]);
          else
            fenceDone(gen, false, reason(removed.getException()));
          return;
        }
        if (circles.isEmpty())
          return;
        List<Geofence> built = new ArrayList<>();
        for (int i = 0; i < circles.size(); i++) {
          Map<String, Object> c = obj(circles.get(i));
          double lat = n(c, "lat", Double.NaN), lon = n(c, "lon", Double.NaN);
          float radius = (float) n(c, "radius", 0);
          if (!Double.isFinite(lat) || !Double.isFinite(lon) || !(radius > 0))
            continue;
          built.add(new Geofence.Builder()
                        .setRequestId("r" + i)
                        .setCircularRegion(lat, lon, radius)
                        .setExpirationDuration(Geofence.NEVER_EXPIRE)
                        .setTransitionTypes(
                            Geofence.GEOFENCE_TRANSITION_ENTER | Geofence.GEOFENCE_TRANSITION_EXIT)
                        .setNotificationResponsiveness(RESPONSIVENESS_MS)
                        .build());
        }
        if (built.isEmpty()) {
          fenceDone(gen, false, "no usable circle");
          return;
        }
        try {
          fences
              .addGeofences(new GeofencingRequest.Builder().setInitialTrigger(0).addGeofences(built).build(),
                  regions)
              .addOnCompleteListener(added -> fenceDone(gen, added.isSuccessful(), reason(added.getException())));
        } catch (RuntimeException refused) {
          fenceDone(gen, false, reason(refused));
        }
      });
    } catch (RuntimeException refused) {
      fenceDone(gen, false, reason(refused));
    }
  }

  /** Play's status name, never a circle: this goes to the log. */
  private static String reason(Exception problem) {
    if (problem instanceof ApiException)
      return GeofenceStatusCodes.getStatusCodeString(((ApiException) problem).getStatusCode());
    return problem == null ? "no reason given" : problem.getClass().getSimpleName();
  }

  private void fenceDone(int gen, boolean ok, String why) {
    if (gen != generation)
      return;
    if (!ok)
      HostLog.w("RegionWatch", "Play refused the circles: " + why);
    accuracy = !ok && "GEOFENCE_NOT_AVAILABLE".equals(why);
    health.fence(ok);
    settle(gen);
  }

  /**
   * Say what the registrations add up to, once it changes. A failure is told to the VM, which
   * shows it, and tried again a few times. Never called for a superseded attempt.
   */
  private void settle(int gen) {
    if (gen != generation || session.closed)
      return;
    String next = health.status();
    if ("registering".equals(next))
      return;
    if (RegionHealth.FAILED.equals(next) && accuracy)
      next = "location_accuracy";
    if (next.equals(status))
      return;
    status = next;
    // A host call can be on the stack (a registration that failed at once): tell the VM after it.
    main.post(() -> {
      if (gen == generation && !session.closed)
        session.emit("on_region", map("status", status));
    });
    if (RegionHealth.FAILED.equals(health.status())) {
      long delay = health.nextRetry();
      if (delay >= 0)
        main.postDelayed(() -> retry(gen), delay);
    }
  }

  private void retry(int gen) {
    if (gen != generation || session.closed || requested == null || requested.isEmpty())
      return;
    String before = status;
    retrying = true;
    String after;
    try {
      after = watch(requested);
    } finally {
      retrying = false;
    }
    if (!after.equals(before) && !"motion pending".equals(after))
      session.emit("on_region", map("status", after));
  }

  String burst(double seconds) {
    if (!(seconds > 0)) {
      stop();
      return "";
    }
    if (!allowed(Manifest.permission.ACCESS_FINE_LOCATION))
      return "Allow precise location";
    if (!app.getSystemService(LocationManager.class).isLocationEnabled())
      return "Turn on location";
    if (deadline > SystemClock.elapsedRealtime())
      return "";
    long duration = delayMillis(Math.min(seconds, MAX_SECONDS));
    deadline = SystemClock.elapsedRealtime() + duration;
    last = 0;
    try {
      app.startForegroundService(new Intent(app, FixBurst.class));
      main.postDelayed(timeout, duration);
      return "";
    } catch (RuntimeException denied) {
      deadline = 0;
      return "Android blocked sampling";
    }
  }

  void ready() {
    if (deadline <= SystemClock.elapsedRealtime()) {
      finish("ended");
      return;
    }
    if (!session.sampler.burst(SAMPLE_SECONDS, fix -> {
          long now = SystemClock.elapsedRealtime();
          if (now >= deadline) {
            finish("ended");
            return;
          }
          long stamp = fix.getElapsedRealtimeMillis();
          if (last != 0 && stamp - last < MIN_SAMPLE_MS)
            return;
          last = stamp;
          session.emit("on_region",
              map("at", stamp / 1000, "age", (now - stamp) / 1000.0, "lat", fix.getLatitude(), "lon",
                  fix.getLongitude(), "acc", (double) fix.getAccuracy()));
        }))
      finish("Location unavailable");
  }

  void finish(String reason) {
    stop();
    session.emit("on_region", map("end", reason));
  }

  void stop() {
    main.removeCallbacks(timeout);
    deadline = 0;
    session.sampler.burst(0, null);
    app.stopService(new Intent(app, FixBurst.class));
  }
}
