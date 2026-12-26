// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.Activity;
import android.content.Context;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.ImageFormat;
import android.graphics.Matrix;
import android.graphics.Rect;
import android.graphics.SurfaceTexture;
import android.graphics.YuvImage;
import android.hardware.camera2.CameraAccessException;
import android.hardware.camera2.CameraCaptureSession;
import android.hardware.camera2.CameraCharacteristics;
import android.hardware.camera2.CameraDevice;
import android.hardware.camera2.CameraManager;
import android.hardware.camera2.CaptureRequest;
import android.hardware.camera2.params.OutputConfiguration;
import android.hardware.camera2.params.SessionConfiguration;
import android.hardware.camera2.params.StreamConfigurationMap;
import android.media.Image;
import android.media.ImageReader;
import android.os.Handler;
import android.os.HandlerThread;
import android.util.Range;
import android.util.Size;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.ScaleGestureDetector;
import android.view.Surface;
import android.view.TextureView;
import android.widget.FrameLayout;
import android.widget.TextView;
import java.io.ByteArrayOutputStream;
import java.lang.ref.WeakReference;
import java.nio.ByteBuffer;
import java.util.Arrays;
import java.util.Base64;
import java.util.Map;

/**
 * The camera, as a view and as frames (the `camera` node and host.camera_frame). It shows what the
 * back camera sees and hands over one frame when asked: a coarse grid of brightness always, and
 * the picture and the words in it when the call asks for them. When a frame is taken, what is
 * done with it and when the camera runs are the module's: this opens the camera while the node is
 * in a visible window and closes it when it is not, so no camera runs behind the app.
 *
 * A pinch changes the zoom at once, for the feel of it, and tells the module the ratio it ended on
 * (`<id>.zoom`); the node's `zoom` is what the module holds. The frame is taken at that zoom, so
 * the picture handed over is the picture shown.
 */
final class CameraNode extends FrameLayout {
  /** The brightness grid's size: enough to see a row of a screen change, small enough to compare. */
  static final int GRID_W = 32, GRID_H = 24;
  /** Both streams fit what every camera must offer beside a preview (CameraDevice, PREVIEW size). */
  static final int MAX_W = 1920, MAX_H = 1080;

  private static WeakReference<CameraNode> live = new WeakReference<>(null);

  String identity;
  private final PadSession session;
  private final TextView fallback;
  private TextureView preview;
  private HandlerThread thread;
  private Handler handler;
  private CameraDevice device;
  private CameraCaptureSession captures;
  private volatile ImageReader reader;
  private Surface previewSurface;
  /** The preview's texture, kept through a rebuild of the tree: the view would drop it on leaving
   * its window and make another, and the camera would be drawing into nothing. */
  private SurfaceTexture held;
  private Size size;
  private int sensorOrientation;
  private Range<Float> zoomRange = new Range<>(1f, 1f);
  private float zoom = 1f;
  private boolean pinching;
  private boolean opening;
  private volatile Ask pending;
  private final ScaleGestureDetector pinch;

  private static final class Ask {
    final Map<String, Object> options;
    final PadSession.Answer answer;
    Ask(Map<String, Object> options, PadSession.Answer answer) {
      this.options = options;
      this.answer = answer;
    }
  }

  CameraNode(Activity activity, PadSession session) {
    super(activity);
    this.session = session;
    setSaveFromParentEnabled(false);
    setBackgroundColor(0xFF000000);
    fallback = new TextView(activity);
    fallback.setGravity(Gravity.CENTER);
    fallback.setTextColor(0xFFFFFFFF);
    addView(fallback);
    pinch = new ScaleGestureDetector(activity, new ScaleGestureDetector.SimpleOnScaleGestureListener() {
      @Override public boolean onScaleBegin(ScaleGestureDetector d) {
        pinching = true;
        return true;
      }
      @Override public boolean onScale(ScaleGestureDetector d) {
        setZoom(zoom * d.getScaleFactor());
        return true;
      }
      @Override public void onScaleEnd(ScaleGestureDetector d) {
        pinching = false;
        CameraNode.this.session.action(identity + ".zoom", (double) zoom);
      }
    });
  }

  static boolean available(Context context) {
    return context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY);
  }

  /** host.camera_frame(options, cb): one frame from the camera that is showing, or why not. */
  static void frame(PadSession session, Map<String, Object> options, PadSession.Answer answer) {
    CameraNode node = live.get();
    if (node == null || node.session != session || node.captures == null
        || !node.isAttachedToWindow() || node.getWindowVisibility() != VISIBLE) {
      answer.error("The camera is not showing.");
      return;
    }
    node.ask(new Ask(options, answer));
  }

  void update(Map<String, Object> node) {
    fallback.setText(s(node, "fallback"));
    if (preview == null && isAttachedToWindow() && getWindowVisibility() == VISIBLE) start();
    float wanted = (float) n(node, "zoom", 1);
    if (device == null) zoom = Math.max(1f, wanted); // held to the camera's range once it is open
    else if (!pinching && Math.abs(wanted - zoom) > 0.005f) setZoom(wanted);
  }

  @Override public boolean onTouchEvent(MotionEvent event) {
    if (event.getPointerCount() > 1 && getParent() != null)
      getParent().requestDisallowInterceptTouchEvent(true);
    pinch.onTouchEvent(event);
    return true;
  }

  private void setZoom(float wanted) {
    float next = Math.max(zoomRange.getLower(), Math.min(zoomRange.getUpper(), wanted));
    if (next == zoom) return;
    zoom = next;
    repeat();
  }

  @Override protected void onAttachedToWindow() {
    super.onAttachedToWindow();
    if (held != null && preview != null && preview.getSurfaceTexture() != held) preview.setSurfaceTexture(held);
    if (getWindowVisibility() == VISIBLE) start();
  }

  @Override protected void onWindowVisibilityChanged(int visibility) {
    super.onWindowVisibilityChanged(visibility);
    if (visibility != VISIBLE) stop();
    else if (isAttachedToWindow()) start();
  }

  @Override protected void onDetachedFromWindow() {
    // A tree rebuild may reparent this node synchronously.
    new Handler(android.os.Looper.getMainLooper()).post(() -> {
      if (!isAttachedToWindow()) stop();
    });
    super.onDetachedFromWindow();
  }

  @Override protected void onLayout(boolean changed, int l, int t, int r, int b) {
    super.onLayout(changed, l, t, r, b);
    place();
  }

  private int displayDegrees() {
    android.view.Display display = getDisplay();
    return display == null ? 0 : display.getRotation() * 90;
  }

  /** How far a frame is turned, clockwise, to stand upright on the display as it is held. */
  static int turn(int sensorOrientation, int displayDegrees) {
    return ((sensorOrientation - displayDegrees) % 360 + 360) % 360;
  }

  /**
   * The preview fits inside the node at the picture's own shape. A TextureView draws the camera's
   * frames upright for a display that is not turned, stretched over the view: for a turned display
   * they are turned back and the stretch undone.
   */
  private void place() {
    if (preview == null || size == null || getWidth() == 0 || getHeight() == 0) return;
    int degrees = displayDegrees();
    boolean sideways = turn(sensorOrientation, degrees) % 180 == 90;
    float w = sideways ? size.getHeight() : size.getWidth(), h = sideways ? size.getWidth() : size.getHeight();
    float scale = Math.min(getWidth() / w, getHeight() / h);
    int vw = Math.max(1, Math.round(w * scale)), vh = Math.max(1, Math.round(h * scale));
    LayoutParams p = (LayoutParams) preview.getLayoutParams();
    if (p.width != vw || p.height != vh) {
      p.width = vw;
      p.height = vh;
      p.gravity = Gravity.CENTER;
      preview.setLayoutParams(p);
    }
    Matrix m = new Matrix();
    if (degrees == 180) {
      m.postRotate(180, vw / 2f, vh / 2f);
    } else if (degrees != 0) {
      m.postRotate(-degrees, vw / 2f, vh / 2f);
      m.postScale(vw / (float) vh, vh / (float) vw, vw / 2f, vh / 2f);
    }
    preview.setTransform(m);
  }

  private void start() {
    if (preview != null || opening) return;
    if (getContext().checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED)
      return;
    opening = true;
    thread = new HandlerThread("camera");
    thread.start();
    handler = new Handler(thread.getLooper());
    TextureView view = new TextureView(getContext());
    preview = view;
    addView(view, new LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT, Gravity.CENTER));
    fallback.setVisibility(GONE);
    view.setSurfaceTextureListener(new TextureView.SurfaceTextureListener() {
      @Override public void onSurfaceTextureAvailable(SurfaceTexture texture, int w, int h) {
        if (held == null) {
          held = texture;
          open(texture);
        }
      }
      @Override public void onSurfaceTextureSizeChanged(SurfaceTexture texture, int w, int h) {
        place();
      }
      @Override public boolean onSurfaceTextureDestroyed(SurfaceTexture texture) {
        return texture != held;
      }
      @Override public void onSurfaceTextureUpdated(SurfaceTexture texture) {}
    });
  }

  /** The largest size at most MAX_W by MAX_H, a 4:3 one first: a screen fills more of it. */
  static Size choose(Size[] sizes) {
    Size best = null;
    boolean bestWide = true;
    for (Size s : sizes) {
      if (s.getWidth() > MAX_W || s.getHeight() > MAX_H) continue;
      boolean wide = s.getWidth() * 3 != s.getHeight() * 4;
      long area = (long) s.getWidth() * s.getHeight();
      if (best == null || (bestWide && !wide)
          || (wide == bestWide && area > (long) best.getWidth() * best.getHeight())) {
        best = s;
        bestWide = wide;
      }
    }
    return best;
  }

  private void open(SurfaceTexture texture) {
    if (device != null || preview == null) return;
    CameraManager manager = (CameraManager) getContext().getSystemService(Context.CAMERA_SERVICE);
    try {
      String chosen = null;
      CameraCharacteristics facts = null;
      for (String id : manager.getCameraIdList()) {
        CameraCharacteristics c = manager.getCameraCharacteristics(id);
        Integer facing = c.get(CameraCharacteristics.LENS_FACING);
        boolean back = facing != null && facing == CameraCharacteristics.LENS_FACING_BACK;
        if (chosen == null || back) {
          chosen = id;
          facts = c;
        }
        if (back) break;
      }
      StreamConfigurationMap streams =
          facts == null ? null : facts.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP);
      Size picked = streams == null ? null : choose(streams.getOutputSizes(ImageFormat.YUV_420_888));
      if (chosen == null || picked == null) {
        failed("This device has no camera Jevons can use.");
        return;
      }
      size = picked;
      Integer orientation = facts.get(CameraCharacteristics.SENSOR_ORIENTATION);
      sensorOrientation = orientation == null ? 90 : orientation;
      Range<Float> range = facts.get(CameraCharacteristics.CONTROL_ZOOM_RATIO_RANGE);
      // Below 1 is a wider lens, which makes a screen smaller: never wanted here.
      if (range != null) zoomRange = new Range<>(Math.max(1f, range.getLower()), Math.max(1f, range.getUpper()));
      zoom = Math.max(zoomRange.getLower(), Math.min(zoomRange.getUpper(), zoom));
      texture.setDefaultBufferSize(picked.getWidth(), picked.getHeight());
      previewSurface = new Surface(texture);
      ImageReader current = ImageReader.newInstance(picked.getWidth(), picked.getHeight(), ImageFormat.YUV_420_888, 2);
      reader = current;
      current.setOnImageAvailableListener(this::taken, handler);
      place();
      manager.openCamera(chosen, new CameraDevice.StateCallback() {
        @Override public void onOpened(CameraDevice camera) {
          onMain(() -> opened(camera, current));
        }
        @Override public void onDisconnected(CameraDevice camera) {
          camera.close();
          onMain(() -> {
            if (reader == current) failed("Another app took the camera.");
          });
        }
        @Override public void onError(CameraDevice camera, int error) {
          camera.close();
          onMain(() -> {
            if (reader == current) failed("The camera did not open.");
          });
        }
      }, handler);
    } catch (CameraAccessException | SecurityException | IllegalArgumentException problem) {
      failed("The camera did not open.");
    }
  }

  private void opened(CameraDevice camera, ImageReader current) {
    if (preview == null || reader != current) {
      camera.close();
      return;
    }
    device = camera;
    try {
      camera.createCaptureSession(new SessionConfiguration(SessionConfiguration.SESSION_REGULAR,
          Arrays.asList(new OutputConfiguration(previewSurface), new OutputConfiguration(reader.getSurface())),
          handler::post, new CameraCaptureSession.StateCallback() {
            @Override public void onConfigured(CameraCaptureSession s) {
              onMain(() -> {
                if (device != camera) {
                  s.close();
                  return;
                }
                captures = s;
                opening = false;
                live = new WeakReference<>(CameraNode.this);
                repeat();
                session.action(identity + ".ready", map("zoom", (double) zoom,
                    "zoom_max", (double) zoomRange.getUpper()));
              });
            }
            @Override public void onConfigureFailed(CameraCaptureSession s) {
              onMain(() -> {
                if (device == camera) failed("The camera did not start.");
              });
            }
          }));
    } catch (CameraAccessException | IllegalArgumentException | IllegalStateException problem) {
      failed("The camera did not start.");
    }
  }

  private CaptureRequest.Builder request(boolean frame) throws CameraAccessException {
    CaptureRequest.Builder b = device.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW);
    b.addTarget(previewSurface);
    if (frame) b.addTarget(reader.getSurface());
    b.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE);
    b.set(CaptureRequest.CONTROL_ZOOM_RATIO, zoom);
    return b;
  }

  private void repeat() {
    if (captures == null || device == null) return;
    try {
      captures.setRepeatingRequest(request(false).build(), null, handler);
    } catch (CameraAccessException | IllegalStateException | IllegalArgumentException problem) {
      failed("The camera stopped.");
    }
  }

  private void ask(Ask ask) {
    if (pending != null) {
      ask.answer.error("The previous camera frame is still pending.");
      return;
    }
    pending = ask;
    try {
      captures.capture(request(true).build(), null, handler);
    } catch (CameraAccessException | IllegalStateException | IllegalArgumentException problem) {
      refuse("The camera stopped.");
    }
  }

  private void refuse(String why) {
    Ask ask = pending;
    pending = null;
    if (ask != null) ask.answer.error(why);
  }

  /** On the camera thread, read only luma for a grid-only request. */
  private void taken(ImageReader from) {
    Ask ask = pending;
    if (from != reader) return;
    try (Image image = from.acquireLatestImage()) {
      if (image == null || ask == null) return;
      int w = image.getWidth(), h = image.getHeight();
      Image.Plane y = image.getPlanes()[0];
      String grid = grid(y.getBuffer(), y.getRowStride(), w, h);
      boolean picture = yes(ask.options.get("image")) || yes(ask.options.get("text"));
      byte[] nv21 = picture ? nv21(image) : null;
      int turn = picture ? turn(sensorOrientation, displayDegrees()) : 0;
      float at = zoom;
      onMain(() -> {
        if (from != reader || pending != ask) return;
        pending = null;
        if (picture)
          session.media.execute(() -> answer(ask, nv21, w, h, turn, grid, at));
        else
          ask.answer.send(gridAndZoom(grid, at));
      });
    } catch (RuntimeException | OutOfMemoryError problem) {
      onMain(() -> {
        if (from == reader && pending == ask)
          refuse("The camera frame could not be read.");
      });
    }
  }

  private static Map<String, Object> gridAndZoom(String grid, float zoom) {
    return map("grid", grid, "grid_width", GRID_W, "grid_height", GRID_H, "zoom", (double) zoom);
  }

  /** The Y plane averaged into GRID_W by GRID_H cells, two hex digits a cell, row by row. */
  static String grid(ByteBuffer y, int rowStride, int w, int h) {
    StringBuilder out = new StringBuilder(GRID_W * GRID_H * 2);
    for (int gy = 0; gy < GRID_H; gy++) {
      for (int gx = 0; gx < GRID_W; gx++) {
        int x0 = gx * w / GRID_W, x1 = (gx + 1) * w / GRID_W, y0 = gy * h / GRID_H, y1 = (gy + 1) * h / GRID_H;
        int sx = Math.max(1, (x1 - x0) / 6), sy = Math.max(1, (y1 - y0) / 6);
        long sum = 0;
        int count = 0;
        for (int py = y0; py < y1; py += sy)
          for (int px = x0; px < x1; px += sx) {
            int at = py * rowStride + px;
            if (at < y.limit()) {
              sum += y.get(at) & 0xFF;
              count++;
            }
          }
        int v = count == 0 ? 0 : (int) (sum / count);
        out.append(Character.forDigit(v >> 4, 16)).append(Character.forDigit(v & 15, 16));
      }
    }
    return out.toString();
  }

  private static byte[] nv21(Image image) {
    int w = image.getWidth(), h = image.getHeight();
    byte[] out = new byte[w * h * 3 / 2];
    Image.Plane[] planes = image.getPlanes();
    ByteBuffer y = planes[0].getBuffer(), u = planes[1].getBuffer(), v = planes[2].getBuffer();
    int yStride = planes[0].getRowStride();
    for (int row = 0; row < h; row++) {
      y.position(row * yStride);
      y.get(out, row * w, Math.min(w, y.remaining()));
    }
    int cStride = planes[1].getRowStride(), cStep = planes[1].getPixelStride();
    int at = w * h;
    for (int row = 0; row < h / 2; row++)
      for (int col = 0; col < w / 2; col++) {
        int from = row * cStride + col * cStep;
        out[at++] = from < v.limit() ? v.get(from) : (byte) 128;
        out[at++] = from < u.limit() ? u.get(from) : (byte) 128;
      }
    return out;
  }

  /** Off the camera's thread: the picture upright, its words, and the JPEG at the size asked. */
  private void answer(Ask ask, byte[] nv21, int w, int h, int turn, String grid, float at) {
    Map<String, Object> out = gridAndZoom(grid, at);
    boolean image = yes(ask.options.get("image")), text = yes(ask.options.get("text"));
    Bitmap upright;
    try {
      ByteArrayOutputStream whole = new ByteArrayOutputStream();
      new YuvImage(nv21, ImageFormat.NV21, w, h, null).compressToJpeg(new Rect(0, 0, w, h), 95, whole);
      byte[] bytes = whole.toByteArray();
      Bitmap decoded = BitmapFactory.decodeByteArray(bytes, 0, bytes.length);
      if (decoded == null) throw new IllegalStateException("no picture");
      if (turn != 0) {
        Matrix m = new Matrix();
        m.postRotate(turn);
        upright = Bitmap.createBitmap(decoded, 0, 0, decoded.getWidth(), decoded.getHeight(), m, true);
        decoded.recycle();
      } else {
        upright = decoded;
      }
    } catch (RuntimeException | OutOfMemoryError problem) {
      ask.answer.error("The camera's frame could not be read.");
      return;
    }
    Runnable finish = () -> {
      try {
        if (image) {
          double most = Math.max(10000, n(ask.options, "max_pixels", 1000000));
          int quality = (int) Math.max(30, Math.min(95, n(ask.options, "quality", 70)));
          double area = (double) upright.getWidth() * upright.getHeight();
          Bitmap sized = upright;
          if (area > most) {
            double k = Math.sqrt(most / area);
            sized = Bitmap.createScaledBitmap(upright, Math.max(1, (int) (upright.getWidth() * k)),
                Math.max(1, (int) (upright.getHeight() * k)), true);
          }
          ByteArrayOutputStream jpeg = new ByteArrayOutputStream();
          sized.compress(Bitmap.CompressFormat.JPEG, quality, jpeg);
          out.put("data", Base64.getEncoder().encodeToString(jpeg.toByteArray()));
          out.put("mime", "image/jpeg");
          out.put("bytes", jpeg.size());
          out.put("width", sized.getWidth());
          out.put("height", sized.getHeight());
        }
        ask.answer.send(out);
      } catch (RuntimeException | OutOfMemoryError problem) {
        ask.answer.error("The camera's frame could not be kept.");
      }
    };
    if (!text) {
      finish.run();
      return;
    }
    TextReader.read(upright, lines -> {
      if (lines != null) {
        out.put("lines", lines);
        out.put("read_width", upright.getWidth());
        out.put("read_height", upright.getHeight());
      } else {
        out.put("text_error", true);
      }
      session.media.execute(finish);
    });
  }

  private void onMain(Runnable r) {
    session.main.post(r);
  }

  private void failed(String why) {
    stop();
    fallback.setText(why);
    session.action(identity + ".failed", why);
  }

  void stop() {
    if (live.get() == this) live = new WeakReference<>(null);
    opening = false;
    refuse("The camera stopped.");
    CameraCaptureSession s = captures;
    CameraDevice d = device;
    ImageReader r = reader;
    HandlerThread t = thread;
    captures = null;
    device = null;
    reader = null;
    thread = null;
    handler = null;
    try {
      if (s != null) s.close();
    } catch (RuntimeException gone) {
      // The camera service had already ended it.
    }
    if (d != null) d.close();
    if (r != null) r.close();
    if (previewSurface != null) previewSurface.release();
    previewSurface = null;
    if (held != null) held.release();
    held = null;
    if (t != null) t.quitSafely();
    if (preview != null) {
      removeView(preview);
      preview = null;
    }
    fallback.setVisibility(VISIBLE);
  }
}
