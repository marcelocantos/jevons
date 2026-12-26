// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.File;
import java.io.IOException;
import java.util.List;
import java.util.Map;

/**
 * The widget's only data source: the service's usage rows in the pad's database, which the app
 * already syncs over sqlpipe. It is opened read-only and for as long as one query takes: the
 * database is WAL, so reading beside the app's own handles neither blocks nor is blocked. It is
 * opened with the app's own SQLite, never Android's: two libraries with one file open in one
 * process drop each other's locks, and this file holds the owner's drafts.
 * The widget has no credential, network path or store of its own.
 */
final class UsageReplica {
  private UsageReplica() {}

  /**
   * The usage tables, or null when the pad has none yet (never paired or synced, or a
   * service from before the tables). Throws when they are there and cannot be read: the
   * caller retries.
   */
  static UsageView.Replica read(File pad) {
    if (!pad.isFile()) return null;
    long db = 0;
    try {
      db = DeviceSync.openReader(pad.getPath());
      SqlReplica.scope(db, "chat");
      List<Map<String, Object>> source = rows(db,
          "SELECT revision, pending, problem FROM usage_limit_source WHERE pk = 1");
      if (source.isEmpty()) return null;
      Map<String, Object> s = source.get(0);
      var head = new UsageView.Source(UsageRows.text(s, "revision"), UsageRows.number(s, "pending") != 0,
          UsageRows.text(s, "problem"));
      // The history column is the charts' and large: the widget reads only the pace line.
      return new UsageView.Replica(head,
          rows(db, "SELECT provider, label, company, status, reason, stale, stale_reason, as_of, stale_after "
              + "FROM usage_limit_backend WHERE active = 1 ORDER BY ord"),
          rows(db, "SELECT provider, used_percent, band, resets_at, state, short_label, family, pace_line "
              + "FROM usage_limit WHERE active = 1 ORDER BY ord"));
    } catch (IOException problem) {
      // A pad that has not been given the usage tables yet is not a fault.
      if (problem.getMessage() != null && problem.getMessage().contains("no such table")) return null;
      throw new IllegalStateException(problem.getMessage(), problem);
    } finally {
      if (db != 0) SqlReplica.close(db);
    }
  }

  private static List<Map<String, Object>> rows(long db, String sql) throws IOException {
    return SqlReplica.queryHandle(db, sql, new Object[0]);
  }
}
