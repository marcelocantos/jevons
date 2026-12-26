// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.graphics.*;
import android.text.*;
import java.util.*;

/** Draws Luau icon and attachment display lists. */
final class DisplayList {
  final PadSession session;
  final float density;
  final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
  private final Map<String, Integer> previewWait = new HashMap<>();

  DisplayList(PadSession session) {
    this.session = session;
    density = session.context.getResources().getDisplayMetrics().density;
  }
  /** Draws at this many pixels to a point, not the screen's (host.draw_image). */
  DisplayList(PadSession session, float scale) {
    this.session = session;
    density = scale;
  }

  /** Whether every picture these ops draw is here; one that is not is asked for. */
  boolean ready(List<Object> ops, int depth) {
    boolean all = true;
    for (Object raw : ops) {
      Map<String, Object> m = obj(raw);
      if (s(m, "op").equals("image"))
        all &= sessionImage(m) != null;
      else if (s(m, "op").equals("group") && depth < 32)
        all &= ready(list(m.get("ops")), depth + 1);
    }
    return all;
  }

  static int color(Object v, int fallback) {
    String s = str(v);
    switch (s) {
      case "primary":
        return 0xff202124;
      case "secondary":
        return 0xff6b7280;
      case "white":
      case "background":
        return Color.WHITE;
      case "black":
        return Color.BLACK;
      case "accent":
        return 0xff007aff;
      case "red":
        return 0xffdc2626;
      case "orange":
        return 0xffc56a00;
      case "secondary_background":
        return 0xffeeeeee;
    }
    try {
      if (s.length() == 9 && s.charAt(0) == '#') {
        long n = Long.parseLong(s.substring(1), 16);
        return (int) ((n >>> 8) | ((n & 255) << 24));
      }
      return Color.parseColor(s);
    } catch (Exception ignored) {
      return fallback;
    }
  }
  static float f(Map<String, Object> m, String key, float fallback) {
    return (float) n(m, key, fallback);
  }
  static Path data(Object raw) {
    List<Object> d = list(raw);
    Path p = new Path();
    int i = 0;
    try {
      while (i < d.size()) {
        String command = str(d.get(i++));
        switch (command) {
          case "M":
            p.moveTo((float) num(d.get(i++), 0), (float) num(d.get(i++), 0));
            break;
          case "L":
            p.lineTo((float) num(d.get(i++), 0), (float) num(d.get(i++), 0));
            break;
          case "Q":
            p.quadTo((float) num(d.get(i++), 0), (float) num(d.get(i++), 0),
                (float) num(d.get(i++), 0), (float) num(d.get(i++), 0));
            break;
          case "C":
            p.cubicTo((float) num(d.get(i++), 0), (float) num(d.get(i++), 0),
                (float) num(d.get(i++), 0), (float) num(d.get(i++), 0), (float) num(d.get(i++), 0),
                (float) num(d.get(i++), 0));
            break;
          case "Z":
            p.close();
            break;
          default:
            return new Path();
        }
      }
    } catch (IndexOutOfBoundsException malformed) {
      return new Path();
    }
    return p;
  }
  void setup(Object value, float alpha, Paint.Style style, Map<String, Object> m) {
    paint.reset();
    paint.setAntiAlias(true);
    paint.setStyle(style);
    paint.setStrokeWidth(f(m, "width", 1));
    paint.setStrokeCap(s(m, "cap").equals("butt") ? Paint.Cap.BUTT
            : s(m, "cap").equals("square")        ? Paint.Cap.SQUARE
                                                  : Paint.Cap.ROUND);
    paint.setStrokeJoin(s(m, "join").equals("bevel") ? Paint.Join.BEVEL
            : s(m, "join").equals("miter")           ? Paint.Join.MITER
                                                     : Paint.Join.ROUND);
    paint.setColor(color(value, Color.BLACK));
    paint.setAlpha((int) (Color.alpha(paint.getColor()) * alpha));
    List<Object> dash = list(m.get("dash"));
    if (dash.size() >= 2) {
      float[] values = new float[dash.size()];
      for (int i = 0; i < values.length; i++)
        values[i] = (float) Math.max(0.01, num(dash.get(i), 1));
      paint.setPathEffect(new DashPathEffect(values, 0));
    }
    Map<String, Object> gradient = obj(value);
    List<Object> stops = list(gradient.get("stops"));
    if (stops.size() >= 2) {
      int[] colors = new int[stops.size()];
      float[] positions = new float[stops.size()];
      for (int i = 0; i < stops.size(); i++) {
        Object stop = stops.get(i);
        colors[i] = color(stop instanceof Map ? obj(stop).get("color") : stop, Color.BLACK);
        positions[i] = stop instanceof Map ? f(obj(stop), "offset", (float) i / (stops.size() - 1))
                                           : (float) i / (stops.size() - 1);
      }
      Map<String, Object> linear = obj(gradient.get("linear")),
                          radial = obj(gradient.get("radial"));
      if (!linear.isEmpty())
        paint.setShader(new LinearGradient(f(linear, "x1", 0), f(linear, "y1", 0),
            f(linear, "x2", 1), f(linear, "y2", 1), colors, positions, Shader.TileMode.CLAMP));
      else if (!radial.isEmpty())
        paint.setShader(new RadialGradient(f(radial, "x", 0), f(radial, "y", 0),
            Math.max(.01f, f(radial, "r1", 1)), colors, positions, Shader.TileMode.CLAMP));
    }
    if (s(m, "blend").equals("multiply"))
      paint.setXfermode(new PorterDuffXfermode(PorterDuff.Mode.MULTIPLY));
    if (s(m, "blend").equals("clear"))
      paint.setXfermode(new PorterDuffXfermode(PorterDuff.Mode.CLEAR));
  }
  void draw(Canvas c, List<Object> ops, int depth) {
    if (depth > 32)
      return;
    for (Object raw : ops) {
      Map<String, Object> m = obj(raw);
      String op = s(m, "op");
      float x = f(m, "x", 0), y = f(m, "y", 0), w = f(m, "w", 0), h = f(m, "h", 0),
            r = f(m, "r", 0), alpha = f(m, "alpha", 1);
      if (op.equals("group")) {
        c.save();
        Map<String, Object> t = obj(m.get("translate")), scale = obj(m.get("scale")),
                            origin = obj(m.get("origin"));
        List<Object> matrix = list(m.get("transform"));
        if (matrix.size() == 6) {
          Matrix transform = new Matrix();
          transform.setValues(
              new float[] {(float) num(matrix.get(0), 1), (float) num(matrix.get(2), 0),
                  (float) num(matrix.get(4), 0), (float) num(matrix.get(1), 0),
                  (float) num(matrix.get(3), 1), (float) num(matrix.get(5), 0), 0, 0, 1});
          c.concat(transform);
        }
        c.translate(f(t, "x", 0), f(t, "y", 0));
        c.translate(f(origin, "x", 0), f(origin, "y", 0));
        c.rotate((float) Math.toDegrees(n(m, "rotate", 0)));
        float sx = m.get("scale") instanceof Number ? f(m, "scale", 1) : f(scale, "x", 1),
              sy = m.get("scale") instanceof Number ? sx : f(scale, "y", sx);
        c.scale(sx, sy);
        c.translate(-f(origin, "x", 0), -f(origin, "y", 0));
        if (s(m, "units").equals("screen")) {
          float[] values = new float[9];
          c.getMatrix().getValues(values);
          float k = (float) Math.hypot(values[0], values[3]) / density;
          if (k > 0)
            c.scale(1 / k, 1 / k);
        }
        Object clip = m.get("clip");
        if (clip instanceof Map) {
          Map<String, Object> box = obj(clip);
          c.clipRect(f(box, "x", 0), f(box, "y", 0), f(box, "x", 0) + f(box, "w", 0),
              f(box, "y", 0) + f(box, "h", 0));
        } else if (clip != null)
          c.clipPath(data(clip));
        draw(c, list(m.get("ops")), depth + 1);
        c.restore();
        continue;
      }
      if (op.equals("text")) {
        TextPaint p = textPaint(m);
        p.setColor(color(m.get("color"), Color.BLACK));
        p.setAlpha((int) (Color.alpha(p.getColor()) * alpha));
        StaticLayout layout = textLayout(s(m, "text"), m, p, w);
        float oy = s(m, "valign").equals("center") ? (h - layout.getHeight()) / 2
            : s(m, "valign").equals("bottom")      ? h - layout.getHeight()
                                                   : 0;
        c.save();
        c.translate(x, y + Math.max(0, oy));
        layout.draw(c);
        c.restore();
        continue;
      }
      if (op.equals("image")) {
        Bitmap bitmap = sessionImage(m);
        if (bitmap != null) {
          RectF dest = new RectF(x, y, x + w, y + h);
          Map<String, Object> crop = obj(m.get("crop"));
          Rect src = null;
          if (!crop.isEmpty())
            src = new Rect((int) (f(crop, "x", 0) * bitmap.getWidth()),
                (int) (f(crop, "y", 0) * bitmap.getHeight()),
                (int) ((f(crop, "x", 0) + f(crop, "w", 1)) * bitmap.getWidth()),
                (int) ((f(crop, "y", 0) + f(crop, "h", 1)) * bitmap.getHeight()));
          else if (!s(m, "fit").equals("stretch")) {
            float k = s(m, "fit").equals("fill")
                ? Math.max(w / bitmap.getWidth(), h / bitmap.getHeight())
                : Math.min(w / bitmap.getWidth(), h / bitmap.getHeight());
            float iw = bitmap.getWidth() * k, ih = bitmap.getHeight() * k;
            dest =
                new RectF(x + (w - iw) / 2, y + (h - ih) / 2, x + (w + iw) / 2, y + (h + ih) / 2);
          }
          c.save();
          Path clip = new Path();
          clip.addRoundRect(x, y, x + w, y + h, r, r, Path.Direction.CW);
          c.clipPath(clip);
          paint.reset();
          paint.setFilterBitmap(true);
          paint.setAlpha((int) (255 * alpha));
          c.drawBitmap(bitmap, src, dest, paint);
          c.restore();
        }
        continue;
      }
      Path path = new Path();
      switch (op) {
        case "rect":
          path.addRoundRect(x, y, x + w, y + h, r, r, Path.Direction.CW);
          break;
        case "ellipse":
          path.addOval(x, y, x + w, y + h, Path.Direction.CW);
          break;
        case "circle":
          path.addCircle(x, y, r, Path.Direction.CW);
          break;
        case "line":
          path.moveTo(f(m, "x1", 0), f(m, "y1", 0));
          path.lineTo(f(m, "x2", 0), f(m, "y2", 0));
          break;
        case "path":
          path = data(m.get("d"));
          break;
        case "polyline": {
          List<Object> pts = list(m.get("pts")), widths = list(m.get("widths"));
          setup(m.get("stroke"), alpha, Paint.Style.STROKE, m);
          for (int i = 0; i + 3 < pts.size(); i += 2) {
            float ax = (float) num(pts.get(i), 0), ay = (float) num(pts.get(i + 1), 0),
                  bx = (float) num(pts.get(i + 2), 0), by = (float) num(pts.get(i + 3), 0);
            if (widths.size() == pts.size() / 2 - 1) {
              paint.setStrokeWidth(Math.round(num(widths.get(i / 2), 1) * 4) / 4f);
              c.drawLine(ax, ay, bx, by, paint);
            } else {
              if (i == 0)
                path.moveTo(ax, ay);
              path.lineTo(bx, by);
            }
          }
          break;
        }
        default:
          continue;
      }
      if (m.get("fill") != null) {
        setup(m.get("fill"), alpha, Paint.Style.FILL, m);
        c.drawPath(path, paint);
      }
      if (m.get("stroke") != null) {
        setup(m.get("stroke"), alpha, Paint.Style.STROKE, m);
        c.drawPath(path, paint);
      }
    }
  }
  Bitmap sessionImage(Map<String, Object> m) {
    String key = s(m, "data");
    boolean remote = key.isEmpty();
    if (remote) {
      // A staged picture is a path on this service (chat.luau), not inline bytes.
      key = s(m, "url");
      if (!key.startsWith("/v1/thread/attachment?"))
        return null;
    }
    Object cached = session.imageCache.get(key);
    if (cached instanceof Bitmap)
      return (Bitmap) cached;
    if (cached instanceof Long until) {
      if (System.currentTimeMillis() < until)
        return null;
      session.imageCache.remove(key);
    } else if (cached != null)
      return null;
    session.imageCache.put(key, true);
    String source = key;
    if (remote)
      HostLog.i("DisplayList", "attachment fetch");
    session.media.execute(() -> {
      Bitmap result = null;
      try {
        byte[] bytes = remote
            ? session.fetchBytes(source)
            : android.util.Base64.decode(source, android.util.Base64.DEFAULT);
        if (bytes != null && bytes.length > 0) {
          BitmapFactory.Options options = new BitmapFactory.Options();
          options.inJustDecodeBounds = true;
          BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
          options.inSampleSize = 1;
          while (Math.max(options.outWidth, options.outHeight) / options.inSampleSize > 4096)
            options.inSampleSize *= 2;
          options.inJustDecodeBounds = false;
          result = BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
          if (result != null && remote)
            HostLog.i("DisplayList", "attachment preview " + result.getWidth() + "x" + result.getHeight());
        }
      } catch (Exception ignored) {
      }
      Bitmap bitmap = result;
      session.main.post(() -> {
        if (bitmap != null) {
          previewWait.remove(source);
          session.imageCache.put(source, bitmap);
        } else {
          int wait = previewWait.getOrDefault(source, 1000);
          previewWait.put(source, Math.min(wait * 2, 30_000));
          session.imageCache.put(source, System.currentTimeMillis() + wait);
          HostLog.w("DisplayList", "could not decode attachment preview");
        }
        if (session.ui != null)
          session.ui.imagesArrived();
      });
    });
    return null;
  }
  static TextPaint textPaint(Map<String, Object> m) {
    TextPaint p = new TextPaint(Paint.ANTI_ALIAS_FLAG);
    p.setTextSize(f(m, "size", 16));
    p.setTypeface(Typeface.create(s(m, "font").equals("mono") ? "monospace" : "sans-serif",
        s(m, "weight").equals("bold") ? Typeface.BOLD : Typeface.NORMAL));
    return p;
  }
  /** A text op's lines: wrapped at width, or on one line when width is not positive. */
  static StaticLayout textLayout(String text, Map<String, Object> m, TextPaint p, float width) {
    int wrap = Math.max(1, (int) (width > 0 ? width : Math.max(1, p.measureText(text) + 1)));
    Layout.Alignment align = s(m, "align").equals("center") ? Layout.Alignment.ALIGN_CENTER
        : s(m, "align").matches("right|trailing")           ? Layout.Alignment.ALIGN_OPPOSITE
                                                            : Layout.Alignment.ALIGN_NORMAL;
    return StaticLayout.Builder.obtain(text, 0, text.length(), p, wrap)
        .setAlignment(align)
        .setIncludePad(false)
        .build();
  }
  /**
   * host.measure_text(text, style, max_width?): the box a text op of this style takes, {width,
   * height, lines, baseline}, from the same paint and line breaking the op is drawn with.
   */
  static Map<String, Object> measureText(String text, Map<String, Object> style, double maxWidth) {
    TextPaint p = textPaint(style);
    StaticLayout layout = textLayout(text, style, p, (float) maxWidth);
    float widest = 0;
    for (int i = 0; i < layout.getLineCount(); i++)
      widest = Math.max(widest, layout.getLineWidth(i));
    return map("width", Math.ceil(widest), "height", (double) layout.getHeight(), "lines",
        (double) layout.getLineCount(), "baseline",
        (double) (layout.getLineCount() > 0 ? layout.getLineBaseline(0) : 0));
  }
}
