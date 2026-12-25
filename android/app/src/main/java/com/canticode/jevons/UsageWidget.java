// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.PendingIntent;
import android.appwidget.AppWidgetManager;
import android.appwidget.AppWidgetProvider;
import android.content.BroadcastReceiver;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.os.UserManager;
import android.util.SizeF;
import android.widget.RemoteViews;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * The home-screen and lock-screen plan-usage widget. A native host surface (a launcher draws it,
 * not the Luau bundle), kept small: it draws the usage rows the app's own chat replica already
 * holds (UsageReplica) and nothing else. It has no credential, no network path and no store of
 * its own: what Android keeps of the last rendering is all that outlives the replica.
 *
 * <p>The replica moves when the app syncs: in front, behind, or woken (SyncWake). Each sync that
 * changed it calls {@link #chatChanged}. A periodic job (UsageWidgetJob) redraws the ages, the
 * stale deadline and the pace marker, which move with the clock, and syncs once if the app has
 * no session keeping the replica current.
 */
public final class UsageWidget extends AppWidgetProvider {
  static final String TAG = "UsageWidget";
  /** Chat changes arrive in bursts; the widget redraws at most this often because of them. */
  static final long MIN_GAP_MS = 20_000;
  private static final int MAX_RESPONSIVE_SIZES = 16;
  private static final ExecutorService WORK = Executors.newSingleThreadExecutor();
  private static final Handler MAIN = new Handler(Looper.getMainLooper());
  /** Whether a widget is placed: null until known. The chat hook asks it on every change. */
  private static volatile Boolean placed;
  /** What was last drawn, to skip a redraw that would change nothing. Memory only. */
  private static UsageView.WidgetView drawn;
  private static boolean redrawPending;
  private static long redrawnAt;

  @Override
  public void onEnabled(Context context) {
    placed = true;
    UsageJobs.schedulePeriodic(context);
  }

  @Override
  public void onUpdate(Context context, AppWidgetManager manager, int[] ids) {
    placed = true;
    UsageJobs.schedulePeriodic(context);
    refreshLater(context, true);
  }

  /** Folding, unfolding and resizing change the sizes the host reports: lay out for each again. */
  @Override
  public void onAppWidgetOptionsChanged(Context context, AppWidgetManager manager, int id, Bundle options) {
    super.onAppWidgetOptionsChanged(context, manager, id, options);
    refreshLater(context, true);
  }

  @Override
  public void onReceive(Context context, Intent intent) {
    super.onReceive(context, intent);
    // Hosts can keep the prior RemoteViews across an APK update: draw the placed widgets again.
    if (Intent.ACTION_MY_PACKAGE_REPLACED.equals(intent.getAction())) refreshLater(context, true);
  }

  @Override
  public void onDisabled(Context context) {
    placed = false;
    UsageJobs.cancel(context);
  }

  /** The widget's receiver outlives the broadcast only through goAsync. */
  private void refreshLater(Context context, boolean force) {
    Context app = context.getApplicationContext();
    BroadcastReceiver.PendingResult result = goAsync();
    WORK.execute(() -> {
      try {
        if (!refresh(app, force)) UsageJobs.scheduleNow(app);
      } finally {
        result.finish();
      }
    });
  }

  /**
   * The chat replica changed (main thread). Redraws, at most once per MIN_GAP_MS however many
   * changes arrive, and not at all while no widget is placed.
   */
  static void chatChanged(Context context) {
    if (Boolean.FALSE.equals(placed) || redrawPending) return;
    redrawPending = true;
    Context app = context.getApplicationContext();
    long wait = Math.max(0, redrawnAt + MIN_GAP_MS - SystemClock.elapsedRealtime());
    MAIN.postDelayed(() -> {
      redrawPending = false;
      redrawnAt = SystemClock.elapsedRealtime();
      WORK.execute(() -> {
        if (!refresh(app, false)) UsageJobs.scheduleNow(app);
      });
    }, wait);
  }

  /**
   * Reads the replica and draws it on every placed widget. False when the replica exists and
   * could not be read: the caller retries with backoff, and the widget says so meanwhile.
   * Serialised on one thread; never on the main thread.
   */
  static boolean refresh(Context context, boolean force) {
    UserManager users = context.getSystemService(UserManager.class);
    // The replica is credential-protected: before the first unlock leave what the widget shows.
    if (users != null && !users.isUserUnlocked()) return true;
    AppWidgetManager manager = AppWidgetManager.getInstance(context);
    int[] ids = manager.getAppWidgetIds(new ComponentName(context, UsageWidget.class));
    placed = ids.length > 0;
    if (ids.length == 0) return true;
    UsageView.WidgetView view;
    boolean read = true;
    try {
      view = UsageView.compose(UsageReplica.read(UsageReplica.file(context)), System.currentTimeMillis());
    } catch (RuntimeException problem) {
      HostLog.e(TAG, "the usage replica could not be read: " + problem);
      // Keep the last rows, say why they are not current.
      view = new UsageView.WidgetView(UsageView.TITLE + " · cannot read usage — retrying",
          drawn == null ? List.of() : drawn.rows());
      read = false;
    }
    if (force || !view.equals(drawn)) {
      publish(context, manager, ids, view);
      drawn = view;
    }
    return read;
  }

  private static void publish(Context context, AppWidgetManager manager, int[] ids, UsageView.WidgetView view) {
    // A tap opens Jevons: the one place the usage is read in full.
    PendingIntent tap = PendingIntent.getActivity(context, 1,
        new Intent(context, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    for (int id : ids) manager.updateAppWidget(id, responsive(context, view, manager.getAppWidgetOptions(id), tap));
  }

  /**
   * One layout per size the host reports (OPTION_APPWIDGET_SIZES), so a foldable's outer and
   * inner screens each get bars sized to the space they show. RemoteViews accepts at most
   * MAX_RESPONSIVE_SIZES entries.
   */
  static RemoteViews responsive(Context context, UsageView.WidgetView view, Bundle options, PendingIntent tap) {
    @SuppressWarnings("deprecation")
    ArrayList<SizeF> reported = options.getParcelableArrayList(AppWidgetManager.OPTION_APPWIDGET_SIZES);
    List<SizeF> sizes = reported == null ? List.of() : reported.stream().distinct().limit(MAX_RESPONSIVE_SIZES).toList();
    if (sizes.isEmpty()) {
      int height = options.getInt(AppWidgetManager.OPTION_APPWIDGET_MAX_HEIGHT,
          options.getInt(AppWidgetManager.OPTION_APPWIDGET_MIN_HEIGHT, 90));
      return UsageRender.render(context, view, height, tap);
    }
    Map<SizeF, RemoteViews> bySize = new HashMap<>();
    for (SizeF size : sizes) bySize.put(size, UsageRender.render(context, view, (int) size.getHeight(), tap));
    return new RemoteViews(bySize);
  }
}
