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
  /** The current clip's lead-in (LeadIn), while it runs. */
  android.media.AudioTrack lead;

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
              start(answer, player -> player.setDataSource(new Clip(data)), n(source, "lead", 0),
                  s(source, "playback"));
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
  void playFetched(Fetch fetch, double lead, String playback, PadSession.Answer answer) {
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
        if (session.audioAllowed()) {
          Map<String, Object> led = new LinkedHashMap<>(source);
          led.put("lead", lead);
          led.put("playback", playback);
          play(led, answer);
        }
        else
          answer.stopped();
      });
    });
  }

  interface Source {
    void set(MediaPlayer player) throws IOException;
  }
  private void start(PadSession.Answer answer, Source source, double leadSeconds, String playback) {
    MediaPlayer p = new MediaPlayer();
    AudioAttributes attributes = new AudioAttributes.Builder()
            .setUsage(session.backgroundAudio() ? AudioAttributes.USAGE_VOICE_COMMUNICATION : AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_UNKNOWN)
            .build();
    p.setAudioAttributes(attributes);
    // The lead-in starts now, while the clip prepares; the clip starts once it has run.
    long leadMs = LeadIn.millis(leadSeconds);
    long due = android.os.SystemClock.uptimeMillis() + leadMs;
    if (leadMs > 0) {
      lead = LeadIn.start(attributes, leadMs);
      if (lead != null)
        session.busyState.playing(true);
    }
    p.setOnPreparedListener(mp -> {
      if (mp != player || !session.audioAllowed())
        return;
      session.busyState.playing(true);
      Runnable go = () -> {
        if (mp != player || !session.audioAllowed())
          return;
        mp.start();
        session.playbackStarted(playback);
      };
      long wait = due - android.os.SystemClock.uptimeMillis();
      if (wait > 0)
        session.main.postDelayed(go, wait);
      else
        go.run();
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
      LeadIn.release(lead);
      lead = null;
      session.busyState.playing(false);
      answer.error("the audio could not be played");
    }
  }
  private void endPlayback(MediaPlayer mp, Map<String, Object> result) {
    if (mp != player)
      return;
    PadSession.Answer answer = played;
    LeadIn.release(lead);
    lead = null;
    player.release();
    player = null;
    played = null;
    session.busyState.playing(false);
    if (answer != null)
      answer.send(result);
  }
  /**
   * host.audio_gain(level): the clip playing now is turned down to level (0..1) of its volume, or
   * back up. It is the clip's own volume, not the device's; a clip that begins later is a new
   * player at full volume, so nothing turned down here stays down past its clip.
   */
  void gain(double level) {
    if (player == null)
      return;
    float g = clamp(level);
    try {
      player.setVolume(g, g);
    } catch (IllegalStateException released) {
      // The clip ended under the call.
    }
  }
  /** A gain as a player takes it: 0..1, and full volume for what is not a number. */
  static float clamp(double level) {
    return Double.isNaN(level) ? 1f : (float) Math.max(0, Math.min(1, level));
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
