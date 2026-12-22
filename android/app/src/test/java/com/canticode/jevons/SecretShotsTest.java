// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;

import java.util.*;
import org.junit.Test;

/**
 * A screenshot taken while a secret field was on screen is neither offered back nor read
 * (docs/design/secret-cards.md). The library is a stand-in holding one synthetic image.
 */
public class SecretShotsTest {
  private static final byte[] PIXELS = "SYNTHETIC-screenshot-7f3a9c21".getBytes();

  private double now = 10_000;
  private final SecretShots gate = new SecretShots(() -> now);
  private int loads;

  /** A field on screen from 10100 to 10130. */
  private void aCardCameAndWent() {
    now = 10_100;
    gate.fields(true);
    now = 10_130;
    gate.fields(false);
  }

  private SecretShots.Shot shot(double... taken) {
    return new SecretShots.Shot(() -> {
      loads++;
      return map("image", map("data", PIXELS));
    }, taken);
  }

  private Map<String, Object> latest(double... taken) throws Exception {
    return gate.latest("granted", () -> shot(taken));
  }

  private Map<String, Object> read(double... taken) throws Exception {
    return gate.read(() -> shot(taken));
  }

  private static boolean holdsBytes(Object o) {
    if (o instanceof byte[])
      return true;
    Iterable<?> in = o instanceof Map ? ((Map<?, ?>) o).values() : o instanceof List ? (List<?>) o : List.of();
    for (Object v : in)
      if (holdsBytes(v))
        return true;
    return false;
  }

  private void assertWithheld(double... taken) throws Exception {
    Map<String, Object> offered = latest(taken), read = read(taken);
    assertFalse("offered " + taken[0], offered.containsKey("screenshot"));
    assertEquals(SecretShots.REFUSED, read.get("error"));
    assertFalse(holdsBytes(offered));
    assertFalse(holdsBytes(read));
    assertEquals("its bytes were loaded", 0, loads);
  }

  private void assertGiven(double... taken) throws Exception {
    assertTrue("withheld " + taken[0], holdsBytes(latest(taken).get("screenshot")));
    assertTrue(holdsBytes(read(taken)));
  }

  @Test
  public void aScreenshotTakenWhileAFieldShowedIsNeitherOfferedNorRead() throws Exception {
    aCardCameAndWent();
    now = 10_200;
    assertWithheld(10_115);
    now = 10_130 + 3600;
    assertWithheld(10_115);
  }

  @Test
  public void oneTakenOutsideTheIntervalIsGiven() throws Exception {
    aCardCameAndWent();
    now = 10_200;
    assertGiven(10_140);
    assertGiven(10_090);
  }

  @Test
  public void theSecondsAroundAnIntervalCountAsInIt() throws Exception {
    aCardCameAndWent();
    assertWithheld(10_100 - SecretShots.BEFORE);
    assertWithheld(10_130 + SecretShots.AFTER);
    assertGiven(10_130 + SecretShots.AFTER + 0.1);
  }

  @Test
  public void eitherOfAScreenshotsTimesWithholdsIt() throws Exception {
    aCardCameAndWent();
    assertWithheld(10_500, 10_115);
    assertWithheld(10_115, 10_500);
  }

  @Test
  public void whileAFieldIsOnScreenNothingIsReadAtAll() throws Exception {
    gate.fields(true);
    Map<String, Object> offered = gate.latest("granted", () -> fail());
    Map<String, Object> read = gate.read(() -> fail());
    assertEquals(map("error", SecretShots.REFUSED), offered);
    assertEquals(map("error", SecretShots.REFUSED), read);
  }

  private static SecretShots.Shot fail() {
    throw new AssertionError("the library was asked while a field was on screen");
  }

  @Test
  public void aFieldThatComesOnScreenDuringTheReadStopsIt() throws Exception {
    SecretShots.Shot slow = new SecretShots.Shot(() -> {
      gate.fields(true);
      return map("image", map("data", PIXELS));
    }, 9_990);
    assertEquals(map("error", SecretShots.REFUSED), gate.read(() -> slow));
    gate.fields(false);
    now = 20_000;
    SecretShots.Shot again = new SecretShots.Shot(() -> {
      gate.fields(true);
      return map("thumb", PIXELS);
    }, 19_990);
    assertFalse(holdsBytes(gate.latest("granted", () -> again)));
  }

  /** A library row: DATE_ADDED in column 1 (s), DATE_TAKEN in column 2 (ms), either null. */
  private static android.database.Cursor row(Long added, Long taken) {
    Long[] columns = {1L, added, taken};
    return (android.database.Cursor) java.lang.reflect.Proxy.newProxyInstance(
        SecretShotsTest.class.getClassLoader(), new Class<?>[] {android.database.Cursor.class},
        (proxy, method, args) -> {
          Long value = columns[(Integer) args[0]];
          if (method.getName().equals("isNull"))
            return value == null;
          assertEquals("getLong", method.getName());
          return value == null ? 0L : value;
        });
  }

  @Test
  public void aRowThatDoesNotSayWhenItWasMadeMightShowTheField() throws Exception {
    aCardCameAndWent();
    for (android.database.Cursor unsaid : List.of(row(null, null), row(0L, 0L), row(null, -1L))) {
      double[] taken = Screenshots.times(unsaid);
      assertEquals(0, taken.length);
      assertEquals(SecretShots.REFUSED, read(taken).get("error"));
      assertFalse(holdsBytes(latest(taken)));
    }
    assertArrayEquals(new double[] {10_115}, Screenshots.times(row(10_115L, null)), 0);
    assertArrayEquals(new double[] {10_115}, Screenshots.times(row(null, 10_115_000L)), 0);
    assertArrayEquals(new double[] {10_115, 10_116}, Screenshots.times(row(10_116L, 10_115_000L)), 0);
  }

  @Test
  public void aFieldThatCameAndWentWhileTheNewestLoadedWithholdsIt() throws Exception {
    now = 20_000;
    SecretShots.Shot shot = new SecretShots.Shot(() -> {
      gate.fields(true);
      gate.fields(false);
      return map("thumb", PIXELS);
    }, 19_999);
    Map<String, Object> offered = gate.latest("granted", () -> shot);
    assertFalse(offered.containsKey("screenshot"));
    assertFalse(holdsBytes(offered));
  }

  @Test
  public void aCardWaitingAfterARestartWithholdsTheHourBeforeLaunch() throws Exception {
    assertGiven(9_000);
    loads = 0;
    aCardCameAndWent();
    assertWithheld(9_000);
    assertWithheld(10_000 - 3600);
    assertGiven(10_000 - 3600 - SecretShots.BEFORE - 1);
  }

  @Test
  public void aStoppedAppShowsNoField() throws Exception {
    now = 10_100;
    gate.fields(true);
    now = 10_130;
    gate.visible(false);
    // Another app's screenshot, taken while the card waits behind it.
    now = 10_500;
    gate.fields(true);
    now = 10_900;
    gate.visible(true);
    now = 10_960;
    gate.fields(false);
    assertGiven(10_500);
    loads = 0;
    assertWithheld(10_115);
    assertWithheld(10_930);
  }
}
