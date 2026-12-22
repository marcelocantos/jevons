// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

/**
 * When a live share sends, and how often it looks (docs/design/live-location.md, "Rate and
 * battery"). Every constant is here. Pure, with the caller's clock, so the JVM tests replay
 * whole journeys through it (LocationReplayTest).
 *
 * <p>Sending is one smooth rule: send once the time since the last send reaches
 * {@link #threshold}(d), where d is how far the phone is from the last position it SENT, less
 * what the fixes' own error could explain. There is no fence and no still or moving state.
 *
 * <p>Looking follows from the same rule: from the recent speed, when will the next send fall
 * due? Look three times before then.
 */
final class LocationRate {
  /** The threshold at no distance, and the least it falls to. */
  static final double MAX_S = 300, MIN_S = 10;
  /** The distance, in metres, that halves the threshold. */
  static final double HALF_M = 20;
  /** How many times two fixes' combined accuracy counts as noise, not movement. */
  static final double NOISE = 2;
  /** A fix is asked for between this often and this seldom. */
  static final double SAMPLE_MIN_S = 5, SAMPLE_MAX_S = 30;
  /** The recent speed fades with this time constant, so a red light does not end a drive. */
  static final double FADE_S = 60;
  /** One wild fix can imply any speed; nothing faster than a fast train is believed. */
  static final double FASTEST_MPS = 70;
  /** The motion sensor says the phone has set off: assume town driving until fixes tell. */
  static final double SET_OFF_MPS = 8;
  /** The relay forgets its shares after 70 to 140 quiet seconds, so it hears from us sooner. */
  static final double KEEP_ALIVE_S = 45, KEEP_ALIVE_RETRY_S = 10;

  private static final class Fix {
    final double lat, lon, acc, at;
    Fix(double lat, double lon, double acc, double at) {
      this.lat = lat;
      this.lon = lon;
      this.acc = Math.max(1, acc);
      this.at = at;
    }
  }

  private Fix last, sent;
  private double sentAt, promise;
  private double speed, speedAt;

  /** A stopped share must not lend its cadence to the next one. */
  void reset() {
    last = sent = null;
    speed = speedAt = 0;
  }

  /** A fix taken at a time, in seconds of one steady clock. Answers false for one that is not new. */
  boolean note(double lat, double lon, double acc, double at) {
    if (last != null && at <= last.at)
      return false;
    Fix now = new Fix(lat, lon, acc, at);
    if (last != null)
      hint(moved(last, now) / (at - last.at), at);
    last = now;
    return true;
  }

  /** The motion sensor fired: look closely until the fixes say otherwise. */
  void setOff(double now) {
    hint(SET_OFF_MPS, now);
  }

  /** Whether the last fix is news and is due to be sent. The first one always is. */
  boolean due(double now) {
    if (last == null)
      return false;
    if (sent == null)
      return true;
    return last != sent && now - sentAt >= Math.min(threshold(distance()), promise);
  }

  /** The fix being sent and what was promised with it, until the host has it. */
  static final class Mark {
    private final Fix fix;
    private final double at, promise;
    private Mark(Fix fix, double at, double promise) {
      this.fix = fix;
      this.at = at;
      this.promise = promise;
    }
  }

  Mark mark(double now) {
    return new Mark(last, now, promise(now));
  }

  /** The host has the marked fix. A send that failed changes nothing, so it stays due. */
  void sent(Mark mark) {
    sent = mark.fix;
    sentAt = mark.at;
    promise = mark.promise;
  }

  /** The latest a fix sent now is followed by another: within a few sends' time when moving. */
  private double promise(double now) {
    return Math.min(MAX_S, 4 * nextSend(speed(now)));
  }

  /**
   * The "every" a blob sent now carries. The page calls a position late at three times this,
   * so it covers the promise, the age of the fix that keeps it, and one failed try.
   */
  int every(double now) {
    return (int) Math.ceil((promise(now) + 30 + 2 * sampleS(now)) / 3);
  }

  /** How long until the next fix is wanted. */
  double sampleS(double now) {
    return Math.max(SAMPLE_MIN_S, Math.min(SAMPLE_MAX_S, nextSend(speed(now)) / 3));
  }

  /** Metres from the last sent position that the two fixes' errors do not explain. */
  double distance() {
    if (last == null || sent == null)
      return 0;
    // A much better fix is news too, even in the same place: the first may be from a mast.
    return Math.max(moved(sent, last), sent.acc - 2 * last.acc);
  }

  static double threshold(double metres) {
    return Math.max(MIN_S, MAX_S * HALF_M / (HALF_M + metres));
  }

  /** When threshold(speed × t) = t: how long after a send the next falls due at this speed. */
  static double nextSend(double speed) {
    if (speed < 0.01)
      return MAX_S;
    return Math.max(MIN_S,
        (Math.sqrt(HALF_M * HALF_M + 4 * speed * MAX_S * HALF_M) - HALF_M) / (2 * speed));
  }

  private double speed(double now) {
    return speed * Math.exp(-Math.max(0, now - speedAt) / FADE_S);
  }

  private void hint(double mps, double now) {
    speed = Math.max(Math.min(mps, FASTEST_MPS), speed(now));
    speedAt = now;
  }

  /** Taken off in squares: noise hides a short move whole, and a long one hardly at all. */
  private static double moved(Fix a, Fix b) {
    double apart = metres(a.lat, a.lon, b.lat, b.lon), noise = NOISE * Math.hypot(a.acc, b.acc);
    return apart <= noise ? 0 : Math.sqrt(apart * apart - noise * noise);
  }

  static double metres(double lat1, double lon1, double lat2, double lon2) {
    double r = 6371000;
    double p1 = Math.toRadians(lat1), p2 = Math.toRadians(lat2);
    double dp = Math.toRadians(lat2 - lat1), dl = Math.toRadians(lon2 - lon1);
    double a = Math.sin(dp / 2) * Math.sin(dp / 2)
        + Math.cos(p1) * Math.cos(p2) * Math.sin(dl / 2) * Math.sin(dl / 2);
    return 2 * r * Math.asin(Math.min(1, Math.sqrt(a)));
  }
}
