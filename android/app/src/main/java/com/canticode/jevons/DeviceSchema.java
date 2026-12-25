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

  /** Applies statements to the database behind handle; true when it changed. What a table's
   * expressions may call is checked before anything is written (PadSchema.h); a refused
   * declaration changes nothing. */
  static boolean apply(long handle, List<String> statements) throws IOException {
    String[] tables = new String[statements.size()];
    for (int i = 0; i < tables.length; i++) {
      String statement = statements.get(i);
      Matcher m = CREATE.matcher(statement);
      if (!m.find())
        throw new IOException("device_schema: expected CREATE TABLE, got: " + head(statement));
      String table = m.group(1);
      String lower = table.toLowerCase(Locale.ROOT);
      if (RESERVED.contains(lower) || lower.startsWith("_") || lower.startsWith("sqlite_"))
        throw new IOException("device_schema: " + table + " is not the bundle's to declare");
      tables[i] = table;
    }
    return DeviceSync.declare(handle, tables, statements.toArray(new String[0]));
  }

  private static String head(String s) {
    return s.length() > 60 ? s.substring(0, 60) + "…" : s;
  }
}
