// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.os.Handler;
import android.os.Process;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Says, in a file Spyder reads over adb, whether the app is recording or playing, so an
 * unattended install never replaces it mid-dictation or mid-reply (spyder T315). The file is
 * "spyder-busy" in the app-specific external files directory, readable by adb's shell user:
 *
 * <pre>
 *   state=recording|playing|idle
 *   pid=&lt;this process&gt;
 *   at=&lt;unix milliseconds of the write&gt;
 *   updating=&lt;versionCode&gt;   (only while Android is silently installing it over this app)
 * </pre>
 *
 * The updating line is the app's own word that its in-app updater has committed an install: Spyder
 * defers its standing order's install of the same build rather than replace the app a second time
 * (🎯T1541). It is a claim about this process only: Spyder believes it while the process named is
 * alive and the write is recent, and the install replacing the app ends both.
 *
 * While busy it is rewritten every HEARTBEAT_MS. Spyder believes a busy claim only while the
 * process it names is alive, so a crash mid-recording does not hold installs back.
 */
final class BusyState {
  static final String FILE = "spyder-busy";
  static final long HEARTBEAT_MS = 10_000;
  private static final long CLAIM_WAIT_MS = 1_000;
  static final String RECORDING = "recording", PLAYING = "playing", IDLE = "idle";

  private final Context context;
  private final Handler main;
  private final ExecutorService writer = Executors.newSingleThreadExecutor();
  private long streamingSince;
  Runnable changed = () -> {};
  synchronized long streamingSince() { return streamingSince; }
  private boolean dictating, listening, capturing, playing, speaking, teaching;
  private volatile long updating;

  private final Runnable beat = new Runnable() {
    public void run() {
      String state = state();
      if (state.equals(IDLE))
        return;
      write(state);
      main.postDelayed(this, HEARTBEAT_MS);
    }
  };

  BusyState(Context context, Handler main) {
    this.context = context.getApplicationContext();
    this.main = main;
    update();
  }

  /** Speech recognition holds the microphone. */
  synchronized void listening(boolean on) {
    if (listening != on) {
      listening = on;
      update();
    }
  }
  /** Hosted recognition streams the microphone to the daemon. */
  synchronized void capturing(boolean on) {
    if (capturing != on) {
      capturing = on;
      update();
    }
  }
  /** A player is playing. */
  synchronized void playing(boolean on) {
    if (playing != on) {
      playing = on;
      update();
    }
  }

  /** Text-to-speech is saying something. */
  synchronized void speaking(boolean on) {
    if (speaking != on) {
      speaking = on;
      update();
    }
  }

  /** A module's take is being recorded, or one is with the recogniser (host.takes). */
  synchronized void teaching(boolean on) {
    if (teaching != on) {
      teaching = on;
      update();
    }
  }

  // Luau owns the whole turn, including redials and the wait for a final.
  synchronized void dictating(boolean on) {
    if (dictating != on) {
      dictating = on;
      update();
    }
  }
  synchronized boolean turnActive() { return dictating; }

  /**
   * Android is silently installing this version over the app (0: it is not). Setting it waits,
   * briefly, for the file to be written, because the install commits right after and the claim
   * must be on the device before Spyder can look for it. A write that does not finish in time is
   * not waited for: the install is then what it was before the claim existed.
   */
  void updating(long version) {
    java.util.concurrent.Future<?> done;
    synchronized (this) {
      if (updating == version)
        return;
      updating = version;
      done = write(state());
    }
    if (version == 0)
      return;
    try {
      done.get(CLAIM_WAIT_MS, java.util.concurrent.TimeUnit.MILLISECONDS);
    } catch (Exception late) {
      HostLog.w("BusyState", "the update claim was not written in time");
    }
  }

  synchronized boolean recording() { return state().equals(RECORDING); }
  private synchronized String state() {
    return dictating || listening || capturing || teaching ? RECORDING : playing || speaking ? PLAYING : IDLE;
  }
  private synchronized void update() {
    if (state().equals(IDLE))
      streamingSince = 0;
    else if (streamingSince == 0)
      streamingSince = android.os.SystemClock.elapsedRealtime();
    main.post(changed);
    main.removeCallbacks(beat);
    String state = state();
    // The always-open microphone (host.phrases) gives way to the app's own listen and voice.
    // It keeps listening beside them for a phrase the module wants heard then ("Jevons, mic
    // off"), except beside the platform's recogniser or a take, which record elsewhere.
    WakeService.busy(!state.equals(IDLE), !(listening || teaching));
    write(state);
    if (!state.equals(IDLE))
      main.postDelayed(beat, HEARTBEAT_MS);
  }
  /** The file's text. Pure, so a test can read the contract. */
  static String text(String state, int pid, long at, long updating) {
    return "state=" + state + "\npid=" + pid + "\nat=" + at + "\n" + (updating > 0 ? "updating=" + updating + "\n" : "");
  }

  private java.util.concurrent.Future<?> write(String state) {
    String text = text(state, Process.myPid(), System.currentTimeMillis(), updating);
    return writer.submit(() -> {
      File dir = context.getExternalFilesDir(null);
      if (dir == null)
        return; // shared storage is not mounted: Spyder reads nothing and falls back
      File tmp = new File(dir, FILE + ".tmp");
      try (FileOutputStream out = new FileOutputStream(tmp)) {
        out.write(text.getBytes(StandardCharsets.UTF_8));
        out.getFD().sync();
      } catch (IOException problem) {
        // A file that may say less than the truth is worse than none: without it Spyder
        // falls back to the audio service.
        tmp.delete();
        new File(dir, FILE).delete();
        return;
      }
      if (!tmp.renameTo(new File(dir, FILE))) {
        tmp.delete();
        new File(dir, FILE).delete();
      }
    });
  }
}
