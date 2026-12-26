// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.app.PendingIntent;
import android.content.*;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.graphics.*;
import android.media.ExifInterface;
import android.net.Uri;
import android.os.Environment;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import java.io.*;
import java.util.*;

/**
 * Camera, photo picker, file pickers, share sheet and clipboard: the platform UI behind the
 * media capabilities (🎯T75–🎯T78). What the media is for is the pad module's business.
 * Decoding and encoding run on the session's media thread; answers return on the main thread.
 */
final class MediaRequests {
  static final String SHARE_CHOSEN = "com.canticode.jevons.SHARE_CHOSEN";
  static final String SHARE_REQUEST = "request";
  /**
   * The share sheet finishes before it reports the chosen target; wait this long after it
   * closes before answering that nothing was chosen.
   */
  static final long SHARE_CHOICE_GRACE_MILLIS = 1500;
  static final String CLIP_LABEL = "Jevons";

  final PadSession session;
  final Context context;
  int shares = 0;

  MediaRequests(PadSession session) {
    this.session = session;
    this.context = session.context;
  }

  static boolean resolves(Context context, Intent intent) {
    return !context.getPackageManager()
                .queryIntentActivities(intent, PackageManager.MATCH_DEFAULT_ONLY)
                .isEmpty();
  }
  static boolean canTakePhoto(Context context) {
    return context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)
        && resolves(context, new Intent(MediaStore.ACTION_IMAGE_CAPTURE));
  }
  static boolean canPickPhoto(Context context) {
    return resolves(context, new Intent(MediaStore.ACTION_PICK_IMAGES).setType("image/*"));
  }
  static boolean canShare(Context context) {
    return resolves(context, new Intent(Intent.ACTION_SEND).setType(Media.TEXT));
  }
  static boolean canSaveFile(Context context) {
    return resolves(context,
        new Intent(Intent.ACTION_CREATE_DOCUMENT)
            .addCategory(Intent.CATEGORY_OPENABLE)
            .setType(Media.ANY));
  }
  static boolean canOpenFile(Context context) {
    return resolves(context,
        new Intent(Intent.ACTION_OPEN_DOCUMENT)
            .addCategory(Intent.CATEGORY_OPENABLE)
            .setType(Media.ANY));
  }

  // MARK: Images

  /**
   * An image file as media, upright, its long edge at most maxPixels (0: as it is). The
   * original bytes pass through when nothing needs changing and the type is mime (or, with
   * mime null, JPEG or PNG); otherwise it is re-encoded as mime, or as PNG when the source
   * was PNG and JPEG for anything else.
   */
  static Map<String, Object> image(byte[] bytes, double maxPixels, String mime, String filename)
      throws IOException {
    return image(bytes, maxPixels, mime, filename, false);
  }
  /**
   * As above; with clean, the original bytes never pass through: the pixels are always
   * encoded again, so the result carries nothing else the file held (EXIF, where a photo
   * was taken).
   */
  static Map<String, Object> image(
      byte[] bytes, double maxPixels, String mime, String filename, boolean clean)
      throws IOException {
    // The bytes as they are when nothing has to change; else at most Media.MAX_DECODED_PIXELS
    // are ever decoded (Media.decode).
    BitmapFactory.Options bounds = new BitmapFactory.Options();
    bounds.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0)
      throw new IOException("not an image this device can read");
    String source = bounds.outMimeType == null ? "" : bounds.outMimeType;
    int orientation = orientation(bytes);
    boolean transposed = orientation == ExifInterface.ORIENTATION_TRANSPOSE
        || orientation == ExifInterface.ORIENTATION_ROTATE_90
        || orientation == ExifInterface.ORIENTATION_TRANSVERSE
        || orientation == ExifInterface.ORIENTATION_ROTATE_270;
    int width = transposed ? bounds.outHeight : bounds.outWidth,
        height = transposed ? bounds.outWidth : bounds.outHeight;
    int[] size = Media.fitted(width, height, maxPixels);
    String target = mime != null ? mime : source.equals(Media.PNG) ? Media.PNG : Media.JPEG;
    boolean upright = orientation == ExifInterface.ORIENTATION_NORMAL
        || orientation == ExifInterface.ORIENTATION_UNDEFINED;
    if (!clean && upright && size[0] == width && size[1] == height && target.equals(source)
        && bytes.length <= Media.SEND_IMAGE_BYTES)
      return Media.media(bytes, target, Media.renamed(filename, target), width, height, null);
    Media.Decode plan = Media.decode(width, height, maxPixels);
    size = new int[] {plan.width(), plan.height()};
    BitmapFactory.Options decode = new BitmapFactory.Options();
    decode.inSampleSize = plan.sample();
    Bitmap raw = BitmapFactory.decodeByteArray(bytes, 0, bytes.length, decode);
    if (raw == null)
      throw new IOException("not an image this device can read");
    Matrix turn = new Matrix();
    switch (orientation) {
      case ExifInterface.ORIENTATION_FLIP_HORIZONTAL:
        turn.setScale(-1, 1);
        break;
      case ExifInterface.ORIENTATION_ROTATE_180:
        turn.setRotate(180);
        break;
      case ExifInterface.ORIENTATION_FLIP_VERTICAL:
        turn.setRotate(180);
        turn.postScale(-1, 1);
        break;
      case ExifInterface.ORIENTATION_TRANSPOSE:
        turn.setRotate(90);
        turn.postScale(-1, 1);
        break;
      case ExifInterface.ORIENTATION_ROTATE_90:
        turn.setRotate(90);
        break;
      case ExifInterface.ORIENTATION_TRANSVERSE:
        turn.setRotate(-90);
        turn.postScale(-1, 1);
        break;
      case ExifInterface.ORIENTATION_ROTATE_270:
        turn.setRotate(-90);
        break;
      default:
        break;
    }
    Bitmap oriented = turn.isIdentity()
        ? raw
        : Bitmap.createBitmap(raw, 0, 0, raw.getWidth(), raw.getHeight(), turn, true);
    Bitmap scaled = oriented.getWidth() == size[0] && oriented.getHeight() == size[1]
        ? oriented
        : Bitmap.createScaledBitmap(oriented, size[0], size[1], true);
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    boolean png = target.equals(Media.PNG);
    scaled.compress(png ? Bitmap.CompressFormat.PNG : Bitmap.CompressFormat.JPEG,
        png ? 100 : Media.JPEG_QUALITY, out);
    if (scaled != oriented)
      scaled.recycle();
    if (oriented != raw)
      oriented.recycle();
    raw.recycle();
    byte[] encoded = out.toByteArray();
    if (encoded.length > Media.SEND_IMAGE_BYTES) {
      if (maxPixels > 0 && maxPixels <= 512)
        throw new Media.TooLarge();
      double next = maxPixels > 0 ? Math.max(512, maxPixels / 2) : 1024;
      return image(bytes, next, Media.JPEG, filename, true);
    }
    return Media.media(encoded, png ? Media.PNG : Media.JPEG,
        Media.renamed(filename, target), size[0], size[1], null);
  }
  /** As above, its limits as a module gives them: {max_pixels?, max_area?, clean?}. */
  static Map<String, Object> image(
      byte[] bytes, Map<String, Object> options, String mime, String filename) throws IOException {
    double maxPixels = n(options, "max_pixels", 0), maxArea = n(options, "max_area", 0);
    int[] size = maxArea > 0 ? imageSize(bytes) : null;
    return image(bytes, size == null ? maxPixels : Media.longest(size[0], size[1], maxPixels, maxArea),
        mime, filename, yes(options.get("clean")));
  }
  /**
   * host.read_image(handle, {max_pixels?, max_area?, clean?}, cb): cb({image = media}) of a file
   * another app handed over (a share), or {error}.
   */
  void readImage(File file, Map<String, Object> options, PadSession.Answer answer) {
    if (file == null) {
      answer.error("no such file");
      return;
    }
    session.media.execute(() -> {
      try (InputStream in = new FileInputStream(file)) {
        answer.send(map("image", image(Media.read(in), options, null, file.getName())));
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }
  static int orientation(byte[] bytes) {
    try {
      return new ExifInterface(new ByteArrayInputStream(bytes))
          .getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL);
    } catch (IOException | RuntimeException unreadable) {
      return ExifInterface.ORIENTATION_NORMAL;
    }
  }
  /** Width and height of an image file, or null when it is not one this device decodes. */
  static int[] imageSize(byte[] bytes) {
    BitmapFactory.Options bounds = new BitmapFactory.Options();
    bounds.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
    return bounds.outWidth > 0 && bounds.outHeight > 0
        ? new int[] {bounds.outWidth, bounds.outHeight}
        : null;
  }

  /** What a content URI holds: its bytes (at most Media.MAX_BYTES), name and type. */
  record Content(byte[] bytes, String filename, String mime) {}
  static Content content(Context context, Uri uri) throws IOException {
    ContentResolver resolver = context.getContentResolver();
    String name = null;
    long size = -1;
    try (Cursor c = resolver.query(
             uri, new String[] {OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null)) {
      if (c != null && c.moveToFirst()) {
        int n = c.getColumnIndex(OpenableColumns.DISPLAY_NAME),
            s = c.getColumnIndex(OpenableColumns.SIZE);
        if (n >= 0 && !c.isNull(n))
          name = c.getString(n);
        if (s >= 0 && !c.isNull(s))
          size = c.getLong(s);
      }
    } catch (RuntimeException noColumns) {
      // Some providers answer no query at all; the stream still says everything needed.
    }
    if (size > Media.MAX_BYTES)
      throw new Media.TooLarge();
    String mime = resolver.getType(uri);
    try (InputStream in = resolver.openInputStream(uri)) {
      if (in == null)
        throw new FileNotFoundException("the file could not be opened");
      return new Content(Media.read(in), name, mime == null ? "application/octet-stream" : mime);
    }
  }
  /** Every URI an activity result carries (one in data, several in its clip). */
  static List<Uri> uris(Intent data) {
    List<Uri> out = new ArrayList<>();
    if (data == null)
      return out;
    ClipData clip = data.getClipData();
    if (clip != null)
      for (int i = 0; i < clip.getItemCount(); i++)
        if (clip.getItemAt(i).getUri() != null)
          out.add(clip.getItemAt(i).getUri());
    if (out.isEmpty() && data.getData() != null)
      out.add(data.getData());
    return out;
  }

  // MARK: Camera

  void takePhoto(Map<String, Object> options, PadSession.Answer answer) {
    if (!canTakePhoto(context)) {
      answer.error(PadSession.UNAVAILABLE);
      return;
    }
    // The manifest declares CAMERA (CameraNode), so the system's camera app is only started for
    // an app that holds it: ask first, and say so if the owner declines.
    String camera = android.Manifest.permission.CAMERA;
    if (context.checkSelfPermission(camera) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
      session.requests.permissions(new String[] {camera}, granted -> {
        if (granted.contains(camera))
          takePhoto(options, answer);
        else
          answer.error("Allow the camera for Jevons in Settings to take a photo.");
      });
      return;
    }
    File file;
    try {
      file = SharedFiles.create(context, "photo.jpg");
    } catch (IOException problem) {
      answer.failure(problem);
      return;
    }
    Uri uri = SharedFiles.uri(context, file);
    Intent intent = new Intent(MediaStore.ACTION_IMAGE_CAPTURE)
                        .putExtra(MediaStore.EXTRA_OUTPUT, uri)
                        .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION
                            | Intent.FLAG_GRANT_READ_URI_PERMISSION);
    intent.setClipData(ClipData.newRawUri(CLIP_LABEL, uri));
    String refused = session.requests.start(intent, (code, data) -> {
      if (code != Activity.RESULT_OK) {
        SharedFiles.delete(file);
        answer.cancel();
        return;
      }
      session.media.execute(() -> {
        try (InputStream in = new FileInputStream(file)) {
          byte[] bytes = Media.read(in);
          if (bytes.length == 0)
            throw new IOException("the camera returned no photo");
          answer.send(map("image", image(bytes, options, Media.JPEG, "photo.jpg")));
        } catch (Exception problem) {
          answer.failure(problem);
        } finally {
          SharedFiles.delete(file);
        }
      });
    });
    if (refused != null) {
      SharedFiles.delete(file);
      answer.error(refused);
    }
  }

  // MARK: Photo library

  void pickPhoto(Map<String, Object> options, PadSession.Answer answer) {
    int limit = Math.max(1, (int) n(options, "limit", 1));
    Intent intent = new Intent(MediaStore.ACTION_PICK_IMAGES).setType("image/*");
    if (limit > 1)
      intent.putExtra(
          MediaStore.EXTRA_PICK_IMAGES_MAX, Math.min(limit, MediaStore.getPickImagesMaxLimit()));
    String refused = session.requests.start(intent, (code, data) -> {
      List<Uri> picked = uris(data);
      if (code != Activity.RESULT_OK || picked.isEmpty()) {
        answer.cancel();
        return;
      }
      session.media.execute(() -> {
        List<Uri> selection = picked.subList(0, Math.min(limit, picked.size()));
        List<Object> images = new ArrayList<>();
        Exception failed = null;
        for (Uri uri : selection) {
          try {
            Content c = content(context, uri);
            images.add(image(c.bytes(), options, null,
                c.filename() == null ? "photo" : c.filename()));
          } catch (Exception problem) {
            if (failed == null) failed = problem;
          }
        }
        answer.send(receivedImages(selection.size(), images, failed));
      });
    });
    if (refused != null)
      answer.error(refused);
  }

  // MARK: Files

  void openFile(Map<String, Object> options, PadSession.Answer answer) {
    String[] types = Media.mimeTypes(list(options.get("types")));
    boolean multiple = yes(options.get("multiple"));
    Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT)
                        .addCategory(Intent.CATEGORY_OPENABLE)
                        .setType(Media.commonType(types));
    if (types.length > 1)
      intent.putExtra(Intent.EXTRA_MIME_TYPES, types);
    if (multiple)
      intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
    String refused = session.requests.start(intent, (code, data) -> {
      List<Uri> picked = uris(data);
      if (code != Activity.RESULT_OK || picked.isEmpty()) {
        answer.cancel();
        return;
      }
      session.media.execute(() -> {
        try {
          List<Object> files = new ArrayList<>();
          for (Uri uri : multiple ? picked : picked.subList(0, 1)) {
            Content c = content(context, uri);
            int[] size = c.mime().startsWith("image/") ? imageSize(c.bytes()) : null;
            files.add(Media.media(c.bytes(), c.mime(), Media.filename(c.filename(), "file", c.mime()),
                size == null ? null : size[0], size == null ? null : size[1], null));
          }
          answer.send(map("files", files));
        } catch (Exception problem) {
          answer.failure(problem);
        }
      });
    });
    if (refused != null)
      answer.error(refused);
  }

  void saveFile(Map<String, Object> media, PadSession.Answer answer) {
    String mime = s(media, "mime").isEmpty() ? "application/octet-stream" : s(media, "mime");
    byte[] bytes;
    try {
      bytes = Media.bytes(media);
    } catch (IOException problem) {
      answer.failure(problem);
      return;
    }
    Intent intent = new Intent(Intent.ACTION_CREATE_DOCUMENT)
                        .addCategory(Intent.CATEGORY_OPENABLE)
                        .setType(mime)
                        .putExtra(Intent.EXTRA_TITLE,
                            Media.filename(s(media, "filename"), "jevons", mime));
    String refused = session.requests.start(intent, (code, data) -> {
      Uri uri = data == null ? null : data.getData();
      if (code != Activity.RESULT_OK || uri == null) {
        answer.cancel();
        return;
      }
      session.media.execute(() -> {
        try (OutputStream out = context.getContentResolver().openOutputStream(uri, "wt")) {
          if (out == null)
            throw new IOException("the file could not be written");
          out.write(bytes);
          answer.send(map("saved", true));
        } catch (Exception problem) {
          answer.failure(problem);
        }
      });
    });
    if (refused != null)
      answer.error(refused);
  }

  // MARK: A picture saved, fetched or drawn

  /** The most pixels a drawn picture may have. */
  static final double MAX_DRAWN = 24e6;
  /** How long a drawing waits for the pictures in it, and between looks. */
  static final long DRAW_WAIT_MILLIS = 15_000, DRAW_LOOK_MILLIS = 60;

  /**
   * host.save_image(media, cb): into the device's own photos, as a new picture of this app's (no
   * permission is needed for that). cb({saved = true}) or {error}. A picture half written is
   * never listed: it stays pending until all of it is there, and goes if it cannot be.
   */
  void saveImage(Map<String, Object> image, PadSession.Answer answer) {
    session.media.execute(() -> {
      ContentResolver resolver = context.getContentResolver();
      Uri row = null;
      try {
        byte[] bytes = Media.bytes(image);
        String mime = s(image, "mime").isEmpty() ? Media.PNG : s(image, "mime");
        if (!mime.startsWith("image/"))
          throw new IOException("not an image");
        ContentValues values = new ContentValues();
        values.put(MediaStore.Images.Media.DISPLAY_NAME,
            Media.filename(s(image, "filename"), "jevons", mime));
        values.put(MediaStore.Images.Media.MIME_TYPE, mime);
        values.put(MediaStore.Images.Media.RELATIVE_PATH,
            Environment.DIRECTORY_PICTURES + "/" + CLIP_LABEL);
        values.put(MediaStore.Images.Media.IS_PENDING, 1);
        row = resolver.insert(
            MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY), values);
        if (row == null)
          throw new IOException("the photos could not be written to");
        try (OutputStream out = resolver.openOutputStream(row)) {
          if (out == null)
            throw new IOException("the photos could not be written to");
          out.write(bytes);
        }
        ContentValues whole = new ContentValues();
        whole.put(MediaStore.Images.Media.IS_PENDING, 0);
        if (resolver.update(row, whole, null, null) != 1)
          throw new IOException("the photos could not be written to");
        answer.send(map("saved", true));
      } catch (Exception problem) {
        if (row != null)
          try {
            resolver.delete(row, null, null);
          } catch (RuntimeException alreadyGone) {
            HostLog.w("MediaRequests", "a picture not saved could not be removed");
          }
        answer.failure(problem);
      }
    });
  }

  /**
   * A picture to save or copy, as the bytes it came in when they are a kind the gallery and
   * the clipboard take (no pixel is decoded, whatever its size); anything else through image.
   */
  static Map<String, Object> original(byte[] bytes, String filename) throws IOException {
    BitmapFactory.Options bounds = new BitmapFactory.Options();
    bounds.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
    String type = bounds.outMimeType;
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0 || bytes.length > Media.SEND_IMAGE_BYTES
        || !(Media.JPEG.equals(type) || Media.PNG.equals(type) || "image/gif".equals(type)
            || "image/webp".equals(type)))
      return image(bytes, 0, null, filename);
    boolean turned = orientation(bytes) >= ExifInterface.ORIENTATION_TRANSPOSE;
    return Media.media(bytes, type, Media.renamed(filename, type),
        turned ? bounds.outHeight : bounds.outWidth, turned ? bounds.outWidth : bounds.outHeight,
        null);
  }

  /** host.fetch_image(path, cb): a picture the service keeps, cb({image = media}) or {error}. */
  void fetchImage(String path, PadSession.Answer answer) {
    if (!path.startsWith("/v1/thread/attachment?")) {
      answer.error("not a picture of the service's");
      return;
    }
    session.media.execute(() -> {
      try {
        byte[] bytes = session.fetchBytes(path);
        if (bytes == null)
          throw new IOException("the image could not be fetched");
        answer.send(map("image", original(bytes, "jevons-image")));
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }

  /**
   * host.draw_image({width, height, ops, scale?, background?, filename?}, cb): a display list as a
   * PNG, scale pixels to a point (2), drawn by the same code as a `drawing` node. It waits for the
   * pictures in it. cb({image = media}) or {error}.
   */
  void drawImage(Map<String, Object> spec, PadSession.Answer answer) {
    drawImage(spec, answer, android.os.SystemClock.uptimeMillis() + DRAW_WAIT_MILLIS);
  }
  private void drawImage(Map<String, Object> spec, PadSession.Answer answer, long until) {
    double w = n(spec, "width", 0), h = n(spec, "height", 0);
    double scale = n(spec, "scale", 2);
    if (!(w > 0 && h > 0 && scale > 0)) {
      answer.error("nothing to draw");
      return;
    }
    float k = (float) Math.min(scale, Math.sqrt(MAX_DRAWN / (w * h)));
    List<Object> ops = list(spec.get("ops"));
    DisplayList painter = new DisplayList(session, k);
    if (!painter.ready(ops, 0)) {
      if (android.os.SystemClock.uptimeMillis() > until)
        answer.error("a picture in it did not load");
      else
        session.main.postDelayed(() -> drawImage(spec, answer, until), DRAW_LOOK_MILLIS);
      return;
    }
    Bitmap bitmap;
    try {
      bitmap = Bitmap.createBitmap(Math.max(1, (int) Math.round(w * k)),
          Math.max(1, (int) Math.round(h * k)), Bitmap.Config.ARGB_8888);
      Canvas canvas = new Canvas(bitmap);
      if (spec.get("background") != null)
        canvas.drawColor(DisplayList.color(spec.get("background"), Color.WHITE));
      canvas.scale(k, k);
      painter.draw(canvas, ops, 0);
    } catch (RuntimeException | OutOfMemoryError problem) {
      HostLog.w("MediaRequests", "draw_image " + problem.getClass().getSimpleName());
      answer.error("it could not be drawn");
      return;
    }
    session.media.execute(() -> {
      try {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        bitmap.compress(Bitmap.CompressFormat.PNG, 100, out);
        answer.send(map("image",
            Media.media(out.toByteArray(), Media.PNG,
                Media.filename(s(spec, "filename"), "jevons", Media.PNG), bitmap.getWidth(),
                bitmap.getHeight(), null)));
      } catch (Exception problem) {
        answer.failure(problem);
      } finally {
        bitmap.recycle();
      }
    });
  }

  // MARK: Share

  /** Items as the contract gives them: media ({data, mime, ...}), {text} or {url}. */
  void share(Map<String, Object> options, PadSession.Answer answer) {
    List<Object> items = list(options.get("items"));
    session.media.execute(() -> {
      ArrayList<Uri> streams = new ArrayList<>();
      List<String> mimes = new ArrayList<>(), texts = new ArrayList<>();
      try {
        for (Object raw : items) {
          Map<String, Object> item = obj(raw);
          if (!s(item, "data").isEmpty()) {
            String mime = s(item, "mime").isEmpty() ? "application/octet-stream" : s(item, "mime");
            File file = SharedFiles.write(context,
                Media.filename(s(item, "filename"), "jevons", mime), Media.bytes(item));
            streams.add(SharedFiles.uri(context, file));
            mimes.add(mime);
          } else if (item.get("text") instanceof String)
            texts.add(s(item, "text"));
          else if (item.get("url") instanceof String)
            texts.add(s(item, "url"));
        }
      } catch (Exception problem) {
        answer.failure(problem);
        return;
      }
      session.main.post(() -> {
        if (streams.isEmpty() && texts.isEmpty()) {
          answer.error("nothing to share");
          return;
        }
        Intent send = new Intent(streams.size() > 1 ? Intent.ACTION_SEND_MULTIPLE
                                                    : Intent.ACTION_SEND);
        send.setType(streams.isEmpty() ? Media.TEXT
                                       : Media.commonType(mimes.toArray(new String[0])));
        if (!texts.isEmpty())
          send.putExtra(Intent.EXTRA_TEXT, String.join("\n", texts));
        if (streams.size() == 1)
          send.putExtra(Intent.EXTRA_STREAM, streams.get(0));
        else if (streams.size() > 1)
          send.putParcelableArrayListExtra(Intent.EXTRA_STREAM, streams);
        if (!streams.isEmpty()) {
          ClipData clip = ClipData.newRawUri(CLIP_LABEL, streams.get(0));
          for (Uri uri : streams.subList(1, streams.size())) clip.addItem(new ClipData.Item(uri));
          send.setClipData(clip);
          send.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        }
        // The chooser reports the chosen target through this broadcast; it has no result.
        int request = ++shares;
        BroadcastReceiver chosen = new BroadcastReceiver() {
          @Override
          public void onReceive(Context c, Intent intent) {
            if (intent.getIntExtra(SHARE_REQUEST, 0) != request)
              return;
            forget(this);
            ComponentName target =
                intent.getParcelableExtra(Intent.EXTRA_CHOSEN_COMPONENT, ComponentName.class);
            answer.send(target == null
                    ? map("completed", true)
                    : map("completed", true, "activity", target.getPackageName()));
          }
        };
        context.registerReceiver(
            chosen, new IntentFilter(SHARE_CHOSEN), Context.RECEIVER_NOT_EXPORTED);
        Runnable finish = () -> {
          forget(chosen);
          answer.send(map("completed", false));
        };
        PendingIntent callback = PendingIntent.getBroadcast(context, request,
            new Intent(SHARE_CHOSEN)
                .setPackage(context.getPackageName())
                .putExtra(SHARE_REQUEST, request),
            PendingIntent.FLAG_MUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        Intent chooser = Intent.createChooser(send, null, callback.getIntentSender());
        String refused = session.requests.start(chooser,
            (code, data) -> session.main.postDelayed(finish, SHARE_CHOICE_GRACE_MILLIS));
        if (refused != null) {
          forget(chosen);
          answer.error(refused);
        }
      });
    });
  }

  private void forget(BroadcastReceiver receiver) {
    try {
      context.unregisterReceiver(receiver);
    } catch (IllegalArgumentException alreadyGone) {
      // The choice arrived, or the grace period ended, first.
    }
  }

  // MARK: Clipboard

  /**
   * What the clipboard holds, {image, text} as booleans, from its description alone: nothing
   * is read, so the system shows no "pasted from clipboard" notice.
   */
  Map<String, Object> peekClipboard() {
    ClipboardManager clipboard = context.getSystemService(ClipboardManager.class);
    ClipDescription description = null;
    try {
      description = clipboard.hasPrimaryClip() ? clipboard.getPrimaryClipDescription() : null;
    } catch (RuntimeException refused) {
      // The app is not in front: the clipboard is not ours to ask about.
    }
    if (description == null)
      return map("image", false, "text", false);
    return map("image", description.hasMimeType("image/*"), "text",
        description.hasMimeType("text/*"));
  }

  /**
   * The images among content handed to a text field (the keyboard's image suggestion, a
   * paste, a drop), as {images = {media, ...}}, each at most maxPixels on its long edge and
   * encoded again. The URIs are read at once, on this thread: the permission to read them
   * lasts only as long as the content does.
   */
  void receiveImages(List<Uri> uris, Map<String, Object> limits, java.util.function.Consumer<Map<String, Object>> deliver) {
    List<Content> contents = new ArrayList<>();
    Exception unreadable = null;
    for (Uri uri : uris) {
      try {
        contents.add(content(context, uri));
      } catch (Exception problem) {
        unreadable = problem;
      }
    }
    Exception first = unreadable;
    session.media.execute(() -> {
      List<Object> images = new ArrayList<>();
      Exception failed = first;
      for (Content c : contents) {
        try {
          images.add(image(c.bytes(), limits, null,
              c.filename() == null ? "image" : c.filename()));
        } catch (Exception problem) {
          if (failed == null) failed = problem;
        }
      }
      Map<String, Object> answer = receivedImages(uris.size(), images, failed);
      session.main.post(() -> deliver.accept(answer));
    });
  }

  static Map<String, Object> receivedImages(int selected, List<Object> images, Exception failure) {
    int omitted = selected - images.size();
    if (omitted == 0) return map("images", images);
    String reason = failure instanceof Media.TooLarge ? PadSession.TOO_LARGE
        : failure == null || failure.getMessage() == null ? "the image could not be read" : failure.getMessage();
    return images.isEmpty() ? map("error", reason, "omitted", omitted)
        : map("images", images, "failure", reason, "omitted", omitted);
  }

  /**
   * {image = media} (PNG, long edge at most max_pixels) or {text} or {}. While a secret field is
   * on screen the clipboard's text is not given, since it may be what goes into the field: the
   * answer is {error}. An image still is, so pasting one keeps working.
   */
  void readClipboard(Map<String, Object> options, PadSession.Answer answer) {
    ClipboardManager clipboard = context.getSystemService(ClipboardManager.class);
    if (SecretShots.SHARED.refusing() && clipboard.hasPrimaryClip()) {
      // The clip itself is not fetched: its description says whether it is an image, and only
      // an image is given. Anything else is refused without reading what it holds.
      ClipDescription description = clipboard.getPrimaryClipDescription();
      if (description == null || !description.hasMimeType("image/*")) {
        answer.send(map("error", SecretShots.REFUSED));
        return;
      }
    }
    ClipData clip = clipboard.hasPrimaryClip() ? clipboard.getPrimaryClip() : null;
    if (clip == null || clip.getItemCount() == 0) {
      answer.send(map());
      return;
    }
    ClipData.Item item = clip.getItemAt(0);
    Uri uri = item.getUri();
    String type = uri == null ? null : context.getContentResolver().getType(uri);
    boolean image = uri != null
        && ((type != null && type.startsWith("image/"))
            || clip.getDescription().hasMimeType("image/*"));
    if (!image) {
      if (SecretShots.SHARED.refusing()) {
        answer.send(map("error", SecretShots.REFUSED));
        return;
      }
      CharSequence text = item.coerceToText(context);
      answer.send(text == null || text.length() == 0 ? map() : map("text", text.toString()));
      return;
    }
    // clean: encoded again whatever it was, a photo as JPEG and anything else as PNG.
    boolean clean = yes(options.get("clean"));
    session.media.execute(() -> {
      try {
        Content c = content(context, uri);
        answer.send(map("image",
            image(c.bytes(), options, clean ? null : Media.PNG, "pasted.png")));
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }

  /** content {text} or {image = media}; answers {ok = true}. */
  void writeClipboard(Map<String, Object> content, PadSession.Answer answer) {
    ClipboardManager clipboard = context.getSystemService(ClipboardManager.class);
    if (content.get("text") instanceof String) {
      clipboard.setPrimaryClip(ClipData.newPlainText(CLIP_LABEL, s(content, "text")));
      answer.send(map("ok", true));
      return;
    }
    Map<String, Object> image = obj(content.get("image"));
    if (image.isEmpty()) {
      answer.error("nothing to copy");
      return;
    }
    session.media.execute(() -> {
      try {
        String mime = s(image, "mime").isEmpty() ? Media.PNG : s(image, "mime");
        File file = SharedFiles.write(
            context, Media.filename(s(image, "filename"), "image", mime), Media.bytes(image));
        session.main.post(() -> {
          clipboard.setPrimaryClip(ClipData.newUri(
              context.getContentResolver(), CLIP_LABEL, SharedFiles.uri(context, file)));
          answer.send(map("ok", true));
        });
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }
}
