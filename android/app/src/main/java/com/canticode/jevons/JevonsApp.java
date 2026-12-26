// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Application;

/** Runs once per process, before any activity or service: the one place a start is recorded. */
public final class JevonsApp extends Application {
  // One owner of the device database. An activity adopts the background
  // session, including any in-flight replica exchanges, when it opens.
  private PadSession session;

  // The install result and MY_PACKAGE_REPLACED can arrive in either
  // order. Do not create a session ahead of location recovery.
  private long handsFreeUntil;

  void resumeHandsFree(long until) {
    handsFreeUntil = until;
    if (session != null) deliverHandsFree(session);
  }

  void deliverHandsFree(PadSession pad) {
    if (handsFreeUntil == 0 || pad.closed || pad.vm == null || !PadSession.ACTIVE.equals(pad.lifecycle))
      return;
    long until = handsFreeUntil;
    handsFreeUntil = 0;
    if (android.os.SystemClock.elapsedRealtime() < until && pad.vm.defines("on_hands_free_update"))
      pad.emit("on_hands_free_update");
  }

  /** The session, if there is one; never makes one. */
  PadSession current() {
    return session == null || session.closed ? null : session;
  }

  PadSession acquire() {
    if (session == null || session.closed) {
      session = new PadSession(this);
      // Only the replacement broadcast may consume this credential.
      session.liveLocation.discardMissedHandoff();
    }
    return session;
  }

  /**
   * Syncs the chat replica once, in a session of its own if there is none, and calls [settled]
   * when it has settled (at once when there is nothing to sync: unpaired, or no replica). The
   * closed-app wake (SyncWake) and the usage widget's job both come in here. Main thread.
   */
  void syncOnce(Runnable settled) {
    PadSession pad = acquire();
    if (pad.closed || pad.chatReplica == null || !pad.secrets.has("pad-token")) {
      settled.run();
      return;
    }
    pad.chatReplica.whenSettled(settled);
    if (pad.vm == null) pad.recoverReplica();
    // A held read may be on a connection the radio dropped while asleep: start a fresh one.
    else pad.chatReplica.reconnect();
  }

  /**
   * As {@link #syncOnce}, but only when no session is keeping the replica current: a running
   * one syncs itself, and a periodic caller should not disturb its held read. Main thread.
   */
  void syncIfUnattended(Runnable settled) {
    if (current() != null) settled.run();
    else syncOnce(settled);
  }

  void recover(boolean replaced) {
    if (session == null || session.closed) {
      PadSession fresh = session = new PadSession(this);
      if (!replaced)
        fresh.liveLocation.discardMissedHandoff();
      if (replaced) {
        fresh.apk.replaced();
        fresh.liveLocation.resumeHandoff();
      }
      fresh.recover();
    } else if (replaced) {
      // The window beat MY_PACKAGE_REPLACED. Never overwrite a share
      // the user may already have started in this session.
      session.liveLocation.discardMissedHandoff();
    }
  }

  // Not called when the activity goes away: the session stays so sync and alerts continue,
  // and the next launch adopts it. PadSession.backgroundAudioEnded is the remaining caller,
  // when a conversation outlives the window and then ends.
  void release(PadSession ended) {
    if (session == ended)
      session = null;
    ended.close();
  }

  @Override
  public void onCreate() {
    super.onCreate();
    // First, so everything after it is on the record, a crash at launch included.
    HostLog.start(this);
    ExitReporter.start(this);
    PadCallService.clearStale(this);
  }
}
