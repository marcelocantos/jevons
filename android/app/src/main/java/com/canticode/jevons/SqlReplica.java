// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.util.*;

/** A replica with one owner: the service's tables, or one listen's words. It adopts the remote schema. */
final class SqlReplica implements AutoCloseable {
  static {
    System.loadLibrary("jevons_sqlpipe");
  }

  /** sqlpipe's Replica::State. */
  static final int INIT = 0, HANDSHAKE = 1, DIFF_BUCKETS = 2, DIFF_ROWS = 3, LIVE = 4, ERROR = 5;
  /** What one batch from the daemon did: messages for it (a batch, or null), rows changed. */
  record Received(byte[] reply, boolean changed, int changes) {}

  private long handle;
  /** A reset failed, so sqlpipe's replica is still as it was, live perhaps, though its place in the
   * daemon's stream is not known. Until one succeeds, or the replica is opened again, it is in
   * error here: a live one asks only for what changed, and would miss what was lost. */
  private boolean unreset;
  /** This replica's pipe session (X-Jevons-Replica); a new one after every reset. */
  String session = newSession();

  /** The database is the pad's own, and stays open when this is closed. */
  private final boolean borrowed;

  SqlReplica(String path, String[] tables) throws IOException {
    handle = open(path, tables);
    borrowed = false;
  }

  private SqlReplica(long handle) {
    this.handle = handle;
    borrowed = true;
  }

  /** The replica of the service's tables in the pad's own database (ServiceTables). */
  static SqlReplica on(long database) {
    return new SqlReplica(database);
  }

  static String newSession() {
    return UUID.randomUUID().toString();
  }

  @Override
  public void close() {
    if (handle != 0 && !borrowed)
      close(handle);
    handle = 0;
  }

  private long h() throws IOException {
    if (handle == 0)
      throw new IOException("replica closed");
    return handle;
  }

  int state() {
    return handle == 0 || unreset ? ERROR : state(handle);
  }
  boolean live() {
    return state() == LIVE;
  }
  long seq() {
    return handle == 0 ? 0 : seq(handle);
  }
  /** The state's name for modules: init, syncing, live or error. */
  String stateName() {
    switch (state()) {
      case INIT:
        return "init";
      case LIVE:
        return "live";
      case ERROR:
        return "error";
      default:
        return "syncing";
    }
  }

  /** The first message of a (re)connect, as a one-message batch. */
  byte[] converge() throws IOException {
    h();
    if (unreset)
      startOver();
    byte[] raw = converge(handle);
    if (raw == null || raw.length < 2)
      throw new IOException("converge produced nothing");
    // [serialized message][u8 delivery]
    return batch(List.of(Arrays.copyOf(raw, raw.length - 1)));
  }

  /** Reconnect under a new session, keeping the local rows. One that fails is tried again by the
   * next converge, which says why it cannot. */
  void reset() {
    if (handle == 0)
      return;
    try {
      startOver();
    } catch (IOException problem) {
      HostLog.w("SqlReplica", "the replica could not start over: " + problem.getMessage());
    }
  }

  private void startOver() throws IOException {
    unreset = true;
    reset(handle);
    unreset = false;
    session = newSession();
  }

  /** One batch from the daemon ([u32 count][message]...). */
  Received receive(byte[] batch) throws IOException {
    if (batch == null || batch.length < 4 || count(batch) == 0)
      return new Received(null, false, 0);
    h();
    if (unreset)
      throw new IOException("the replica has not started over");
    int before = state();
    byte[] out = handle(handle, batch);
    HandleResult r = handleResult(out);
    return new Received(r.messages.isEmpty() ? null : batch(r.messages),
        r.changes > 0 || (before != LIVE && state() == LIVE), r.changes);
  }

  List<Map<String, Object>> query(String sql, Object... args) throws IOException {
    long db = h();
    scope(db, "chat");
    try {
      return queryHandle(db, sql, args);
    } finally {
      scope(db, null);
    }
  }

  /** Rows of any open handle's database (a replica, or the device master). */
  static List<Map<String, Object>> queryHandle(long handle, String sql, Object[] args) throws IOException {
    List<Object> flat = new ArrayList<>();
    query(handle, sql, args, flat);
    List<Map<String, Object>> rows = new ArrayList<>();
    if (flat.isEmpty())
      return rows;
    String[] names = (String[]) flat.get(0);
    for (int at = 1; at + names.length <= flat.size(); at += names.length) {
      Map<String, Object> row = new LinkedHashMap<>();
      for (int i = 0; i < names.length; i++) {
        Object v = flat.get(at + i);
        if (v != null)
          row.put(names[i], v);
      }
      rows.add(row);
    }
    return rows;
  }
  // MARK: sqlpipe's byte formats at the C boundary (sqlpipe_capi.h)

  record HandleResult(List<byte[]> messages, int changes) {}

  /** [u32 count][message]..., each message serialized as [u32 len][body]. */
  static byte[] batch(List<byte[]> messages) {
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    writeU32(out, messages.size());
    for (byte[] m : messages) out.writeBytes(m);
    return out.toByteArray();
  }

  /** The ends of a channel, as the one address names a message's sender (sqlpipe's PeerMessage). */
  static final int AS_MASTER = 0, AS_REPLICA = 1;

  /** A batch as the one address takes it: each message [u32 len][sender][body]. */
  static byte[] sentAs(int sender, byte[] batch) {
    List<byte[]> messages = split(batch);
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    writeU32(out, messages.size());
    for (byte[] m : messages) {
      writeU32(out, m.length - 4 + 1);
      out.write(sender);
      out.write(m, 4, m.length - 4);
    }
    return out.toByteArray();
  }

  /** The messages of an answer that `sender` sent, as a batch. */
  static byte[] sentBy(int sender, byte[] answer) throws IOException {
    if (answer.length < 4) throw new IOException("an answer cut short");
    List<byte[]> all = split(answer), out = new ArrayList<>();
    if (all.size() != count(answer)) throw new IOException("an answer cut short");
    for (byte[] m : all) {
      if (m.length < 6) throw new IOException("a message with no sender");
      if (m[4] != sender) continue;
      ByteArrayOutputStream plain = new ByteArrayOutputStream();
      writeU32(plain, m.length - 4 - 1);
      plain.write(m, 5, m.length - 5);
      out.add(plain.toByteArray());
    }
    return batch(out);
  }

  /** The messages of a batch. */
  static List<byte[]> split(byte[] batch) {
    List<byte[]> out = new ArrayList<>();
    if (batch == null || batch.length < 4)
      return out;
    long n = readU32(batch, 0);
    int at = 4;
    for (long i = 0; i < n; i++) {
      if (at + 4 > batch.length)
        break;
      int total = 4 + (int) readU32(batch, at);
      if (total < 4 || at + total > batch.length)
        break;
      out.add(Arrays.copyOfRange(batch, at, at + total));
      at += total;
    }
    return out;
  }

  static int count(byte[] batch) {
    return batch == null || batch.length < 4 ? 0 : (int) readU32(batch, 0);
  }

  /** An encoded HandleResult: [u32 n]([message][u8 delivery])... [u32 changes]... */
  static HandleResult handleResult(byte[] b) {
    List<byte[]> messages = new ArrayList<>();
    if (b == null || b.length < 4)
      return new HandleResult(messages, 0);
    long n = readU32(b, 0);
    int at = 4;
    for (long i = 0; i < n; i++) {
      if (at + 4 > b.length)
        return new HandleResult(messages, 0);
      int total = 4 + (int) readU32(b, at);
      if (total < 4 || at + total + 1 > b.length)
        return new HandleResult(messages, 0);
      messages.add(Arrays.copyOfRange(b, at, at + total));
      at += total + 1;
    }
    if (at + 4 > b.length)
      return new HandleResult(messages, 0);
    return new HandleResult(messages, (int) readU32(b, at));
  }

  static long readU32(byte[] b, int at) {
    return (b[at] & 0xffL) | (b[at + 1] & 0xffL) << 8 | (b[at + 2] & 0xffL) << 16
        | (b[at + 3] & 0xffL) << 24;
  }
  static void writeU32(ByteArrayOutputStream out, long v) {
    out.write((int) (v & 0xff));
    out.write((int) (v >> 8 & 0xff));
    out.write((int) (v >> 16 & 0xff));
    out.write((int) (v >> 24 & 0xff));
  }

  private static native long open(String path, String[] tables)
      throws IOException;
  static native void close(long handle);
  private static native byte[] converge(long handle) throws IOException;
  private static native byte[] handle(long handle, byte[] batch) throws IOException;
  private static native void reset(long handle) throws IOException;
  private static native int state(long handle);
  private static native long seq(long handle);
  private static native void query(long handle, String sql, Object[] args, List<Object> out)
      throws IOException;
  static native void scope(long handle, String scope) throws IOException;
  static native int exec(long handle, String sql, Object[] args) throws IOException;
}
