// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.Test;

/**
 * Hostile applets on the pad's own VM (vm.cpp, built for this Mac by make -C android host-vm):
 * internal/webpad/luau/applet_vm_cases.luau, the cases the test VM and iOS run too. Each case
 * answers "ok"; a module's own pcall loop fails with its limit instead of holding the thread.
 */
public class AppletVmTest {
  private static Luau cases() throws Exception {
    Path file = java.nio.file.Paths.get("../../internal/webpad/luau/applet_vm_cases.luau");
    String source = new String(Files.readAllBytes(file), StandardCharsets.UTF_8);
    Luau vm = new Luau((name, args) -> null, new String[0]);
    vm.setClockCeiling(LOADED_CEILING_SECONDS);
    vm.load(Map.of("cases", source), "cases");
    return vm;
  }

  @Test(timeout = 20000)
  public void everyHostileAppletIsStoppedAndTheHostGoesOn() throws Exception {
    try (Luau vm = cases()) {
      List<?> names = (List<?>) vm.call("list");
      assertTrue("the cases are listed", names.size() >= 9);
      for (Object name : names) assertEquals("case " + name, "ok", vm.call((String) name));
    }
  }

  @Test(timeout = 10000)
  public void aModulesPcallLoopIsStoppedByItsLimit() throws Exception {
    try (Luau vm = cases()) {
      IllegalStateException e = assertThrows(IllegalStateException.class, () -> vm.call("host_loop"));
      assertTrue(e.getMessage(), e.getMessage().contains("time limit"));
    }
  }

  /**
   * A call that waits is not a call that runs away. A host function that blocks longer than both
   * limits uses the clock and almost no CPU, as a thread does that the system has not scheduled
   * (a busy device, a collector pause): it must not cost the module or the applet its limit. The
   * runaway cases above are the other half: the same limits stop a loop that spends the CPU.
   */
  @Test(timeout = 20000)
  public void aCallThatOnlyWaitsIsNotStopped() throws Exception {
    String source =
        "local function work() local n = 0 for i = 1, 1000 do n += i end return n end\n"
            + "local env = { stall = function() host.stall() end }\n"
            + "return {\n"
            + "  module_waits = function() host.stall() return work() == 500500 and 'ok' or 'wrong' end,\n"
            + "  applet_waits = function()\n"
            + "    local chunk = loadapplet('stall() local n = 0 for i = 1, 1000 do n += i end return n', 'stalls', env)\n"
            + "    local ok, n = appletcall(chunk)\n"
            + "    if not ok then return 'a waiting applet was stopped: ' .. tostring(n) end\n"
            + "    return n == 500500 and 'ok' or 'wrong'\n"
            + "  end,\n"
            + "}\n";
    try (Luau vm =
        new Luau(
            (name, args) -> {
              try {
                Thread.sleep(600); // past the applet's 100 ms and the call's 250 ms
              } catch (InterruptedException e) {
                throw new IllegalStateException(e);
              }
              return null;
            },
            new String[] {"stall"})) {
      vm.setClockCeiling(LOADED_CEILING_SECONDS);
      vm.load(Map.of("cases", source), "cases");
      assertEquals("ok", vm.call("module_waits"));
      assertEquals("ok", vm.call("applet_waits"));
    }
  }

  /**
   * A frame's limit is for a pad someone is looking at. A new bundle's start-up calls, and the
   * calls of a pad that is not on screen, are unhurried (PadSession.load, PadSession.lifecycle):
   * they run past 250 ms of CPU, as the Fold's first view of a fresh VM did on its slow cores
   * (2026-12-25), and are still stopped by the clock ceiling. Turned off, the frame's limit is
   * back. Without the unhurried flag in vm.cpp's run the second call fails.
   */
  @Test(timeout = 60000)
  public void anUnhurriedCallRunsPastAFramesLimitAndStillStopsAtTheCeiling() throws Exception {
    String source =
        "return { burn = function(ms)\n"
            + "  local from = host.cpu()\n"
            + "  while host.cpu() - from < ms do for _ = 1, 20000 do end end\n"
            + "  return 'ok'\n"
            + "end }\n";
    try (Luau vm = new Luau((name, args) -> (double) cpuMillis(Thread.currentThread()), new String[] {"cpu"})) {
      vm.setClockCeiling(LOADED_CEILING_SECONDS);
      vm.load(Map.of("cases", source), "cases");
      IllegalStateException hurried = assertThrows(IllegalStateException.class, () -> vm.call("burn", 600.0));
      assertTrue(hurried.getMessage(), hurried.getMessage().contains("time limit"));
      vm.setUnhurried(true);
      assertEquals("ok", vm.call("burn", 600.0));
      vm.setClockCeiling(0.3);
      IllegalStateException ceiling = assertThrows(IllegalStateException.class, () -> vm.call("burn", 60000.0));
      assertTrue(ceiling.getMessage(), ceiling.getMessage().contains("time limit"));
      vm.setClockCeiling(LOADED_CEILING_SECONDS);
      vm.setUnhurried(false);
      assertThrows(IllegalStateException.class, () -> vm.call("burn", 600.0));
    }
  }

  // The JVM's thread CPU times (java.lang.management), reached by reflection: the tests compile
  // against Android's API, which has no such package, and run on this Mac's JVM, which does.
  private static final Object THREADS;
  private static final Method THREAD_CPU;

  static {
    try {
      THREADS = Class.forName("java.lang.management.ManagementFactory").getMethod("getThreadMXBean").invoke(null);
      THREAD_CPU = Class.forName("java.lang.management.ThreadMXBean").getMethod("getThreadCpuTime", long.class);
    } catch (ReflectiveOperationException e) {
      throw new ExceptionInInitializerError(e);
    }
  }

  /** The CPU a thread has used, in milliseconds. */
  private static long cpuMillis(Thread t) {
    try {
      return (Long) THREAD_CPU.invoke(THREADS, t.getId()) / 1_000_000;
    } catch (ReflectiveOperationException e) {
      throw new IllegalStateException(e);
    }
  }

  /** The CPU the calling thread has used: the thread that runs the VM. */
  private static long cpuMillis() {
    return cpuMillis(Thread.currentThread());
  }

  private static final long CEILING_MILLIS = 2500; // ClockCeiling in vm.cpp
  /**
   * The cases that are not about the ceiling set this one: on a machine at load 170 or more a
   * healthy call, and each runaway in turn, is stretched past 2.5 s of the clock (cv 8369).
   */
  private static final double LOADED_CEILING_SECONDS = 60;
  // A call that waited and then spins is stopped by its CPU, 250 ms of it (100 for an applet):
  // one left to the ceiling would have spun for most of 2 s more.
  private static final long SPIN_STOP_MILLIS = 1000;

  private static final String WAITERS =
      "local function work() local n = 0 for i = 1, 1000 do n += i end return n end\n"
          + "local env = { stall = function() host.stall() end, nap = function() host.nap() end }\n"
          + "return {\n"
          + "  module_waits = function() host.stall() return work() == 500500 and 'ok' or 'wrong' end,\n"
          + "  applet_waits = function()\n"
          + "    local chunk = loadapplet('stall() local n = 0 for i = 1, 1000 do n += i end return n', 'stalls', env)\n"
          + "    local ok, n = appletcall(chunk)\n"
          + "    if not ok then return 'a waiting applet was stopped: ' .. tostring(n) end\n"
          + "    return n == 500500 and 'ok' or 'wrong'\n"
          + "  end,\n"
          + "  module_waits_then_spins = function() host.stall() while true do end end,\n"
          + "  applet_waits_then_spins = function()\n"
          + "    local chunk = loadapplet('stall() while true do end', 'spins', env)\n"
          + "    local ok, why = appletcall(chunk)\n"
          + "    return tostring(ok) .. ': ' .. tostring(why)\n"
          + "  end,\n"
          + "  module_naps = function() for _ = 1, 400 do host.nap() end return 'ran to its end' end,\n"
          + "  applet_naps = function()\n"
          + "    local chunk = loadapplet('for _ = 1, 400 do nap() end return 1', 'naps', env)\n"
          + "    local ok, why = appletcall(chunk)\n"
          + "    return tostring(ok) .. ': ' .. tostring(why)\n"
          + "  end,\n"
          + "}\n";

  private static void sleep(long millis) {
    try {
      Thread.sleep(millis);
    } catch (InterruptedException e) {
      throw new IllegalStateException(e);
    }
  }

  /**
   * The limits count the CPU of the thread that runs the VM, not the process's: while the call
   * waits, another thread of the process burns more CPU than the limit allows, and the call is
   * still not stopped. The burner's own CPU is measured, so a burner that never got to run cannot
   * make this pass for nothing.
   */
  @Test(timeout = 30000)
  public void anotherThreadsCpuIsNotTheCalls() throws Exception {
    AtomicBoolean stop = new AtomicBoolean();
    long[] burnt = new long[1];
    Thread burner =
        new Thread(
            () -> {
              while (!stop.get()) {
                for (int i = 0; i < 100_000; i++) ;
              }
            });
    burner.setDaemon(true);
    burner.start();
    try (Luau vm =
        new Luau(
            (name, args) -> {
              long from = cpuMillis(burner);
              long began = System.nanoTime();
              // Until the burner has used 400 ms of its own CPU (more than either limit), however starved it is.
              while ((cpuMillis(burner) - from < 400
                      || System.nanoTime() - began < 400_000_000L)
                  && System.nanoTime() - began < 60_000_000_000L) sleep(10);
              burnt[0] = cpuMillis(burner) - from;
              return null;
            },
            new String[] {"stall", "nap"})) {
      vm.setClockCeiling(LOADED_CEILING_SECONDS);
      vm.load(Map.of("cases", WAITERS), "cases");
      assertEquals("ok", vm.call("module_waits"));
      assertTrue("the other thread burnt " + burnt[0] + " ms of CPU during the wait", burnt[0] >= 400);
      burnt[0] = 0;
      assertEquals("ok", vm.call("applet_waits"));
      assertTrue("the other thread burnt " + burnt[0] + " ms of CPU during the wait", burnt[0] >= 400);
    } finally {
      stop.set(true);
    }
  }

  /**
   * A wait does not excuse what comes after it: a call that waited past its clock limit and then
   * spins is stopped by the CPU it spends, as one that never waited is, and not left to run until
   * the ceiling.
   */
  @Test(timeout = 30000)
  public void aCallThatWaitedPastItsLimitAndThenSpinsIsStopped() throws Exception {
    try (Luau vm = new Luau((name, args) -> { sleep(400); return null; }, new String[] {"stall", "nap"})) {
      vm.setClockCeiling(LOADED_CEILING_SECONDS);
      vm.load(Map.of("cases", WAITERS), "cases");
      long from = cpuMillis();
      IllegalStateException e =
          assertThrows(IllegalStateException.class, () -> vm.call("module_waits_then_spins"));
      long spent = cpuMillis() - from;
      assertTrue(e.getMessage(), e.getMessage().contains("time limit"));
      assertTrue("the module was left to the ceiling: " + spent + " ms of CPU", spent < SPIN_STOP_MILLIS);
      from = cpuMillis();
      String applet = (String) vm.call("applet_waits_then_spins");
      spent = cpuMillis() - from;
      assertTrue(applet, applet.startsWith("false: ") && applet.contains("time limit"));
      assertTrue("the applet was left to the ceiling: " + spent + " ms of CPU", spent < SPIN_STOP_MILLIS);
    }
  }

  /**
   * A call that mostly waits spends almost no CPU, so the limits never count it out; the clock
   * ceiling stops it, before the system's own limit (Android's is 5 s). Its host function naps 20
   * ms, 400 times (8 s): it must not come to the end. The floor of this test is the ceiling: it
   * waits 2.5 s twice by design.
   */
  @Test(timeout = 30000)
  public void aCallThatMostlyWaitsIsStoppedByTheClockCeiling() throws Exception {
    AtomicInteger naps = new AtomicInteger();
    try (Luau vm =
        new Luau(
            (name, args) -> {
              if (name.equals("nap")) naps.incrementAndGet();
              sleep(name.equals("nap") ? 20 : 400);
              return null;
            },
            new String[] {"stall", "nap"})) {
      vm.load(Map.of("cases", WAITERS), "cases");
      long began = System.nanoTime();
      IllegalStateException e = assertThrows(IllegalStateException.class, () -> vm.call("module_naps"));
      long took = (System.nanoTime() - began) / 1_000_000;
      assertTrue(e.getMessage(), e.getMessage().contains("time limit"));
      assertTrue("a call that waited ran to its end: " + naps + " naps", naps.get() < 400);
      assertTrue("stopped after " + took + " ms, before the ceiling", took >= CEILING_MILLIS - 100);
      naps.set(0);
      try {
        String applet = (String) vm.call("applet_naps");
        assertTrue(applet, applet.startsWith("false: ") && applet.contains("time limit"));
      } catch (IllegalStateException late) {
        // A stall past the applet's reserve before the ceiling stopped the applet: the module's went too.
        assertTrue(late.getMessage(), late.getMessage().contains("time limit"));
      }
      assertTrue("an applet that waited ran to its end: " + naps + " naps", naps.get() < 400);
    }
  }

  /** A timer's delay the host can hold: NaN, negative, infinite and huge never run at once. */
  @Test
  public void timerDelaysAreHeld() {
    assertEquals(0, Values.delayMillis(Double.NaN));
    assertEquals(0, Values.delayMillis(-5));
    assertEquals(1500, Values.delayMillis(1.5));
    long week = 7L * 86400 * 1000;
    assertEquals(week, Values.delayMillis(Double.POSITIVE_INFINITY));
    assertEquals(week, Values.delayMillis(1e308));
  }
}
