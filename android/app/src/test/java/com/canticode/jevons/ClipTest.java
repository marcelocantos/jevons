// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import org.junit.Test;

public final class ClipTest {
  @Test
  public void decoderCanSeekReadAPartialTailAndClose() {
    AudioHost.Clip clip = new AudioHost.Clip(new byte[]{1, 2, 3, 4});
    byte[] buffer = new byte[5];
    assertEquals(4, clip.getSize());
    assertEquals(2, clip.readAt(2, buffer, 1, 4));
    assertArrayEquals(new byte[]{0, 3, 4, 0, 0}, buffer);
    assertEquals(1, clip.readAt(0, buffer, 0, 1));
    assertEquals(1, buffer[0]);
    assertEquals(0, clip.readAt(4, buffer, 0, 0));
    assertEquals(-1, clip.readAt(4, buffer, 0, 1));
    clip.close();
    assertEquals(0, clip.getSize());
    assertEquals(-1, clip.readAt(0, buffer, 0, 1));
  }
}
