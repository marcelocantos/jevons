// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.pm.PackageManager;
import android.media.*;
import java.io.*;
import java.util.*;

/** Playback of a clip supplied by Luau while the pad owns audio. */
final class AudioHost {
  final PadSession session;
  MediaPlayer player;
  PadSession.Answer played;
  int playGeneration;

  AudioHost(PadSession session) {
    this.session = session;
  }
  static boolean canRecord(android.content.Context context) {
    return context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_MICROPHONE);
  }

  /** Reply bytes stay in memory, including while MediaPlayer prepares. */
  static final class Clip extends MediaDataSource {
    private byte[] bytes;
    Clip(byte[] bytes) {
      this.bytes = bytes;
    }
    @Override public synchronized int readAt(long position, byte[] buffer, int offset, int size) {
      if (size == 0) return 0;
      if (position < 0 || position >= bytes.length)
        return -1;
      int count = Math.min(size, bytes.length - (int) position);
      System.arraycopy(bytes, (int) position, buffer, offset, count);
      return count;
    }
    @Override public synchronized long getSize() { return bytes.length; }
    @Override public synchronized void close() { bytes = new byte[0]; }
  }

  void play(Map<String, Object> source, PadSession.Answer answer) {
    stop();
    int generation = ++playGeneration;
    played = answer;
    if (!s(source, "data").isEmpty()) {
      session.media.execute(() -> {
        try {
          byte[] data = Media.bytes(source);
          session.main.post(() -> {
            if (generation == playGeneration && session.audioAllowed())
              start(answer, player -> player.setDataSource(new Clip(data)));
          });
        } catch (Exception problem) {
          session.main.post(() -> {
            if (generation == playGeneration) {
              played = null;
              answer.failure(problem);
            }
          });
        }
      });
      return;
    }
    played = null;
    answer.error("nothing to play");
  }
  /** A clip this host fetches itself (a direct spoken reply): {data, mime}, or the reason not. */
  interface Fetch {
    Map<String, Object> get() throws DirectVoice.Problem;
  }

  /**
   * Plays a clip fetched off the main thread. A stop or another play while it is fetched answers
   * this one stopped, and the clip, when it comes, is dropped. A failure to fetch it is answered
   * as {error = "direct: why"}, for the module to fall back and show why.
   */
  void playFetched(Fetch fetch, PadSession.Answer answer) {
    stop();
    int generation = ++playGeneration;
    played = answer;
    session.network.execute(() -> {
      Map<String, Object> clip = null;
      String problem;
      try {
        clip = fetch.get();
        problem = null;
      } catch (DirectVoice.Problem p) {
        problem = (p.declined ? "declined: " : "direct: ") + p.getMessage();
      } catch (RuntimeException p) {
        problem = "direct: the reply could not be fetched";
      }
      Map<String, Object> source = clip;
      String why = problem;
      session.main.post(() -> {
        if (generation != playGeneration)
          return;
        played = null;
        if (source == null) {
          answer.error(why);
          return;
        }
        if (session.audioAllowed())
          play(source, answer);
        else
          answer.stopped();
      });
    });
  }

  interface Source {
    void set(MediaPlayer player) throws IOException;
  }
  private void start(PadSession.Answer answer, Source source) {
    MediaPlayer p = new MediaPlayer();
    p.setAudioAttributes(new AudioAttributes.Builder()
            .setUsage(session.backgroundAudio() ? AudioAttributes.USAGE_VOICE_COMMUNICATION : AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_UNKNOWN)
            .build());
    p.setOnPreparedListener(mp -> {
      if (mp == player && session.audioAllowed()) {
        mp.start();
        session.busyState.playing(true);
      }
    });
    p.setOnCompletionListener(mp -> endPlayback(mp, map("finished", true)));
    p.setOnErrorListener((mp, what, extra) -> {
      endPlayback(mp, map("error", "the audio could not be played"));
      return true;
    });
    try {
      source.set(p);
      player = p;
      p.prepareAsync();
    } catch (IOException | RuntimeException problem) {
      p.release();
      player = null;
      played = null;
      session.busyState.playing(false);
      answer.error("the audio could not be played");
    }
  }
  private void endPlayback(MediaPlayer mp, Map<String, Object> result) {
    if (mp != player)
      return;
    PadSession.Answer answer = played;
    player.release();
    player = null;
    played = null;
    session.busyState.playing(false);
    if (answer != null)
      answer.send(result);
  }
  void stop() {
    playGeneration++;
    if (player != null) {
      try {
        player.stop();
      } catch (IllegalStateException notStarted) {
        // Still preparing; releasing it below is enough.
      }
      endPlayback(player, map("stopped", true));
    } else if (played != null) {
      // Still decoding the clip.
      PadSession.Answer answer = played;
      played = null;
      answer.stopped();
    }
  }
}
