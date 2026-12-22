// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import org.junit.After;
import org.junit.Before;
import org.junit.Test;

/**
 * A replica whose reset fails must converge before it polls again. The real SqlReplica and replica.cpp
 * over the real sqlpipe, built for this Mac by make -C android host-replica, whose resets fail on
 * demand. The daemon is a master of the same library.
 */
public class ReplicaResetTest {
  static { System.loadLibrary("jevons_sqlpipe"); }
  private static native void failResets(int n);
  private static native int unfreed();

  private long daemon;
  private SqlReplica pad;

  @Before public void converged() throws IOException {
    daemon = DeviceSync.open(":memory:", "CREATE TABLE message (pk INTEGER PRIMARY KEY, text TEXT)");
    pad = new SqlReplica(":memory:", new String[] {});
    write("first");
    poll();
    assertTrue(pad.live());
    assertEquals(List.of("first"), held());
  }

  @After public void close() {
    failResets(0);
    pad.close();
    SqlReplica.close(daemon);
    assertEquals("errors sqlpipe gave out and nobody freed", 0, unfreed());
  }

  private void write(String text) throws IOException {
    SqlReplica.exec(daemon, "INSERT INTO message (text) VALUES (?)", new Object[] {text});
  }

  private List<String> held() throws IOException {
    List<String> out = new ArrayList<>();
    for (var row : pad.query("SELECT text FROM message ORDER BY pk")) out.add((String) row.get("text"));
    return out;
  }

  /** The daemon's reply to a request; an empty one asks for what changed. */
  private byte[] answer(byte[] body) throws IOException {
    List<byte[]> out = new ArrayList<>();
    if (body == null)
      out.addAll(SqlReplica.handleResult(DeviceSync.messages(daemon, null)).messages());
    for (byte[] message : SqlReplica.split(body))
      out.addAll(SqlReplica.handleResult(DeviceSync.messages(daemon, message)).messages());
    return SqlReplica.batch(out);
  }

  /** What ChatSync asks and when: only what changed from a live replica, else a convergence. */
  private void poll() throws IOException {
    byte[] body = pad.live() ? null : pad.converge();
    for (int round = 0; round < 16; round++) {
      body = pad.receive(answer(body)).reply();
      if (body == null && pad.state() == SqlReplica.INIT) body = pad.converge();
      if (body == null) return;
    }
    fail("the replica did not settle");
  }

  @Test public void aFailedResetAfterALostReplyConvergesAndMissesNothing() throws IOException {
    write("the last change");
    answer(null); // the daemon has told it; the reply is lost on the way
    String before = pad.session;
    failResets(1);
    pad.reset();
    assertFalse("live, it would ask only for what changed since the reply it lost", pad.live());
    assertEquals("error", pad.stateName());
    assertEquals("a stream that did not start over is not a new one", before, pad.session);
    poll();
    assertTrue(pad.live());
    assertNotEquals(before, pad.session);
    assertEquals(List.of("first", "the last change"), held());
  }

  @Test public void untilAResetSucceedsNothingIsPolledOrTaken() throws IOException {
    write("the last change");
    byte[] late = answer(null);
    failResets(3);
    pad.reset();
    IOException why = assertThrows(IOException.class, this::poll);
    assertEquals("injected reset failure", why.getMessage());
    assertThrows(IOException.class, () -> pad.receive(late));
    pad.reset();
    assertFalse(pad.live());
    poll();
    assertEquals(List.of("first", "the last change"), held());
  }

  @Test public void aReplicaOpenedAgainOwesNothing() throws IOException {
    failResets(1);
    pad.reset();
    pad.close();
    pad = new SqlReplica(":memory:", new String[] {});
    assertEquals("init", pad.stateName());
    poll();
    assertEquals(List.of("first"), held());
  }
}
