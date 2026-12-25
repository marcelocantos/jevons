// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.database.sqlite.SQLiteException;
import java.io.File;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The widget's only data source: the usage rows of the chat replica the app already syncs over
 * sqlpipe (files/jevons-replica/chat.db). It is opened read-only and for as long as one query
 * takes: the replica is WAL, so reading beside the app's own handle neither blocks nor is blocked.
 * The widget has no credential, network path or store of its own.
 */
final class UsageReplica {
  private UsageReplica() {}

  static File file(Context context) {
    return new File(new File(context.getFilesDir(), "jevons-replica"), "chat.db");
  }

  /**
   * The usage tables, or null when the replica has none yet (never paired or synced, or a
   * service from before the tables). Throws when the replica exists and cannot be read: the
   * caller retries.
   */
  static UsageView.Replica read(File chat) {
    if (!chat.isFile()) return null;
    SQLiteDatabase db = SQLiteDatabase.openDatabase(chat.getPath(), null,
        SQLiteDatabase.OPEN_READONLY | SQLiteDatabase.NO_LOCALIZED_COLLATORS);
    try {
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
    } catch (SQLiteException problem) {
      // A replica that has not adopted the usage tables yet is not a fault.
      if (problem.getMessage() != null && problem.getMessage().contains("no such table")) return null;
      throw problem;
    } finally {
      db.close();
    }
  }

  private static List<Map<String, Object>> rows(SQLiteDatabase db, String sql) {
    List<Map<String, Object>> out = new ArrayList<>();
    try (Cursor cursor = db.rawQuery(sql, null)) {
      while (cursor.moveToNext()) {
        Map<String, Object> row = new LinkedHashMap<>();
        for (int i = 0; i < cursor.getColumnCount(); i++) {
          switch (cursor.getType(i)) {
            case Cursor.FIELD_TYPE_INTEGER -> row.put(cursor.getColumnName(i), cursor.getLong(i));
            case Cursor.FIELD_TYPE_FLOAT -> row.put(cursor.getColumnName(i), cursor.getDouble(i));
            case Cursor.FIELD_TYPE_STRING -> row.put(cursor.getColumnName(i), cursor.getString(i));
            default -> {}
          }
        }
        out.add(row);
      }
    }
    return out;
  }
}
