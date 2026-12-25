// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.ActivityManager;
import android.app.PendingIntent;
import android.content.*;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageInstaller.SessionParams;
import android.net.Uri;
import android.os.SystemClock;
import android.provider.Settings;
import java.io.*;
import java.nio.file.Files;
import java.security.MessageDigest;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import okhttp3.Call;

/** The chat master chooses the bytes. No Lua call, URL or intent can supply an APK. */
final class ApkUpdate {
  private record Build(String hash, long version, long size, long published) {}
  // Serialise cache access even across activity recreation.
  private static final java.util.concurrent.ExecutorService worker = Executors.newSingleThreadExecutor();
  private static final String CHECKSUM = "APK checksum mismatch";
  private static final long MAX_SIZE = 128L << 20;
  private static final int BUFFER = 64 << 10;
  private static final long RESULT_MS = 120_000;
  private static final long BOOT_GRACE_MS = 45_000;
  private static final long MAX_BACKOFF_MS = 300_000;
  // How long Android's confirmation may stay up before it is taken as dismissed.
  private static final long APPROVAL_MS = 600_000;
  // Back in front with a confirmation still pending: this long for Android to
  // report that Back dismissed it, before it is put in front of the owner again.
  private static final long REASK_MS = 1_500;
  // Back from Android's confirmation reports the abort and returns to Jevons
  // within this long of each other, in either order. An abort that Jevons does
  // not come back from in this time was an app switch.
  private static final long RESUME_MS = 3_000;
  // A confirmation dismissed while Jevons was in front is offered again after
  // these waits, the last one repeating. One dismissed while Jevons was behind
  // (an app switch took it away) is not a refusal and waits for nothing.
  private static final long[] REOFFER_MS = {120_000, 600_000, 1_800_000};
  private final PadSession pad;
  private final PackageInstaller installer;
  private Build wanted;
  private Call transfer;
  private Intent approval;
  private int staged = -1, failures, dismissals;
  private boolean inCar;
  private long retryAt, installedAt, dismissedAway;
  private String last = "", action = "", problem = "";
  private boolean committing, reported, asking, reasking;
  private final Runnable retry = this::follow;
  private final Runnable timeout = () -> failed("Android did not finish installing the update");
  private final Runnable lapsed = this::dismissed;
  private final Runnable again = this::askAgain;

  ApkUpdate(PadSession pad) {
    this.pad = pad;
    installer = pad.context.getPackageManager().getPackageInstaller();
    worker.execute(() -> {
      // An interrupted download is a cache file. A staging session left
      // uncommitted by process death has no reader and only takes space.
      try {
        for (var old : installer.getMySessions())
          if (!old.isCommitted() && pad.context.getPackageName().equals(old.getAppPackageName()))
            installer.abandonSession(old.getSessionId());
      } catch (RuntimeException unavailable) {
        HostLog.w("ApkUpdate", "could not reclaim abandoned staging space");
      }
    });
  }

  boolean committing() {
    return committing;
  }

  private void note(String reason) {
    if (last.equals(reason))
      return;
    last = reason;
    pad.event("client.apk", "Android update: " + reason,
        map("running", BuildConfig.VERSION_CODE, "rev", BuildConfig.GIT_COMMIT, "installed_at", installedAt,
            "offered", wanted == null ? 0 : wanted.version, "published",
            wanted == null ? 0 : wanted.published));
  }

  private void show(String next, String why) {
    if (action.equals(next) && problem.equals(why))
      return;
    action = next;
    problem = why;
    pad.main.post(() -> {
      if (!pad.closed)
        pad.update();
    });
  }

  Map<String, Object> info() {
    // behind: the build served is newer than the one running. About (jevons.luau) says so
    // only while something waits on the owner, and the new build, once running, has nothing to say.
    return map("action", action, "reason", problem, "reopen", reopen, "share_stopped", shareStopped,
        "behind", wanted != null && wanted.version > BuildConfig.VERSION_CODE,
        "offered", wanted == null ? 0 : wanted.version, "version", BuildConfig.VERSION_CODE,
        "name", BuildConfig.VERSION_NAME, "rev", BuildConfig.GIT_COMMIT);
  }

  void act() {
    pad.main.post(() -> {
      if (pad.closed || pad.requests.activity == null || committing || StepUp.showing())
        return;
      try {
        if (action.equals("grant")) {
          pad.requests.activity.startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
              Uri.fromParts("package", pad.context.getPackageName(), null)));
        } else if (action.equals("confirm") && approval != null) {
          // The owner reasking: car mode and a wait after a dismissal do not apply.
          follow();
          if (approval != null && !committing && ready()) {
            prepare(true);
            pad.requests.activity.startActivity(approval);
          }
        } else if (action.equals("retry") || action.equals("again")) {
          retryAt = 0;
          dismissals = 0;
          follow();
        }
      } catch (Exception e) {
        failed("Android could not open the installer");
      }
    });
  }

  private void abandon() {
    if (staged >= 0) {
      try {
        installer.abandonSession(staged);
      } catch (RuntimeException gone) {
        HostLog.w("ApkUpdate", "session already closed");
      }
    }
    staged = -1;
    approval = null;
  }

  void reset() {
    pad.main.removeCallbacks(retry);
    if (transfer != null)
      transfer.cancel();
    transfer = null;
    if (!committing)
      abandon();
    wanted = null;
    last = "";
    failures = 0;
    dismissals = 0;
    dismissedAway = 0;
    retryAt = 0;
    show("", "");
  }

  private void failed(String why) {
    pad.main.removeCallbacks(timeout);
    pad.main.removeCallbacks(lapsed);
    pad.main.removeCallbacks(again);
    committing = asking = reasking = false;
    pad.busyState.updating(0);
    pad.liveLocation.clearHandoff();
    abandon();
    failures++;
    retryAt = SystemClock.elapsedRealtime() + Math.min(MAX_BACKOFF_MS, 2_000L << Math.min(8, failures));
    note(why + " (attempt " + failures + ")");
    if (failures >= 2) {
      // A repeatedly corrupt publication must not cost another APK every
      // five minutes on mobile data. Retry by hand or on a new publication.
      if (why.equals(CHECKSUM))
        retryAt = Long.MAX_VALUE;
      show("retry", why);
    }
    pad.main.removeCallbacks(retry);
    if (retryAt != Long.MAX_VALUE)
      pad.main.postDelayed(retry, Math.max(0, retryAt - SystemClock.elapsedRealtime()));
  }

  /** Re-evaluate on sync and on a change to microphone or activity state. */
  void follow() {
    if (pad.closed)
      return;
    if (committing) {
      // Android's confirmation is up or was left behind by an app switch,
      // and no word has come. Back in front, the owner is owed it again.
      if (asking && inFront() && !inCar && !reasking) {
        reasking = true;
        pad.main.postDelayed(again, REASK_MS);
      }
      return;
    }
    if (pad.chatReplica == null || !pad.secrets.has("pad-token"))
      return;
    if (dismissedAway != 0 && inFront()) {
      long since = SystemClock.elapsedRealtime() - dismissedAway;
      long at = dismissedAway;
      dismissedAway = 0;
      if (since < RESUME_MS) {
        // Straight back in front of Jevons: that was Back from the confirmation, not an app switch.
        long wait = nextWait();
        retryAt = at + wait;
        note("confirmation dismissed; offering again in " + wait / 1000 + " s");
        show("again", "");
        pad.main.removeCallbacks(retry);
        pad.main.postDelayed(retry, Math.max(0, retryAt - SystemClock.elapsedRealtime()));
        return;
      }
    }
    if (!reported) {
      try {
        installedAt =
            pad.context.getPackageManager().getPackageInfo(pad.context.getPackageName(), 0).lastUpdateTime;
      } catch (android.content.pm.PackageManager.NameNotFoundException missing) {
        HostLog.w("ApkUpdate", "Android has no installation time");
      }
      pad.device.state("running_apk",
          map("version", BuildConfig.VERSION_CODE, "rev", BuildConfig.GIT_COMMIT, "installed_at",
              installedAt));
      note("running");
      reported = true;
    }
    if (!pad.chatReplica.replica.live())
      return;
    try {
      var rows =
          pad.chatReplica.query("SELECT sha256, version, size, published FROM served_apk", new Object[0]);
      Build next = null;
      if (!rows.isEmpty()) {
        var row = rows.get(0);
        next = new Build(s(row, "sha256"), (long) n(row, "version", 0), (long) n(row, "size", 0),
            (long) n(row, "published", 0));
      }
      if (!java.util.Objects.equals(next, wanted)) {
        if (wanted != null && wanted.version > BuildConfig.VERSION_CODE)
          note("publication withdrawn or superseded");
        reset();
        wanted = next;
        String keep = next == null || next.version <= BuildConfig.VERSION_CODE ? "" : next.hash;
        worker.execute(() -> clean(keep));
      }
      if (wanted == null)
        return;
      if (wanted.version <= BuildConfig.VERSION_CODE) {
        note(wanted.version == BuildConfig.VERSION_CODE ? "landed" : "older build ignored");
        return;
      }
      if (!BundleFollow.validHash(wanted.hash) || wanted.size < 1 || wanted.size > MAX_SIZE) {
        note("invalid publication");
        return;
      }
      if (!pad.context.getPackageManager().canRequestPackageInstalls()) {
        if (staged >= 0)
          abandon();
        note("allow installs from Jevons");
        show("grant", "");
        return;
      }
      if (action.equals("grant"))
        show("", "");
      if (transfer != null || SystemClock.elapsedRealtime() < retryAt)
        return;
      if (approval != null) {
        offer();
        return;
      }
      // On the Android 17 Fold emulator an immediate install after boot
      // returned CONFIRM_INSTALL even with the grant. At 45 s it was silent.
      if (SystemClock.uptimeMillis() < BOOT_GRACE_MS) {
        note("Android just booted");
        pad.main.removeCallbacks(retry);
        pad.main.postAtTime(retry, BOOT_GRACE_MS);
        return;
      }
      if (staged == -1) {
        fetch(wanted);
      } else if (ready()) {
        prepare(false);
        try (var session = installer.openSession(staged)) {
          Intent result = new Intent(pad.context, InstallResult.class).setAction(InstallResult.ACTION);
          // Carry one bit in the existing installer callback, never in
          // preferences. The process is replaced before success arrives.
          if (pad.vm != null && pad.vm.defines("hands_free_selected")
              && Boolean.TRUE.equals(pad.call("hands_free_selected"))) {
            result.putExtra("handsFreeUntil", SystemClock.elapsedRealtime() + RESULT_MS);
            result.putExtra("handsFreeVersion", wanted.version);
          }
          PendingIntent callback = PendingIntent.getBroadcast(
              pad.context, staged, result, PendingIntent.FLAG_MUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
          session.commit(callback.getIntentSender());
        }
      }
    } catch (Exception e) {
      if (committing)
        failed("Android could not commit the install");
      else
        HostLog.w("ApkUpdate", "cannot read publication: " + e.getClass().getSimpleName());
    }
  }

  private boolean ready() {
    // A passive wake listener may be replaced. A phrase starting a turn may not.
    if (WakeService.phrasePending() || pad.startingAudio()) {
      note("starting audio");
      return false;
    }
    if (pad.dictating()) {
      note("dictating");
      return false;
    }
    // Include a dictation keyboard’s own microphone.
    if (pad.busyState.streamingSince() != 0) {
      note("speaking");
      return false;
    }
    if (WakeService.otherRecording(pad.context)) {
      note("another app is recording");
      return false;
    }
    if (!pad.typed.settle()) {
      note("saving draft");
      return false;
    }
    String hold = pad.liveLocation.updateHold();
    if (hold != null) {
      note(hold);
      return false;
    }
    return true;
  }

  private void prepare(boolean asking) {
    committing = true;
    pad.liveLocation.handoff(wanted.version);
    note(asking ? "asking Android to confirm" : "installing");
    show("", "");
    // A silent install answers within moments. A confirmation waits for a person.
    this.asking = asking;
    reasking = false;
    if (asking) {
      pad.main.postDelayed(lapsed, APPROVAL_MS);
    } else {
      // Say so where Spyder looks, before the commit: its standing order for this build
      // must not install it a second time while Android is doing it (🎯T1541).
      pad.busyState.updating(wanted.version);
      pad.main.postDelayed(timeout, RESULT_MS);
    }
  }

  private boolean inFront() {
    return PadSession.ACTIVE.equals(pad.lifecycle) && pad.requests.activity != null;
  }

  /**
   * Show Android's confirmation, but only to someone looking at Jevons. A
   * confirmation opened while Jevons is behind is lost to the next app
   * switch, and Android reports that as an abort. The card and the shade
   * notice (jevons.luau) carry the ask until the owner is back. Not in car
   * mode, where nothing is read or tapped.
   */
  private void offer() {
    // Not over an approval's screen (StepUp.showing): it is asked when Jevons is next in front.
    if (committing || approval == null || !inFront() || inCar || !ready() || StepUp.showing())
      return;
    Intent confirm = approval;
    prepare(true);
    // Not inside the lifecycle callback that brought Jevons to the front.
    pad.main.post(() -> {
      var activity = pad.requests.activity;
      // An approval that came up since offer was asked: the installer waits, as a confirmation
      // left behind does (follow asks again once Jevons is in front with nothing over it).
      if (pad.closed || activity == null || !committing || approval != confirm || StepUp.showing())
        return;
      try {
        activity.startActivity(confirm);
      } catch (RuntimeException refused) {
        failed("Android could not open the installer");
      }
    });
  }

  private void askAgain() {
    reasking = false;
    var activity = pad.requests.activity;
    // Not over an approval's screen (StepUp.showing): follow asks again later.
    if (pad.closed || !committing || !asking || approval == null || activity == null || !inFront() || inCar || StepUp.showing())
      return;
    note("asking Android to confirm again");
    try {
      activity.startActivity(approval);
    } catch (RuntimeException refused) {
      failed("Android could not open the installer");
    }
  }

  private long nextWait() {
    return REOFFER_MS[Math.min(dismissals++, REOFFER_MS.length - 1)];
  }

  /** The car-mode state (car.luau). Leaving it is a chance to offer what waited. */
  void car(boolean on) {
    if (inCar == on)
      return;
    inCar = on;
    if (!on)
      pad.main.post(this::follow);
  }

  /**
   * The confirmation went away unanswered: a swipe to another app, Back, or
   * nobody there. That is not a refusal. The owner's intent is that updates
   * install, so it is offered again the next time Jevons is in front, with
   * a growing wait when it was dismissed while in front, so it cannot nag.
   * Meanwhile the "again" card says it is waiting and offers it now.
   */
  private void dismissed() {
    pad.main.removeCallbacks(timeout);
    pad.main.removeCallbacks(lapsed);
    pad.main.removeCallbacks(again);
    committing = asking = reasking = false;
    pad.busyState.updating(0);
    pad.liveLocation.clearHandoff();
    abandon();
    long wait = RESUME_MS;
    if (inFront()) {
      wait = nextWait();
      note("confirmation dismissed; offering again in " + wait / 1000 + " s");
      // The wait is long. A dismissed update stays on the owner's card, with a way to bring it back now.
      show("again", "");
    } else {
      dismissedAway = SystemClock.elapsedRealtime();
      note("confirmation dismissed while away; offering again");
    }
    retryAt = SystemClock.elapsedRealtime() + wait;
    if (!inFront())
      show("", "");
    pad.main.removeCallbacks(retry);
    pad.main.postDelayed(retry, wait);
  }

  void result(Intent intent) {
    if (intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1) != staged || staged < 0)
      return;
    pad.main.removeCallbacks(timeout);
    pad.main.removeCallbacks(lapsed);
    pad.main.removeCallbacks(again);
    asking = reasking = false;
    int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
    if (status == PackageInstaller.STATUS_SUCCESS)
      return;
    if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
      approval = intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent.class);
      if (approval != null) {
        committing = false;
        pad.busyState.updating(0);
        pad.liveLocation.clearHandoff();
        note("Android requires confirmation");
        show("confirm", "");
        // In front of the owner, ask now; behind, the card and the shade carry it.
        pad.main.post(this::follow);
        return;
      }
    }
    if (status == PackageInstaller.STATUS_FAILURE_ABORTED) {
      dismissed();
      return;
    }
    failed(switch (status) {
      case PackageInstaller.STATUS_FAILURE_STORAGE -> "Not enough storage";
      case PackageInstaller.STATUS_FAILURE_BLOCKED -> "Android blocked installation";
      case PackageInstaller.STATUS_FAILURE_INVALID -> "Android rejected the APK";
      case PackageInstaller.STATUS_FAILURE_CONFLICT -> "Package or signature conflict";
      default -> "Android install failure " + status;
    });
  }

  private boolean reopen, shareStopped;

  void shareStopped() {
    shareStopped = true;
    pad.main.post(() -> {
      if (!pad.closed && shareStopped && pad.vm != null) {
        pad.emit("on_apk_share_stopped");
        if (PadSession.ACTIVE.equals(pad.lifecycle))
          shareStopped = false;
      }
    });
  }
  void replaced() {
    // A standing-order replacement has its own guarded launch. Only a
    // self-install may restore a foreground window. If Android cannot tell
    // us what was in front, leave a passive notice and never grab focus.
    boolean inFront = false;
    try {
      String name = pad.context.getPackageName();
      var source = pad.context.getPackageManager().getInstallSourceInfo(name);
      if (!name.equals(source.getInstallingPackageName()))
        return;
      var exits =
          pad.context.getSystemService(ActivityManager.class).getHistoricalProcessExitReasons(name, 0, 1);
      // Nothing to return to when Jevons was behind. Hey Jevons has its own notice.
      reopen = true;
      if (!exits.isEmpty()) {
        reopen = inFront = exits.get(0).getImportance() == ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND;
        note(inFront ? "replaced in foreground" : "replaced in background");
      }
    } catch (Exception e) {
      note("previous foreground unavailable");
    }
    if (inFront && Settings.canDrawOverlays(pad.context)) {
      try {
        pad.context.startActivity(
            new Intent(pad.context, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
      } catch (RuntimeException refused) {
        note("Android refused to reopen");
      }
    }
  }

  void activeDelivered() {
    shareStopped = false;
  }

  void opened() {
    reopen = false;
    pad.main.post(() -> {
      // The window can open while the interface is still loading. The notice it
      // queued then would outlive the return it asks for, so clear it after.
      pad.notifications.cancel("jevons-updated");
    });
  }

  private File cache(String hash) {
    return new File(pad.context.getCacheDir(), "update-" + hash + ".apk");
  }
  private void clean(String hash) {
    File[] stale =
        pad.context.getCacheDir().listFiles((d, name) -> name.matches("update-[0-9a-f]{64}\\.apk"));
    if (stale != null)
      for (File f : stale)
        if (!f.equals(cache(hash)) && !f.delete())
          HostLog.w("ApkUpdate", "cannot remove old download");
  }

  private void fetch(Build build) {
    File file = cache(build.hash);
    long offset = file.length();
    var request = pad.requestBuilder("/v1/pad/apk/" + build.hash).header("Accept-Encoding", "identity");
    if (offset > 0 && offset < build.size)
      request.header("Range", "bytes=" + offset + "-");
    // Keep the socket read timeout for stalls. A slow link can take
    // longer than the ordinary whole-call deadline while making progress.
    Call call = transfer = pad.http.newBuilder().callTimeout(0, TimeUnit.SECONDS)
                               .build().newCall(request.build());
    note(offset == 0 ? "downloading" : "resuming");
    worker.execute(() -> {
      int id = -1;
      String why = "";
      try {
        if (file.length() != build.size) {
          download(call, file, build, offset);
        } else {
          // A complete cache may predate this pairing or a withdrawal.
          try (var head = pad.http.newCall(call.request().newBuilder().head().build()).execute()) {
            if (head.code() != 200)
              throw new Fault("Publication unavailable (HTTP " + head.code() + ")");
          }
        }
        if (call.isCanceled())
          throw new Fault("Download cancelled");
        id = stage(file, build);
      } catch (IOException e) {
        why = e instanceof Fault ? e.getMessage() : "Download or storage interrupted";
      } catch (Exception e) {
        why = "Cannot stage update (" + e.getClass().getSimpleName() + ")";
      }
      final int ready = id;
      final String failure = why;
      pad.main.post(() -> {
        if (call != transfer || pad.closed) {
          if (ready >= 0) {
            try {
              installer.abandonSession(ready);
            } catch (RuntimeException gone) {
              HostLog.w("ApkUpdate", "obsolete session already closed");
            }
          }
          return;
        }
        transfer = null;
        if (ready < 0)
          failed(failure);
        else {
          staged = ready;
          follow();
        }
      });
    });
  }

  private static final class Fault extends IOException {
    Fault(String reason) {
      super(reason);
    }
  }

  private static void download(Call call, File file, Build b, long offset) throws IOException {
    try (var response = call.execute()) {
      boolean append = response.code() == 206;
      if (append
          && (!("bytes " + offset + "-" + (b.size - 1) + "/" + b.size)
                  .equals(response.header("Content-Range"))
              || offset != file.length()))
        throw new Fault("Invalid download range");
      if (!append && response.code() != 200)
        throw new Fault("Download failed (HTTP " + response.code() + ")");
      long remaining = b.size - (append ? offset : 0);
      try (var in = response.body().byteStream(); var out = new FileOutputStream(file, append)) {
        byte[] buf = new byte[BUFFER];
        for (int n; (n = in.read(buf)) != -1;) {
          if ((remaining -= n) < 0)
            throw new Fault("Download exceeds published size");
          out.write(buf, 0, n);
        }
        if (remaining != 0)
          throw new Fault("Download interrupted");
      }
    }
  }

  /**
   * Hash the exact stream written into the unopened package session.
   * Android still verifies the signature, including for a debuggable APK.
   */
  private int stage(File file, Build b) throws Exception {
    SessionParams params = new SessionParams(SessionParams.MODE_FULL_INSTALL);
    params.setAppPackageName(pad.context.getPackageName());
    params.setRequireUserAction(SessionParams.USER_ACTION_NOT_REQUIRED);
    params.setSize(b.size);
    int id = installer.createSession(params);
    try (var session = installer.openSession(id)) {
      MessageDigest digest = MessageDigest.getInstance("SHA-256");
      try (var in = new FileInputStream(file); var out = session.openWrite("base.apk", 0, b.size)) {
        byte[] buf = new byte[BUFFER];
        for (int n; (n = in.read(buf)) != -1;) {
          digest.update(buf, 0, n);
          out.write(buf, 0, n);
        }
        session.fsync(out);
      }
      if (!b.hash.equals(hex(digest.digest()))) {
        Files.deleteIfExists(file.toPath());
        throw new Fault(CHECKSUM);
      }
      var info = pad.context.getPackageManager().getPackageArchiveInfo(file.getPath(), 0);
      if (info == null || !pad.context.getPackageName().equals(info.packageName)
          || info.getLongVersionCode() != b.version || b.version <= BuildConfig.VERSION_CODE)
        throw new Fault("Wrong APK package or version");
      return id;
    } catch (Exception failure) {
      installer.abandonSession(id);
      throw failure;
    }
  }

  private static String hex(byte[] bytes) {
    StringBuilder s = new StringBuilder();
    for (byte b : bytes) s.append(String.format("%02x", b));
    return s.toString();
  }
}
