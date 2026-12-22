// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.ContentResolver;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.os.StatFs;
import android.provider.OpenableColumns;
import android.webkit.MimeTypeMap;
import java.io.*;
import java.nio.file.Files;
import java.util.*;

/**
 * File handles.
 *
 * <p>A handle is an opaque string naming one file in the app's cache. Media that used to cross the
 * Luau VM as base64 can travel as a handle instead: the bytes stay in the host, and the module
 * passes the handle to whatever takes it next (an upload, a share, a viewer). Handle files are
 * the shared files other apps can be granted (SharedFiles), so they expire with those, a day after
 * they were made.
 */
final class HostFiles {
  static final String HANDLE_PREFIX = "file:";
  /** The most a module may read into the VM in one call. */
  static final int MAX_READ = 8 * 1024 * 1024;
  private final Context context;

  HostFiles(Context context) {
    this.context = context;
  }

  // MARK: Handles

  /** The file a handle names, or null when it names none (never made, or expired). */
  File file(Object handle) {
    String h = str(handle);
    if (!h.startsWith(HANDLE_PREFIX))
      return null;
    String id = h.substring(HANDLE_PREFIX.length());
    if (id.isEmpty() || id.contains("/") || id.contains(".."))
      return null;
    File[] inside = new File(SharedFiles.folder(context), id).listFiles();
    return inside != null && inside.length == 1 && inside[0].isFile() ? inside[0] : null;
  }
  /** The handle of a file SharedFiles.create made. */
  static String handle(File file) {
    return HANDLE_PREFIX + file.getParentFile().getName();
  }
  static String mime(File file) {
    String name = file.getName();
    int dot = name.lastIndexOf('.');
    String mime = dot < 0 ? null
        : MimeTypeMap.getSingleton().getMimeTypeFromExtension(
            name.substring(dot + 1).toLowerCase(Locale.ROOT));
    return mime == null ? "application/octet-stream" : mime;
  }
  /** {file = handle, mime, size, filename}: what a module is given in place of {data, ...}. */
  Map<String, Object> describe(File file, String mime) {
    return map("file", handle(file), "mime", mime == null || mime.isEmpty() ? mime(file) : mime,
        "size", (double) file.length(), "filename", file.getName());
  }
  Map<String, Object> stat(Object handle) {
    File f = file(handle);
    return f == null ? null : describe(f, null);
  }
  void release(Object handle) {
    SharedFiles.delete(file(handle));
  }
  /** A new handle file holding these bytes. */
  Map<String, Object> create(byte[] bytes, String filename, String mime) throws IOException {
    File f = SharedFiles.write(context, Media.filename(filename, "file", mime), bytes);
    return describe(f, mime);
  }
  /** The most a file handed to the app may be. */
  static final long MAX_INCOMING_BYTES = 512L << 20;
  /**
   * A new handle file holding what a content URI holds, copied as a stream, at most
   * MAX_INCOMING_BYTES. Only another app's content: a file:// URI or one of this app's own
   * provider would let whoever sent the intent copy the app's private files out.
   */
  Map<String, Object> copy(Uri uri) throws IOException {
    if (!"content".equals(uri.getScheme()))
      throw new IOException("only content from another app can be opened");
    String authority = str(uri.getAuthority());
    if (authority.startsWith(context.getPackageName()))
      throw new IOException("only content from another app can be opened");
    ContentResolver resolver = context.getContentResolver();
    String name = null;
    try (Cursor c =
             resolver.query(uri, new String[] {OpenableColumns.DISPLAY_NAME}, null, null, null)) {
      if (c != null && c.moveToFirst() && !c.isNull(0))
        name = c.getString(0);
    } catch (RuntimeException noColumns) {
      // Some providers answer no query; the last path segment names the file instead.
    }
    if (name == null)
      name = uri.getLastPathSegment();
    String mime = resolver.getType(uri);
    File f = SharedFiles.create(context, Media.filename(name, "file", str(mime)));
    try (InputStream in = resolver.openInputStream(uri)) {
      if (in == null)
        throw new FileNotFoundException("the file could not be opened");
      PadSession.copyCapped(in, f, MAX_INCOMING_BYTES);
    } catch (IOException | RuntimeException failed) {
      SharedFiles.delete(f);
      throw failed instanceof IOException ? (IOException) failed : new IOException(failed);
    }
    return describe(f, mime);
  }
  /** host.file_read(handle, {offset?, length?}) -> {data = base64, eof}. */
  Map<String, Object> read(Object handle, Map<String, Object> options) {
    File f = file(handle);
    if (f == null)
      return map("error", "no such file");
    long offset = (long) Math.max(0, n(options, "offset", 0));
    int length = (int) Math.min(MAX_READ, Math.max(0, n(options, "length", MAX_READ)));
    try (RandomAccessFile raf = new RandomAccessFile(f, "r")) {
      raf.seek(Math.min(offset, raf.length()));
      byte[] buffer = new byte[(int) Math.min(length, raf.length() - raf.getFilePointer())];
      raf.readFully(buffer);
      return map("data", Base64.getEncoder().encodeToString(buffer), "eof",
          raf.getFilePointer() >= raf.length());
    } catch (IOException failed) {
      return map("error", str(failed.getMessage()));
    }
  }

  /**
   * A result on its way to a module that asked for handles: every media table in it
   * ({data, mime, ...}) becomes {file, mime, size, ...}, its other fields kept.
   */
  Object toHandles(Object value) {
    if (value instanceof List) {
      List<Object> out = new ArrayList<>();
      for (Object item : (List<?>) value)
        out.add(toHandles(item));
      return out;
    }
    if (!(value instanceof Map))
      return value;
    Map<String, Object> m = obj(value), out = new LinkedHashMap<>();
    if (m.get("data") instanceof String && m.get("mime") instanceof String) {
      try {
        out.putAll(m);
        out.remove("data");
        out.putAll(create(Media.bytes(m), s(m, "filename"), s(m, "mime")));
        return out;
      } catch (IOException failed) {
        return m; // The bytes are still good as they were.
      }
    }
    for (Map.Entry<String, Object> e : m.entrySet())
      out.put(e.getKey(), toHandles(e.getValue()));
    return out;
  }
  /**
   * An argument from a module on its way to a call that takes media: every {file = handle}
   * without data gains the file's bytes, so calls written for {data} take handles unchanged.
   */
  Object inflate(Object value) {
    if (value instanceof List) {
      List<Object> out = new ArrayList<>();
      for (Object item : (List<?>) value)
        out.add(inflate(item));
      return out;
    }
    if (!(value instanceof Map))
      return value;
    Map<String, Object> m = obj(value), out = new LinkedHashMap<>();
    for (Map.Entry<String, Object> e : m.entrySet())
      out.put(e.getKey(), inflate(e.getValue()));
    File f = m.containsKey("data") ? null : file(m.get("file"));
    if (f != null && f.length() <= Media.MAX_BYTES) {
      try {
        out.put("data", Base64.getEncoder().encodeToString(Files.readAllBytes(f.toPath())));
        out.putIfAbsent("mime", mime(f));
        out.putIfAbsent("filename", f.getName());
      } catch (IOException unreadable) {
        // The call answers that there is no data.
      }
    }
    return out;
  }

  // MARK: Disk space

  Map<String, Object> space() {
    StatFs fs = new StatFs(context.getFilesDir().getPath());
    return map("free", (double) fs.getAvailableBytes(), "total", (double) fs.getTotalBytes());
  }
}
