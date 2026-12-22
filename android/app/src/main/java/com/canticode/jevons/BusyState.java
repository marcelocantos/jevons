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
 * </pre>
 *
 * While busy it is rewritten every HEARTBEAT_MS. Spyder believes a busy claim only while the
 * process it names is alive, so a crash mid-recording does not hold installs back.
 */
final class BusyState {
  static final String FILE = "spyder-busy";
  static final long HEARTBEAT_MS = 10_000;
  static final String RECORDING = "recording", PLAYING = "playing", IDLE = "idle";

  private final Context context;
  private final Handler main;
  private final ExecutorService writer = Executors.newSingleThreadExecutor();
  private long streamingSince;
  Runnable changed = () -> {};
  synchronized long streamingSince() { return streamingSince; }
  private boolean dictating, listening, capturing, playing, speaking, teaching;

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
    WakeService.busy(!state.equals(IDLE));
    write(state);
    if (!state.equals(IDLE))
      main.postDelayed(beat, HEARTBEAT_MS);
  }
  private void write(String state) {
    String text = "state=" + state + "\npid=" + Process.myPid() + "\nat=" + System.currentTimeMillis()
        + "\n";
    writer.execute(() -> {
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
