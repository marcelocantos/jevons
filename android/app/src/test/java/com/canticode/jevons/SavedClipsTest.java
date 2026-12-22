// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.io.File;
import java.nio.file.Files;
import org.junit.Test;

public final class SavedClipsTest {
  @Test
  public void theOldStoreGoesWithEverythingInIt() throws Exception {
    File root = Files.createTempDirectory("saved-clips").toFile();
    File dir = new File(root, SavedClips.DIR);
    assertTrue(dir.mkdir());
    Files.write(new File(dir, "0123456789abcdef.wav").toPath(), new byte[] {1, 2});
    Files.write(new File(dir, "fedcba9876543210.wav").toPath(), new byte[] {3});
    Files.write(new File(dir, "aaaaaaaaaaaaaaaa.part").toPath(), new byte[] {4});
    File takes = new File(root, "voice-takes");
    assertTrue(takes.mkdir());
    Files.write(new File(takes, "hj-desk-near-01.pcm").toPath(), new byte[] {5});
    assertEquals(4, SavedClips.purge(root));
    assertFalse(takes.exists());
    assertFalse(dir.exists());
  }

  @Test
  public void aSecondStartFindsNothing() throws Exception {
    File root = Files.createTempDirectory("saved-clips").toFile();
    assertTrue(new File(root, "voice-takes").mkdir());
    assertEquals(0, SavedClips.purge(root));
    assertEquals(-1, SavedClips.purge(root));
  }

  @Test
  public void nothingElseIsTouched() throws Exception {
    File root = Files.createTempDirectory("saved-clips").toFile();
    File other = new File(root, "other.bin");
    Files.write(other.toPath(), new byte[] {1});
    assertEquals(-1, SavedClips.purge(root));
    assertTrue(other.exists());
  }
}
