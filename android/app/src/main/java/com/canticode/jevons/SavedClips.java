// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.File;

/**
 * Removes the voice clips earlier builds saved. Dictation audio now lives in memory only and is
 * dropped once its words land (the owner, 2026-12-15): nothing of the owner's voice is kept on the
 * device. Earlier builds kept a WAV per hosted listen under the no-backup directory, in
 * "voice-clips". Early teaching builds also held PCM in "voice-takes" and a synthetic WAV in cache.
 * Starting again finds nothing and does nothing.
 */
final class SavedClips {
  /** Where earlier builds kept them. */
  static final String DIR = "voice-clips";

  private SavedClips() {}

  /** Deletes the old store under {@code root}; returns the files removed, or -1 when there was none. */
  static int purge(File root) {
    int clips = purgeStore(new File(root, DIR));
    int takes = purgeStore(new File(root, "voice-takes"));
    return clips < 0 && takes < 0 ? -1 : Math.max(0, clips) + Math.max(0, takes);
  }

  private static int purgeStore(File dir) {
    if (!dir.exists())
      return -1;
    int removed = 0;
    File[] files = dir.listFiles();
    if (files != null) {
      for (File f : files) {
        // The store held only files; a directory here is not ours to walk.
        if (f.isFile() && f.delete())
          removed++;
      }
    }
    if (!dir.delete())
      HostLog.w("SavedClips", "voice: an old recording directory could not be removed");
    return removed;
  }

  /** The app's own purge, logged with a count and nothing else. */
  static void purge(android.content.Context context) {
    File wav = new File(context.getCacheDir(), "take-spoken.wav");
    if (wav.exists() && !wav.delete())
      HostLog.w("SavedClips", "voice: could not remove old synthetic speech");
    int removed = purge(context.getNoBackupFilesDir());
    if (removed >= 0)
      HostLog.i("SavedClips", "voice: deleted " + removed + " saved voice clips");
  }
}
