// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.app.Activity;
import android.app.Dialog;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Handler;
import android.os.Looper;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Base64;
import java.util.Iterator;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/**
 * What the owner reads before a fingerprint (docs/design/step-up.md): this host's own screen,
 * drawn from the bytes that are about to be signed and from nothing else. The challenge holds
 * the summary and the SHA-256 of its detail; the detail is the lines here. So every line the
 * owner is shown is inside what the key signs, and nothing a bundle draws stands between the
 * two: a module cannot show one message and have another signed.
 *
 * <p>One step (owner, 2026-12-24): the words and the fingerprint are on this one screen, and
 * there is never a Confirm or Continue before the fingerprint, for any action. The system's
 * prompt rises by itself, after a pause that is not a step: nothing is tapped in it.
 *
 * <p>The one rule, held by Gate and by nothing else: the prompt is asked for only once the
 * whole detail has been laid out clear of the part of the display the system's sheet takes
 * (place: the words' rectangle and the sheet's do not meet, and the end of the words has been
 * on screen), and it has been so, in front and unchanged, for SETTLE_MS. A screen that is up
 * is not a screen that has been read.
 *
 * <p>This screen offers Cancel and nothing that approves.
 *
 * <p>A detail that cannot be drawn whole is not signed: more than sixteen lines, a line that
 * is not exactly a label with one of a text, a block of words or a picture, a character that
 * does not show, a picture that does not decode. Nothing is tidied for the screen.
 */
final class StepUpConfirm {
  static final int MAX_LINES = 16, MAX_LABEL = 64, MAX_TEXT = 512, MAX_BLOCK = 64 << 10, MAX_IMAGE = 256 << 10;
  /**
   * How long the words are in view, their end seen, before the prompt: every action, whether
   * they fit or were scrolled. Without it a finger resting on a side sensor, or a face, signs in
   * the frame the screen appears, and a slip on the card's button cannot be stopped. It is the
   * pause the screen had before the one-step change, long enough to see what came up and reach
   * Cancel; the screen says the prompt is coming meanwhile. It is not a step: there is nothing
   * to tap.
   */
  static final long SETTLE_MS = 1000;
  /**
   * Where the system draws its prompt, as measured on the Android 17 emulator of a folding
   * Pixel (the owner's Fold is one), on both displays, in all four rotations, with a one line
   * and a 200 byte summary, at text sizes 1.0 and 1.3 (scripts/android_step_up_journey.py,
   * panel_clear, measures it again on every run and fails when the sheet is outside this):
   *
   * <ul>
   * <li>a display at least LARGE_DP on its shorter side, or one held upright: a sheet against
   * the bottom of the display, at most SHEET_WIDTH_DP wide, as tall as its words make it
   * (sheetDp);
   * <li>a smaller display on its side: a panel the whole height of the display and
   * SHEET_WIDTH_DP wide, against the left or the right edge, which leaves the words a third of
   * a line each.
   * </ul>
   *
   * The system's own rule (SystemUI, PromptViewModel.position and DisplayStateRepository) agrees
   * with that and says more than the emulator showed: on a display that is not large, a quarter
   * turn puts the panel at the right or the left, and upside down puts the sheet at the TOP on a
   * device whose fingerprint sensor is under the screen. The emulator's is not, so its sheet
   * stayed at the bottom there; an app is not told where the sensor is. So a display that is
   * not large and is turned at all (turned) is given no room.
   *
   * Another maker's prompt has not been measured. The three-button bar was measured once; its height is added.
   */
  static final int LARGE_DP = 600, SHEET_WIDTH_DP = 640;
  /** A display this close above LARGE_DP is not counted as large: the system's own sum may round the other way. */
  static final int LARGE_GUARD_DP = 16;
  /** The least height the words are given. With less there is nothing to read them in. */
  static final int MIN_WORDS_DP = 120;

  /**
   * The most the system's bottom sheet is tall, in dp, for a title of that many lines and a
   * description (the summary) of that many, at that text size. What does not change with the
   * words is 416 (the mark, the hint, Cancel, the app's badge, the sheet's own margins); a line
   * of the title is 33 sp and one of the description 21 sp, and 45 sp is the app's name and a
   * margin for error that grows with the text. The measured sheets were 28 to 71 dp shorter.
   * Text smaller than 1.0 is counted as 1.0.
   */
  static float sheetDp(float fontScale, int titleLines, int descriptionLines) {
    return 416 + Math.max(1, fontScale) * (45 + 33 * Math.max(1, titleLines) + 21 * Math.max(1, descriptionLines));
  }

  /**
   * The part of a display of w by h pixels the system's prompt may take, {left, top, right,
   * bottom}: the band against the bottom that a sheet of sheetDp is in, across the whole width
   * (where in it the sheet sits is the system's own), or the whole display where the prompt is
   * a side panel, which may be on either side, or a sheet that may be at the top. turned: the
   * system counts the display as turned from upright (turned). The system chooses by that,
   * which is not the same as being wider than tall on every device, so either counts.
   */
  static int[] sheet(int w, int h, float density, float sheetDp, boolean turned) {
    boolean large = Math.min(w, h) >= (LARGE_DP + LARGE_GUARD_DP) * density;
    if (!large && (w > h || turned))
      return new int[] {0, 0, w, h};
    return new int[] {0, Math.max(0, h - (int) Math.ceil(sheetDp * density)), w, h};
  }

  /**
   * Whether the system counts a display at that rotation (Surface.ROTATION_0 to _270) as turned
   * from upright, as its prompt does: any rotation but none. reversed is the device's
   * config_reverseDefaultRotation, for which the system counts one quarter on.
   */
  static boolean turned(int rotation, boolean reversed) {
    return (reversed ? (rotation + 1) % 4 : rotation) != 0;
  }

  /** Whether two rectangles, each {left, top, right, bottom}, share any point. An empty one shares none. */
  static boolean meet(int[] a, int[] b) {
    return a[0] < a[2] && a[1] < a[3] && b[0] < b[2] && b[1] < b[3] && a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3];
  }

  /**
   * Where the words are against the system's prompt: CLEAR, or why they cannot be kept clear.
   * UNDER_WINDOW: the window does not take the display's whole height. TURNED: the display is
   * turned, or wider than tall, and the prompt leaves the words no room, beside them, below or
   * above; held upright it has more to leave. CRAMPED: the display is upright and there is
   * still no room.
   */
  static final int CLEAR = 0, UNDER_WINDOW = 1, TURNED = 2, CRAMPED = 3;

  /**
   * The one test of where things are, on rectangles alone: the window's, the display's, the
   * words' (the scrolled column's room, as it is laid out) and the system's prompt's (sheet),
   * each {left, top, right, bottom} in the display's pixels. Clear when the window takes the
   * display's whole height, the words have minWords of height, and the words' rectangle and the
   * prompt's do not meet. Nothing here knows of a fold or a posture: a display the prompt
   * leaves no room on is refused whatever it is called. turned (turned) only chooses which of
   * the two sentences the owner is given.
   */
  static int place(int[] window, int[] display, int[] words, int[] sheet, int minWords, boolean turned) {
    if (!wholeHeight(window[1], window[3], display[1], display[3]))
      return UNDER_WINDOW;
    if (words[3] - words[1] >= minWords && !meet(words, sheet))
      return CLEAR;
    return turned || display[2] - display[0] > display[3] - display[1] ? TURNED : CRAMPED;
  }

  /**
   * Lab aid, lab builds only (BuildConfig.LAB, the app a journey installs; the owner's is not
   * one, debuggable or not): `settings put global jevons_step_up_settle_ms N` makes the screen
   * wait at least N milliseconds before the prompt, so a journey can act inside the wait (leave
   * the app, rotate, open something over the screen). Never shorter than without it and never
   * longer than MAX_SETTLE_MS.
   */
  static final String SETTLE_KNOB = "jevons_step_up_settle_ms";
  static final long MAX_SETTLE_MS = 60_000;

  /** The pause before the prompt, given whether this is a lab build and what the knob says (0 when unset). */
  static long settleMs(boolean lab, long knob) {
    return lab ? Math.min(MAX_SETTLE_MS, Math.max(SETTLE_MS, knob)) : SETTLE_MS;
  }

  private static long settleMs(Activity activity) {
    long knob = BuildConfig.LAB ? android.provider.Settings.Global.getLong(activity.getContentResolver(), SETTLE_KNOB, 0) : 0;
    return settleMs(BuildConfig.LAB, knob);
  }

  /**
   * Whether a window from windowTop to windowBottom takes the whole height of a display from
   * displayTop to displayBottom. The system places its sheet against the display, not the
   * window, and this screen keeps the display's bottom for it: a window that ends higher, or
   * starts lower, has that room somewhere else.
   */
  static boolean wholeHeight(int windowTop, int windowBottom, int displayTop, int displayBottom) {
    return windowTop <= displayTop && windowBottom >= displayBottom;
  }

  private static int[] box(android.graphics.Rect r) {
    return new int[] {r.left, r.top, r.right, r.bottom};
  }

  private static String said(int[] box) {
    return "[" + box[0] + "," + box[1] + "][" + box[2] + "," + box[3] + "]";
  }

  /** How many lines the system's prompt draws the words on, in a column of that width: its own measure, with this device's fonts. */
  private static int lines(Activity activity, String words, float sp, int width) {
    android.text.TextPaint paint = new android.text.TextPaint(android.graphics.Paint.ANTI_ALIAS_FLAG);
    paint.setTextSize(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, sp, activity.getResources().getDisplayMetrics()));
    return android.text.StaticLayout.Builder.obtain(words, 0, words.length(), paint, Math.max(1, width)).build().getLineCount();
  }

  /**
   * The system's prompt for this title and summary on the display the activity is on (sheet),
   * in the display's pixels. The prompt's column is taken as narrower than it was measured (its
   * margins were 24 or 32 dp a side), so that a line it breaks is never one fewer here. The
   * navigation bar's height is added to the sheet's: the sheets were measured with the gesture
   * bar, and a taller bar (three buttons) may lift the sheet by as much.
   */
  private static int[] sheet(Activity activity, int[] display, String title, String summary, boolean turned) {
    float density = activity.getResources().getDisplayMetrics().density;
    float fontScale = activity.getResources().getConfiguration().fontScale;
    int w = display[2] - display[0], h = display[3] - display[1];
    int column = Math.min(w, Math.round(SHEET_WIDTH_DP * density)) - Math.round(88 * density);
    int bar = activity.getWindowManager().getMaximumWindowMetrics().getWindowInsets().getInsets(WindowInsets.Type.navigationBars()).bottom;
    float tall = sheetDp(fontScale, lines(activity, title, 24, column), lines(activity, summary, 14, column)) + Math.max(0, bar) / density;
    int[] sheet = sheet(w, h, density, tall, turned);
    return new int[] {display[0] + sheet[0], display[1] + sheet[1], display[0] + sheet[2], display[1] + sheet[3]};
  }

  /** Whether the system counts the display the activity is on as turned from upright (turned). */
  private static boolean turned(Activity activity) {
    int rotation = activity.getDisplay() == null ? android.view.Surface.ROTATION_0 : activity.getDisplay().getRotation();
    // The system's own setting, which has no public name. A device without it is not reversed.
    int id = android.content.res.Resources.getSystem().getIdentifier("config_reverseDefaultRotation", "bool", "android");
    return turned(rotation, id != 0 && android.content.res.Resources.getSystem().getBoolean(id));
  }

  /** The longest side a picture is decoded to. */
  private static final int MAX_SIDE = 2048;

  private StepUpConfirm() {}

  /** One line of a detail: a label over a text (one line), a block (words over lines) or a picture's bytes. */
  static final class Line {
    final String label, text, block;
    final byte[] image;

    Line(String label, String text, String block, byte[] image) {
      this.label = label;
      this.text = text;
      this.block = block;
      this.image = image;
    }
  }

  /**
   * Whether a character does not show, or changes how what is beside it reads: a control
   * character other than tab and line feed, soft hyphen, a zero-width or joining character, a
   * bidirectional mark or override, an invisible operator, a filler, a variation selector
   * other than the text and emoji ones, a tag character, a private-use or replacement
   * character, a surrogate on its own. By code point, not by a Unicode table that differs from
   * one runtime to the next: the service (stepup.go, stepUpHidden), the Signal sender and the
   * iOS host hold the same list (internal/service/testdata/outbound-vectors.json, hidden).
   */
  static boolean hidden(int cp) {
    return cp <= 0x08 || (cp >= 0x0B && cp <= 0x1F) || (cp >= 0x7F && cp <= 0x9F) || cp == 0xAD || cp == 0x34F
        || (cp >= 0x600 && cp <= 0x605) || cp == 0x61C || cp == 0x6DD || cp == 0x70F || (cp >= 0x890 && cp <= 0x891) || cp == 0x8E2
        || (cp >= 0x115F && cp <= 0x1160) || (cp >= 0x17B4 && cp <= 0x17B5) || (cp >= 0x180B && cp <= 0x180F)
        || (cp >= 0x200B && cp <= 0x200F) || (cp >= 0x2028 && cp <= 0x202E) || (cp >= 0x2060 && cp <= 0x206F) || cp == 0x3164
        || (cp >= 0xD800 && cp <= 0xDFFF) || (cp >= 0xE000 && cp <= 0xF8FF) || (cp >= 0xFE00 && cp <= 0xFE0D) || cp == 0xFEFF || cp == 0xFFA0
        || (cp >= 0xFFF0 && cp <= 0xFFFF) || cp == 0x110BD || cp == 0x110CD || (cp >= 0x13430 && cp <= 0x1343F)
        || (cp >= 0x1BCA0 && cp <= 0x1BCA3) || (cp >= 0x1D173 && cp <= 0x1D17A) || cp >= 0xE0000;
  }

  /** Whether every character of the words shows. Tabs and line feeds are the words' own. */
  static boolean shownWhole(String words) {
    for (int i = 0; i < words.length();) {
      int cp = words.codePointAt(i);
      if (hidden(cp))
        return false;
      i += Character.charCount(cp);
    }
    return true;
  }

  private static boolean blank(String words) {
    for (int i = 0; i < words.length();) {
      int cp = words.codePointAt(i);
      if (!Character.isWhitespace(cp) && !Character.isSpaceChar(cp))
        return false;
      i += Character.charCount(cp);
    }
    return true;
  }

  /**
   * Reads a detail's lines, or answers null for one this screen cannot show whole. shown is
   * the text the challenge holds the digest of (StepUp.Challenge.shows is checked first).
   */
  static List<Line> lines(String shown) {
    if (shown == null)
      return null;
    try {
      JSONArray array = new JSONArray(shown);
      if (array.length() > MAX_LINES)
        return null;
      List<Line> lines = new ArrayList<>();
      for (int i = 0; i < array.length(); i++) {
        Object item = array.get(i);
        if (!(item instanceof JSONObject))
          return null;
        JSONObject o = (JSONObject) item;
        String text = null, block = null;
        byte[] image = null;
        int kinds = 0;
        for (Iterator<String> keys = o.keys(); keys.hasNext();) {
          String key = keys.next();
          Object value = o.get(key);
          if (!(value instanceof String))
            return null;
          String v = (String) value;
          switch (key) {
            case "label":
              break;
            case "text":
              if (!StepUp.Challenge.value(v, MAX_TEXT))
                return null;
              text = v;
              kinds++;
              break;
            case "block":
              if (blank(v) || v.getBytes(StandardCharsets.UTF_8).length > MAX_BLOCK || !shownWhole(v))
                return null;
              block = v;
              kinds++;
              break;
            case "image":
              image = Base64.getDecoder().decode(v);
              if (image.length == 0 || image.length > MAX_IMAGE)
                return null;
              kinds++;
              break;
            default:
              // A line with something this screen would not draw.
              return null;
          }
        }
        Object label = o.opt("label");
        if (!(label instanceof String) || !StepUp.Challenge.value((String) label, MAX_LABEL) || kinds != 1)
          return null;
        lines.add(new Line((String) label, text, block, image));
      }
      return lines;
    } catch (Exception notLines) {
      return null;
    }
  }

  /**
   * Whether a scrolled column of content pixels, in a viewport of viewport pixels scrolled to
   * scrollY, shows its end: all of it fits, or it is scrolled to within a pixel of the bottom. A
   * column not laid out yet (no viewport, or no content) has not been seen.
   */
  static boolean atEnd(int scrollY, int viewport, int content) {
    return viewport > 0 && content > 0 && (content <= viewport || scrollY + viewport >= content - 1);
  }

  /**
   * The one gate every fingerprint prompt passes, and the one place the rule of this screen is
   * held: the prompt is asked for only once the words are where the owner can read them
   * (visible: the screen in its window, that window the one in front, the words clear of where
   * the system's prompt comes, and their end on screen as they are laid out now) and have been so,
   * unchanged, for SETTLE_MS (settled). Words that fit and words that had to be scrolled go
   * through the same two tests. Nothing but ask leads to the prompt. Held apart from the views
   * so that it can be tested whole.
   *
   * <p>Each change answers whether to time the settle from now: the words have just become
   * visible, or what is drawn or its room has changed while they were.
   */
  static final class Gate {
    /**
     * Where the screen is: up and waiting, the fingerprint asked for (still up), gone, gone
     * because the challenge's time ran out, gone because the words could not be kept clear of
     * the system's prompt (where says how: a place other than CLEAR).
     */
    static final int UP = 0, ASKING = 1, GONE = 2, LAPSED = 3, REFUSED = 4;
    int where = CLEAR;
    /**
     * The screen was in front and then was not, before the prompt was asked for. The approval
     * is over: a prompt never rises by itself after whatever came over the words, and there is
     * no button that would raise one.
     */
    boolean broken;
    boolean attached, focused, clear, settled, read, tall;
    int ended = UP;
    private int viewport = -1, content = -1;
    private boolean told;

    /** Whether the words are where the owner can read them now. */
    boolean visible() {
      return ended == UP && !broken && attached && focused && clear && read;
    }
    /** Whether the fingerprint may be asked for now. */
    boolean ready() {
      return visible() && settled;
    }
    /** Whether the fingerprint is to be asked for now. True once at most: the screen is ASKING from then on. */
    boolean ask() {
      if (!ready())
        return false;
      ended = ASKING;
      return true;
    }
    private boolean changed(boolean was, boolean moved) {
      if (ended == ASKING)
        return false;
      if (!visible()) {
        settled = false;
        return false;
      }
      if (was && !moved)
        return false;
      settled = false;
      return true;
    }
    /** The screen's window came or went. A screen out of its window has not been up at all. */
    boolean attach(boolean is) {
      boolean was = visible();
      attached = is;
      return changed(was, false);
    }
    /**
     * The window came to the front or left it. Leaving the front before the prompt was asked
     * for breaks the approval (broken).
     */
    boolean focus(boolean has) {
      boolean was = visible();
      if (!has && focused && ended == UP)
        broken = true;
      focused = has;
      return changed(was, false);
    }
    /**
     * Where the words are against the system's prompt (place). Anywhere but clear of it ends
     * the approval (REFUSED, and where): the caller takes the screen down, and says why.
     */
    boolean placed(int place) {
      boolean was = visible();
      clear = place == CLEAR;
      if (!clear && ended == UP) {
        ended = REFUSED;
        where = place;
      }
      return changed(was, false);
    }
    /** The settle's time has passed: it counts only for words that are visible still. */
    void settle() {
      if (visible())
        settled = true;
    }
    /**
     * The column was laid out or scrolled. Its end counts as seen only for the layout it was
     * seen in: when what is drawn grows, or its room shrinks, it is asked again.
     */
    boolean laid(int scrollY, int viewport, int content) {
      boolean was = visible();
      if (viewport > 0 && content > viewport)
        tall = true;
      boolean end = atEnd(scrollY, viewport, content);
      boolean moved = viewport != this.viewport || content != this.content;
      if (moved) {
        this.viewport = viewport;
        this.content = content;
        read = end;
      } else if (end) {
        read = true;
      }
      return changed(was, moved);
    }
    /** The challenge's time ran out. Answers whether the screen was still up to be taken down for it. */
    boolean lapse() {
      if (ended != UP && ended != ASKING)
        return false;
      ended = LAPSED;
      return true;
    }
    /**
     * The screen went, however it went. Answers 0 when that has been told already, else GONE,
     * LAPSED or REFUSED: what the caller is told, once.
     */
    int leave() {
      if (told)
        return 0;
      told = true;
      attached = false;
      settled = false;
      ended = ended == LAPSED || ended == REFUSED ? ended : GONE;
      return ended;
    }
    boolean gone() {
      return told;
    }
  }

  private interface Focus {
    void changed(boolean has);
  }

  /** A key's name (the SHA-256 of its DER, hex) in groups of four, as the Mac shows it. */
  static String groups(String name) {
    StringBuilder out = new StringBuilder();
    for (int i = 0; i < name.length(); i += 4) {
      if (i > 0)
        out.append(' ');
      out.append(name, i, Math.min(i + 4, name.length()));
    }
    return out.toString();
  }

  private static Bitmap picture(byte[] bytes) {
    BitmapFactory.Options bounds = new BitmapFactory.Options();
    bounds.inJustDecodeBounds = true;
    BitmapFactory.decodeByteArray(bytes, 0, bytes.length, bounds);
    if (bounds.outWidth < 1 || bounds.outHeight < 1)
      return null;
    BitmapFactory.Options options = new BitmapFactory.Options();
    options.inSampleSize = 1;
    while (Math.max(bounds.outWidth, bounds.outHeight) / options.inSampleSize > MAX_SIDE)
      options.inSampleSize *= 2;
    try {
      return BitmapFactory.decodeByteArray(bytes, 0, bytes.length, options);
    } catch (OutOfMemoryError tooLarge) {
      return null;
    }
  }

  private static int dp(Activity activity, float v) {
    return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, v, activity.getResources().getDisplayMetrics()));
  }

  private static TextView words(Activity activity, String said, float size, boolean bold) {
    TextView view = new TextView(activity);
    view.setText(said);
    view.setTextSize(TypedValue.COMPLEX_UNIT_SP, size);
    if (bold)
      view.setTypeface(Typeface.DEFAULT_BOLD);
    return view;
  }

  private static void add(LinearLayout column, View view, int top) {
    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
    params.topMargin = top;
    column.addView(view, params);
  }

  /**
   * Shows the screen: the heading for the action, the challenge's own summary, and every line
   * of its detail, all of it readable by scrolling. The fingerprint is asked for (confirmed)
   * only through Gate, and by itself, SETTLE_MS after the words are in view, so what is drawn
   * below the first screenful (the rest of a message or a file, a command) is approved too. No
   * sooner than notBefore (uptime milliseconds: StepUp.Touches). A screen that loses the front
   * before the prompt is asked for is cancelled, and so is one whose window is taken away (the
   * activity is rebuilt for a rotation or a fold, or ends), with any prompt over it. A screen
   * whose words cannot be kept clear of the system's prompt (place: a split screen or a pop-up
   * window, a small display on its side, a display with no room left) is refused: windowed is
   * run, with which.
   * No other app's window is drawn over it, and a touch that came through one is not taken.
   * Answers false, having shown nothing, when there is no window to show it in or a picture
   * does not decode: then nothing is signed.
   * confirmed is run at most once, on the main thread, and the screen stays up behind the
   * prompt it asks for: the caller takes it down with stop's runnable when the fingerprint
   * has answered. After that, or instead of it, exactly one of cancelled, lapsed and windowed
   * is run when the screen goes: lapsed when the challenge's time ran out with it still up,
   * windowed when the words could not be kept clear of the system's prompt, cancelled for
   * anything else (Cancel, back, stop's runnable). A caller that has its answer by then
   * ignores it.
   */
  static boolean show(Activity activity, String heading, String summary, List<Line> lines, long expires, long notBefore,
      java.util.function.Consumer<Runnable> stop, Runnable confirmed, Runnable cancelled, Runnable lapsed, java.util.function.IntConsumer windowed) {
    if (activity == null || activity.isFinishing() || activity.isDestroyed())
      return false;
    List<Bitmap> pictures = new ArrayList<>();
    for (Line line : lines) {
      Bitmap bitmap = line.image == null ? null : picture(line.image);
      if (line.image != null && bitmap == null)
        return false;
      pictures.add(bitmap);
    }
    Dialog dialog = new Dialog(activity, android.R.style.Theme_DeviceDefault_DayNight);
    dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
    int pad = dp(activity, 20);

    LinearLayout column = new LinearLayout(activity);
    column.setOrientation(LinearLayout.VERTICAL);
    column.setPadding(pad, pad, pad, pad);
    add(column, words(activity, heading, 22, true), 0);
    add(column, words(activity, "Your fingerprint approves exactly what is on this screen.", 13, false), dp(activity, 6));
    TextView what = words(activity, summary, 17, false);
    add(column, what, dp(activity, 14));
    for (int i = 0; i < lines.size(); i++) {
      Line line = lines.get(i);
      add(column, words(activity, line.label, 12, true), dp(activity, 16));
      if (line.text != null) {
        add(column, words(activity, line.text, 16, false), dp(activity, 2));
      } else if (line.block != null) {
        // Words that are sent or run, as they are: every character, in a face that tells
        // l from 1 and O from 0, wrapped and never cut.
        TextView block = words(activity, line.block, 14, false);
        block.setTypeface(Typeface.MONOSPACE);
        GradientDrawable box = new GradientDrawable();
        box.setColor(0x22808080);
        box.setCornerRadius(dp(activity, 8));
        block.setBackground(box);
        block.setPadding(dp(activity, 10), dp(activity, 8), dp(activity, 10), dp(activity, 8));
        add(column, block, dp(activity, 4));
      } else {
        ImageView image = new ImageView(activity);
        image.setImageBitmap(pictures.get(i));
        image.setAdjustViewBounds(true);
        image.setScaleType(ImageView.ScaleType.FIT_START);
        image.setContentDescription(line.label);
        add(column, image, dp(activity, 4));
      }
    }
    ScrollView scroll = new ScrollView(activity);
    scroll.setFillViewport(true);
    scroll.setScrollbarFadingEnabled(false);
    scroll.addView(column, new ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    Button cancel = new Button(activity);
    cancel.setText("Cancel");
    // What happens next, so that the pause before the prompt is not a dead screen: nothing on
    // this screen approves. Two lines' room whatever it says, so that saying it never moves the
    // words.
    TextView hint = words(activity, "", 14, true);
    hint.setLines(2);
    hint.setGravity(Gravity.CENTER_VERTICAL);
    LinearLayout bar = new LinearLayout(activity);
    bar.setOrientation(LinearLayout.HORIZONTAL);
    bar.setGravity(Gravity.CENTER_VERTICAL);
    bar.setPadding(pad, dp(activity, 8), pad, dp(activity, 8));
    bar.addView(cancel, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));
    LinearLayout.LayoutParams rest = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1);
    rest.leftMargin = dp(activity, 16);
    bar.addView(hint, rest);
    // Where the system's prompt comes on this display, for these words (sheet). The display is
    // read once: the approval ends when it changes (onConfigurationChanged below).
    int[] display = box(activity.getWindowManager().getMaximumWindowMetrics().getBounds());
    boolean turned = turned(activity);
    int[] sheet = sheet(activity, display, heading, summary, turned);
    int minWords = dp(activity, MIN_WORDS_DP);
    // The prompt's room, kept at the bottom of the window whatever the bars are. Cancel and the
    // hint sit at its top: they are for the pause before the prompt, which then comes over
    // them with a Cancel of its own, so they take no height from the words.
    android.widget.FrameLayout below = new android.widget.FrameLayout(activity);
    below.addView(bar, new android.widget.FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.TOP));

    Handler main = new Handler(Looper.getMainLooper());
    Gate gate = new Gate();
    // Told of the window's focus: set below, once what it runs exists.
    Focus[] focus = {null};
    android.content.res.Configuration shownIn = new android.content.res.Configuration(activity.getResources().getConfiguration());
    LinearLayout root = new LinearLayout(activity) {
      // The screen it is on changed under it (turned, folded, unfolded, resized). Android
      // usually rebuilds the activity for that, which ends the approval (MainActivity.onDestroy);
      // where it does not, or not yet, the approval ends here just the same: what was read was
      // read on another screen.
      @Override
      protected void onConfigurationChanged(android.content.res.Configuration now) {
        super.onConfigurationChanged(now);
        if (now.diff(shownIn) != 0)
          StepUp.dismiss();
      }
      @Override
      public void onWindowFocusChanged(boolean has) {
        super.onWindowFocusChanged(has);
        if (focus[0] != null)
          focus[0].changed(has);
      }
    };
    root.setOrientation(LinearLayout.VERTICAL);
    // A tap that came through another app's window drawn over this one is not the owner's, on
    // any part of the screen: a ViewGroup that filters drops the touch before its children.
    root.setFilterTouchesWhenObscured(true);
    // The words take what the prompt leaves. Nothing of them is laid out where it comes.
    root.addView(scroll, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1));
    root.addView(below, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, sheet[3] - sheet[1]));
    // The window runs under the system bars and the cutout: nothing to read sits behind them.
    // The bottom is the prompt's room, measured from the display's edge, so it is not padded.
    root.setOnApplyWindowInsetsListener((view, insets) -> {
      android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
      view.setPadding(bars.left, bars.top, bars.right, 0);
      return insets;
    });
    dialog.setContentView(root);
    Window window = dialog.getWindow();
    if (window != null) {
      window.setLayout(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT);
      // No keyboard left up from the composer comes over the words.
      window.setSoftInputMode(android.view.WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN);
      // No other app's overlay is drawn over what the owner reads (HIDE_OVERLAY_WINDOWS).
      window.setHideOverlayWindows(true);
    }

    Runnable[] timers = {null, null, null};
    // The screen is gone, by whichever way: told once, as a lapse or as a cancel.
    Runnable leave = () -> {
      int how = gate.leave();
      if (how == 0)
        return;
      for (Runnable timer : timers)
        main.removeCallbacks(timer);
      if (how == Gate.LAPSED)
        lapsed.run();
      else if (how == Gate.REFUSED)
        windowed.accept(gate.where);
      else
        cancelled.run();
    };
    // Takes the window down, if it is still up to be taken down. An activity rebuilt or ended
    // has taken the window with it, and a dialog dismissed then throws.
    Runnable down = () -> {
      if (gate.gone() || !dialog.isShowing() || !root.isAttachedToWindow())
        return;
      try {
        dialog.cancel();
      } catch (RuntimeException windowGone) {
        HostLog.w("StepUpConfirm", "the screen's window was gone before it was closed");
      }
      leave.run();
    };
    Runnable timeUp = () -> {
      if (gate.lapse()) {
        down.run();
        leave.run();
      }
    };
    // Where the words are on the display now: the scrolled column's room.
    java.util.function.Supplier<int[]> words = () -> {
      int[] at = new int[2];
      scroll.getLocationOnScreen(at);
      return new int[] {at[0], at[1], at[0] + scroll.getWidth(), at[1] + scroll.getHeight()};
    };
    // The one way to the prompt (Gate.ask).
    // Posted, never run from inside a layout or focus callback: it reads the Keystore, and the
    // gate is read again when it runs.
    Runnable asking = () -> {
      if (!gate.ask())
        return;
      HostLog.i("StepUpConfirm", "the fingerprint is asked for; the words are in " + said(words.get()) + ", the prompt is given " + said(sheet));
      // The prompt has its own Cancel, and comes over this one.
      bar.setVisibility(View.INVISIBLE);
      confirmed.run();
    };
    Runnable enable = () -> {
      hint.setText(gate.tall && !gate.read ? "Scroll to the end to approve." : gate.read && gate.clear ? "Asking for your fingerprint\u2026" : "");
      main.removeCallbacks(asking);
      if (gate.ready())
        main.post(asking);
    };
    timers[1] = () -> {
      // Another approval ended moments ago (StepUp.Touches): the prompt waits out the quiet.
      long quiet = notBefore - android.os.SystemClock.uptimeMillis();
      if (quiet > 0) {
        main.postDelayed(timers[1], quiet);
        return;
      }
      // A banner of this app's that alerted just before the screen came up may still hang over
      // its top, and the words there: the prompt waits until it has gone (Notifications.alerting).
      long banner = Notifications.alerting(activity);
      if (banner > 0) {
        main.postDelayed(timers[1], banner + settleMs(activity));
        return;
      }
      gate.settle();
      enable.run();
    };
    Runnable settle = timers[1];
    // Every change is put to the gate, which says whether the settle starts again.
    java.util.function.Consumer<Boolean> timed = start -> {
      if (start) {
        long ms = settleMs(activity);
        main.removeCallbacks(settle);
        main.postDelayed(settle, ms);
        HostLog.i("StepUpConfirm", "the words are in view; the pause before the prompt is " + ms + " ms");
      }
      enable.run();
    };
    Runnable seen = () -> {
      View content = scroll.getChildAt(0);
      if (content == null)
        return;
      if (!root.isLaidOut())
        return;
      int[] frame = box(activity.getWindowManager().getCurrentWindowMetrics().getBounds());
      boolean placed = gate.placed(place(frame, display, words.get(), sheet, minWords, turned));
      if (gate.ended == Gate.REFUSED) {
        String why = gate.where == UNDER_WINDOW ? "the window does not take the display's whole height"
            : gate.where == TURNED ? "the system's prompt would come over the words on a display turned this way"
            : "the system's prompt leaves the words no room on this display";
        HostLog.i("StepUpConfirm", why + ": the approval is refused (the window is " + said(frame) + " of " + said(display) + ", the words are in "
            + said(words.get()) + ", the prompt is given " + said(sheet) + ")");
        main.post(down);
        return;
      }
      boolean laid = gate.laid(scroll.getScrollY(), scroll.getHeight() - scroll.getPaddingTop() - scroll.getPaddingBottom(), content.getHeight());
      timed.accept(placed || laid);
    };
    scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> seen.run());
    scroll.getViewTreeObserver().addOnGlobalLayoutListener(seen::run);
    timers[0] = timeUp;
    timers[2] = asking;
    focus[0] = has -> {
      timed.accept(gate.focus(has));
      if (gate.broken && gate.ended == Gate.UP) {
        HostLog.i("StepUpConfirm", "something came over the screen before the prompt: the approval is cancelled");
        main.post(down);
      }
    };
    root.addOnAttachStateChangeListener(new View.OnAttachStateChangeListener() {
      @Override
      public void onViewAttachedToWindow(View view) {
        timed.accept(gate.attach(true));
        focus[0].changed(view.hasWindowFocus());
      }
      @Override
      public void onViewDetachedFromWindow(View view) {
        // Closed, or the activity was rebuilt or ended under it: either way it is not shown.
        leave.run();
      }
    });
    cancel.setOnClickListener(v -> down.run());
    dialog.setOnDismissListener(d -> leave.run());
    stop.accept(() -> {
      if (Looper.myLooper() == Looper.getMainLooper())
        down.run();
      else
        main.post(down);
    });
    try {
      dialog.show();
    } catch (RuntimeException noWindow) {
      return false;
    }
    main.postDelayed(timeUp, Math.max(0, expires - System.currentTimeMillis()));
    return true;
  }

  /**
   * host.step_up_show_key: shows the name of this device's fingerprint key (the SHA-256 of
   * its DER, in groups of four) in this host's own window. It is what the owner compares
   * with the key a program on the Mac says it is about to trust, so it comes from the key in
   * this device's hardware and from nowhere a bundle or the Mac can write.
   */
  static void showKey(Activity activity) {
    // Not over an approval: nothing of this app's comes over the screen a fingerprint approves.
    if (activity == null || activity.isFinishing() || activity.isDestroyed() || StepUp.showing())
      return;
    hideKey();
    String name = StepUp.keyName();
    String said = name == null ? "This device has no fingerprint key yet." : groups(name);
    TextView key = words(activity, said, 20, false);
    if (name != null)
      key.setTypeface(Typeface.MONOSPACE);
    int pad = dp(activity, 24);
    key.setPadding(pad, dp(activity, 12), pad, 0);
    Dialog shown = new android.app.AlertDialog.Builder(activity)
        .setTitle("This device's fingerprint key")
        .setMessage(name == null ? null
            : "Compare all sixteen groups with the key marked NEW for this device on the approving device's screen, before its fingerprint, and at the Mac. If any differs, cancel there.")
        .setView(key)
        .setPositiveButton("Done", null)
        .create();
    shown.setOnDismissListener(d -> {
      if (keyShown == d)
        keyShown = null;
    });
    keyShown = shown;
    shown.show();
  }
  /** The key's window, while it is up: taken down with the activity it is in, not left to leak. */
  private static Dialog keyShown;

  /** Takes the key's window down: its activity is going (MainActivity.onDestroy). */
  static void hideKey() {
    Dialog shown = keyShown;
    keyShown = null;
    if (shown != null && shown.isShowing())
      shown.dismiss();
  }
}
