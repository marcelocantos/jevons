// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.function.Predicate;

/**
 * What the recogniser writes during one stretch of sound, kept past its own pauses.
 *
 * <p>The device's recogniser breaks a stretch at each pause: it says that segment's last words as
 * a partial result with several readings, and its next partial begins again from nothing. Its
 * final result has the last segment only. Where talk or noise goes on after "Hey Jevons" (a car,
 * 2026-12-25), the phrase was in a segment that nobody looked at, and it was lost. So each segment
 * is looked at as it ends, and one that carries a phrase is kept with the words that follow it.
 * Pure, for tests.
 */
final class Segments {
  private final Predicate<String> carries;
  private String found, after = "", latest = "";
  private boolean ended;
  private int finished;
  private int follow;
  private boolean following;

  /**
   * A recogniser need not pause or offer alternatives. Once a phrase has continuing
   * words, give it the same short follow time as a completed segment. A revision
   * that withdraws it disarms the timer. Never freeze a partial as a segment:
   * each new partial replaces it, including the words after the phrase.
   */
  int follow(boolean continuing) {
    if (!found() && !continuing) {
      following = false;
      return 0;
    }
    if (following) return 0;
    following = true;
    return ++follow;
  }

  String due(int timer) {
    return following && follow == timer ? result("") : "";
  }

  /** carries: whether a segment's readings (one a line, best first) are something to act on. */
  Segments(Predicate<String> carries) {
    this.carries = carries;
  }

  /**
   * The words so far. True when this ended the first segment that carries a phrase: the stretch
   * then need not last until the room is quiet.
   */
  boolean partial(String readings) {
    // Begun again without having said that it ended: a recogniser that offers one reading.
    boolean again = !ended && !latest.isEmpty() && restarted(latest, readings);
    boolean hit = again && finish(latest);
    latest = readings;
    ended = readings.indexOf('\n') >= 0;
    return (ended && finish(readings)) || hit;
  }

  private boolean finish(String readings) {
    finished++;
    if (found != null) {
      after = join(after, best(readings));
      latest = "";
      return false;
    }
    if (!carries.test(readings))
      return false;
    found = readings;
    latest = "";
    return true;
  }

  /** Whether a segment that carries a phrase has ended. */
  boolean found() {
    return found != null;
  }

  /** How many segments have ended. */
  int finished() {
    return finished;
  }

  /**
   * What the stretch said. last: the recogniser's final readings, or "" when it had none. With a
   * phrase in an earlier segment, each of that segment's readings with the words said after it;
   * and that segment alone when the words after it make it another thing (a command is the whole
   * of what was said).
   */
  String result(String last) {
    String end = last.isEmpty() ? latest : last;
    if (found == null)
      return end;
    String rest = ended ? after : join(after, best(end));
    // The final repeats a segment already ended: its words are not said twice.
    if (rest.isEmpty() || best(found).trim().equalsIgnoreCase(rest))
      return found;
    StringBuilder all = new StringBuilder();
    for (String reading : found.split("\n"))
      all.append(all.length() == 0 ? "" : "\n").append(join(reading, rest));
    return carries.test(all.toString()) ? all.toString() : found;
  }

  /** Whether now is a new beginning, not before revised: much shorter, and not its start. */
  private static boolean restarted(String before, String now) {
    String[] was = PhraseMatch.words(best(before)), is = PhraseMatch.words(best(now));
    return was.length >= 2 && is.length == 1 && !was[0].startsWith(is[0]) && !is[0].startsWith(was[0]);
  }

  private static String best(String readings) {
    int end = readings.indexOf('\n');
    return end < 0 ? readings : readings.substring(0, end);
  }

  private static String join(String a, String b) {
    return (a.trim() + " " + b.trim()).trim();
  }
}
