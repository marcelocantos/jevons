// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;

final class Luau implements AutoCloseable {
  static {
    System.loadLibrary("jevons_pad");
  }
  interface Host {
    Object call(String name, Object[] args);
  }
  static final class Fn {
    final int ref;
    private Object audioPermit;
    Fn(int ref) {
      this.ref = ref;
    }
  }
  private long handle;
  private final Host host;
  // A timer or completion from a failed turn may still update the UI. It must
  // never reopen audio, even after a new gesture enables fresh requests.
  static final class AudioAccess {
    private Object permit = new Object();
    private Fn invoking;

    void invalidate() {
      permit = null;
    }
    void userGesture() {
      if (permit == null)
        permit = new Object();
    }
    boolean allowed() {
      return permit != null && (invoking == null || invoking.audioPermit == permit);
    }
    void remember(Object[] args) {
      for (Object arg : args)
        if (arg instanceof Fn fn)
          fn.audioPermit = allowed() ? permit : null;
    }
    Object invoke(Fn callback, java.util.function.Supplier<Object> work) {
      Fn previous = invoking;
      invoking = callback;
      try {
        return work.get();
      } finally {
        invoking = previous;
      }
    }
  }
  final AudioAccess audio = new AudioAccess();
  /** Where the time of each call in and out goes (UiTiming); null times nothing. */
  UiTiming timing;
  /**
   * How many calls into the VM are running on this thread's stack. A call made while one runs
   * (a host call answering into Luau) shares the outer call's time limit (vm.cpp), so
   * PadSession.Answer never runs a callback while this is above zero.
   */
  private int depth;
  /** Whether a call into the VM is running: a host call is being made from inside Luau. */
  boolean busy() {
    return depth > 0;
  }
  Luau(Host host, String[] functions) {
    this.host = host;
    handle = create(functions);
  }
  /**
   * How long a call may run by the clock alone, whatever its CPU (2.5 s by default, the pad's). Only
   * a test sets another, on a machine so busy that a healthy call is stretched past it.
   */
  void setClockCeiling(double seconds) {
    setClockCeiling(handle, seconds);
  }
  /**
   * Whether a call is limited by the clock ceiling alone, and not also by the 0.25 s of CPU one
   * frame may take. The session sets it for a new bundle's start-up calls and while the pad is
   * not on screen (PadSession.load, PadSession.lifecycle): vm.cpp, run, says why.
   */
  void setUnhurried(boolean on) {
    setUnhurried(handle, on);
  }
  private Object hostCall(String name, Object[] args) {
    audio.remember(args);
    UiTiming t = timing;
    if (t == null)
      return host.call(name, args);
    long start = t.now();
    try {
      return host.call(name, args);
    } finally {
      t.add("host." + name, (t.now() - start) / UiTiming.NANOS_PER_MS);
    }
  }
  void load(Map<String, Object> sources, String entry) {
    depth++;
    try {
      load(handle, sources, entry);
    } finally {
      depth--;
    }
  }
  Object call(String name, Object... args) {
    UiTiming t = timing;
    String stage = "luau." + name;
    long start = t == null ? 0 : t.begin(stage);
    depth++;
    try {
      return call(handle, name, args);
    } finally {
      depth--;
      if (t != null)
        t.end(stage, start);
    }
  }
  /** Whether the app table has a function named name (an optional handler is defined). */
  boolean defines(String name) {
    return handle != 0 && defines(handle, name);
  }
  Object invoke(Fn fn, Object... args) {
    UiTiming t = timing;
    long start = t == null ? 0 : t.begin("luau.callback");
    depth++;
    try {
      return audio.invoke(fn, () -> invoke(handle, fn.ref, args));
    } finally {
      depth--;
      if (t != null)
        t.end("luau.callback", start);
    }
  }
  void release(Fn fn) {
    if (handle != 0)
      release(handle, fn.ref);
  }
  private final List<Runnable> closing = new ArrayList<>();
  /** Runs once when this state closes: what the host holds for it is let go (StateHolds). */
  void onClose(Runnable action) {
    if (handle == 0)
      action.run();
    else
      closing.add(action);
  }
  @Override
  public void close() {
    if (handle != 0) {
      destroy(handle);
      handle = 0;
      List<Runnable> actions = new ArrayList<>(closing);
      closing.clear();
      for (Runnable action : actions)
        action.run();
    }
  }
  private native long create(String[] names);
  private native void load(long handle, Map<String, Object> sources, String entry);
  private native Object call(long handle, String name, Object[] args);
  private native boolean defines(long handle, String name);
  private native Object invoke(long handle, int ref, Object[] args);
  private native void release(long handle, int ref);
  private native void setClockCeiling(long handle, double seconds);
  private native void setUnhurried(long handle, boolean on);
  private native void destroy(long handle);
}
