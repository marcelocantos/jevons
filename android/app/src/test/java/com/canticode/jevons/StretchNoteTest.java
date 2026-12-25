// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.util.Map;
import org.junit.Test;

/** The account of a stretch of speech (StretchNote): every reading, how loud, and how it ended. */
public class StretchNoteTest {
  @Test
  public void everythingTheRecogniserWroteIsInIt() {
    StretchNote n = new StretchNote(1_800_000_000_000L, 1000);
    n.mic("a lab file");
    n.sound(300, 100);
    n.sound(400, 120);
    n.partial("Hey", 1200);
    n.partial("Hey", 1300);
    n.partial("Hey Kevin\nHey Jevon", 1500);
    n.over("quiet", 2300);
    n.over("at its longest", 2400);
    n.written("Hey Kevin\nHey Jevon\nHay given");
    Map<String, Object> m = n.account("Hey Kevin\nHey Jevon\nHay given", 2500);
    assertEquals(1_800_000_000_000.0, m.get("at"));
    assertEquals(1300.0, m.get("ms"));
    assertEquals(200.0, m.get("answer_ms"));
    assertEquals("quiet", m.get("ended"));
    assertEquals("200 Hey\n500 Hey Kevin|Hey Jevon", m.get("partials"));
    assertEquals("Hey Kevin\nHey Jevon\nHay given", m.get("written"));
    assertEquals(354.0, m.get("level"));
    assertEquals(400.0, m.get("peak"));
    assertEquals(100.0, m.get("room"));
    assertEquals(120.0, m.get("room_after"));
  }

  @Test
  public void nothingWrittenSaysWhyAndLongTalkIsBounded() {
    StretchNote n = new StretchNote(0, 0);
    n.trouble("the recogniser did not answer");
    n.trouble("recogniser error 5");
    for (int i = 0; i < 2000; i++)
      n.partial("word " + i, i);
    Map<String, Object> m = n.account(null, 10);
    assertEquals("the recogniser did not answer", m.get("trouble"));
    assertEquals("", m.get("readings"));
    assertTrue(((String) m.get("partials")).length() < StretchNote.MOST_PARTIALS);
  }
}
