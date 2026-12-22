// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** The passphrase is held for as long as the service said, and blanked from logs that long. */
public class HomeKeyTest {
  private long elapsed = 1000, wall = 5_000_000;
  private final HomeKey home = new HomeKey(() -> elapsed, () -> wall);

  private boolean take(String key, long ttl, long until) {
    return home.take(home.generation(), "Home", key, ttl, until);
  }

  @Test
  public void itIsDroppedWhenItsTimeRunsOut() {
    assertTrue(take("held-key-ttl-01", 60_000, wall + 3_600_000));
    elapsed += 59_999;
    assertEquals("held-key-ttl-01", home.get().key());
    elapsed += 1;
    assertNull(home.get());
  }

  @Test
  public void itIsDroppedWhenTheMacStopsKeepingIt() {
    assertTrue(take("held-key-until", 600_000, wall + 1000));
    wall += 1000;
    assertNull(home.get());
    assertFalse(take("held-key-until", 600_000, wall));
    assertFalse(take("held-key-until", 0, wall + 1000));
  }

  @Test
  public void noAnswerKeepsItLongerThanTheHostAllows() {
    assertTrue(take("held-key-capped", Long.MAX_VALUE / 4, Long.MAX_VALUE));
    elapsed += HomeKey.MAX_TTL_MS;
    assertNull(home.get());
  }

  @Test
  public void anAnswerThatArrivesAfterTheLeaveIsNotKept() {
    long asked = home.generation();
    home.forget();
    assertFalse(home.take(asked, "Home", "held-key-late1", 60_000, wall + 60_000));
    assertNull(home.get());
  }

  @Test
  public void logsAreBlankedWhileItIsHeldAndItIsUnregisteredAfter() {
    String key = "held-key-for-logs";
    assertTrue(take(key, 60_000, wall + 60_000));
    assertEquals("x " + HostLog.REDACTED, HostLog.redact("x " + key));
    assertTrue(take(key, 60_000, wall + 60_000));
    assertEquals("x " + HostLog.REDACTED, HostLog.redact("x " + key));
    home.forget();
    assertNull(home.get());
    assertEquals("x " + key, HostLog.redact("x " + key));
    assertFalse(new HomeKey.Held("Home", key, 1, 1).toString().contains(key));
  }

  @Test
  public void releasingItLeavesAPermanentSecretBlanked() {
    String key = "also-a-pad-secret";
    HostLog.secret(key);
    assertTrue(take(key, 60_000, wall + 60_000));
    home.forget();
    assertEquals(HostLog.REDACTED, HostLog.redact(key));
  }
}
