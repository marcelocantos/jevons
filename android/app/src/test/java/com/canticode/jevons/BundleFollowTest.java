// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.Map;
import org.junit.Test;

/** The bundle a pad runs is a function of the facts, decided again when any of them changes. */
public class BundleFollowTest {
  private static final String A = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
  private static final String B = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
  private static final String C = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc";

  private static final Map<String,Object> sources = Map.of("jevons","return {}", "bundle_hash","error('wrong')");
  private static final String hash = BundleFollow.digest(sources);
  private static final Map<String,Object> body = Values.map("entry","jevons","hash",hash,"modules",sources);

  @Test
  public void rejectOversizedAndDeep() throws Exception {
    String original = Values.json(body);
    for (String raw : new String[]{original + " ".repeat(4 << 20),
        "{\"extra\":" + "[".repeat(40) + "1" + "]".repeat(40) + "," + original.substring(1)}) {
      byte[] bytes = raw.getBytes(java.nio.charset.StandardCharsets.UTF_8);
      assertThrows(java.io.IOException.class, () -> BundleFollow.load(hash, new java.io.ByteArrayInputStream(bytes)));
      var file = java.nio.file.Files.createTempFile("bundle", ".json");
      try {
        java.nio.file.Files.write(file, bytes);
        try (var input = java.nio.file.Files.newInputStream(file)) {
          assertThrows(java.io.IOException.class, () -> BundleFollow.load(hash, input));
        }
      } finally { java.nio.file.Files.delete(file); }
    }
  }

  @Test
  public void sharedManifestVectors() throws Exception {
    var lines = new String(java.nio.file.Files.readAllBytes(java.nio.file.Path.of("../../internal/padmod/vectors.json")), java.nio.charset.StandardCharsets.UTF_8);
    var errors = new java.util.ArrayList<String>();
    for (Object item : Values.list(Values.decode(lines))) {
      var v = Values.obj(item);
      String raw = Values.s(v, "manifest");
      String got = "";
      try {
        got = BundleFollow.digest(BundleFollow.decodeObject(raw.getBytes(java.nio.charset.StandardCharsets.UTF_8)));
      } catch (java.io.IOException | org.json.JSONException invalid) {}
      if (!got.equals(v.get("expected"))) errors.add(Values.s(v,"name"));
    }
    assertTrue(errors.toString(),errors.isEmpty());
  }

  @Test
  public void theOnlyVMInputIsVerifiedAndReconstructed() throws Exception {
    assertNull(BundleFollow.verify(A, body));
    assertNull(BundleFollow.verify(A, Values.map("hash", A, "entry", "jevons", "modules", sources)));
    assertNull(BundleFollow.verify(hash, Values.map("hash", A, "entry", "jevons", "modules", sources)));
    assertNull(BundleFollow.verify(hash, Values.map("hash",hash,"entry","jevons")));
    BundleFollow.Verified v = BundleFollow.verify(hash, body);
    assertEquals("return \"" + hash + "\"", v.modules.get("bundle_hash"));
    assertNotNull(BundleFollow.verify(hash, Values.obj(Values.decode(v.encoded()))));
  }

  @Test
  public void aPublishThatArrivesDuringADownloadIsNotMissed() {
    var hold = new BundleFollow.Hold();
    assertEquals(BundleFollow.Action.FETCH, BundleFollow.decide(C,2,A,B,BundleFollow.verify(hash, body),hold,0,null).action());
    assertEquals(BundleFollow.Action.NONE, BundleFollow.decide(C,2,A,C,null,hold,0,null).action());
    assertEquals(BundleFollow.Action.FETCH, BundleFollow.decide(C,2,A,"",null,hold,0,null).action());
  }

  @Test
  public void anUnchangedHoldIsNotWrittenAgainAndChangingReasonsCannotRenewIt() {
    var hold = new BundleFollow.Hold();
    var v = BundleFollow.verify(hash, body);
    hold.observe("composer", 1, 0);
    assertEquals(BundleFollow.Action.LOAD, BundleFollow.decide(hash,5,A,"",v,hold,2,null).action());
    hold.observe("pairing", 100, 0);
    var first = BundleFollow.decide(hash,5,A,"",v,hold,101,null);
    assertEquals(BundleFollow.Action.NONE, first.action());
    assertEquals(100 + BundleFollow.PAIR_HOLD_MS, first.fact().until());
    assertNull(BundleFollow.decide(hash,5,A,"",v,hold,102,first.fact()).fact());
    assertEquals(first.fact(), BundleFollow.decide(hash,5,A,"",v,hold,102,null).fact());
    hold.observe("audio", 105, 0);
    assertEquals(BundleFollow.Action.LOAD, BundleFollow.decide(hash,5,A,"",v,hold,first.fact().until(),first.fact()).action());
    hold.observe("", 0, 0);
    hold.observe("audio", 120, 0);
    assertEquals(120 + BundleFollow.AUDIO_HOLD_MS, hold.until);
  }

  @Test
  public void aWallClockStepCannotExtendStreaming() {
    var hold = new BundleFollow.Hold();
    long boot = 100, wall = 4_000_000;
    hold.observe("audio", boot, wall - boot);
    var v = BundleFollow.verify(hash, body);
    var fact = BundleFollow.decide(hash,5,A,"",v,hold,boot,null).fact();
    assertEquals(wall + BundleFollow.AUDIO_HOLD_MS, fact.until());
    hold.observe("audio", boot, wall - boot - 3_600_000);
    assertEquals(wall + BundleFollow.AUDIO_HOLD_MS,hold.wallUntil);
    assertEquals(BundleFollow.Action.LOAD, BundleFollow.decide(hash,5,A,"",v,hold,
        boot + BundleFollow.AUDIO_HOLD_MS, fact).action());
  }

  @Test
  public void anIsolatedStartupErrorIsNotARefusal() {
    var records = new BundleFollow.Records();
    var v = BundleFollow.verify(hash, body);
    assertNull(records.failure(v,5,"init","topics:12: database busy"));
    assertNull(records.failure(v,5,"load","topics:4: syntax error"));
    assertEquals("refused", records.failure(v,5,"load","topics:4: syntax error").kind());
  }

  @Test
  public void aTimeLimitIsVisibleAndCounted() {
    var records = new BundleFollow.Records();
    var v = BundleFollow.verify(hash, body);
    for (int i = 1; i <= 2; i++) {
      var failure = records.failure(v,5,"init","module exceeded its execution time limit");
      assertNotNull(failure);
      assertEquals("timeout",failure.kind());
      assertTrue(failure.json().contains("\"count\":" + i));
      assertEquals(BundleFollow.Action.LOAD,BundleFollow.decide(hash,5,A,"",v,new BundleFollow.Hold(),0,failure).action());
    }
  }

  // One try a second, for ever, froze a pad in use: each compiles the whole interface.
  @Test
  public void aStartThatRanOutOfTimeIsTriedLessAndLessOftenButNeverGivenUp() {
    assertEquals(1000, BundleFollow.retryDelay(1));
    assertEquals(2000, BundleFollow.retryDelay(2));
    assertEquals(64_000, BundleFollow.retryDelay(7));
    assertEquals(BundleFollow.RETRY_MAX_MS, BundleFollow.retryDelay(10));
    assertEquals(BundleFollow.RETRY_MAX_MS, BundleFollow.retryDelay(Integer.MAX_VALUE));
    assertEquals(1000, BundleFollow.retryDelay(0));
    long total = 0;
    for (int count = 1; count <= 8; count++) total += BundleFollow.retryDelay(count);
    // Eight tries in the service's three minutes of grace and a little over (bundlewatch.go).
    assertTrue(total > 180_000 && total < 300_000);
  }

  @Test
  public void acceptanceClearsOldGapsForThisPadOnly() throws Exception {
    String sql = "CREATE TABLE pad_state(pad_id,key,value,at,UNIQUE(pad_id,key));"
        + "INSERT INTO pad_state VALUES('p','bundle_gap/a','old',1),('p','bundle_gap/b','new',2),"
        + "('other','bundle_gap/a','other',1),('p','visibility','front',1);"
        + BundleFollow.CLEAR_GAPS.replaceFirst("[?]", "'p'").replace("?", "'bundle_gap/b'") + ";"
        + "SELECT group_concat(value) FROM pad_state;"
        + BundleFollow.CLEAR_GAPS.replaceFirst("[?]", "'p'").replace("?", "''") + ";"
        + "SELECT group_concat(value) FROM pad_state;";
    Process db = new ProcessBuilder("sqlite3", ":memory:", sql).start();
    assertEquals(0,db.waitFor());
    assertEquals("new,other,front\nother,front\n",new String(db.getInputStream().readAllBytes()));
  }

  @Test
  public void aTimeLimitIsTriedAgainAndACompileFailureIsNot() {
    var v = BundleFollow.verify(hash, body);
    var hold = new BundleFollow.Hold();
    var records = new BundleFollow.Records();
    assertEquals("timeout",records.failure(v,5,"init","topics:1258: module exceeded its execution time limit").kind());
    assertNull(records.failure(v,5,"load","topics:4: syntax error"));
    var bad = records.failure(v,5,"load","topics:4: syntax error");
    assertEquals("topics",bad.module());
    assertEquals("load",bad.stage());
    assertEquals(BundleFollow.Action.NONE, BundleFollow.decide(hash,5,A,"",v,hold,0,bad).action());
    assertEquals(BundleFollow.Action.LOAD, BundleFollow.decide(hash,6,A,"",v,hold,0,bad).action());
  }

  @Test
  public void aFailedWriteIsStillDueAndAnUnchangedRowIsComplete() {
    var records = new BundleFollow.Records();
    var v = BundleFollow.verify(hash, body);
    assertNull(records.failure(v, 5, "load", "topics:4: syntax error"));
    var bad = records.failure(v, 5, "load", "topics:4: syntax error");
    BundleFollow.Records.Store failed = (key, value) -> { throw new IllegalStateException("busy"); };
    records.accepted(v, 42);
    assertThrows(IllegalStateException.class, () -> records.report(failed));
    assertFalse(records.reported());
    records.report((key, value) -> {
      assertEquals("running_bundle", key);
      assertTrue(value.contains(hash));
      return false;
    });
    assertTrue(records.reported());
    assertThrows(IllegalStateException.class, () -> records.record(bad, failed));
    assertNull(records.written);
    records.record(bad, (key, value) -> false);
    assertEquals(bad, records.written);
  }

  @Test
  public void theDigestMatchesTheServiceManifest() {
    String hash = BundleFollow.digest(Map.of("a", "x&y<z>", "jevons", "return \"hi\"\n", "bundle_hash", "return \"no\""));
    assertEquals("720d8d2c914229086f7beb16f971284b3ac479df871c210f4e81271896eb950a", hash);
  }

  @Test
  public void theDeviceStatementDoesNotChangeAnIdenticalRow() throws Exception {
    String sql = "CREATE TABLE pad_state(pad_id,key,value,at,UNIQUE(pad_id,key));";
    for (int i : new int[]{1,2}) {
      sql += BundleFollow.REPLACE.replace("?, ?, ?, ?", "'p', 'gap', 'audio', " + i) + "; SELECT changes(),at FROM pad_state;";
    }
    Process db = new ProcessBuilder("sqlite3", ":memory:", sql).start();
    assertEquals(0,db.waitFor());
    assertEquals("1|1\n0|1\n",new String(db.getInputStream().readAllBytes()));
  }
}
