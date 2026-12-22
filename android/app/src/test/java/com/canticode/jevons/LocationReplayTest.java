// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Random;
import org.junit.Test;

/**
 * Whole journeys through the shipped LocationRate, beside the rule it replaced (15 s, or 60 s
 * after two fixes within 25 m). Made-up tracks, a second at a time, with noisy fixes. It
 * prints the comparison in the design note, and writes what was sent as tracks that
 * `jevons location replay` plays (build/location-replay).
 */
public class LocationReplayTest {
  private static final double LAT = -33.8568, LON = 151.2153, POLL_S = 5;
  private static final int SEEDS = 200;

  /** A journey: metres along a line for each second; NaN speed means moving with no fix. */
  private static final class Journey {
    final String name;
    final List<Double> at = new ArrayList<>();
    final List<Boolean> sky = new ArrayList<>();
    final boolean indoors;
    /** The second it sets off after a stop, or -1; and whether the motion sensor says so. */
    int setsOff = -1;
    double x;
    boolean longStop;

    Journey(String name, boolean indoors) {
      this.name = name;
      this.indoors = indoors;
      at.add(0.0);
      sky.add(true);
    }
    Journey go(int seconds, double speed) {
      return go(seconds, speed, true);
    }
    Journey go(int seconds, double target, boolean fixes) {
      double v = at.size() < 2 ? 0 : at.get(at.size() - 1) - at.get(at.size() - 2);
      if (longStop && target > 0)
        setsOff = at.size() - 1;
      longStop = target == 0 && seconds >= 600;
      for (int i = 0; i < seconds; i++) {
        v = target > v ? Math.min(target, v + 1.5) : Math.max(target, v - 2.5);
        x += v;
        at.add(x);
        sky.add(fixes);
      }
      return this;
    }
  }

  private static List<Journey> journeys() {
    Journey town = new Journey("Town, with lights", false);
    for (int i = 0; i < 20; i++)
      town.go(50, 13).go(20 + 10 * (i % 4), 0);
    return List.of(
        new Journey("Still, indoors", true).go(4 * 3600, 0),
        new Journey("Walk", false).go(1800, 1.4),
        town,
        new Journey("Highway", false).go(1800, 30),
        new Journey("Train, 3 min tunnel", false).go(600, 20).go(180, 20, false).go(600, 20),
        new Journey("Drive, stop, drive", false).go(600, 13).go(1200, 0).go(600, 13));
  }

  private static final class Sent {
    double t, x, y, acc;
    int every;
  }

  private static final class Result {
    double perHour, worstError, meanError, longestGap, notice = -1, usualNotice;
    int falseLate;
    double samples;
    final List<Sent> sends = new ArrayList<>();
  }

  /** The rule until now: 15 s, or 60 s after two fixes within 25 m of the one before. */
  private static final class OldRate {
    int still;
    double[] was;
    void note(double x, double y) {
      still = was != null && Math.hypot(x - was[0], y - was[1]) < 25 ? still + 1 : 0;
      was = new double[] {x, y};
    }
    int every() {
      return still >= 2 ? 60 : 15;
    }
  }

  private static Result run(Journey j, boolean old, boolean sensor, int seed) {
    Random random = new Random(seed);
    LocationRate rate = new LocationRate();
    OldRate was = new OldRate();
    Result out = new Result();
    double nx = random.nextGaussian(), ny = random.nextGaussian();
    // Out of step with the journey: a real one does not set off on a sample.
    double nextFix = random.nextInt(8);
    boolean armed = true;
    double worstNow = 0;
    int moving = 0;
    for (int t = 0; t < j.at.size(); t++) {
      double x = j.at.get(t);
      moving = t > 0 && x != j.at.get(t - 1) ? moving + 1 : 0;
      // Errors drift, as a real receiver's do, over about half a minute.
      nx = 0.97 * nx + 0.243 * random.nextGaussian();
      ny = 0.97 * ny + 0.243 * random.nextGaussian();
      if (sensor && !old && armed && moving == 10) {
        rate.setOff(t);
        nextFix = Math.min(nextFix, t + 3);
        armed = false;
      }
      if (moving == 0)
        armed = true;
      boolean fresh = false;
      double fx = 0, fy = 0, acc = 0;
      if (t >= nextFix && j.sky.get(t)) {
        double every = old ? was.every() : rate.sampleS(t);
        boolean coarse = j.indoors || every > 25;
        acc = (coarse ? 18 : 6) * (0.8 + 0.6 * random.nextDouble());
        fx = x + nx * acc / 1.5;
        fy = ny * acc / 1.5;
        fresh = true;
        out.samples++;
        if (old) {
          was.note(fx, fy);
          nextFix = t + was.every();
        } else {
          rate.note(LAT + Math.toDegrees(fy / 6371000),
              LON + Math.toDegrees(fx / 6371000 / Math.cos(Math.toRadians(LAT))), acc, t);
          nextFix = t + rate.sampleS(t);
        }
      }
      if (fresh)
        pending = new double[] {fx, fy, acc, t};
      boolean send = old ? fresh : (fresh || t % 5 == 0) && rate.due(t);
      if (send) {
        Sent s = new Sent();
        s.t = pending[3];
        s.x = pending[0];
        s.y = pending[1];
        s.acc = pending[2];
        if (!old)
          rate.sent(rate.mark(t));
        s.every = old ? was.every() : rate.every(t);
        if (!out.sends.isEmpty() && j.sky.get(t))
          out.longestGap = Math.max(out.longestGap, s.t - out.sends.get(out.sends.size() - 1).t);
        out.sends.add(s);
      }
      if (out.sends.isEmpty())
        continue;
      Sent page = out.sends.get(out.sends.size() - 1);
      double error = Math.hypot(x - page.x, page.y);
      out.meanError += error / j.at.size();
      if (j.sky.get(t))
        out.worstError = Math.max(out.worstError, error);
      if (j.sky.get(t) && t - page.t > Math.max(45, 3 * page.every))
        out.falseLate++;
      if (j.setsOff >= 0 && t > j.setsOff && out.notice < 0 && page.x - j.at.get(j.setsOff) > 40)
        out.notice = t - j.setsOff + POLL_S;
    }
    out.perHour = out.sends.size() * 3600.0 / j.at.size();
    return out;
  }

  private static double[] pending;

  private static Result many(Journey j, boolean old, boolean sensor) {
    Result all = new Result();
    for (int seed = 0; seed < SEEDS; seed++) {
      Result one = run(j, old, sensor, seed);
      all.perHour += one.perHour / SEEDS;
      all.samples += one.samples * 3600.0 / j.at.size() / SEEDS;
      all.meanError += one.meanError / SEEDS;
      all.worstError = Math.max(all.worstError, one.worstError);
      all.longestGap = Math.max(all.longestGap, one.longestGap);
      all.notice = Math.max(all.notice, one.notice);
      all.usualNotice += one.notice / SEEDS;
      all.falseLate += one.falseLate;
    }
    return all;
  }

  @Test
  public void journeysComparedWithTheOldRule() throws IOException {
    Path dir = Path.of("build", "location-replay");
    Files.createDirectories(dir);
    StringBuilder table = new StringBuilder(
        "| Journey | Rule | Sends/h | Fixes/h | Mean error, m | Largest error, m | Longest gap, s | Setting off shows, s |\n");
    List<Runnable> checks = new ArrayList<>();
    for (Journey j : journeys()) {
      Result was = many(j, true, false), now = many(j, false, true), blind = many(j, false, false);
      row(table, j.name, "old", was);
      row(table, j.name, "new", now);
      if (j.setsOff >= 0)
        row(table, j.name, "new, no motion sensor", blind);
      write(dir.resolve(j.name.replaceAll("[^A-Za-z0-9]+", "-").toLowerCase(Locale.ROOT) + ".json"),
          run(j, false, true, 1).sends);
      checks.add(() -> check(j, now, blind));
    }
    System.out.println(table);
    Files.write(dir.resolve("table.md"), table.toString().getBytes(StandardCharsets.UTF_8));
    checks.forEach(Runnable::run);
  }

  private static void check(Journey j, Result now, Result blind) {
    for (Result r : List.of(now, blind)) {
      assertEquals(j.name + ": a working phone shown as late", 0, r.falseLate);
      assertTrue(j.name + ": gap " + r.longestGap, r.longestGap <= 345);
    }
    if (j.setsOff >= 0) {
      assertTrue("setting off took " + now.usualNotice + ", worst " + now.notice,
          now.usualNotice <= 30 && now.notice <= 35);
      assertTrue("setting off unaided took " + blind.notice, blind.notice <= 45);
    }
    if (j.indoors)
      assertTrue("still sent " + now.perHour + " an hour", now.perHour <= 15);
    if (j.name.equals("Walk"))
      assertTrue("a walk sent " + now.perHour + " an hour", now.perHour <= 70 && now.perHour >= 40);
  }

  private static void row(StringBuilder table, String journey, String rule, Result r) {
    table.append(String.format(Locale.ROOT, "| %s | %s | %.0f | %.0f | %.0f | %.0f | %.0f | %s |%n", journey, rule,
        r.perHour, r.samples, r.meanError, r.worstError, r.longestGap, r.notice < 0 ? "" : String.format(Locale.ROOT, "%.0f (worst %.0f)", r.usualNotice, r.notice)));
  }

  private static void write(Path file, List<Sent> sends) throws IOException {
    StringBuilder b = new StringBuilder("[");
    double t = 0;
    for (Sent s : sends) {
      b.append(b.length() == 1 ? "\n" : ",\n").append(String.format(Locale.ROOT,
          "{\"lat\": %.6f, \"lon\": %.6f, \"acc\": %.0f, \"after\": %.0f, \"every\": %d}",
          LAT + Math.toDegrees(s.y / 6371000),
          LON + Math.toDegrees(s.x / 6371000 / Math.cos(Math.toRadians(LAT))), s.acc, s.t - t, s.every));
      t = s.t;
    }
    Files.write(file, b.append("\n]\n").toString().getBytes(StandardCharsets.UTF_8));
  }
}
