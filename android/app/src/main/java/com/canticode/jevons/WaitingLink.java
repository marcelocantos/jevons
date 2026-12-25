// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.function.Consumer;
import java.util.function.Function;

/**
 * A hands-free listen's link until its first words (🎯T1519). While nobody speaks there is no
 * connection to a recogniser at all: the sound is judged here and dropped ({@link FirstSpeech}).
 * When a voice begins, the real link is made, and gets the second before the voice and then
 * everything after, in order.
 *
 * <p>A noise can open it too. When the recogniser says it has heard all of the noise and there
 * were no words in it, the connection is closed and the wait goes on. That is never decided by a
 * clock, so a slow link cannot cost the owner's words: until the recogniser has said so, or if
 * it never does, everything goes on being sent. Once there is a word, it is an ordinary link.
 *
 * <p>In a noisy room (a car) that would open one connection after another, so there it is as if
 * nothing waited: see {@link Room}.
 */
final class WaitingLink implements VoiceLink {
  /** Seconds without a voice before a noise is taken to be over. */
  static final double OVER = 2;
  /** Seconds the recogniser must have heard past the end of the noise. */
  static final double PAST = 1;
  /** Marks the start fields: the first frames are the past, and may go faster than real time. */
  static final String WAITED = "waited";

  /**
   * What one listen's wait leaves for the next to know. A room is noisy once connections have
   * opened NOISES times for nothing with no QUIET seconds of quiet between: the last of them stays
   * open, and each listen after connects at once. QUIET seconds of quiet, counted only while
   * waiting, end it. So a noisy room costs one connection a listen, as if nothing waited, and at
   * most one more when it is first found noisy.
   */
  static final class Room {
    static final int NOISES = 2;
    static final double QUIET = 60;
    private int noises;
    /** Seconds since the last noise, and before a voice not yet known to be words or noise. */
    private double quiet, before;
    private boolean unknown;

    synchronized boolean noisy() {
      return noises >= NOISES;
    }
    synchronized void frame(boolean voice, double seconds) {
      if (voice) {
        if (!unknown)
          before = quiet;
        unknown = true;
        quiet = 0;
        return;
      }
      quiet += seconds;
      if (quiet >= OVER)
        unknown = false;
      if (quiet >= QUIET)
        noises = 0;
    }
    synchronized void noise() {
      noises++;
    }
    /** It was words, not a noise. */
    synchronized void words() {
      if (unknown)
        quiet = before;
      unknown = false;
    }
  }

  private final Room room;
  private final Function<Consumer<String>, VoiceLink> make;
  private final Consumer<String> receive;
  /** Told each time a connection is opened for a voice (true) or closed after a noise (false). */
  private final Consumer<Boolean> opening;
  private final FirstSpeech ears = new FirstSpeech();
  private Map<String, Object> start = map();
  private VoiceLink link;
  private boolean words, stopped, closed;
  /** The latest voice was a noise, and the room knows; or there was none yet. */
  private boolean counted;
  /** Bytes given to the link, and how many when a voice was last under way. */
  private long bytes, voiceBytes;

  WaitingLink(Room room, Function<Consumer<String>, VoiceLink> make, Consumer<String> receive, Consumer<Boolean> opening) {
    this.room = room;
    this.make = make;
    this.receive = receive;
    this.opening = opening;
  }

  /** The link in use, or null while waiting. */
  synchronized VoiceLink link() {
    return link;
  }

  @Override public synchronized void start(Map<String, Object> fields) {
    start = new HashMap<>(fields);
    start.put(WAITED, true);
  }

  @Override public synchronized void audio(byte[] frame) {
    if (closed || stopped)
      return;
    if (words) {
      link.audio(frame);
      return;
    }
    boolean voice = ears.take(frame);
    if (link != null) {
      send(frame);
      if (voice) {
        voiceBytes = bytes;
        counted = false;
      }
      room.frame(voice, seconds(frame.length));
      return;
    }
    List<byte[]> begun = ears.begun();
    room.frame(begun != null, seconds(frame.length));
    if (begun == null && !room.noisy())
      return;
    counted = begun == null;
    VoiceLink[] made = {null};
    made[0] = link = make.apply(text -> heard(made[0], text));
    bytes = 0;
    opening.accept(true);
    link.start(start);
    for (byte[] f : counted ? List.of(frame) : begun)
      send(f);
    voiceBytes = counted ? 0 : bytes;
  }

  private static double seconds(long bytes) {
    return bytes / (2.0 * HostedSpeech.SAMPLE_RATE);
  }

  private void send(byte[] frame) {
    bytes += frame.length;
    link.audio(frame);
  }

  /** A record from a link: words settle it; "heard" says how much has been listened to. */
  private void heard(VoiceLink from, String text) {
    Map<String, Object> record;
    try {
      record = obj(decode(text));
    } catch (Exception unreadable) {
      record = map(); // the listen itself says so
    }
    synchronized (this) {
      if (closed || from != link)
        return;
      if (!"heard".equals(s(record, "type"))) {
        if (!words && !HostedSpeech.words(record).isEmpty()) {
          words = true;
          room.words();
        }
      } else {
        double past = num(record.get("seconds"), 0) - seconds(voiceBytes);
        if (words || stopped || ears.quiet() < OVER || past < PAST)
          return;
        if (!counted)
          room.noise();
        counted = true;
        if (room.noisy())
          return;
        link.close();
        link = null;
        ears.again();
        opening.accept(false);
        return;
      }
    }
    receive.accept(text);
  }

  @Override public synchronized void stop() {
    if (stopped || closed)
      return;
    stopped = true;
    if (link != null)
      link.stop();
    else // Nobody spoke, and that is known: there is nothing to wait for.
      receive.accept(json(map("type", "end", "reason", "stopped", "complete", true)));
  }

  @Override public synchronized boolean mending() {
    return link != null && link.mending();
  }

  @Override public synchronized void ended() {
    if (link != null)
      link.ended();
  }

  @Override public synchronized void close() {
    closed = true;
    if (link != null)
      link.close();
  }
}
