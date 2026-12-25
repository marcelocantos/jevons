// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.*;

/**
 * The file journal earlier builds kept host log lines in until the daemon had them
 * ({@code filesDir/jevons-log}: numbered segment files and a state file whose second line is the
 * number shipped). Nothing writes it any more. A device that still has one moves what the daemon
 * had not taken into {@code pad_log} once, and the folder is deleted when that has been committed
 * (or at once when there is nothing to move). Bounded: the newest {@link #MAX_LINES} lines, from at
 * most {@link #MAX_BYTES} of files read.
 */
final class LegacyJournal {
  static final String FOLDER = "jevons-log";
  static final int MAX_LINES = 2000;
  static final long MAX_BYTES = 4L << 20;
  private static final String SUFFIX = ".log", STATE = "state.json", PREFIX = "{\"seq\":";

  private LegacyJournal() {}

  /** Hands the journal's unshipped lines to HostLog, oldest first, then deletes the folder. */
  static void migrate(File dir) {
    if (!dir.isDirectory())
      return;
    List<PadLog.Row> rows = unshipped(dir);
    if (rows.isEmpty()) {
      delete(dir);
      return;
    }
    PadLog.Row last = rows.remove(rows.size() - 1);
    for (PadLog.Row row : rows)
      HostLog.submit(row);
    HostLog.submit(new PadLog.Row(last.source(), last.line(), last.at(), null, () -> delete(dir)));
  }

  /** The lines after the shipped number as rows, oldest first. */
  static List<PadLog.Row> unshipped(File dir) {
    long shipped = shipped(dir);
    File[] files = dir.listFiles((d, name) -> name.endsWith(SUFFIX));
    if (files == null)
      return new ArrayList<>();
    Arrays.sort(files, Comparator.comparing(File::getName));
    ArrayDeque<PadLog.Row> newestFirst = new ArrayDeque<>();
    long bytes = 0;
    for (int i = files.length - 1; i >= 0 && newestFirst.size() < MAX_LINES && bytes < MAX_BYTES; i--) {
      String text;
      try {
        text = new String(Files.readAllBytes(files[i].toPath()), StandardCharsets.UTF_8);
      } catch (IOException unreadable) {
        continue;
      }
      bytes += text.length();
      List<PadLog.Row> segment = new ArrayList<>();
      for (String line : text.split("\n"))
        if (seq(line) > shipped) {
          PadLog.Row row = row(line);
          if (row != null)
            segment.add(row);
        }
      for (int j = segment.size() - 1; j >= 0 && newestFirst.size() < MAX_LINES; j--)
        newestFirst.addFirst(segment.get(j));
    }
    return new ArrayList<>(newestFirst);
  }

  /** A journal line as a pad_log row, in the form HostLog writes now (no sequence number). */
  private static PadLog.Row row(String line) {
    try {
      Map<String, Object> m = obj(decode(line));
      long at = (long) n(m, "t", System.currentTimeMillis());
      Object fields = m.get("fields");
      return new PadLog.Row(PadLog.HOST, PadLog.hostLine(at, s(m, "level").isEmpty() ? HostLog.INFO : s(m, "level"),
          s(m, "tag"), s(m, "message"), fields == null ? null : json(fields)), at);
    } catch (Exception malformed) {
      return null;
    }
  }

  private static long seq(String line) {
    if (!line.startsWith(PREFIX))
      return 0;
    int end = line.indexOf(',', PREFIX.length());
    if (end < 0)
      return 0;
    try {
      return Long.parseLong(line.substring(PREFIX.length(), end));
    } catch (NumberFormatException malformed) {
      return 0;
    }
  }

  /** The state file is four lines: journal id, shipped, dropped, dropped-before. */
  private static long shipped(File dir) {
    try {
      String[] parts = new String(Files.readAllBytes(new File(dir, STATE).toPath()), StandardCharsets.UTF_8)
          .trim().split("\n");
      return parts.length >= 2 ? Long.parseLong(parts[1]) : 0;
    } catch (IOException | NumberFormatException absent) {
      return 0;
    }
  }

  static void delete(File dir) {
    File[] files = dir.listFiles();
    if (files != null)
      for (File f : files)
        f.delete();
    dir.delete();
  }
}
