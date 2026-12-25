// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.Activity;
import android.content.ContentUris;
import android.content.Context;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.provider.MediaStore;
import android.util.Size;
import android.view.PixelCopy;
import android.view.View;
import android.view.Window;
import android.view.WindowManager;
import java.io.ByteArrayOutputStream;
import java.util.*;

/**
 * Screenshots for a module to attach: this app's own window as it is now, and the
 * newest screenshot the system saved (taken in any app). Primitives only; when and how to offer
 * them is the module's business.
 *
 * <pre>
 * host.capture_view({max_pixels}, cb)        -- cb({image = media (PNG)} | {error})
 * host.latest_screenshot({thumb_pixels}, cb) -- cb({access, screenshot = {id, taken_at, age,
 *                                            --   width, height, thumb = media}?})
 * host.read_screenshot(id, {max_pixels}, cb) -- cb({image = media} | {error})
 * host.screenshot_access(cb)                 -- asks; cb({access})
 * </pre>
 *
 * access is "granted", "partial" (the owner let Jevons see only photos they chose, which
 * rarely include a new screenshot), "denied" (it can be asked) or "blocked" (the system will
 * not ask again: settings).
 */
final class Screenshots {
  static final String GRANTED = "granted", PARTIAL = "partial", DENIED = "denied",
                      BLOCKED = "blocked";
  static final String READ_IMAGES = Manifest.permission.READ_MEDIA_IMAGES;
  /** Android 14's "selected photos" access. */
  static final String READ_SELECTED = "android.permission.READ_MEDIA_VISUAL_USER_SELECTED";
  /** Where earlier builds kept "the owner has been asked" (AskedFlags takes it up once). */
  static final String ASKED = "screenshots.asked";
  /** The name it goes by among the permissions asked for (AskedFlags). */
  static final String ASKED_AS = "screenshots";
  /** A thumbnail's long edge when the module names none. */
  static final int THUMB_PIXELS = 256;
  /** The folder every Android maker saves screenshots in, under Pictures or DCIM. */
  static final String FOLDER = "%Screenshots/%";

  final PadSession session;
  final Context context;

  Screenshots(PadSession session) {
    this.session = session;
    this.context = session.context;
  }

  static boolean granted(Context context, String name) {
    return context.checkSelfPermission(name) == PackageManager.PERMISSION_GRANTED;
  }

  String access() {
    if (granted(context, READ_IMAGES))
      return GRANTED;
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE
        && granted(context, READ_SELECTED))
      return PARTIAL;
    Activity activity = session.requests.activity;
    boolean asked = session.asked.asked(ASKED_AS, ASKED);
    return asked && activity != null && !activity.shouldShowRequestPermissionRationale(READ_IMAGES)
        ? BLOCKED
        : DENIED;
  }

  /** Asks for every photo (the system offers "selected photos" beside it on Android 14). */
  void requestAccess(PadSession.Answer answer) {
    String now = access();
    if (now.equals(GRANTED) || now.equals(BLOCKED) || session.requests.activity == null) {
      answer.send(map("access", now));
      return;
    }
    session.asked.mark(ASKED_AS);
    String[] names = Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE
        ? new String[] {READ_IMAGES, READ_SELECTED}
        : new String[] {READ_IMAGES};
    session.requests.permissions(names, granted -> answer.send(map("access", access())));
  }

  private static final String[] COLUMNS = {MediaStore.Images.Media._ID,
      MediaStore.Images.Media.DATE_ADDED, MediaStore.Images.Media.DATE_TAKEN,
      MediaStore.Images.Media.WIDTH, MediaStore.Images.Media.HEIGHT};

  private static Uri images() {
    return MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL);
  }

  /**
   * The times a row says it was made: DATE_ADDED is seconds, DATE_TAKEN milliseconds, and
   * either may be missing. None when neither says (SecretShots.covers takes that as "it might").
   */
  static double[] times(Cursor c) {
    double added = c.isNull(1) ? 0 : c.getLong(1);
    double taken = c.isNull(2) ? 0 : c.getLong(2) / 1000.0;
    if (taken > 0)
      return added > 0 ? new double[] {taken, added} : new double[] {taken};
    return added > 0 ? new double[] {added} : new double[0];
  }

  /** The newest image in a Screenshots folder that this app may see, or null. */
  private SecretShots.Shot newest(int thumbPixels) {
    String where = MediaStore.Images.Media.RELATIVE_PATH + " LIKE ?";
    String order = MediaStore.Images.Media.DATE_ADDED + " DESC";
    try (Cursor c = context.getContentResolver().query(
             images(), COLUMNS, where, new String[] {FOLDER}, order)) {
      if (c == null || !c.moveToFirst())
        return null;
      long id = c.getLong(0);
      double[] taken = times(c);
      // One that does not say when it was made is not offered as "just taken", as on iOS.
      if (taken.length == 0)
        return null;
      Map<String, Object> shot = map("id", String.valueOf(id), "taken_at", taken[0], "age",
          Math.max(0, System.currentTimeMillis() / 1000.0 - taken[0]));
      if (!c.isNull(3) && !c.isNull(4)) {
        shot.put("width", (double) c.getInt(3));
        shot.put("height", (double) c.getInt(4));
      }
      return new SecretShots.Shot(() -> {
        Bitmap thumb = context.getContentResolver().loadThumbnail(
            ContentUris.withAppendedId(images(), id), new Size(thumbPixels, thumbPixels), null);
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        thumb.compress(Bitmap.CompressFormat.JPEG, Media.JPEG_QUALITY, out);
        shot.put("thumb", Media.media(out.toByteArray(), Media.JPEG, "thumb.jpg",
            thumb.getWidth(), thumb.getHeight(), null));
        thumb.recycle();
        return shot;
      }, taken);
    }
  }

  /** The image of that id that this app may see, or null. */
  private SecretShots.Shot find(long id, double maxPixels) {
    Uri uri = ContentUris.withAppendedId(images(), id);
    try (Cursor c = context.getContentResolver().query(uri, COLUMNS, null, null, null)) {
      if (c == null || !c.moveToFirst())
        return null;
      return new SecretShots.Shot(() -> {
        MediaRequests.Content content = MediaRequests.content(context, uri);
        // Always encoded again: what reaches the thread is the pixels alone.
        return map("image",
            MediaRequests.image(content.bytes(), maxPixels, Media.PNG, "screenshot.png", true));
      }, times(c));
    }
  }

  void latest(Map<String, Object> options, PadSession.Answer answer) {
    if (SecretShots.SHARED.refusing()) {
      answer.send(map("error", SecretShots.REFUSED));
      return;
    }
    String access = access();
    if (access.equals(DENIED) || access.equals(BLOCKED)) {
      answer.send(map("access", access));
      return;
    }
    int thumbPixels = (int) Math.max(32, n(options, "thumb_pixels", THUMB_PIXELS));
    session.media.execute(() -> {
      try {
        answer.send(SecretShots.SHARED.latest(access, () -> newest(thumbPixels)));
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }

  void read(String id, Map<String, Object> options, PadSession.Answer answer) {
    long n;
    try {
      n = Long.parseLong(id);
    } catch (NumberFormatException bad) {
      answer.error("no such screenshot");
      return;
    }
    double maxPixels = n(options, "max_pixels", 0);
    session.media.execute(() -> {
      try {
        answer.send(SecretShots.SHARED.read(() -> find(n, maxPixels)));
      } catch (SecurityException refused) {
        answer.error(PadSession.DENIED);
      } catch (Exception problem) {
        answer.failure(problem);
      }
    });
  }

  /**
   * This app's windows as they are on the screen, canvas and GL views included: the activity's,
   * and over it the open sheet (a Dialog, a window of its own) with the dim it casts. The
   * keyboard and the system bars are not the app's and are left out.
   */
  void captureView(Map<String, Object> options, PadSession.Answer answer) {
    // What an agent asked the owner for is on screen: it is not captured, masked or not.
    if (session.ui instanceof PadViews && !((PadViews) session.ui).secretIds.isEmpty()) {
      answer.error(SecretShots.REFUSED);
      return;
    }
    Activity activity = session.requests.activity;
    if (activity == null) {
      answer.error(ActivityRequests.NO_WINDOW);
      return;
    }
    List<Window> windows = new ArrayList<>();
    windows.add(activity.getWindow());
    if (session.ui instanceof PadViews) {
      android.app.Dialog sheet = ((PadViews) session.ui).dialog;
      if (sheet != null && sheet.isShowing() && sheet.getWindow() != null)
        windows.add(sheet.getWindow());
    }
    View base = windows.get(0).getDecorView();
    int width = base.getWidth(), height = base.getHeight();
    if (width <= 0 || height <= 0) {
      answer.error("the screen could not be captured");
      return;
    }
    Bitmap out = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
    int[] origin = new int[2];
    base.getLocationOnScreen(origin);
    copyNext(windows, 0, out, origin, n(options, "max_pixels", 0), answer);
  }

  /** Copies windows[i] onto out at its place on the screen, then the rest, then answers. */
  private void copyNext(List<Window> windows, int i, Bitmap out, int[] origin, double maxPixels,
      PadSession.Answer answer) {
    if (i == windows.size()) {
      encode(out, maxPixels, answer);
      return;
    }
    Window window = windows.get(i);
    View decor = window.getDecorView();
    if (decor.getWidth() <= 0 || decor.getHeight() <= 0) {
      copyNext(windows, i + 1, out, origin, maxPixels, answer);
      return;
    }
    Bitmap layer = Bitmap.createBitmap(decor.getWidth(), decor.getHeight(), Bitmap.Config.ARGB_8888);
    PixelCopy.request(window, layer, result -> {
      if (result != PixelCopy.SUCCESS) {
        layer.recycle();
        out.recycle();
        answer.error("the screen could not be captured");
        return;
      }
      android.graphics.Canvas canvas = new android.graphics.Canvas(out);
      WindowManager.LayoutParams at = window.getAttributes();
      if (i > 0 && (at.flags & WindowManager.LayoutParams.FLAG_DIM_BEHIND) != 0)
        canvas.drawColor(android.graphics.Color.argb(Math.round(at.dimAmount * 255), 0, 0, 0));
      int[] where = new int[2];
      decor.getLocationOnScreen(where);
      canvas.drawBitmap(layer, where[0] - origin[0], where[1] - origin[1], null);
      layer.recycle();
      copyNext(windows, i + 1, out, origin, maxPixels, answer);
    }, new Handler(Looper.getMainLooper()));
  }

  private void encode(Bitmap bitmap, double maxPixels, PadSession.Answer answer) {
    session.media.execute(() -> {
      try {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        bitmap.compress(Bitmap.CompressFormat.PNG, 100, out);
        answer.send(map("image", MediaRequests.image(out.toByteArray(), maxPixels, Media.PNG, "jevons.png")));
      } catch (Exception problem) {
        answer.failure(problem);
      } finally {
        bitmap.recycle();
      }
    });
  }
}
