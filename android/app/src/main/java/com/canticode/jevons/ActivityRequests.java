// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import java.util.*;

/**
 * Activities started for a result, and runtime permission prompts, on behalf of the session.
 * It lives in the session, which outlives activity recreation, so a result that reaches the
 * next MainActivity still finds its request. MainActivity forwards both callbacks here.
 */
final class ActivityRequests {
  interface Result {
    void finished(int resultCode, Intent data);
  }
  interface Grants {
    void finished(Set<String> granted);
  }
  /** Activity request codes must fit in the low 16 bits. */
  static final int FIRST_CODE = 1, LAST_CODE = 0xffff;
  /** Why a request could not start: no MainActivity to show it from. */
  static final String NO_WINDOW = "no window to show it in";

  private final Context context;
  private final Map<Integer, Result> results = new HashMap<>();
  private final Map<Integer, Grants> grants = new HashMap<>();
  private int next = FIRST_CODE;
  Activity activity;

  ActivityRequests(Context context) {
    this.context = context;
  }
  private int code() {
    int code = next;
    next = next >= LAST_CODE ? FIRST_CODE : next + 1;
    return code;
  }
  /** Starts intent for a result. Returns null when started, else why it could not start. */
  String start(Intent intent, Result result) {
    if (activity == null)
      return NO_WINDOW;
    // Nothing is opened over an approval's screen (StepUp.showing).
    if (StepUp.showing())
      return StepUp.APPROVING;
    int code = code();
    results.put(code, result);
    try {
      activity.startActivityForResult(intent, code);
      return null;
    } catch (ActivityNotFoundException | SecurityException problem) {
      results.remove(code);
      return failure(problem);
    }
  }
  /**
   * What a start that threw means. Nothing on the device handles the intent: unavailable.
   * The system refused it (a permission, a URI grant): denied. Anything else is the
   * failure itself, never "this device has none".
   */
  static String failure(Exception problem) {
    if (problem instanceof ActivityNotFoundException)
      return "unavailable";
    if (problem instanceof SecurityException)
      return PadSession.DENIED;
    return problem.getMessage() == null ? problem.getClass().getSimpleName() : problem.getMessage();
  }
  /**
   * Asks for any of names not yet granted (the system prompt appears on first use only) and
   * reports which are granted. Without an activity it reports what is already granted.
   */
  void permissions(String[] names, Grants then) {
    Set<String> granted = new HashSet<>();
    List<String> missing = new ArrayList<>();
    for (String name : names) {
      if (context.checkSelfPermission(name) == PackageManager.PERMISSION_GRANTED)
        granted.add(name);
      else
        missing.add(name);
    }
    // The system's prompt would come over an approval's screen: not while one is up.
    if (missing.isEmpty() || activity == null || StepUp.showing()) {
      then.finished(granted);
      return;
    }
    int code = code();
    grants.put(code, then);
    activity.requestPermissions(names, code);
  }
  boolean granted(String name) {
    return context.checkSelfPermission(name) == PackageManager.PERMISSION_GRANTED;
  }
  void activityResult(int code, int resultCode, Intent data) {
    Result result = results.remove(code);
    if (result != null)
      result.finished(resultCode, data);
  }
  void permissionResult(int code, String[] names, int[] outcomes) {
    Grants then = grants.remove(code);
    if (then == null)
      return;
    Set<String> granted = new HashSet<>();
    // An interrupted prompt reports no outcomes: nothing new was granted.
    for (int i = 0; i < names.length && i < outcomes.length; i++)
      if (outcomes[i] == PackageManager.PERMISSION_GRANTED)
        granted.add(names[i]);
    for (String name : names)
      if (granted(name))
        granted.add(name);
    then.finished(granted);
  }
}
