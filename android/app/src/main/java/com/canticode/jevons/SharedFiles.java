// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.content.*;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import android.webkit.MimeTypeMap;
import java.io.*;
import java.util.*;

/**
 * Files this app hands to other apps (the camera's output, shares, drags, copied images), served
 * by content URI from one cache folder. Other apps reach only the URIs they are granted.
 * Each file sits in its own random folder so it keeps the name the receiver sees.
 */
public final class SharedFiles extends ContentProvider {
  static final String FOLDER = "jevons-shared";
  /** Shared files older than this are removed when the app starts. */
  static final long LIFETIME_MILLIS = 24L * 60 * 60 * 1000;

  static String authority(Context context) {
    return context.getPackageName() + ".files";
  }
  static File folder(Context context) {
    return new File(context.getCacheDir(), FOLDER);
  }

  /** A new empty file named filename, ready to write and share. */
  static File create(Context context, String filename) throws IOException {
    File dir = new File(folder(context), UUID.randomUUID().toString());
    if (!dir.mkdirs())
      throw new IOException("cannot create a shared file");
    File file = new File(dir, Media.filename(filename, "file", ""));
    if (!file.createNewFile())
      throw new IOException("cannot create a shared file");
    return file;
  }
  static File write(Context context, String filename, byte[] data) throws IOException {
    File file = create(context, filename);
    try (FileOutputStream out = new FileOutputStream(file)) {
      out.write(data);
    }
    return file;
  }
  static Uri uri(Context context, File file) {
    return new Uri.Builder()
        .scheme(ContentResolver.SCHEME_CONTENT)
        .authority(authority(context))
        .appendPath(file.getParentFile().getName())
        .appendPath(file.getName())
        .build();
  }
  static void delete(File file) {
    if (file == null)
      return;
    file.delete();
    File dir = file.getParentFile();
    if (dir != null)
      dir.delete();
  }
  static void prune(Context context) {
    File[] dirs = folder(context).listFiles();
    if (dirs == null)
      return;
    long cutoff = System.currentTimeMillis() - LIFETIME_MILLIS;
    for (File dir : dirs) {
      File[] files = dir.listFiles();
      if (dir.lastModified() >= cutoff || files == null)
        continue;
      for (File f : files) f.delete();
      dir.delete();
    }
  }

  private File file(Uri uri) throws FileNotFoundException {
    List<String> segments = uri.getPathSegments();
    if (segments.size() != 2)
      throw new FileNotFoundException(uri.toString());
    try {
      File root = folder(getContext()).getCanonicalFile();
      File file = new File(new File(root, segments.get(0)), segments.get(1)).getCanonicalFile();
      File parent = file.getParentFile();
      if (parent == null || !root.equals(parent.getParentFile()) || !file.isFile())
        throw new FileNotFoundException(uri.toString());
      return file;
    } catch (IOException e) {
      throw new FileNotFoundException(uri.toString());
    }
  }

  @Override
  public boolean onCreate() {
    return true;
  }
  @Override
  public String getType(Uri uri) {
    String name = uri.getLastPathSegment(), ext = "";
    if (name != null && name.lastIndexOf('.') > 0)
      ext = name.substring(name.lastIndexOf('.') + 1).toLowerCase(Locale.ROOT);
    String mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext);
    return mime == null ? "application/octet-stream" : mime;
  }
  @Override
  public Cursor query(
      Uri uri, String[] projection, String selection, String[] args, String order) {
    File file;
    try {
      file = file(uri);
    } catch (FileNotFoundException missing) {
      return null;
    }
    String[] columns =
        projection == null ? new String[] {OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}
                           : projection;
    List<String> names = new ArrayList<>();
    List<Object> values = new ArrayList<>();
    for (String column : columns) {
      if (OpenableColumns.DISPLAY_NAME.equals(column)) {
        names.add(column);
        values.add(file.getName());
      } else if (OpenableColumns.SIZE.equals(column)) {
        names.add(column);
        values.add(file.length());
      }
    }
    MatrixCursor cursor = new MatrixCursor(names.toArray(new String[0]), 1);
    cursor.addRow(values);
    return cursor;
  }
  @Override
  public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
    return ParcelFileDescriptor.open(file(uri), ParcelFileDescriptor.parseMode(mode));
  }
  @Override
  public Uri insert(Uri uri, ContentValues values) {
    throw new UnsupportedOperationException("Only this app creates and removes shared files");
  }
  @Override
  public int update(Uri uri, ContentValues values, String selection, String[] args) {
    throw new UnsupportedOperationException("Only this app creates and removes shared files");
  }
  @Override
  public int delete(Uri uri, String selection, String[] args) {
    throw new UnsupportedOperationException("Only this app creates and removes shared files");
  }
}
