// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;
import static org.junit.Assume.*;

import java.io.IOException;
import java.nio.file.*;
import org.junit.Test;

/**
 * This JVM is in the test sandbox the build was started in (scripts/sandbox.py). Gradle can hand a
 * build to a daemon that was started outside, and the tests would then run outside with it; the
 * daemon is given the build's environment, so the canary's name reaches it and the write shows it.
 */
public class SandboxTest {
  @Test public void theTestsRunInTheSandboxTheBuildWasStartedIn() throws Exception {
    String canary = System.getenv("JEVONS_SANDBOX_CANARY");
    assumeTrue("Gradle was not started by scripts/sandbox.py", canary != null && Files.isDirectory(Paths.get(canary)));
    Path probe = Paths.get(canary, "probe-jvm-" + System.nanoTime());
    try {
      Files.createFile(probe);
    } catch (FileSystemException refused) {
      assertTrue("refused, but not by the sandbox: " + refused, String.valueOf(refused.getMessage()).contains("Operation not permitted"));
      return;
    }
    Files.delete(probe);
    fail("the test JVM could write the sandbox's canary: Gradle ran the tests in a daemon started outside");
  }
}
