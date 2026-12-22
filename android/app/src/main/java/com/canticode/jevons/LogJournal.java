// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.*;

/**
 * The app's log, kept on the device until the daemon has it. Every line is written to a
 * file before the call that logged it returns, so the lines just before a crash are still there on
 * the next launch. Lines carry a sequence number that is never reused within a journal; the daemon
 * says which number it has taken up to, and only then does the journal count them as sent.
 *
 * <p>The journal is a folder of segment files, each named by the sequence number of its first
 * line. When the folder passes its size limit the oldest segment goes. Sent lines are the oldest,
 * so they go first; a segment holding unsent lines goes only when nothing older is left, and the
 * number of lines lost that way is kept and reported with the next batch.
 *
 * <p>Plain Java, so the rules are tested off the device.
 */
final class LogJournal {
  static final long SEGMENT_BYTES = 1L << 20, MAX_BYTES = 32L << 20;
  private static final String SUFFIX = ".log", STATE = "state.json", PREFIX = "{\"seq\":";
  private final File dir;
  private final long segmentBytes, maxBytes;
  /** First sequence numbers of the segments on disk, oldest first. */
  private final TreeSet<Long> segments = new TreeSet<>();
  private FileOutputStream out;
  private long outBytes, next = 1, shipped, dropped, droppedBefore;
  private String id = "";

  LogJournal(File dir) {
    this(dir, SEGMENT_BYTES, MAX_BYTES);
  }
  LogJournal(File dir, long segmentBytes, long maxBytes) {
    this.dir = dir;
    this.segmentBytes = segmentBytes;
    this.maxBytes = maxBytes;
    dir.mkdirs();
    readState();
    File[] files = dir.listFiles();
    if (files != null)
      for (File f : files)
        if (f.getName().endsWith(SUFFIX))
          try {
            segments.add(Long.parseLong(f.getName().substring(0, f.getName().length() - SUFFIX.length())));
          } catch (NumberFormatException notOurs) {
            // Left alone.
          }
    next = shipped + 1;
    if (!segments.isEmpty()) {
      long newest = segments.last();
      next = Math.max(next, newest);
      for (String line : lines(newest))
        next = Math.max(next, seq(line) + 1);
      // A line cut short by a crash has no newline: the next line must not join it.
      File last = file(newest);
      try (RandomAccessFile raf = new RandomAccessFile(last, "rw")) {
        if (raf.length() > 0) {
          raf.seek(raf.length() - 1);
          if (raf.read() != '\n') {
            raf.seek(raf.length());
            raf.write('\n');
          }
        }
      } catch (IOException unreadable) {
        // The next append starts a new segment instead.
        segments.add(next);
      }
    }
    if (id.isEmpty()) {
      id = UUID.randomUUID().toString();
      writeState();
    }
  }

  /** Names this journal: a reinstalled app has another, whose numbers begin again. */
  synchronized String id() {
    return id;
  }
  synchronized long shipped() {
    return shipped;
  }
  /** The number of the last line written, 0 when none has been. */
  synchronized long last() {
    return next - 1;
  }
  synchronized long dropped() {
    return dropped;
  }
  synchronized long droppedBefore() {
    return droppedBefore;
  }
  synchronized boolean pending() {
    return next - 1 > shipped;
  }

  /**
   * Appends one line. body is a JSON object's members without the braces ("t":1,"level":...);
   * the line written is {"seq":N,body}. sync also forces it to storage, for the last line
   * before the process dies. Returns the line's number, or 0 when it could not be written.
   */
  synchronized long append(String body, boolean sync) {
    try {
      if (out == null || outBytes >= segmentBytes)
        rotate();
      long seq = next;
      byte[] line = (PREFIX + seq + "," + body + "}\n").getBytes(StandardCharsets.UTF_8);
      out.write(line);
      if (sync)
        out.getFD().sync();
      outBytes += line.length;
      next = seq + 1;
      return seq;
    } catch (IOException full) {
      close();
      return 0;
    }
  }

  private void rotate() throws IOException {
    close();
    long first = next;
    if (!segments.isEmpty() && file(segments.last()).length() < segmentBytes)
      first = segments.last();
    segments.add(first);
    File f = file(first);
    out = new FileOutputStream(f, true);
    outBytes = f.length();
    trim();
  }

  /** Removes the oldest segments while the journal is over its size; never the one being written. */
  private void trim() {
    long total = 0;
    for (long s : segments)
      total += file(s).length();
    boolean lost = false;
    while (total > maxBytes && segments.size() > 1) {
      long oldest = segments.first(), following = segments.higher(oldest);
      for (String line : lines(oldest))
        if (seq(line) > shipped) {
          dropped++;
          lost = true;
        }
      total -= file(oldest).length();
      file(oldest).delete();
      segments.remove(oldest);
      if (following - 1 > shipped) {
        shipped = following - 1;
        droppedBefore = following;
      }
    }
    if (lost)
      writeState();
  }

  /** Lines numbered after `after`, oldest first, as written: at most maxLines and about maxBytes. */
  synchronized List<String> read(long after, int maxLines, long maxBytes) {
    List<String> result = new ArrayList<>();
    long bytes = 0;
    for (long first : segments) {
      Long following = segments.higher(first);
      if (following != null && following <= after + 1)
        continue;
      for (String line : lines(first)) {
        if (seq(line) <= after)
          continue;
        if (result.size() >= maxLines || (bytes > 0 && bytes + line.length() > maxBytes))
          return result;
        result.add(line);
        bytes += line.length();
      }
    }
    return result;
  }

  /** The daemon has every line up to and including `through`. */
  synchronized void acked(long through) {
    if (through < shipped)
      return;
    shipped = Math.min(through, next - 1);
    if (shipped >= droppedBefore - 1) {
      dropped = 0;
      droppedBefore = 0;
    }
    writeState();
  }

  synchronized void close() {
    if (out != null)
      try {
        out.close();
      } catch (IOException ignored) {
        // Nothing to do for a log file that will not close.
      }
    out = null;
  }

  private File file(long first) {
    return new File(dir, String.format(Locale.ROOT, "%012d%s", first, SUFFIX));
  }
  /** The whole lines of a segment; a line cut short, or not one of ours, is left out. */
  private List<String> lines(long first) {
    List<String> result = new ArrayList<>();
    try {
      String text = new String(Files.readAllBytes(file(first).toPath()), StandardCharsets.UTF_8);
      int start = 0;
      for (int end; (end = text.indexOf('\n', start)) >= 0; start = end + 1) {
        String line = text.substring(start, end);
        if (seq(line) > 0 && line.endsWith("}"))
          result.add(line);
      }
    } catch (IOException unreadable) {
      // An unreadable segment holds no lines.
    }
    return result;
  }
  /** The sequence number a line begins with, 0 when it is not a journal line. */
  static long seq(String line) {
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

  private void readState() {
    try {
      String text =
          new String(Files.readAllBytes(new File(dir, STATE).toPath()), StandardCharsets.UTF_8);
      // Written by writeState below: four fields, in this order.
      String[] parts = text.trim().split("\n");
      if (parts.length >= 4) {
        id = parts[0];
        shipped = Long.parseLong(parts[1]);
        dropped = Long.parseLong(parts[2]);
        droppedBefore = Long.parseLong(parts[3]);
      }
    } catch (IOException | NumberFormatException absent) {
      // A new journal, or one whose state was lost: the daemon tells duplicates by number.
    }
  }
  private void writeState() {
    File tmp = new File(dir, STATE + ".tmp");
    try {
      Files.write(tmp.toPath(),
          (id + "\n" + shipped + "\n" + dropped + "\n" + droppedBefore + "\n")
              .getBytes(StandardCharsets.UTF_8));
      if (!tmp.renameTo(new File(dir, STATE)))
        tmp.delete();
    } catch (IOException failed) {
      // The state is rewritten at the next acknowledgement.
    }
  }
}
