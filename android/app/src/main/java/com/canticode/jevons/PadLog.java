// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.*;

/**
 * The device's own account of itself: the {@code pad_log} table in the device database, which
 * sqlpipe carries to the service with the pad's other rows. This is where a host log line and an
 * exit report are first written; there is no outbox before it (docs/sqlpipe-model.md, rule 1).
 * A log is a log: a line has no other identity than its place, except an exit, which is the
 * platform's own record and is named by it (process id and time of death), so writing it twice
 * writes it once.
 *
 * <p>Sources: {@code host} (HostLog's lines), {@code exit} (how an earlier process ended) and
 * {@code event} (a module's or the pad's events). The table stays bounded in three tiers, so a
 * storm of one kind never pushes out the evidence of another: at most {@link #KEEP_LINES} ordinary
 * rows, {@link #KEEP_FAULTS} error and fatal lines and {@link #KEEP_EXITS} exit reports, the newest
 * of each; pruning waits for {@link #SLACK} rows over that, so a write is not a scan. The whole
 * table is therefore never more than {@code KEEP_LINES + KEEP_FAULTS + KEEP_EXITS + SLACK} rows
 * (2,756), each at most {@link #MAX_LINE} bytes.
 */
final class PadLog {
  static final String HOST = "host", EXIT = "exit", EVENT = "event";
  static final String DDL = """
      CREATE TABLE IF NOT EXISTS pad_log (
        pk INTEGER PRIMARY KEY,
        at INTEGER NOT NULL,
        source TEXT NOT NULL,
        line TEXT NOT NULL
      );
      """;
  static final int KEEP_LINES = 2000, KEEP_FAULTS = 400, KEEP_EXITS = 100, SLACK = 256;
  static final int MAX_LINE = 64 * 1024;
  /** How many characters from the start of a host line say its level: {"t":<ms>,"level":"error". */
  private static final int LEVEL_CHARS = 48;
  /** A host line that is evidence of a fault: written by HostLog with its level near the front. */
  private static final String FAULT =
      "(source = 'host' AND (instr(substr(line, 1, " + LEVEL_CHARS + "), '\"level\":\"error\"') > 0"
          + " OR instr(substr(line, 1, " + LEVEL_CHARS + "), '\"level\":\"fatal\"') > 0))";

  private PadLog() {}

  /**
   * One row to write. {@code line} is its JSON, redacted already; {@code at} the time it is about
   * (a line's own time, an exit's time of death), not the time it reached the database. A row with
   * a {@code key} (JSON that appears in its line, such as {@code "id":"4321@1700000000000"})
   * is written only when no row of its source holds that key. {@code committed} runs after the
   * transaction that holds the row has committed, or when the row is found already written.
   */
  record Row(String source, String line, long at, String key, Runnable committed) {
    Row(String source, String line, long at) {
      this(source, line, at, null, null);
    }
  }

  /** A host line as HostLog writes it: {@code "level"} first, so the table can tell a fault by its front. */
  static String hostLine(long at, String level, String tag, String message, String fields) {
    StringBuilder body = new StringBuilder(message.length() + 96);
    body.append("{\"t\":").append(at)
        .append(",\"level\":").append(org.json.JSONObject.quote(level))
        .append(",\"tag\":").append(org.json.JSONObject.quote(tag))
        .append(",\"message\":").append(org.json.JSONObject.quote(message));
    if (fields != null)
      body.append(",\"fields\":").append(fields);
    return body.append('}').toString();
  }

  /**
   * Writes the rows in one transaction and prunes. Called on the one thread that owns the handle.
   * Returns the rows that were written (not those found already there).
   */
  static int append(long db, List<Row> rows) throws IOException {
    int written = 0;
    SqlReplica.exec(db, "BEGIN IMMEDIATE", null);
    try {
      for (Row row : rows) {
        if (row.key() != null && held(db, row.source(), row.key()))
          continue;
        String line = row.line();
        String source = row.source();
        if (line.getBytes(StandardCharsets.UTF_8).length > MAX_LINE) {
          line = hostLine(row.at(), HostLog.WARN, "pad_log", "oversized diagnostic omitted", null);
          source = HOST;
        }
        // Bytes, for true UTF-8 (JNI strings use modified UTF-8).
        SqlReplica.exec(db, "INSERT INTO pad_log (at,source,line) VALUES (?,?,CAST(? AS TEXT))",
            new Object[] {row.at(), source, line.getBytes(StandardCharsets.UTF_8)});
        written++;
      }
      prune(db);
      SqlReplica.exec(db, "COMMIT", null);
    } catch (IOException | RuntimeException e) {
      SqlReplica.exec(db, "ROLLBACK", null);
      throw e;
    }
    return written;
  }

  private static boolean held(long db, String source, String key) throws IOException {
    return !SqlReplica.queryHandle(db,
        "SELECT 1 AS found FROM pad_log WHERE source = ? AND instr(line, ?) > 0 LIMIT 1",
        new Object[] {source, key}).isEmpty();
  }

  /** The three tiers' bounds, once the table is over the sum of them by the slack. */
  static void prune(long db) throws IOException {
    List<Map<String, Object>> count = SqlReplica.queryHandle(db, "SELECT count(*) AS n FROM pad_log", new Object[0]);
    if ((long) n(count.get(0), "n", 0) <= KEEP_LINES + KEEP_FAULTS + KEEP_EXITS + SLACK)
      return;
    tier(db, "source = 'exit'", KEEP_EXITS);
    tier(db, FAULT, KEEP_FAULTS);
    tier(db, "source <> 'exit' AND NOT " + FAULT, KEEP_LINES);
  }

  private static void tier(long db, String member, int keep) throws IOException {
    SqlReplica.exec(db, "DELETE FROM pad_log WHERE " + member + " AND pk <= "
        + "(SELECT pk FROM pad_log WHERE " + member + " ORDER BY pk DESC LIMIT 1 OFFSET ?)",
        new Object[] {keep});
  }

  /** The host's lines after {@code after} (a row number), oldest first: what host.logs gives a module. */
  static List<Object> hostLines(long db, long after, int limit) throws IOException {
    List<Object> lines = new ArrayList<>();
    for (Map<String, Object> row : SqlReplica.queryHandle(db,
        "SELECT pk, line FROM pad_log WHERE source = 'host' AND pk > ? ORDER BY pk LIMIT ?",
        new Object[] {after, Math.max(1, Math.min(limit, 2000))}))
      try {
        Map<String, Object> line = new LinkedHashMap<>(obj(decode(str(row.get("line")))));
        line.put("seq", row.get("pk"));
        lines.add(line);
      } catch (Exception malformed) {
        // Left out.
      }
    return lines;
  }
}
