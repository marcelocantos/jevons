// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.job.JobInfo;
import android.app.job.JobParameters;
import android.app.job.JobScheduler;
import android.app.job.JobService;
import android.content.ComponentName;
import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

/** The platform scheduler's jobs for the usage widget (no WorkManager, so no Room). */
final class UsageJobs {
  private UsageJobs() {}

  static final int PERIODIC_ID = 138201;
  static final int NOW_ID = 138202;
  static final long PERIOD_MS = 15 * 60 * 1000L;
  static final long BACKOFF_MS = 5 * 60 * 1000L;

  private static JobScheduler scheduler(Context context) {
    return context.getSystemService(JobScheduler.class);
  }

  private static JobInfo.Builder builder(Context context, int id) {
    // No network constraint: the ages must move while the pad is offline. Whatever the job needs
    // from the network it takes through the app's own sync.
    return new JobInfo.Builder(id, new ComponentName(context, UsageWidgetJob.class))
        .setBackoffCriteria(BACKOFF_MS, JobInfo.BACKOFF_POLICY_EXPONENTIAL);
  }

  static void schedulePeriodic(Context context) {
    JobScheduler jobs = scheduler(context);
    if (jobs.getPendingJob(PERIODIC_ID) == null)
      jobs.schedule(builder(context, PERIODIC_ID).setPersisted(true).setPeriodic(PERIOD_MS).build());
  }

  /** A one-off run. The same id replaces one waiting out its backoff, so a retry is never lost. */
  static void scheduleNow(Context context) {
    scheduler(context).schedule(builder(context, NOW_ID).build());
  }

  static void cancel(Context context) {
    scheduler(context).cancel(PERIODIC_ID);
    scheduler(context).cancel(NOW_ID);
  }
}

/**
 * Redraws the widget from the replica; if the app has no session keeping the replica current,
 * syncs it once first, as a closed-app wake does (JevonsApp.syncOnce), so the widget on a
 * closed app does not freeze at the last time the app was open. A replica that cannot be read
 * asks the scheduler to run this again with exponential backoff.
 */
public final class UsageWidgetJob extends JobService {
  /** A sync settles well inside this; a job may run for minutes but the widget need not wait. */
  static final long SETTLE_SECONDS = 25;
  private final ExecutorService executor = Executors.newSingleThreadExecutor();
  private final Handler main = new Handler(Looper.getMainLooper());
  // The scheduler calls this service on the main thread; one run at a time is enough.
  private JobParameters active;

  @Override
  public boolean onStartJob(JobParameters params) {
    if (active != null) return false;
    active = params;
    Context context = getApplicationContext();
    executor.execute(() -> {
      boolean retry;
      try {
        retry = !UsageWidget.refresh(context, true);
        CountDownLatch settled = new CountDownLatch(1);
        main.post(() -> ((JevonsApp) context).syncIfUnattended(settled::countDown));
        if (settled.await(SETTLE_SECONDS, TimeUnit.SECONDS)) retry |= !UsageWidget.refresh(context, true);
      } catch (InterruptedException stopped) {
        Thread.currentThread().interrupt();
        retry = true;
      } catch (RuntimeException problem) {
        HostLog.e(UsageWidget.TAG, "widget job failed: " + problem);
        retry = true;
      }
      boolean again = retry;
      main.post(() -> {
        if (active == params) {
          active = null;
          jobFinished(params, again);
        }
      });
    });
    return true;
  }

  @Override
  public boolean onStopJob(JobParameters params) {
    if (active == params) active = null;
    return true; // interrupted: run again with backoff
  }

  @Override
  public void onDestroy() {
    executor.shutdownNow();
    super.onDestroy();
  }
}
