// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

/** A Soniox stream's messages, added up, are the words a near-miss was heard as. */
public class ClipHearTest {
  @Test
  public void theWordsAreWhatWasMadeFinal() {
    assertEquals("Hey Jevons", ClipHear.readAll(
        "{\"tokens\":[{\"text\":\"Hey \",\"is_final\":true},{\"text\":\"Jev\",\"is_final\":false}]}",
        "{\"tokens\":[{\"text\":\"Jevons\",\"is_final\":true},{\"text\":\"<fin>\",\"is_final\":true},{\"text\":\"<end>\",\"is_final\":true}],\"finished\":true}"));
  }

  @Test
  public void aStartMessageThatNamesWordsIsNotUsed() {
    assertTrue(ClipHear.namesNothing("{\"model\":\"stt-rt-v6\",\"audio_format\":\"pcm_s16le\"}"));
    assertFalse(ClipHear.namesNothing("{\"model\":\"stt-rt-v6\",\"context\":{\"terms\":[\"Jevons\"]}}"));
    assertFalse(ClipHear.namesNothing("not json"));
  }

  @Test
  public void aRefusalIsNoWords() {
    assertEquals("", ClipHear.readAll("{\"error_code\":401,\"error_type\":\"invalid_api_key\"}"));
  }
}
