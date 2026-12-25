// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.*;

/**
 * sqlpipe's query results at the C boundary (sqlpipe_capi.h, sqlpipe_ffi.h), as the rows a module
 * is given: a QueryResult is [u64 id][u32 columns][string]...[u32 rows] and then each row's values,
 * a value a type byte (0 null, 1 integer, 2 real, 3 text, 4 blob) and its bytes; a string is
 * [u32 length][bytes]. A blob is left out of its row, as a null is: no module table holds one.
 */
final class WatchRows {
  record Result(long id, List<Map<String, Object>> rows) {}
  /** A notification: the results that changed, and why any query failed. */
  record Told(List<Result> results, List<String> failures) {}

  private WatchRows() {}

  static Result result(byte[] encoded) throws IOException {
    if (encoded == null || encoded.length == 0)
      throw new IOException("no query result");
    try {
      return read(ByteBuffer.wrap(encoded).order(ByteOrder.LITTLE_ENDIAN));
    } catch (RuntimeException short_) {
      throw new IOException("a query result was cut short");
    }
  }

  /** [u32 count][QueryResult]..., then, when a query failed, [u32 count]([u64 id][string])... */
  static Told told(byte[] encoded) throws IOException {
    List<Result> results = new ArrayList<>();
    List<String> failures = new ArrayList<>();
    if (encoded == null || encoded.length < 4)
      return new Told(results, failures);
    ByteBuffer b = ByteBuffer.wrap(encoded).order(ByteOrder.LITTLE_ENDIAN);
    try {
      for (long n = b.getInt() & 0xffffffffL; n > 0; n--)
        results.add(read(b));
      if (b.remaining() >= 4)
        for (long n = b.getInt() & 0xffffffffL; n > 0; n--) {
          b.getLong();
          failures.add(string(b));
        }
    } catch (RuntimeException short_) {
      throw new IOException("a watch notification was cut short");
    }
    return new Told(results, failures);
  }

  private static Result read(ByteBuffer b) {
    long id = b.getLong();
    String[] names = new String[b.getInt()];
    for (int i = 0; i < names.length; i++)
      names[i] = string(b);
    List<Map<String, Object>> rows = new ArrayList<>();
    for (long n = b.getInt() & 0xffffffffL; n > 0; n--) {
      Map<String, Object> row = new LinkedHashMap<>();
      for (String name : names) {
        Object v = value(b);
        if (v != null)
          row.put(name, v);
      }
      rows.add(row);
    }
    return new Result(id, rows);
  }

  private static Object value(ByteBuffer b) {
    switch (b.get()) {
      case 1: return b.getLong();
      case 2: return b.getDouble();
      case 3: return string(b);
      case 4: b.position(b.position() + b.getInt()); return null;
      default: return null;
    }
  }

  private static String string(ByteBuffer b) {
    byte[] raw = new byte[b.getInt()];
    b.get(raw);
    return new String(raw, StandardCharsets.UTF_8);
  }
}
