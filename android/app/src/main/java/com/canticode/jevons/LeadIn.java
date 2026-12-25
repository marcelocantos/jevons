// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioTrack;
import java.util.Random;

/**
 * A sound's lead-in: host.play_audio({..., lead = seconds}) and host.speak({..., lead = seconds})
 * start a near-silent track on the sound's own stream, and the sound itself only when the lead has
 * passed. An output that wakes slowly (Bluetooth earbuds that fade back in after a quiet spell, or
 * a link changing profile as the microphone lets go) then ramps up over the lead, not over the
 * sound's first word. Whether a sound needs one is the module's to say.
 *
 * <p>The lead is not digital zero but a dither far below hearing (TONE_PEAK / 8192, about
 * -78 dBFS): an output that gates on silence still counts it as sound.
 */
final class LeadIn {
  /** The longest lead a module can ask for, in seconds. */
  static final double MAX_SECONDS = 2;
  /** How long the lead-in track runs on after the sound is due, so the stream never idles between. */
  static final long OVERLAP_MS = 600;
  static final int RATE = 48_000;
  /** The dither's peak, in 16-bit sample units: inaudible, but not zero. */
  static final int DITHER = 4;

  /** A module's lead (seconds) as whole milliseconds, within 0..MAX_SECONDS. */
  static long millis(double seconds) {
    if (!(seconds > 0))
      return 0;
    return Math.round(Math.min(MAX_SECONDS, seconds) * 1000);
  }

  /** Starts the lead-in on attributes for ms (and OVERLAP_MS more); null if it could not start. */
  static AudioTrack start(AudioAttributes attributes, long ms) {
    int count = (int) ((ms + OVERLAP_MS) * RATE / 1000);
    short[] samples = new short[count];
    Random noise = new Random();
    for (int i = 0; i < count; i++)
      samples[i] = (short) (noise.nextInt(2 * DITHER + 1) - DITHER);
    AudioTrack track = null;
    try {
      track = new AudioTrack.Builder()
                  .setAudioAttributes(attributes)
                  .setAudioFormat(new AudioFormat.Builder()
                                      .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                                      .setSampleRate(RATE)
                                      .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                                      .build())
                  .setTransferMode(AudioTrack.MODE_STATIC)
                  .setBufferSizeInBytes(count * 2)
                  .build();
      track.write(samples, 0, count);
      track.play();
      return track;
    } catch (RuntimeException problem) {
      HostLog.w("LeadIn", "lead-in", problem);
      if (track != null)
        track.release();
      return null;
    }
  }

  static void release(AudioTrack track) {
    if (track == null)
      return;
    try {
      track.stop();
    } catch (IllegalStateException notPlaying) {
      // Released below either way.
    }
    track.release();
  }
}
