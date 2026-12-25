// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;

/**
 * Whether the owner has already been asked for a permission: Android answers "denied" both
 * before the first prompt and after "don't ask again", and this is what tells them apart.
 *
 * <p>It is a fact of the device, a {@code pad_state} row under {@code permission_asked/<name>},
 * not a preference: nothing is kept on the device outside its database and the credential
 * stores. Earlier builds kept it in the preferences file; that value is taken up into the row
 * the first time it is asked about, and then deleted.
 */
final class AskedFlags {
  static final String PREFIX = "permission_asked/";

  private final PadSession session;
  /** Marked this run, so a read straight after the mark does not wait for its write. */
  private final Set<String> now = ConcurrentHashMap.newKeySet();

  AskedFlags(PadSession session) {
    this.session = session;
  }

  /** oldPref is the preferences key an earlier build used for the same question. */
  boolean asked(String name, String oldPref) {
    if (now.contains(name))
      return true;
    if (session.preferences.contains(oldPref)) {
      boolean was = session.preferences.getBoolean(oldPref, false);
      if (was)
        mark(name);
      session.preferences.edit().remove(oldPref).apply();
      if (was)
        return true;
    }
    try {
      List<Map<String, Object>> rows = session.device.query(
          "SELECT 1 AS asked FROM pad_state WHERE pad_id = ? AND key = ?",
          new Object[] {session.padID, PREFIX + name}, "r,pad_state");
      if (!rows.isEmpty())
        now.add(name);
      return !rows.isEmpty();
    } catch (RuntimeException unreadable) {
      return false;
    }
  }

  void mark(String name) {
    now.add(name);
    session.device.state(PREFIX + name, true);
  }
}
