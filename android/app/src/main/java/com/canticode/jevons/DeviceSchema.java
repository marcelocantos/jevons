// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.IOException;
import java.util.*;
import java.util.regex.*;

/** The bundle's own tables in the device database (host.device_schema).
 * The bundle declares each table with one CREATE TABLE statement. A table
 * the database lacks is created; a column it lacks is added. Nothing is
 * dropped or changed, so an older bundle keeps working against a newer
 * database, and the service's replica adopts the result. A new NOT NULL
 * column needs a DEFAULT, as SQLite requires. */
final class DeviceSchema {
  private static final Pattern CREATE = Pattern.compile(
      "^\\s*CREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?([A-Za-z_][A-Za-z0-9_]*)\\s*\\(",
      Pattern.CASE_INSENSITIVE);
  /** Tables the host owns; a bundle may not declare them. */
  private static final Set<String> RESERVED = Set.of("pad_state", "pad_log", "served_bundle");

  private DeviceSchema() {}

  static String tables(List<String> statements) {
    StringBuilder names = new StringBuilder();
    for (String statement : statements) {
      Matcher match = CREATE.matcher(statement);
      if (match.find())
        names.append(',').append(match.group(1));
    }
    return names.toString();
  }

  /** declared with statements added, a table named again taking its new statement. The names of
   * these are what a module may read and write, so a later declaration only ever adds: when it
   * replaced them, a second module's two tables shut all the others (2026-12-19). */
  static List<String> merge(List<String> declared, List<String> statements) {
    Map<String, String> byTable = new LinkedHashMap<>();
    for (List<String> list : List.of(declared, statements))
      for (String statement : list) {
        Matcher match = CREATE.matcher(statement);
        byTable.put(match.find() ? match.group(1).toLowerCase(Locale.ROOT) : statement, statement);
      }
    return new ArrayList<>(byTable.values());
  }

  /** Applies statements to the database behind handle; true when it changed. */
  static boolean apply(long handle, List<String> statements) throws IOException {
    boolean changed = false;
    for (String statement : statements) {
      Matcher m = CREATE.matcher(statement);
      if (!m.find())
        throw new IOException("device_schema: expected CREATE TABLE, got: " + head(statement));
      String table = m.group(1);
      if (RESERVED.contains(table.toLowerCase(Locale.ROOT)) || table.startsWith("_") || table.startsWith("sqlite_"))
        throw new IOException("device_schema: " + table + " is not the bundle's to declare");
      Set<String> have = columns(handle, "main", table);
      if (have.isEmpty()) {
        SqlReplica.exec(handle, "CREATE TABLE " + table + " (" + statement.substring(m.end()), null);
        changed = true;
        continue;
      }
      // The declared shape, read by SQLite itself from a scratch copy.
      String scratch = "_declared_" + table;
      SqlReplica.exec(handle, "DROP TABLE IF EXISTS temp." + scratch, null);
      SqlReplica.exec(handle, "CREATE TEMP TABLE " + scratch + " (" + statement.substring(m.end()), null);
      try {
        for (Map<String, Object> col : SqlReplica.queryHandle(handle, "PRAGMA temp.table_info(" + scratch + ")", new Object[0])) {
          String name = String.valueOf(col.get("name"));
          if (have.contains(name.toLowerCase(Locale.ROOT)))
            continue;
          StringBuilder add = new StringBuilder("ALTER TABLE ").append(table).append(" ADD COLUMN ").append(name);
          Object type = col.get("type");
          if (type != null && !String.valueOf(type).isEmpty())
            add.append(' ').append(type);
          if (yes(col.get("notnull")))
            add.append(" NOT NULL");
          Object dflt = col.get("dflt_value");
          if (dflt != null)
            add.append(" DEFAULT ").append(dflt);
          SqlReplica.exec(handle, add.toString(), null);
          changed = true;
        }
      } finally {
        SqlReplica.exec(handle, "DROP TABLE IF EXISTS temp." + scratch, null);
      }
    }
    return changed;
  }

  private static Set<String> columns(long handle, String schema, String table) throws IOException {
    Set<String> names = new HashSet<>();
    for (Map<String, Object> col : SqlReplica.queryHandle(handle, "PRAGMA " + schema + ".table_info(" + table + ")", new Object[0]))
      names.add(String.valueOf(col.get("name")).toLowerCase(Locale.ROOT));
    return names;
  }

  private static boolean yes(Object v) {
    return v instanceof Number n && n.longValue() != 0;
  }

  private static String head(String s) {
    return s.length() > 60 ? s.substring(0, 60) + "…" : s;
  }
}
