// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.animation.ObjectAnimator;
import android.animation.ValueAnimator;
import android.app.*;
import android.content.*;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.text.*;
import android.text.style.ForegroundColorSpan;
import android.text.style.StrikethroughSpan;
import android.view.*;
import android.view.inputmethod.*;
import android.widget.*;
import java.util.*;

/** Android widgets for the shared module view-tree contract. */
final class PadViews implements PadSession.UI {
  private java.lang.ref.WeakReference<MapNode> lastMap = new java.lang.ref.WeakReference<>(null);
  private java.lang.ref.WeakReference<CameraNode> lastCamera = new java.lang.ref.WeakReference<>(null);

  static final int INK = 0xff26364b, MUTED = 0xff65758b, ACCENT = 0xff2563eb, SELECTED = 0xffe8efff,
                   SURFACE = 0xfffafcff, BORDER = 0xffdfe6ee;
  // A form: its background, its inset from the sheet's edges and the gap between its sections;
  // a section's corner and the inset of its rows, header and footer. In points.
  static final int FORM = 0xfff1f4f8, FORM_INSET = 16, FORM_GAP = 18, SECTION_CORNER = 12,
                   SECTION_INSET = 14;
  // How much of a disabled control shows.
  static final float DISABLED_OPACITY = .4f;
  // How finely a progress bar is drawn.
  static final int PROGRESS_STEPS = 1000;
  // How tall a slider's or a toggle's row is, in points: what a finger needs, and what the
  // bundle lays a selection panel out by (theme.selpanel.row).
  static final int CONTROL_HEIGHT = 44;
  // A segmented picker's metrics, in points: a segment's corner and least height, and the
  // track's inset around the segments.
  static final int SEGMENT_CORNER = 8, SEGMENT_HEIGHT = 36, SEGMENT_INSET = 2;
  // A bordered control's fill, a destructive action's colour, and a button's corner in points.
  static final int CONTROL = 0xffeef3f8, DESTRUCTIVE = 0xffdc2626, BUTTON_CORNER = 10;
  final Activity activity;
  final PadSession session;
  final FrameLayout root;
  final DisplayList artwork;
  final KeyCapture keys;
  final Map<String, EditText> editors = new HashMap<>();
  /**
   * The editors among them that are secret_fields (SecretAnswer): their text is never given to
   * the module, host.field will not read or write it, and it is cleared when the field leaves
   * the tree. While one is on screen the windows are FLAG_SECURE and view capture refuses.
   */
  final Set<String> secretIds = new HashSet<>();
  /** The text fields whose node asked for the full event set (events = true). */
  final Set<String> fieldEvents = new HashSet<>();
  /**
   * Field ids to focus once they are enabled and attached. A disabled field cannot
   * take focus, and a rebuild throws the old EditText away, so the request is by id.
   */
  final Set<String> focusWhenEnabled = new HashSet<>();

  /** An EditText that says when its selection moves. */
  static final class FieldEditText extends EditText {
    interface Selection {
      void changed(int start, int end);
    }
    Selection selection;
    /**
     * A tap while this field is disabled. View.setEnabled(false) does not call an
     * OnTouchListener, and onTouchEvent consumes the touch, so the tap would vanish.
     * The callback is only for a field the module asked to hear (the composer).
     */
    Runnable tapWhileDisabled;
    /** A module's write is being made: where the caret passes through on the way is not said. */
    boolean writing;
    /**
     * A disabled tap is one completed gesture. DOWN only arms it: a cancel, or a
     * finger that never landed, reports nothing. Luau decides what the tap means.
     */
    final DisabledTap disabledTap = new DisabledTap();
    FieldEditText(Context context) {
      super(context);
      // Nothing of the field is the platform's to save and put back (its text, its caret): the
      // module's node says both, and a rebuilt window is given them from it.
      setSaveEnabled(false);
    }
    @Override
    protected void onSelectionChanged(int start, int end) {
      super.onSelectionChanged(start, end);
      if (selection != null && !writing)
        selection.changed(start, end);
    }
    @Override
    public boolean onTouchEvent(MotionEvent event) {
      if (!isEnabled() && tapWhileDisabled != null) {
        if (disabledTap.take(event.getActionMasked()))
          tapWhileDisabled.run();
        return true;
      }
      return super.onTouchEvent(event);
    }
  }

  /**
   * Whether a disabled field's gesture is a tap. DOWN arms, CANCEL forgets, UP
   * reports only an arm that was not cancelled. The host does not focus on its own.
   */
  static final class DisabledTap {
    boolean down;

    boolean take(int action) {
      if (action == MotionEvent.ACTION_DOWN) {
        down = true;
        return false;
      }
      if (action == MotionEvent.ACTION_CANCEL) {
        down = false;
        return false;
      }
      if (action == MotionEvent.ACTION_UP && down) {
        down = false;
        return true;
      }
      return false;
    }
  }

  /** Node types that are one view for the whole app and cannot be built a second time. */
  static final Set<String> NOT_MEASURABLE = Set.of("navigation");

  private static boolean measurable(Map<String, Object> n, int depth) {
    if (depth > 32 || NOT_MEASURABLE.contains(s(n, "type")))
      return false;
    for (String key : new String[] {"children", "content", "label_view"})
      for (Object child : n.get(key) instanceof Map ? List.of(n.get(key)) : list(n.get(key)))
        if (child instanceof Map && !measurable(obj(child), depth + 1))
          return false;
    return true;
  }
  private static int spec(Map<String, Object> c, String exact, String most, float density) {
    if (c.get(exact) instanceof Number)
      return View.MeasureSpec.makeMeasureSpec(
          Math.round((float) num(c.get(exact), 0) * density), View.MeasureSpec.EXACTLY);
    if (c.get(most) instanceof Number)
      return View.MeasureSpec.makeMeasureSpec(
          Math.round((float) num(c.get(most), 0) * density), View.MeasureSpec.AT_MOST);
    return View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED);
  }

  /**
   * host.measure(node, constraints): the size a node tree takes when laid out, {width, height,
   * lines?, baseline?, children = {[id] = {x, y, width, height}}}, in points. The tree is built
   * by the same code that builds what is drawn and laid out by the platform, off screen, so the
   * answer is the drawn size and not an estimate. A list of nodes answers a list, in one call.
   *
   * <p>constraints: {max_width?, max_height?} (the room there is) or {width?, height?} (the
   * size it is given). A node's own sizing is honoured: `width`/`height` fix it, `max_width =
   * "infinity"` fills the room, and otherwise it shrink-wraps its content and padding.
   */
  Object measure(Object spec, Map<String, Object> constraints) {
    if (spec instanceof List || (spec instanceof Map && !obj(spec).containsKey("type") && obj(spec).containsKey("1"))) {
      List<Object> out = new ArrayList<>();
      for (Object one : list(spec))
        out.add(measureOne(obj(one), constraints));
      return out;
    }
    return measureOne(obj(spec), constraints);
  }
  private Map<String, Object> measureOne(Map<String, Object> n, Map<String, Object> constraints) {
    if (!measurable(n, 0))
      return map("error", "a " + s(n, "type") + " cannot be measured");
    // What is on screen keeps its views: the copies built here are registered nowhere.
    Map<String, View> keptIdentified = new HashMap<>(identified);
    Map<String, String> keptScrolled = new HashMap<>(scrolled);
    Map<String, EditText> keptEditors = new HashMap<>(editors);
    Set<String> keptEvents = new HashSet<>(fieldEvents);
    editors.clear();
    boolean wasBinding = binding, wasMeasuring = measuring;
    binding = true;
    measuring = true;
    try {
      float density = activity.getResources().getDisplayMetrics().density;
      View view = build(n, 0);
      FrameLayout box = new FrameLayout(activity);
      box.addView(view,
          new FrameLayout.LayoutParams(
              size(n, "width", "infinity".equals(n.get("max_width")) ? -1 : -2),
              size(n, "height", "infinity".equals(n.get("max_height")) ? -1 : -2)));
      box.measure(spec(constraints, "width", "max_width", density),
          spec(constraints, "height", "max_height", density));
      box.layout(0, 0, box.getMeasuredWidth(), box.getMeasuredHeight());
      Map<String, Object> result =
          map("width", (double) view.getWidth() / density, "height", (double) view.getHeight() / density);
      if (view instanceof TextView) {
        result.put("lines", (double) ((TextView) view).getLineCount());
        result.put("baseline", (double) view.getBaseline() / density);
      }
      Map<String, Object> frames = new LinkedHashMap<>();
      frames(view, view, density, frames);
      if (!frames.isEmpty())
        result.put("children", frames);
      return result;
    } catch (RuntimeException failed) {
      return map("error", str(failed.getMessage()));
    } finally {
      binding = wasBinding;
      measuring = wasMeasuring;
      identified.clear();
      identified.putAll(keptIdentified);
      scrolled.clear();
      scrolled.putAll(keptScrolled);
      editors.clear();
      editors.putAll(keptEditors);
      fieldEvents.clear();
      fieldEvents.addAll(keptEvents);
    }
  }
  /** The frame of every node with an id under root, in root's coordinates. */
  private static void frames(View root, View view, float density, Map<String, Object> out) {
    if (view != root && view.getTag() instanceof String) {
      android.graphics.Rect r = new android.graphics.Rect(0, 0, view.getWidth(), view.getHeight());
      if (root instanceof android.view.ViewGroup)
        ((android.view.ViewGroup) root).offsetDescendantRectToMyCoords(view, r);
      out.put((String) view.getTag(), map("x", (double) r.left / density, "y", (double) r.top / density,
          "width", (double) r.width() / density, "height", (double) r.height() / density));
    }
    if (view instanceof android.view.ViewGroup)
      for (int i = 0; i < ((android.view.ViewGroup) view).getChildCount(); i++)
        frames(root, ((android.view.ViewGroup) view).getChildAt(i), density, out);
  }
  /** host.frame(id): where a node now on screen is, in window points, or nil. */
  Object frame(String id) {
    View view = identified.get(id);
    if (view == null || !view.isLaidOut())
      return null;
    float density = activity.getResources().getDisplayMetrics().density;
    int[] at = new int[2];
    view.getLocationInWindow(at);
    return map("x", (double) at[0] / density, "y", (double) at[1] / density, "width",
        (double) view.getWidth() / density, "height", (double) view.getHeight() / density);
  }

  /** The editor action a field's return key asks for (return_key), by the platform's names. */
  static int imeAction(Map<String, Object> n, String id) {
    switch (s(n, "return_key")) {
      case "send":
        return EditorInfo.IME_ACTION_SEND;
      case "go":
        return EditorInfo.IME_ACTION_GO;
      case "search":
        return EditorInfo.IME_ACTION_SEARCH;
      case "next":
        return EditorInfo.IME_ACTION_NEXT;
      case "none":
        return EditorInfo.IME_ACTION_NONE;
      case "done":
        return EditorInfo.IME_ACTION_DONE;
      default:
        return id.equals("chat.draft") ? EditorInfo.IME_ACTION_SEND : EditorInfo.IME_ACTION_DONE;
    }
  }

  /**
   * host.field(id, {command, ...}): "focus", "blur", "select" {start, end}, "insert" {text} at
   * the caret (replacing the selection), "replace" {start, end, text}; no command only reads.
   * Answers {text, start, end, unit = "utf8", focused}, or nil when no such field is on screen.
   * Offsets are UTF-8 byte offsets of the text, the unit of a module's own strings.
   *
   * <p>Selectable text (a node with selectable = true) is read the same way, and only read: what
   * the owner has selected in it is {start, end}. A command does nothing to it. Only a selection
   * the owner can see is one: text without focus draws no highlight and no handles, so a range
   * left in it is answered as none (start = end), and nothing is quoted that was not shown.
   */
  Object fieldCommand(String id, Map<String, Object> command) {
    if (secretIds.contains(id))
      return null;
    if (!editors.containsKey(id) && identified.get(id) instanceof MessageText words && words.isAttachedToWindow()) {
      CharSequence shown = words.getText();
      int from = Math.max(0, Math.min(words.getSelectionStart(), words.getSelectionEnd())),
          to = Math.max(0, Math.max(words.getSelectionStart(), words.getSelectionEnd()));
      if (!words.isFocused())
        to = from;
      return map("text", shown.toString(), "start", (double) FieldEdit.bytes(shown, from),
          "end", (double) FieldEdit.bytes(shown, to), "unit", FIELD_UNIT, "focused", words.isFocused());
    }
    EditText editor = editors.get(id);
    String what = s(command, "command");
    boolean restore = Boolean.TRUE.equals(command.get("restore"));
    if (editor == null) {
      // The bundle restores focus before the first rendering of its editor.
      if (what.equals("focus") && restore && !typingSecret())
        focusWhenEnabled.add(id);
      else if (what.equals("blur"))
        focusWhenEnabled.remove(id);
      return null;
    }
    // Nor does one move focus or the keyboard anywhere while a secret field has the keys:
    // what is typed next would be the module's.
    if ((what.equals("focus") || what.equals("blur")) && typingSecret())
      what = "";
    Editable text = editor.getText();
    int length = FieldEdit.bytes(text, text.length());
    java.util.function.IntUnaryOperator index = bytes -> FieldEdit.index(editor.getText(), bytes);
    InputMethodManager keyboard = activity.getSystemService(InputMethodManager.class);
    switch (what) {
      case "focus":
        // Apply a pending request in the pass that enables and attaches the field.
        if (!editor.isEnabled() || (restore && !editor.isAttachedToWindow())) {
          focusWhenEnabled.add(id);
          break;
        }
        focusWhenEnabled.remove(id);
        asking = true;
        try {
          editor.requestFocus();
        } finally {
          asking = false;
        }
        reassertSelection(id, editor);
        if (keyboard != null)
          keyboard.showSoftInput(editor, InputMethodManager.SHOW_IMPLICIT);
        break;
      case "blur":
        focusWhenEnabled.remove(id);
        asking = true;
        try {
          editor.clearFocus();
        } finally {
          asking = false;
        }
        if (keyboard != null)
          keyboard.hideSoftInputFromWindow(editor.getWindowToken(), 0);
        break;
      case "select": {
        int start = (int) n(command, "start", length);
        editor.setSelection(index.applyAsInt(start), index.applyAsInt((int) n(command, "end", start)));
        break;
      }
      case "insert": {
        int from = Math.max(0, Math.min(editor.getSelectionStart(), editor.getSelectionEnd())),
            to = Math.max(0, Math.max(editor.getSelectionStart(), editor.getSelectionEnd()));
        text.replace(from, to, s(command, "text"));
        break;
      }
      case "replace": {
        int from = index.applyAsInt((int) n(command, "start", 0)),
            to = index.applyAsInt((int) n(command, "end", length));
        text.replace(Math.min(from, to), Math.max(from, to), s(command, "text"));
        break;
      }
      default:
        break;
    }
    text = editor.getText();
    return map("text", text.toString(), "start", (double) FieldEdit.bytes(text, editor.getSelectionStart()),
        "end", (double) FieldEdit.bytes(text, editor.getSelectionEnd()), "unit", FIELD_UNIT, "focused",
        editor.isFocused());
  }
  /** The unit of every text offset a module is given or gives: bytes of UTF-8. */
  static final String FIELD_UNIT = "utf8";

  /**
   * A module changed a field's text. The change is made as the smallest edit, and the caret goes
   * where the node says (selection, in UTF-8 byte offsets of the text as written): the one
   * place a module that is dictating into the field puts it. A node that says nothing leaves
   * the caret to the field, which moves only as that edit moves it (FieldEdit), never to the
   * start or the end because the text was written. The keyboard is told the text changed under
   * it, so it does not go on composing a word that has moved.
   */
  void writeField(EditText editor, String value, Object selection) {
    Editable text = editor.getText();
    String before = text.toString();
    if (before.equals(value))
      return;
    int start = Math.max(0, editor.getSelectionStart()), end = Math.max(0, editor.getSelectionEnd());
    FieldEdit edit = FieldEdit.between(before, value, start);
    FieldEditText field = editor instanceof FieldEditText ? (FieldEditText) editor : null;
    if (field != null)
      field.writing = true;
    boolean placed;
    try {
      text.replace(edit.from, edit.to, edit.text);
      // A filter may have refused part of it: the caret is put only where there is text.
      int length = editor.length();
      placed = placeSelection(editor, selection);
      if (!placed)
        editor.setSelection(Math.min(length, edit.moved(start)), Math.min(length, edit.moved(end)));
    } finally {
      if (field != null)
        field.writing = false;
    }
    // Said once, where it came to rest, and only for the field on screen (not a copy built to
    // be measured). A caret the module itself put is not said back to it: it knows.
    if (!placed && field != null && field.selection != null && !measuring
        && (editor.getSelectionStart() != start || editor.getSelectionEnd() != end))
      field.selection.changed(editor.getSelectionStart(), editor.getSelectionEnd());
    if (editor.isFocused())
      activity.getSystemService(InputMethodManager.class).restartInput(editor);
  }

  /**
   * Puts the caret where a node's selection ({start, end, unit = "utf8"}) says, clamped to the text
   * there is, without telling the module. False when the node says nothing (or not in a unit
   * this host knows): the caret is then the field's own.
   */
  private boolean placeSelection(EditText editor, Object selection) {
    if (!(selection instanceof Map))
      return false;
    Map<String, Object> at = obj(selection);
    if (!s(at, "unit").equals(FIELD_UNIT))
      return false;
    Editable text = editor.getText();
    int from = FieldEdit.index(text, (int) n(at, "start", text.length()));
    int to = FieldEdit.index(text, (int) n(at, "end", FieldEdit.bytes(text, from)));
    boolean was = editor instanceof FieldEditText && ((FieldEditText) editor).writing;
    if (editor instanceof FieldEditText)
      ((FieldEditText) editor).writing = true;
    try {
      editor.setSelection(Math.min(from, to), Math.max(from, to));
    } finally {
      if (editor instanceof FieldEditText)
        ((FieldEditText) editor).writing = was;
    }
    return true;
  }

  /**
   * What each field's node last said of its caret (selection), by id: what a field built again
   * is given, and given back after the platform has had the focus move it.
   */
  final Map<String, Object> declaredSelections = new HashMap<>();
  /** The caret as the node last said it, put again: the platform may move it as it gives the focus. */
  private void reassertSelection(String id, EditText editor) {
    placeSelection(editor, declaredSelections.get(id));
  }
  private void declareSelection(String id, Object selection) {
    if (selection instanceof Map)
      declaredSelections.put(id, selection);
    else
      declaredSelections.remove(id);
  }
  // The content types each text field last declared (`accepts`), null for none.
  final Map<String, String[]> contentTypes = new HashMap<>();
  /** Each such field's content_tag, as last drawn. */
  final Map<String, String> contentTags = new HashMap<>();
  final Map<String, View> identified = new HashMap<>();
  Dialog dialog;
  String sheetID = "", lastTree = "", sheetStructure = "";
  /** The structure of the tree the views on screen were last built from (not a sheet's). */
  String treeStructure = "";
  /** The nodes those structures are of: what the views in each window were built from. */
  Map<String, Object> sheetNode = Map.of(), treeNode = Map.of();
  boolean binding = false;
  /** A copy of a node is being built off screen to be measured (host.measure). */
  boolean measuring = false;
  PadViews(Activity activity, PadSession session) {
    this.activity = activity;
    this.session = session;
    root = new FrameLayout(activity);
    artwork = new DisplayList(session);
    root.addOnLayoutChangeListener((v, l, t, r, b, oldL, oldT, oldR, oldB) -> {
      if (r - l == oldR - oldL && b - t == oldB - oldT)
        return;
      float density = activity.getResources().getDisplayMetrics().density;
      session.width = (r - l) / density;
      session.height = (b - t) / density;
      session.surface.ui.changed();
      session.main.post(session::update);
    });
    // The sheet follows the window it sits over: when the activity's window changes size (fold,
    // rotation, split screen, font or display size) it is placed again from the new size.
    activity.getWindow().getDecorView().addOnLayoutChangeListener(
        (v, l, t, r, b, oldL, oldT, oldR, oldB) -> {
          if (r - l != oldR - oldL || b - t != oldB - oldT)
            placeSheet();
        });
    // A field that had the focus when the last activity was recreated gets it back, with its
    // cursor and the keyboard, as soon as the rebuilt tree holds it.
    restoring = session.keptFocus;
    session.keptFocus = null;
    if (restoring != null) {
      focusWhenEnabled.add(restoring.id);
      giveFocusBack(RESTORE_TRIES);
    }
    scrollingBack = session.keptScroll;
    session.keptScroll = null;
    if (scrollingBack != null && !scrollingBack.isEmpty())
      scrollBack(RESTORE_TRIES);
    keys = new KeyCapture(activity);
    // The key capture sits beside the tree, not in it: the tree is rebuilt at every change,
    // and a view taken out of the window loses the keyboard.
    FrameLayout window = new FrameLayout(activity);
    window.addView(root, new FrameLayout.LayoutParams(-1, -1));
    window.addView(keys, new FrameLayout.LayoutParams(1, 1));
    activity.setContentView(window);
    watchFrames(activity.getWindow());
  }

  // The platform's own timing of each frame a window draws (layout and measure, draw, total),
  // for the log (UiTiming): delivered on a thread of its own, never the main one.
  static android.os.Handler frameHandler;
  final Window.OnFrameMetricsAvailableListener frames = this::frameDrawn;
  void frameDrawn(Window w, android.view.FrameMetrics metrics, int dropped) {
    double ms = UiTiming.NANOS_PER_MS;
    session.timing.frame(metrics.getMetric(android.view.FrameMetrics.LAYOUT_MEASURE_DURATION) / ms,
        metrics.getMetric(android.view.FrameMetrics.DRAW_DURATION) / ms,
        metrics.getMetric(android.view.FrameMetrics.TOTAL_DURATION) / ms);
  }
  void watchFrames(Window w) {
    if (w == null)
      return;
    if (frameHandler == null) {
      android.os.HandlerThread thread = new android.os.HandlerThread("frame-metrics");
      thread.start();
      frameHandler = new android.os.Handler(thread.getLooper());
    }
    w.addOnFrameMetricsAvailableListener(frames, frameHandler);
  }

  int dp(double n) {
    return (int) Math.round(n * density());
  }
  float density() {
    return activity.getResources().getDisplayMetrics().density;
  }
  void detach(View view) {
    if (view.getParent() instanceof android.view.ViewGroup)
      ((android.view.ViewGroup) view.getParent()).removeView(view);
  }
  /**
   * A picture has loaded (DisplayList.sessionImage): every drawing of the tree, the screen's and
   * the sheet's, repaints, and those whose ops name it draw it from the cache now. A drawing's
   * Drawable draws its ops at each draw, so invalidating its view is all it needs.
   */
  @Override
  public void imagesArrived() {
    repaintDrawings(root);
    if (dialog != null && dialog.getWindow() != null)
      repaintDrawings(dialog.getWindow().getDecorView());
  }
  static void repaintDrawings(View view) {
    if (view instanceof ImageView)
      view.invalidate();
    else if (view instanceof TextView) {
      for (Drawable d : ((TextView) view).getCompoundDrawables())
        if (d != null)
          view.invalidate();
    } else if (view instanceof android.view.ViewGroup) {
      android.view.ViewGroup group = (android.view.ViewGroup) view;
      for (int i = 0; i < group.getChildCount(); i++) repaintDrawings(group.getChildAt(i));
    }
  }
  private boolean callAboveLock, callExitPending;

  boolean showingCall() {
    return callAboveLock && PadCallService.onCall();
  }

  boolean callExitPending() {
    return callExitPending;
  }

  @Override
  public void changed() {
    boolean call = PadCallService.onCall() && "ownerCallScreen".equals(s(obj(session.tree.get("root")), "id"));
    if (!call && callAboveLock) {
      // Take the call surface off the lock screen before rendering the private conversation.
      root.setVisibility(View.INVISIBLE);
      activity.setShowWhenLocked(false);
      activity.setTurnScreenOn(false);
      callAboveLock = false;
      callExitPending = true;
    }
    if (!call && callExitPending && activity.getSystemService(android.app.KeyguardManager.class).isKeyguardLocked())
      return;
    if (call != callAboveLock || callExitPending) {
      lastTree = "";
      draggingID = "";
      closeMenu();
    }
    callExitPending = false;
    // Whatever this pass does to the window's views is the host's own doing: a field it takes
    // out and puts back (regraft, a rebuilt sheet, a refilled scroll, the sheet laid out again
    // for a new width) loses and regains the focus and has its caret moved, and none of that is
    // the owner editing. One scope around every way a tree reaches the views, so no path of it
    // is left to remember (hostRebuild).
    String held = hostRebuild == 0 ? heldFieldEvents() : null;
    hostRebuild++;
    try {
      changedTree();
      root.setVisibility(View.VISIBLE);
      if (call && !callAboveLock && "ownerCallScreen".equals(s(treeNode, "id"))
          && (dialog == null || !dialog.isShowing())) {
        activity.setShowWhenLocked(true);
        activity.setTurnScreenOn(true);
        callAboveLock = true;
      }
    } finally {
      hostRebuild--;
      if (held != null && hostRebuild == 0)
        heldFieldSettled(held);
      // Also when building fails part way, with a secret field already made.
      secureSweep();
    }
  }

  /**
   * How many passes of the host building the views from the tree are under way (changed). While
   * one is, a field's change of focus or caret is the host's, and a module is told of none of
   * them: only the owner's touch, key or word is the owner editing. (The same rule as
   * handingOver, for a window rebuilt in place: unfolding, a split screen, a keyboard.)
   */
  private int hostRebuild;
  /** A module's own request for a field's focus is being made (applyPendingFocus): it hears it. */
  private boolean asking;

  /** The id of the field with the focus that the module hears of, or null. */
  private String heldFieldEvents() {
    View held = focused();
    if (!(held instanceof EditText) || !held.isAttachedToWindow())
      return null;
    String id = str(held.getTag());
    return id.isEmpty() || !fieldEvents.contains(id) ? null : id;
  }

  /**
   * A pass of the host is over and the field the module believes has the focus: if it never got
   * it back (it is gone from the window, or another has it) the module hears the caret left, as
   * it does when a recreated window never gives it back (giveFocusBack).
   */
  private void heldFieldSettled(String id) {
    EditText editor = editors.get(id);
    if (editor == null || editor.hasFocus() || focusWhenEnabled.contains(id)
        || find(session.tree, id) == null || restoring != null && restoring.id.equals(id))
      return;
    session.main.post(() -> session.action(id + ".blur", null));
  }

  /**
   * Whether a field's change of focus is one the module is told of: the owner's, or what the
   * module itself asked for. Never the host's own (a window being recreated or rebuilt, a field
   * put back where it was).
   */
  static boolean focusReported(boolean handingOver, boolean rebuilding, boolean asked,
      boolean restoringThis, boolean focused) {
    if (handingOver)
      return false;
    if (focused && restoringThis)
      return false;
    return asked || !rebuilding;
  }

  /** Whether a move of a field's caret is the owner's: never one made while the host rebuilds. */
  static boolean selectionReported(boolean handingOver, boolean rebuilding, boolean restoringThis) {
    return !handingOver && !rebuilding && !restoringThis;
  }

  /**
   * A secret_field's editor. No key walks focus out of its card: Enter, Tab and the arrows
   * reach the card's next or previous secret field, or nothing. Left to the platform, Enter or
   * Tab in a card's last field went on into chat.draft, and what was typed next with it.
   */
  final class SecretEditText extends EditText {
    final String id;
    SecretEditText(Context context, String id) {
      super(context);
      this.id = id;
    }
    @Override
    public View focusSearch(int direction) {
      return secretNeighbour(id, direction);
    }
    @Override
    public boolean onKeyDown(int code, KeyEvent event) {
      // Up and down that the field does not use would reach the scroll around the card, which
      // looks for somewhere to put the focus without asking focusSearch.
      return super.onKeyDown(code, event) || code == KeyEvent.KEYCODE_DPAD_UP
          || code == KeyEvent.KEYCODE_DPAD_DOWN;
    }
  }

  /** The secret field a key in this one may move to: forwards or back in its card, or null. */
  EditText secretNeighbour(String id, int direction) {
    int step = direction == View.FOCUS_FORWARD || direction == View.FOCUS_DOWN ? 1
        : direction == View.FOCUS_BACKWARD || direction == View.FOCUS_UP ? -1 : 0;
    String next = SecretKeys.neighbour(id, step);
    EditText editor = next != null && secretIds.contains(next) ? editors.get(next) : null;
    return editor != null && editor.isEnabled() ? editor : null;
  }

  /** A secret field's text where it is, for SecretAnswer alone; null if it is not on screen. */
  CharSequence secretText(String id) {
    EditText editor = secretIds.contains(id) ? editors.get(id) : null;
    return editor == null || !editor.isAttachedToWindow() ? null : editor.getText();
  }

  /** Clears the named secret fields: the service has their values. */
  void clearSecrets(Collection<String> ids) {
    for (String id : ids) {
      EditText editor = secretIds.contains(id) ? editors.get(id) : null;
      if (editor != null)
        editor.getText().clear();
    }
  }

  /** Whether a secret field has the keys, in the activity's window or the sheet's. */
  boolean typingSecret() {
    if (secretIds.isEmpty())
      return false;
    List<View> fields = new ArrayList<>();
    for (String id : secretIds) fields.add(editors.get(id));
    return SecretKeys.inField(fields, activity.getCurrentFocus(),
        dialog == null ? null : dialog.getCurrentFocus());
  }

  /**
   * A secret field no longer in the tree is cleared and forgotten, and the windows are secure
   * (no screenshots, no recents thumbnail, no screen recording) exactly while one is.
   */
  void secureSweep() {
    for (Iterator<String> it = secretIds.iterator(); it.hasNext();) {
      String id = it.next();
      if (find(session.tree, id) == null) {
        EditText gone = editors.remove(id);
        if (gone != null)
          gone.getText().clear();
        it.remove();
      }
    }
    boolean secure = !secretIds.isEmpty();
    SecretShots.SHARED.fields(secure);
    for (Window w : new Window[] {activity.getWindow(), dialog == null ? null : dialog.getWindow()}) {
      if (w == null)
        continue;
      if (secure)
        w.addFlags(WindowManager.LayoutParams.FLAG_SECURE);
      else
        w.clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }
  }

  private void changedTree() {
    UiTiming timing = session.timing;
    long compared = timing.begin("apply.compare");
    // Before Luau is loaded there is no tree to change when the
    // connection fails or the owner taps Retry.
    String state = session.tree.isEmpty() ? session.bootstrapMessage() : json(session.tree) + session.error;
    boolean same = state.equals(lastTree);
    timing.end("apply.compare", compared);
    if (same)
      return;
    lastTree = state;
    Map<String, Object> node = obj(session.tree.get("root"));
    // A finger holds a control (such as a slider): rebuilding the
    // tree would take the view from under the finger and end the drag at its first move, so a
    // slider took one change and then stood still. The views there are take their new values
    // in place, and the tree is rebuilt when the finger lifts.
    View held = draggingID.isEmpty() ? null : identified.get(draggingID);
    if (held != null && held.isAttachedToWindow()) {
      Map<String, Object> shown = obj(node.get("sheet"));
      if (shown.isEmpty())
        shown = popover(node);
      binding = true;
      bindExisting(node, identified);
      bindExisting(obj(shown.get("node")), identified);
      binding = false;
      rebuildPending = true;
      applyPendingFocus();
      return;
    }
    // What the finger held is no longer there to let go of.
    draggingID = "";
    if (node.isEmpty()) {
      treeStructure = "";
      root.removeAllViews();
      LinearLayout waiting = new LinearLayout(activity);
      waiting.setOrientation(LinearLayout.VERTICAL);
      waiting.setPadding(dp(24), dp(24), dp(24), dp(24));
      TextView title = new TextView(activity);
      title.setText(BuildConfig.APP_NAME);
      title.setTextSize(24);
      waiting.addView(title);
      TextView message = new TextView(activity);
      message.setText(session.bootstrapMessage());
      waiting.addView(message);
      Button retry = new Button(activity);
      retry.setText("Retry");
      retry.setSingleLine(false);
      retry.setOnClickListener(v -> session.retryBootstrap());
      waiting.addView(retry);
      root.addView(waiting);
      return;
    }
    if (dialog == null && !"ownerCallScreen".equals(s(node, "id"))) {
      // A text field of the tree itself is in use, as a sheet's may be (below): a rebuild takes
      // the field out of the window, which cancels the tap before it has placed the caret, so
      // the next word typed went wherever the caret was before. What there is takes
      // its new values in place, and the tree is rebuilt when the field is let go.
      if (editorInUse()) {
        if (!sheetRebuildWaiting) {
          sheetRebuildWaiting = true;
          sheetRebuildWaitingSince = android.os.SystemClock.uptimeMillis();
        }
        binding = true;
        bindExisting(node, identified);
        binding = false;
        applyPendingFocus();
        return;
      }
      sheetRebuildWaiting = false;
      // A text field of the tree itself has the keyboard, and the tree is built from the same
      // views as before: they take their new values in place, as a sheet's do. A rebuild takes
      // the field out of the window and puts it back, which starts the keyboard's session
      // afresh; a letter Gboard had not yet delivered to the old session was lost, so typing
      // while anything else on screen changed dropped letters.
      // When the structure did change, only what changed is built again (regraft), so long as
      // that is not what holds the field.
      View typing = activity.getCurrentFocus();
      if (typing instanceof EditText && typing.isAttachedToWindow() && editors.containsValue(typing)) {
        String structure = json(structure(node, true));
        boolean kept = structure.equals(treeStructure);
        Regraft plan = kept ? null : regraft(treeNode, node, live(identified, root));
        if (plan != null && plan.confined() && !holds(plan.nodes, identified, typing)) {
          binding = true;
          kept = graft(plan.nodes, identified);
          binding = false;
          if (kept) {
            treeStructure = structure;
            treeNode = node;
          }
        } else if (plan != null)
          rebuiltUnderKeyboard("screen", plan);
        if (kept) {
          binding = true;
          bindExisting(node, identified);
          binding = false;
          applyPendingFocus();
          return;
        }
      }
    }
    View focused = dialog == null ? activity.getCurrentFocus() : dialog.getCurrentFocus();
    String focus = focused == null ? "" : str(focused.getTag());
    Map<String, View> previousWidgets = new HashMap<>(identified);
    long rebuilt = timing.begin("apply.root");
    binding = true;
    Map<String, Integer> stood = stood(previousWidgets);
    identified.clear();
    root.removeAllViews();
    View screen = build(node, 0);
    root.addView(screen, new FrameLayout.LayoutParams(-1, -1));
    standAgain(stood, previousWidgets);
    treeStructure = json(structure(node, true));
    treeNode = node;
    timing.end("apply.root", rebuilt);
    Map<String, Object> sheet = obj(node.get("sheet"));
    if (sheet.isEmpty())
      sheet = popover(node);
    String next = s(sheet, "id");
    if (!next.equals(sheetID)) {
      dismiss();
      sheetID = next;
      if (!next.isEmpty()) {
        // The sheet is its own window, so the activity never sees its touches. The
        // pointer watch has to sit on this window, and it must not consume them:
        // a long press here is also the start of the system's text selection.
        dialog = new Dialog(activity) {
          @Override
          public boolean dispatchTouchEvent(MotionEvent ev) {
            if (session.blockTouch()) return true;
            session.surface.observePointer(ev,
                getWindow() == null ? null : getWindow().getDecorView());
            return super.dispatchTouchEvent(ev);
          }
        };
        // A sheet is a window of its own, with its own keys: a hardware key the module captured
        // is the module's here too, and one held as the sheet loses the keys is told released.
        dialog.setOnKeyListener((d, code, event) -> session.keys.event(event));
        Dialog opened = dialog;
        String shownId = next;
        dialog.setOnShowListener(d -> {
          // System back in this window is the module's to veto (HostSurface.sheet).
          if (d == dialog)
            session.surface.sheet(opened, shownId);
          Window shown = opened.getWindow();
          watchFrames(shown);
          if (shown != null)
            shown.getDecorView().getViewTreeObserver().addOnWindowFocusChangeListener(has -> {
              if (!has)
                session.keys.release(session.now());
            });
        });
        // Android delivers this by a message, after dismiss() has returned. A sheet this host
        // closed itself is no longer the open one by then, and is told from one the user
        // closed by that: a flag held around the call was always down again, so a sheet
        // reopened straight after a programmatic close was reported closed and went away.
        dialog.setOnDismissListener(d -> {
          if (d == dialog) {
            String closed = sheetID;
            sheetID = "";
            dialog = null;
            // The window is gone, so what lastTree says is on screen is not: a module that
            // answers the dismissal with the same tree (the chat is the app and does not
            // close) must still have its sheet put back, or the app comes back blank.
            lastTree = "";
            session.surface.sheetGone(opened);
            session.action(closed + ".dismiss", null);
          }
        });
      }
    }
    if (dialog != null) {
      Map<String, Object> content = obj(sheet.get("node"));
      // Compared without what identified scroll views hold: those are refilled in place
      // (bindExisting), so a new chat message does not rebuild the sheet around the draft.
      String structure = json(structure(content, true));
      boolean rebuild = !structure.equals(sheetStructure);
      if (rebuild && !sheetStructure.isEmpty() && editorInUse()) {
        // A text field of this sheet is in use: what there is takes its new values in place,
        // and the sheet is rebuilt when the field is let go (editorReleased).
        if (!sheetRebuildWaiting) {
          sheetRebuildWaiting = true;
          sheetRebuildWaitingSince = android.os.SystemClock.uptimeMillis();
        }
        rebuild = false;
      } else if (rebuild) {
        sheetRebuildWaiting = false;
      }
      Map<String, Integer> sheetStood = rebuild ? stood(previousWidgets) : new HashMap<>();
      // The structure changed: only the nodes that changed are built again, each where it
      // was (regraft). The bar's widgets redraw every few seconds; none of that is a reason
      // to take the message box out of its window, which closes the keyboard.
      if (rebuild && !sheetStructure.isEmpty() && dialog.isShowing() && dialog.getWindow() != null) {
        long grafting = timing.begin("apply.sheet_graft");
        Regraft plan = regraft(sheetNode, content, live(previousWidgets, dialog.getWindow().getDecorView()));
        boolean typing = focused instanceof EditText && focused.isAttachedToWindow();
        if (typing && (!plan.confined() || holds(plan.nodes, previousWidgets, focused)))
          rebuiltUnderKeyboard("sheet", plan);
        if (plan.confined() && graft(plan.nodes, previousWidgets)) {
          rebuild = false;
          sheetStructure = structure;
          sheetNode = content;
        }
        timing.end("apply.sheet_graft", grafting);
      }
      long sheetStart = timing.begin(rebuild ? "apply.sheet_build" : "apply.sheet_bind");
      if (rebuild) {
        View body = build(content, 0);
        if (s(content, "type").equals("navigation"))
          dialog.setContentView(body);
        else {
          // A sheet as tall as its content, which scrolls when the screen is shorter than
          // that (a phone on its side): placeSheet holds it to the room there is.
          ScrollView fitted = new ScrollView(activity);
          fitted.addView(body, new ScrollView.LayoutParams(-1, -2));
          dialog.setContentView(fitted);
        }
        sheetStructure = structure;
        sheetNode = content;
      } else {
        // Draft keystrokes and enabled-state updates must not detach the
        // editor from its IME. Reuse the existing native widget hierarchy.
        bindExisting(content, previousWidgets);
      }
      standAgain(sheetStood, previousWidgets);
      timing.end(rebuild ? "apply.sheet_build" : "apply.sheet_bind", sheetStart);
      if (!dialog.isShowing()) {
        // A sheet is a window over whatever is up. Over an approval's screen, before its
        // prompt or under it, it would be the module's drawing over the host's: the approval
        // ends (StepUp.covered).
        StepUp.covered();
        dialog.show();
      }
      // Selection handles are a system window above every view. Once a later
      // surface covers the selected text they no longer point at it, and they
      // hide whatever opened on top (the emoji picker).
      Window shown = dialog.getWindow();
      View decor = shown == null ? null : shown.getDecorView();
      if (decor != null)
        decor.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
          @Override
          public boolean onPreDraw() {
            ViewTreeObserver observer = decor.getViewTreeObserver();
            if (observer.isAlive())
              observer.removeOnPreDrawListener(this);
            releaseCoveredSelection();
            return true;
          }
        });
      Window window = dialog.getWindow();
      if (window != null) {
        // A full-bleed sheet (the chat on a phone or a foldable) is the screen: square, with no
        // edge of its own. Any other sheet is a rounded card with a margin around it.
        sheetFullBleed = yes(sheet.get("full_bleed"));
        // A full-screen sheet has no outside area to dismiss it. While the IME resizes
        // the window, a touch at the old edge must not close the screen or its editor.
        dialog.setCanceledOnTouchOutside(!sheetFullBleed);
        window.setBackgroundDrawable(
            sheetFullBleed ? surface(SURFACE, 0, false) : surface(SURFACE, SHEET_CORNER, true));
        window.addFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND);
        window.setDimAmount(.22f);
        sheetNavigation = s(obj(sheet.get("node")), "type").equals("navigation");
        sheetWidth = n(sheet, "width", sheetNavigation ? 720 : 400);
        sheetHeight = sheet.containsKey("height") ? n(sheet, "height", 600) : 0;
        window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        placeSheet();
      }
    }
    binding = false;
    if (!focus.isEmpty()) {
      View view = identified.get(focus);
      if (view != null) {
        view.requestFocus();
      }
    }
    // The editor that had the keyboard was taken out of the window (the
    // emoji search closing, a sheet rebuilding). Removing it focuses
    // whichever editor is left, usually the composer, and the keyboard
    // stays up over a message that is not being edited. Hide it unless
    // this update put the same field back.
    if (focused instanceof EditText && !focused.isAttachedToWindow()) {
      View now = dialog != null && dialog.isShowing() ? dialog.getCurrentFocus() : activity.getCurrentFocus();
      boolean restored = now != null && now.isAttachedToWindow() && !focus.isEmpty()
          && focus.equals(str(now.getTag()));
      if (!restored) {
        if (now instanceof EditText)
          now.clearFocus();
        hideImeUnlessEditing();
      }
    }
    applyPendingFocus();
  }

  /**
   * Focus a field that was tapped, or asked to take focus, while it was disabled.
   * Runs after the tree is in the window, in the same pass that enabled it.
   * A field that is still disabled stays in the set.
   */
  /** What the last activity's focused field was (PadSession.keptFocus), until it is given back. */
  PadSession.KeptFocus restoring;

  /**
   * Whether the keyboard was up for the field: the platform closes it as the change begins, a
   * moment before the activity is destroyed, so one closed within the last second counts.
   */
  private boolean keyboardWas(WindowInsets insets) {
    return keyboardInset > 0 || insets != null && insets.isVisible(WindowInsets.Type.ime())
        || android.os.SystemClock.uptimeMillis() - keyboardGoneAt < KEYBOARD_GONE_MS;
  }
  private long keyboardGoneAt = -KEYBOARD_GONE_MS;
  static final long KEYBOARD_GONE_MS = 1000;

  /** How many times, 100 ms apart, the restored field is looked for before it is given up on. */
  static final int RESTORE_TRIES = 30;

  /** The rebuilt tree arrives in passes; the field gets its focus back in the one that holds it. */
  private void giveFocusBack(int tries) {
    root.postDelayed(() -> {
      if (restoring == null)
        return;
      applyPendingFocus();
      if (restoring == null)
        return;
      if (tries > 0)
        giveFocusBack(tries - 1);
      else {
        // The field never came back: the module, which was told nothing of the rebuild,
        // still has the caret in it. Now it hears the caret left.
        if (restoring.events)
          session.action(restoring.id + ".blur", null);
        focusWhenEnabled.remove(restoring.id);
        restoring = null;
      }
    }, 100);
  }

  /** The keyboard waits for the window to have the focus, which the rebuilt one gets a moment later. */
  private void showWhenFocused(EditText editor, InputMethodManager keyboard, int tries) {
    if (editor.hasWindowFocus() && editor.hasFocus()) {
      keyboard.showSoftInput(editor, InputMethodManager.SHOW_IMPLICIT);
      return;
    }
    if (tries > 0 && editor.isAttachedToWindow())
      editor.postDelayed(() -> showWhenFocused(editor, keyboard, tries - 1), 100);
  }

  /** Scroll offsets the last activity left (PadSession.keptScroll), until each is given back. */
  Map<String, Integer> scrollingBack;

  /**
   * Each scroll view of the rebuilt tree is scrolled back to where the reader had it, as soon as
   * its content is tall enough to be there. One put back is left alone after, so the reader is
   * never fought. A transcript that was at its end is not here: it follows its end (EndFollower).
   */
  private void scrollBack(int tries) {
    root.postDelayed(() -> {
      if (scrollingBack == null)
        return;
      for (Iterator<Map.Entry<String, Integer>> it = scrollingBack.entrySet().iterator(); it.hasNext();) {
        Map.Entry<String, Integer> entry = it.next();
        View view = identified.get(entry.getKey());
        if (!(view instanceof ScrollView) || !view.isAttachedToWindow() || view.getHeight() == 0
            || ((ScrollView) view).getChildCount() == 0)
          continue;
        ScrollView scroll = (ScrollView) view;
        int room = scroll.getChildAt(0).getHeight() - scroll.getHeight();
        if (room < entry.getValue() && tries > 0)
          continue;
        scroll.scrollTo(0, Math.max(0, Math.min(entry.getValue(), room)));
        it.remove();
      }
      if (scrollingBack.isEmpty() || tries == 0)
        scrollingBack = null;
      else
        scrollBack(tries - 1);
    }, 100);
  }

  /**
   * Where each list stands, by id, before views are built again (a rebuild, or a graft of the
   * part that changed): a list scrolled down came back at its top. An agent opened the Mac's
   * status at a heading; the panel went there, and jumped back to its top 2.5 seconds later,
   * when the words saying an agent had opened it left the screen, which is a change of structure.
   * A transcript is not here: it keeps its own place (EndFollower).
   */
  Map<String, Integer> stood(Map<String, View> widgets) {
    Map<String, Integer> stood = new HashMap<>();
    for (Map.Entry<String, View> was : widgets.entrySet())
      if (was.getValue() instanceof ScrollView && was.getValue().isAttachedToWindow()
          && was.getValue().getScrollY() > 0 && endFollower((ScrollView) was.getValue()) == null)
        stood.put(was.getKey(), was.getValue().getScrollY());
    return stood;
  }

  /** Puts each list back where it stood, before the next frame is drawn (one that was not built
   * again is where it was already). */
  void standAgain(Map<String, Integer> stood, Map<String, View> before) {
    for (Map.Entry<String, Integer> was : stood.entrySet()) {
      View now = identified.get(was.getKey());
      if (now == null)
        now = before.get(was.getKey());
      if (!(now instanceof ScrollView) || !now.isAttachedToWindow() && now.getParent() == null)
        continue;
      ScrollView scroll = (ScrollView) now;
      if (endFollower(scroll) == null && scroll.getChildAt(0) instanceof LinearLayout)
        settleScroll(scroll, (LinearLayout) scroll.getChildAt(0), was.getValue());
    }
  }

  /** The activity is being recreated for a configuration change: leave its scroll offsets and focused field for the next. */
  void keepState() {
    Map<String, Integer> scrolled = new HashMap<>();
    for (Map.Entry<String, View> entry : identified.entrySet())
      if (entry.getValue() instanceof ScrollView && entry.getValue().isAttachedToWindow()) {
        ScrollView scroll = (ScrollView) entry.getValue();
        // One anchored to its end (the transcript) follows its end if the reader was there.
        EndFollower follower = endFollower(scroll);
        boolean following = follower != null && follower.stand == Stand.AT_END;
        if (!following && (scroll.getScrollY() > 0 || follower != null))
          scrolled.put(entry.getKey(), scroll.getScrollY());
      }
    session.keptScroll = scrolled;
    View held = dialog != null ? dialog.getCurrentFocus() : activity.getCurrentFocus();
    session.keptFocus = null;
    if (!(held instanceof EditText) || !held.isAttachedToWindow() || str(held.getTag()).isEmpty())
      return;
    EditText editor = (EditText) held;
    WindowInsets insets = editor.getRootWindowInsets();
    session.keptFocus = new PadSession.KeptFocus(str(editor.getTag()), keyboardWas(insets),
        fieldEvents.contains(str(editor.getTag())));
  }

  /**
   * The activity is being recreated for a configuration change. A field losing the focus as
   * this window is taken apart, and the same field getting it back in the next (restoring), is
   * the host rebuilding, not the owner moving the caret: neither is reported. A module told of
   * them took a rotation for the owner reaching into the draft to edit it.
   */
  private boolean handingOver;
  void handingOver() {
    handingOver = true;
  }
  /** Whether a field's change of focus is one the module is told of (handingOver). */
  private boolean focusIsOwners(String id, boolean focused) {
    return focusReported(handingOver, hostRebuild > 0, asking, restoring != null && restoring.id.equals(id), focused);
  }
  /**
   * Whether a move of a field's caret is one the module is told of. The platform moves it as the
   * window is taken apart and as the field in the next is given the focus (to the end of its text):
   * not the owner putting it anywhere, and not what the module said it should be (it is put back
   * from the node, placeSelection).
   */
  private boolean selectionIsOwners(String id) {
    return selectionReported(handingOver, hostRebuild > 0, restoring != null && restoring.id.equals(id));
  }

  void applyPendingFocus() {
    if (measuring || focusWhenEnabled.isEmpty())
      return;
    // Asked before the owner went on to a secret field: that request is over.
    if (typingSecret()) {
      focusWhenEnabled.clear();
      return;
    }
    InputMethodManager keyboard = activity.getSystemService(InputMethodManager.class);
    focusWhenEnabled.removeAll(secretIds);
    for (String id : new ArrayList<>(focusWhenEnabled)) {
      EditText editor = editors.get(id);
      if (editor == null || !editor.isEnabled() || !editor.isAttachedToWindow())
        continue;
      focusWhenEnabled.remove(id);
      asking = true;
      try {
        editor.requestFocus();
      } finally {
        asking = false;
      }
      reassertSelection(id, editor);
      boolean show = true;
      if (restoring != null && restoring.id.equals(id)) {
        // The caret is not given back from here: the rebuilt field has the one its node says
        // (writeField), the same as before the window was taken apart.
        show = restoring.keyboard;
        restoring = null;
      }
      if (show && keyboard != null)
        showWhenFocused(editor, keyboard, RESTORE_TRIES);
    }
  }
  // Editors holding keystrokes the module has not heard of yet, by id, with how many reports
  // are on their way. The tree's value for such an editor is older than what it shows: writing
  // it back erased the keystroke (a reply arriving as the owner began to type cost a letter).
  final Map<String, Integer> unsent = new HashMap<>();

  // The control a finger holds (a drawing being dragged, a slider being slid), where a drawing's
  // drag last was (0 to 1 across it), and whether the tree changed meanwhile and is to be
  // rebuilt when the finger lifts.
  String draggingID = "";
  double dragX, dragY;
  boolean rebuildPending;

  // Text fields in use: a finger on one, or its editing menu (Paste, Cut, Copy, Select all)
  // open. Like a held slider, a field in use is not rebuilt from under its gesture: taking it
  // out of the window cancels the long press before the menu appears, and closes a menu that
  // is open. A sheet whose structure changed meanwhile, or the tree itself when the field is not
  // in a sheet, is bound in place, and is rebuilt when the field is let go (or after
  // EDITOR_HOLD_LIMIT_MILLIS, if a release was never reported).
  int editorTouches = 0, editorMenus = 0;
  boolean sheetRebuildWaiting;
  long sheetRebuildWaitingSince;
  static final long EDITOR_HOLD_LIMIT_MILLIS = 20_000;

  boolean editorInUse() {
    if (editorTouches == 0 && editorMenus == 0)
      return false;
    if (sheetRebuildWaiting
        && android.os.SystemClock.uptimeMillis() - sheetRebuildWaitingSince
            >= EDITOR_HOLD_LIMIT_MILLIS) {
      editorTouches = 0;
      editorMenus = 0;
      return false;
    }
    return true;
  }

  /** A text field was let go: the sheet is rebuilt now if it was waiting to be. */
  void editorReleased() {
    root.post(() -> {
      if (sheetRebuildWaiting && editorTouches == 0 && editorMenus == 0) {
        lastTree = "";
        changed();
      }
    });
  }

  /**
   * Counts a field's editing menus as it opens and closes them. It changes nothing in them:
   * the platform's own Paste, Cut, Copy, Select all and the rest stay exactly as they are.
   */
  final ActionMode.Callback editorMenu = new ActionMode.Callback() {
    @Override
    public boolean onCreateActionMode(ActionMode mode, Menu menu) {
      editorMenus++;
      return true;
    }
    @Override
    public boolean onPrepareActionMode(ActionMode mode, Menu menu) {
      return false;
    }
    @Override
    public boolean onActionItemClicked(ActionMode mode, MenuItem item) {
      return false;
    }
    @Override
    public void onDestroyActionMode(ActionMode mode) {
      editorMenus = Math.max(0, editorMenus - 1);
      editorReleased();
    }
  };

  /**
   * The finger let go of the control it held. The tree is rebuilt once this event has been
   * dealt with, never inside it: taking a view out of the hierarchy while its own touch is
   * being dispatched corrupts the parent's list of children.
   */
  void released() {
    root.post(() -> {
      draggingID = "";
      if (rebuildPending) {
        rebuildPending = false;
        lastTree = "";
        changed();
      }
    });
  }

  /** The gesture is over: rebuild the tree if it changed while the finger was down. */
  void gestureEnded() {
    root.post(() -> {
      if (rebuildPending && draggingID.isEmpty()) {
        rebuildPending = false;
        lastTree = "";
        changed();
      }
    });
  }

  /** The node with this id in a view tree, or null. */
  static Map<String, Object> find(Object raw, String id) {
    if (raw instanceof Map) {
      Map<String, Object> node = obj(raw);
      if (id.equals(s(node, "id")))
        return node;
      for (Object child : node.values()) {
        Map<String, Object> found = find(child, id);
        if (found != null)
          return found;
      }
    } else if (raw instanceof List) {
      for (Object child : (List<?>) raw) {
        Map<String, Object> found = find(child, id);
        if (found != null)
          return found;
      }
    }
    return null;
  }

  // The open sheet's size as its node asks (points; height 0 for a navigation sheet's share of
  // the screen or a plain sheet's own height), and how much of the screen's bottom the keyboard
  // covers (pixels).
  boolean sheetNavigation;
  double sheetWidth, sheetHeight;
  /** The sheet asked for the whole screen between the system bars (full_bleed = true). */
  boolean sheetFullBleed;
  /** A sheet's corner radius and the room left around it, in dp, unless it is full-bleed. */
  static final int SHEET_CORNER = 24, SHEET_MARGIN = 12;
  int keyboardInset;

  /**
   * Sizes and places the open sheet. adjustResize does not shrink a window of a set height, nor
   * any window drawn edge to edge, so the keyboard used to cover the bottom of a sheet: the
   * chat's draft could not be seen while it was typed. With the keyboard up the sheet sits at the
   * top of what is left of the screen and is no taller than that.
   */
  void placeSheet() {
    Window window = dialog == null ? null : dialog.getWindow();
    if (window == null)
      return;
    // The app's own window, which is the screen unless it was given a smaller one.
    View frame = activity.getWindow().getDecorView();
    android.graphics.Rect screen = frame.getWidth() > 0
        ? new android.graphics.Rect(0, 0, frame.getWidth(), frame.getHeight())
        : activity.getWindowManager().getCurrentWindowMetrics().getBounds();
    int margin = sheetFullBleed ? 0 : dp(SHEET_MARGIN);
    // Full-bleed: everything between the system bars and cutouts, whatever size was asked.
    int width = sheetFullBleed
        ? screen.width() - frame.getPaddingLeft() - frame.getPaddingRight()
        : Math.min(screen.width() - 2 * margin, dp(sheetWidth));
    int height = sheetFullBleed ? screen.height()
        : sheetHeight > 0 ? dp(sheetHeight)
        : sheetNavigation ? (int) (screen.height() * .88) : WindowManager.LayoutParams.WRAP_CONTENT;
    // What is left between the system bars, or the keyboard when it is up: the activity is
    // padded by both. A sheet is never taller than that; one that would be scrolls.
    int room = screen.height() - frame.getPaddingTop()
        - Math.max(frame.getPaddingBottom(), keyboardInset) - 2 * margin;
    if (height == WindowManager.LayoutParams.WRAP_CONTENT) {
      View content = dialog.findViewById(android.R.id.content);
      if (content != null) {
        content.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
            View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED));
        if (content.getMeasuredHeight() > room)
          height = room;
      }
    } else if (height > room)
      height = room;
    WindowManager.LayoutParams at = window.getAttributes();
    int gravity = keyboardInset > 0 || sheetFullBleed ? Gravity.TOP | Gravity.CENTER_HORIZONTAL
                                                      : Gravity.CENTER;
    // y is measured from under the status bar.
    int y = keyboardInset > 0 || sheetFullBleed ? margin : 0;
    // Placed again at every change of what it depends on, and left alone when nothing moved.
    if (at.gravity == gravity && at.y == y && at.width == width && at.height == height)
      return;
    at.gravity = gravity;
    at.y = y;
    window.setAttributes(at);
    window.setLayout(width, height);
  }

  /**
   * The window's insets changed (system bars, cutout, keyboard, a new size): ime is what the
   * keyboard covers, in pixels. The sheet is placed from the insets as they now stand, whether
   * or not the keyboard moved: a sheet built before the bars' sizes arrived (the activity was
   * recreated by light/dark, a fold, a rotation) used to keep the whole screen for itself and
   * leave its message box under the navigation bar.
   */
  void insetsChanged(int ime) {
    if (ime == 0 && keyboardInset > 0)
      keyboardGoneAt = android.os.SystemClock.uptimeMillis();
    keyboardInset = ime;
    placeSheet();
  }

  /**
   * Whether the views must be rebuilt although the module's tree has not changed: it names a
   * sheet that is not the one open and showing, or a screen with nothing built for it. The
   * platform takes windows away on its own (back cancels a sheet, a stopped activity is
   * recreated), and a comparison with the last tree alone never sees that.
   */
  static boolean stale(String wantedSheet, String openSheet, boolean sheetShowing,
      boolean wantsScreen, boolean screenBuilt) {
    if (!wantedSheet.isEmpty() && (!wantedSheet.equals(openSheet) || !sheetShowing))
      return true;
    return wantsScreen && !screenBuilt;
  }

  /**
   * The activity is in front again: puts back whatever the module's tree asks for that is no
   * longer on screen, so a return from Back, Home, recents or a recreation is never a blank
   * window. A failure to build is reported to the module, never swallowed.
   */
  void reconcile() {
    try {
      Map<String, Object> node = obj(session.tree.get("root"));
      Map<String, Object> sheet = obj(node.get("sheet"));
      if (sheet.isEmpty())
        sheet = popover(node);
      boolean showing = dialog != null && dialog.isShowing();
      if (stale(s(sheet, "id"), sheetID, showing, !node.isEmpty(), root.getChildCount() > 0))
        lastTree = "";
      changed();
    } catch (RuntimeException failed) {
      session.fail("resume", failed);
    }
  }

  /** Takes an open menu down: its window is going (MainActivity.onDestroy). */
  void closeMenu() {
    if (menu != null) {
      AlertDialog closing = menu;
      menu = null;
      closing.dismiss();
    }
  }
  void dismiss() {
    if (dialog != null) {
      Dialog closing = dialog;
      dialog = null;
      session.surface.sheetGone(closing);
      closing.dismiss();
    }
    sheetID = "";
    sheetStructure = "";
    sheetNode = Map.of();
    sheetRebuildWaiting = false;
  }

  /** Whether one of a plan's nodes is what holds a view: building it again takes the view out. */
  static boolean holds(List<Map<String, Object>> nodes, Map<String, View> widgets, View view) {
    for (Map<String, Object> node : nodes) {
      View old = widgets.get(s(node, "id"));
      if (old != null && descendant(old, view))
        return true;
    }
    return false;
  }

  /**
   * A whole window is being rebuilt while a text field in it has the keyboard, which closes
   * the keyboard. It should not happen for a change elsewhere on screen, so the log says which
   * change could not be confined: the next report of a keyboard that went away is read here.
   */
  void rebuiltUnderKeyboard(String window, Regraft plan) {
    List<String> ids = new ArrayList<>();
    for (Map<String, Object> node : plan.nodes) ids.add(s(node, "id"));
    HostLog.log(HostLog.WARN, "PadViews", "rebuilt under the keyboard: the " + window + " changed at "
        + (plan.confined() ? "what holds the field, " + String.join(", ", ids) : plan.unconfined), null);
  }

  static Object structure(Object raw) {
    return structure(raw, false);
  }

  /** Whether a node is a vertical scroll with an id: one bindExisting refills and resizes in place. */
  static boolean refilledScroll(Map<String, Object> node) {
    return !s(node, "id").isEmpty() && s(node, "type").equals("scroll")
        && !s(node, "axis").equals("horizontal");
  }

  /** The keys of an identified vertical scroll that bindExisting sets on its views in place. */
  static final Set<String> SCROLL_FRAME_KEYS = Set.of("height", "padding");

  /**
   * What of a node tree decides which views it is built from; the rest is set on the views in
   * place. As an outline it also leaves out the children of scroll views that have an id.
   */
  static Object structure(Object raw, boolean outline) {
    if (raw instanceof Map) {
      // Sorted: structures are compared as text, and a Luau table's keys come in no set order,
      // so the same node could read as a different one and the sheet was rebuilt under the
      // keyboard at a keystroke.
      // A node with an id has its opacity set in place too (bindExisting): the chat's send
      // button dims while the draft is empty, and that is not a reason to rebuild either.
      Map<String, Object> result = new TreeMap<>();
      for (Map.Entry<String, Object> entry : obj(raw).entrySet())
        if (structural(obj(raw), entry.getKey(), outline))
          result.put(entry.getKey(), structure(entry.getValue(), outline));
      return result;
    }
    if (raw instanceof List) {
      List<Object> result = new ArrayList<>();
      for (Object child : list(raw)) result.add(structure(child, outline));
      return result;
    }
    return raw;
  }

  /**
   * What a scroll's (or an easing container's) children were filled from. An identified
   * vertical scroll's own size and padding are not in it: bindScrollFrame sets them on the
   * view, and refilling for them took the children out of the window, the field being typed
   * into with them. The keyboard opening shortens a scroll whose height is a share of the screen.
   */
  static Object filled(Map<String, Object> node) {
    Object all = structure(node);
    if (refilledScroll(node))
      obj(all).keySet().removeAll(SCROLL_FRAME_KEYS);
    return all;
  }

  /** The keys of any node that are set on its view in place (bindExisting), never structure. */
  static final Set<String> IN_PLACE_KEYS =
      Set.of("value", "selection", "disabled", "ops", "text", "animate_key", "placeholder", "pan_x", "pan_ease",
          "back_guard", "reveal", "reveal_token", "on_end", "to_end_token", "end_row", "end_row_pulls", "on_end_token",
          "on_place", "place");

  /**
   * Whether a node's key decides which views it is built from. The one statement of it:
   * structure() and regraft() both ask here, so what one binds in place the other never rebuilds.
   */
  static boolean structural(Map<String, Object> node, String key, boolean outline) {
    // (animate_key asks a host to ease a change; this host shows it at once, so it is
    // nothing to rebuild for. The chat's status line changes it with every new line, and
    // each one rebuilt the sheet around the draft.)
    // placeholder is set in place (setHint). Changing "Connecting…" to "Message"
    // must not rebuild the sheet: a rebuild drops the editor and the keystroke
    // that arrived as it became able to take input.
    // pan_x and pan_ease are how far the rows are slid, set in place (applyPan).
    if (IN_PLACE_KEYS.contains(key))
      return false;
    boolean identified = !s(node, "id").isEmpty();
    // A node with an id has its opacity and its spoken label set in place too. The Mac's bars
    // in the chat's bar say their readings in the label, a new one every few seconds, and each
    // rebuilt the sheet: the message box left the window and the keyboard closed (2026-12-19).
    if (identified && (key.equals("opacity") || key.equals("label")))
      return false;
    // So are the children of a container that eases their changes of place: it is
    // rearranged in place (rearrange), which is what there is to animate.
    // Only what bindExisting really does refill: a sideways scroll with an id is not, and
    // leaving its children out kept showing the old ones when they changed.
    if (outline && identified && key.equals("children")
        && (refilledScroll(node) || yes(node.get("animate_children"))))
      return false;
    // The size and padding of such a scroll are set in place as well: a topic strip that
    // unfolds changes its height, and that rebuilt the whole sheet (the transcript redrawn
    // from the top, the keyboard dropped) where one layout pass is all it needs.
    return !(outline && refilledScroll(node) && SCROLL_FRAME_KEYS.contains(key));
  }

  // MARK: A change is built where it is

  /**
   * The rule the fixes above were cases of: a change to one part of the tree never rebuilds
   * another. When the structure changes, the views built again are those of the changed nodes
   * alone, each put where the one before it was; every other view stays in its window with
   * what is the view's own (the focus, the keyboard, a selection, how far it is scrolled).
   * The whole tree is rebuilt only when a change cannot be confined to a node that can be
   * swapped, and the log then says which change that was (Regraft.unconfined).
   */
  static final class Regraft {
    /** The nodes to build again, outermost only; empty when nothing structural changed. */
    final List<Map<String, Object>> nodes = new ArrayList<>();
    /** Where the first change that no node confines is, as a path of keys; null when confined. */
    String unconfined;
    /** Ids that more than one node has: which view is which is then not known. */
    final Set<String> repeated = new HashSet<>();
    final Deque<String> path = new ArrayDeque<>();

    boolean confined() {
      return unconfined == null;
    }
  }

  /** The containers whose children are each one view, placed by add() or a zstack's frame. */
  static final Set<String> SLOTTED = Set.of("hstack", "vstack", "grid", "zstack", "navigation");

  /**
   * What of a child its container reads to place it. A change in one is the container's to
   * make, so the container is what is built again.
   */
  static List<Object> placement(Map<String, Object> n) {
    String type = s(n, "type");
    return Arrays.asList(type, json(n.get("width")), json(n.get("height")), json(n.get("max_width")),
        json(n.get("max_height")), s(n, "frame_align"),
        type.equals("spacer") ? json(n.get("min")) : "", type.equals("picker") ? s(n, "style") : "");
  }

  /**
   * How to show `now` with the views built from `was`: which nodes to build again. `live` is
   * the ids whose views are in the window. A node can be swapped when it has an id of its own
   * with a view in the window, sits in a container that holds each child as one view
   * (SLOTTED), is placed there as it was (placement), and is not inside a button or a
   * passthrough (their content is built knowing it is). A change nothing confines sets
   * `unconfined`.
   */
  static Regraft regraft(Map<String, Object> was, Map<String, Object> now, Set<String> live) {
    Regraft plan = new Regraft();
    countIds(now, new HashSet<>(), plan.repeated);
    confine(was, now, false, false, false, live, plan);
    return plan;
  }

  private static void countIds(Object raw, Set<String> seen, Set<String> repeated) {
    if (raw instanceof Map) {
      String id = s(obj(raw), "id");
      if (!id.isEmpty() && !seen.add(id))
        repeated.add(id);
      for (Object child : obj(raw).values()) countIds(child, seen, repeated);
    } else if (raw instanceof List)
      for (Object child : (List<?>) raw) countIds(child, seen, repeated);
  }

  private static boolean differs(Regraft plan) {
    if (plan.unconfined == null) {
      List<String> keys = new ArrayList<>(plan.path);
      Collections.reverse(keys);
      plan.unconfined = String.join(".", keys);
    }
    return false;
  }

  /** Whether the difference between two values is nothing, or lies in nodes added to the plan. */
  private static boolean confine(Object was, Object now, boolean slot, boolean placed,
      boolean handed, Set<String> live, Regraft plan) {
    if (was instanceof Map && now instanceof Map) {
      Map<String, Object> a = obj(was), b = obj(now);
      int mark = plan.nodes.size();
      String noted = plan.unconfined;
      String id = s(b, "id"), type = s(b, "type");
      plan.path.push(id.isEmpty() ? type : type + "#" + id);
      try {
        if (within(a, b, handed, live, plan))
          return true;
      } finally {
        plan.path.pop();
      }
      if (slot && !handed && !id.isEmpty() && id.equals(s(a, "id")) && type.equals(s(a, "type"))
          && !NOT_MEASURABLE.contains(type) && live.contains(id) && !plan.repeated.contains(id)
          && (!placed || placement(a).equals(placement(b)))) {
        // This node holds the change: what was found inside it is its to rebuild.
        plan.nodes.subList(mark, plan.nodes.size()).clear();
        plan.nodes.add(b);
        plan.unconfined = noted;
        return true;
      }
      return false;
    }
    if (was instanceof List && now instanceof List) {
      List<?> a = (List<?>) was, b = (List<?>) now;
      if (a.size() != b.size())
        return differs(plan);
      for (int i = 0; i < a.size(); i++)
        if (!confine(a.get(i), b.get(i), slot, placed, handed, live, plan))
          return false;
      return true;
    }
    // As structure() compares them: by how they are written.
    return json(was).equals(json(now)) || differs(plan);
  }

  private static boolean within(Map<String, Object> a, Map<String, Object> b, boolean handed,
      Set<String> live, Regraft plan) {
    String type = s(b, "type");
    boolean below = handed || yes(b.get("passthrough")) || type.matches("button|menu");
    Set<String> keys = new TreeSet<>(a.keySet());
    keys.addAll(b.keySet());
    for (String key : keys) {
      boolean inA = a.containsKey(key) && structural(a, key, true),
              inB = b.containsKey(key) && structural(b, key, true);
      if (!inA && !inB)
        continue;
      plan.path.push(key);
      try {
        if (inA != inB)
          return differs(plan);
        boolean bar = type.equals("navigation") && (key.equals("leading") || key.equals("trailing"));
        boolean slot = bar || (key.equals("children") && SLOTTED.contains(type));
        if (!confine(a.get(key), b.get(key), slot, !bar, below, live, plan))
          return false;
      } finally {
        plan.path.pop();
      }
    }
    return true;
  }

  /** The ids whose views are in the same window as `within`. */
  static Set<String> live(Map<String, View> widgets, View within) {
    Set<String> ids = new HashSet<>();
    View top = within == null ? null : within.getRootView();
    for (Map.Entry<String, View> e : widgets.entrySet())
      if (top != null && e.getValue().isAttachedToWindow() && e.getValue().getRootView() == top)
        ids.add(e.getKey());
    return ids;
  }

  /**
   * Builds each node of a plan again and puts its view where the one before it was, with the
   * place its container gave that one. Nothing else in the window is touched. False when a
   * view to replace is not there, and the caller rebuilds the whole.
   */
  boolean graft(List<Map<String, Object>> nodes, Map<String, View> previous) {
    for (Map<String, Object> node : nodes) {
      View old = previous.get(s(node, "id"));
      if (old == null || !(old.getParent() instanceof ViewGroup))
        return false;
      ViewGroup parent = (ViewGroup) old.getParent();
      int at = parent.indexOfChild(old);
      ViewGroup.LayoutParams place = old.getLayoutParams();
      // What the old view held is known by its ids no longer.
      previous.values().removeIf(view -> descendant(old, view));
      View fresh = build(node, 1);
      // (A text field is built as the view it was: building it took it out already.)
      if (old.getParent() == parent)
        parent.removeView(old);
      detach(fresh);
      parent.addView(fresh, Math.min(at, parent.getChildCount()), place);
    }
    return true;
  }

  // How far the rows that follow a sideways drag (pan_move) are slid to the left, in points: the
  // scroll node's pan_x. It is set in place, never a reason to rebuild a row. A node with
  // pan_ease takes its change over a moment (the rows springing back), not at once.
  double panShift, panTarget;
  ValueAnimator panEasing;
  final Set<View> panMoves = Collections.newSetFromMap(new WeakHashMap<View, Boolean>());
  static final long PAN_EASE_MILLIS = 220;

  // The views that hold a pan_move view, between it and the scroll view, drawn without clipping
  // while the rows are slid (so what slides is not cut at its own old bounds), with what each did
  // before. Nothing above the scroll view is ever touched: the slide stays inside the transcript's
  // own bounds, and a transcript at rest clips as any other, so rows scrolled out of sight are not
  // drawn.
  final Map<ViewGroup, Boolean> panUnclipped = new WeakHashMap<>();

  void unclipPanPaths() {
    for (View mover : panMoves)
      for (ViewParent up = mover.getParent(); up instanceof ViewGroup && !(up instanceof PanScrollView); up = up.getParent()) {
        ViewGroup holder = (ViewGroup) up;
        if (!panUnclipped.containsKey(holder)) {
          panUnclipped.put(holder, holder.getClipChildren());
          holder.setClipChildren(false);
        }
      }
  }

  void clipPanPaths() {
    for (Map.Entry<ViewGroup, Boolean> was : panUnclipped.entrySet())
      was.getKey().setClipChildren(was.getValue());
    panUnclipped.clear();
  }

  void applyPan(double target, boolean ease) {
    if (target == panTarget)
      return;
    panTarget = target;
    if (panEasing != null)
      panEasing.cancel();
    panEasing = null;
    if (!ease || target == panShift) {
      slide(target);
      return;
    }
    ValueAnimator easing = ValueAnimator.ofFloat((float) panShift, (float) target);
    easing.setDuration(PAN_EASE_MILLIS);
    easing.setInterpolator(new android.view.animation.DecelerateInterpolator());
    easing.addUpdateListener(a -> slide((Float) a.getAnimatedValue()));
    panEasing = easing;
    easing.start();
  }

  void slide(double points) {
    if (points != 0)
      unclipPanPaths();
    else
      clipPanPaths();
    panShift = points;
    float px = (float) (points * density());
    for (View view : panMoves)
      view.setTranslationX(-px);
  }

  void bindExisting(Map<String, Object> node, Map<String, View> previous) {
    String id = s(node, "id");
    View widget = previous.get(id);
    if (widget != null) {
      identified.put(id, widget);
      widget.setEnabled(!yes(node.get("disabled")));
      if (widget instanceof EditText)
        ((EditText) widget).setHint(s(node, "placeholder"));
      widget.setAlpha((float) n(node, "opacity", 1));
      // As built() says it: the node's label, or its id.
      widget.setContentDescription(s(node, "label").isEmpty() ? id : s(node, "label"));
      if (widget instanceof ScrollView && refilledScroll(node))
        bindScrollFrame(widget, node);
      if (widget instanceof PanScrollView)
        applyPan(n(node, "pan_x", 0), yes(node.get("pan_ease")));
      // A scroll view whose content changed is refilled and the views around it stay. The
      // whole sheet used to be rebuilt when a chat message arrived, which took the draft's
      // editor off the keyboard for a moment: a key pressed just then was lost.
      if (widget instanceof ScrollView && s(node, "type").equals("scroll") && draggingID.isEmpty()
          && !json(filled(node)).equals(scrolled.get(id))) {
        ScrollView scroll = (ScrollView) widget;
        LinearLayout group = (LinearLayout) scroll.getChildAt(0);
        // Where the owner had scrolled it: emptying the view sends it to the top, and a
        // list being worked down (sixty voices) must stay where it was. A transcript
        // anchored to its end is not restored here: EndFollower keeps it at the end if the
        // reader was there, and where it was if not.
        int offset = scroll.getScrollY();
        // A filter refills this scroll and detaches the focused field. The field
        // is reused by id; asking for focus again puts the caret back.
        View focused = scroll.findFocus();
        String focusedID = focused == null ? "" : str(focused.getTag());
        // Its children are keyed by id: one whose node is just as it was keeps its views, and
        // only what changed is built (a reply being written rebuilt the whole transcript, every
        // bubble, at each new line of it: 🎯T1460).
        Map<String, View> kept = new HashMap<>();
        for (int i = 0; i < group.getChildCount(); i++) {
          String tag = str(group.getChildAt(i).getTag());
          if (!tag.isEmpty())
            kept.put(tag, group.getChildAt(i));
        }
        // A transcript is put where its rule says once the refill is laid out. Asked for before
        // the rows go: from here until then nothing the refill does to the offset (the focus
        // passing to another row) is taken for the reader's own scrolling.
        EndFollower follower = endFollower(scroll);
        if (follower != null) {
          follower.bindEnd(node);
          follower.bindPlace(node);
          follower.settleBeforeDraw(offset);
        }
        group.removeAllViews();
        fillScroll(scroll, group, node, 0, kept, previous);
        if (!focusedID.isEmpty()) {
          View again = identified.get(focusedID);
          if (again != null)
            again.requestFocus();
        }
        // Put back before the next frame is drawn, once the new children are laid out, not a
        // frame later: that showed the transcript at the top, then jumped it back.
        if (follower == null && offset > 0)
          settleScroll(scroll, group, offset);
        revealRow(scroll, group, node);
        easeToEnd(scroll, group, node);
        return;
      }
      if (widget instanceof ScrollView && (s(node, "type").equals("scroll")
          || (widget instanceof FormScroll && node.containsKey("reveal_token")))) {
        if (endFollower((ScrollView) widget) != null) {
          endFollower((ScrollView) widget).bindEnd(node);
          endFollower((ScrollView) widget).bindPlace(node);
        }
        revealRow((ScrollView) widget, (LinearLayout) ((ScrollView) widget).getChildAt(0), node);
        easeToEnd((ScrollView) widget, (LinearLayout) ((ScrollView) widget).getChildAt(0), node);
      }
      if (yes(node.get("animate_children")) && widget instanceof LinearLayout
          && draggingID.isEmpty() && !json(filled(node)).equals(scrolled.get(id))) {
        rearrange((LinearLayout) widget, node);
        return;
      }
      if (widget instanceof EditText) {
        // A secret field's text is the owner's alone: its node has no value, and writing that
        // back wiped what they had typed at every redraw.
        if (!secretIds.contains(id) && !unsent.containsKey(id) && !session.typed.ahead(id))
          writeField((EditText) widget, s(node, "value"), node.get("selection"));
        declareSelection(id, node.get("selection"));
      } else if (widget instanceof TextView && s(node, "type").equals("text")) {
        // Words that grow in place move the end of a transcript down: EndFollower sees the
        // content change and follows it if the reader was at the end.
        showText((TextView) widget, node, s(node, "text"));
      }
      if (widget instanceof ImageView && s(node, "type").equals("drawing"))
        ((ImageView) widget).setImageDrawable(drawingDrawable(node));
      guardBack(widget, node);
      if (widget instanceof SeekBar)
        ((SeekBar) widget)
            .setProgress((int) ((n(node, "value", 0) - n(node, "min", 0))
                / Math.max(.001, n(node, "max", 1) - n(node, "min", 0)) * 1000));
    }
    // A button's content too: the chat's status line is the text inside one, and its words
    // (Working…, voice's lines, a toast) were never set in place, only when something else
    // rebuilt the sheet.
    for (String key : new String[] {"children", "leading", "trailing", "content", "label_view"})
      for (Object child : node.get(key) instanceof Map ? List.of(node.get(key)) : list(node.get(key)))
        bindExisting(obj(child), previous);
  }
  /**
   * Sets an identified scroll's height and padding from its node, on the view that is there.
   * Both are laid out in the same pass as the refilled children, before the next frame is
   * drawn, so a strip that unfolds is never seen at its old size with its new rows.
   */
  void bindScrollFrame(View widget, Map<String, Object> node) {
    ViewGroup.LayoutParams layout = widget.getLayoutParams();
    int height = size(node, "height", -2);
    if (layout != null && layout.height != height) {
      layout.height = height;
      widget.setLayoutParams(layout);
    }
    if (node.containsKey("padding"))
      applyPadding(widget, node);
    else
      widget.setPadding(0, 0, 0, 0);
  }

  /** The reveal_token each identified scroll last showed, by id: a new one asks for a scroll. */
  final Map<String, Long> revealed = new HashMap<>();

  /** How long the scroll to a revealed row takes. */
  static final int REVEAL_MILLIS = 300;

  /**
   * The offset that puts a row at the top of a scroll view, or as near as the content allows
   * (never past its end, so a short list goes to the bottom instead).
   */
  static int revealOffset(int rowTop, int contentHeight, int room) {
    return Math.max(0, Math.min(rowTop, contentHeight - room));
  }

  /**
   * A scroll node may ask for one of its rows to be brought into view (reveal = the row's id,
   * reveal_token = a number that changes with each ask): the topic strip, when the snoozed
   * topics are listed below its last visible row. The view is animated there before the
   * frame is drawn with the new content laid out. A token met for the first time is taken as
   * shown already, so a rebuilt screen does not scroll again.
   */
  void revealRow(ScrollView scroll, LinearLayout group, Map<String, Object> node) {
    String id = s(node, "id");
    if (id.isEmpty() || !node.containsKey("reveal_token") || scroll == null || group == null)
      return;
    long token = (long) n(node, "reveal_token", 0);
    Long seen = revealed.put(id, token);
    String target = s(node, "reveal");
    if (seen == null || seen == token || target.isEmpty())
      return;
    scroll.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
      @Override
      public boolean onPreDraw() {
        scroll.getViewTreeObserver().removeOnPreDrawListener(this);
        int room = scrollRoom(scroll.getHeight(), scroll.getPaddingTop(), scroll.getPaddingBottom());
        // A list built again in this pass is first put where it stood (standAgain), here and
        // not by settleScroll's own listener, which runs after this one: the move starts from
        // there, and is not undone by it. (Asked for its top while a rebuild put it back where
        // it stood, the usage charts stayed at the provider they were on.)
        Integer stood = settleOffsets.remove(scroll);
        if (stood != null)
          scroll.scrollTo(0, restoredOffset(stood, group.getHeight(), room));
        View row = group.findViewWithTag(target);
        if (row != null) {
          android.graphics.Rect bounds = new android.graphics.Rect();
          row.getDrawingRect(bounds);
          group.offsetDescendantRectToMyCoords(row, bounds);
          int to = revealOffset(bounds.top, group.getHeight(), room);
          if (to != scroll.getScrollY())
            ObjectAnimator.ofInt(scroll, "scrollY", scroll.getScrollY(), to).setDuration(REVEAL_MILLIS).start();
        }
        return true;
      }
    });
  }

  /** The to_end_token each scroll last showed, by id. */
  final Map<String, Long> eased = new HashMap<>();

  /**
   * A scroll anchored to its bottom is asked to go to the end of its content by a change of
   * to_end_token (the chat's scroll-to-bottom button): the bottom of the last row, not where
   * end_row stops the follower. It eases there, and the end is read again at every step, so a
   * reply that grows on the way is still reached. A token met for the first time is taken as
   * shown already, so a rebuilt screen does not scroll again.
   */
  void easeToEnd(ScrollView scroll, LinearLayout group, Map<String, Object> node) {
    String id = s(node, "id");
    if (id.isEmpty() || !node.containsKey("to_end_token") || scroll == null || group == null)
      return;
    long token = (long) n(node, "to_end_token", 0);
    Long seen = eased.put(id, token);
    if (seen == null || seen == token)
      return;
    scroll.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
      @Override
      public boolean onPreDraw() {
        scroll.getViewTreeObserver().removeOnPreDrawListener(this);
        int from = scroll.getScrollY();
        ValueAnimator easing = ValueAnimator.ofFloat(0, 1);
        easing.setDuration(REVEAL_MILLIS);
        easing.addUpdateListener(a -> {
          int room = scrollRoom(scroll.getHeight(), scroll.getPaddingTop(), scroll.getPaddingBottom());
          int bottom = Math.max(0, group.getHeight() - room);
          scroll.scrollTo(0, from + Math.round((bottom - from) * (Float) a.getAnimatedValue()));
        });
        easing.start();
        return true;
      }
    });
  }

  /** A scroll offset kept across a refill, held within the new content's height. */
  static int restoredOffset(int offset, int contentHeight, int viewHeight) {
    return Math.max(0, Math.min(offset, contentHeight - viewHeight));
  }

  // What each identified scroll view, or container that animates its children, was last
  // filled from, as structure text.
  final Map<String, String> scrolled = new HashMap<>();

  /** How long a child's change of place takes, and how far below its row the one that
   * travelled dips on the way (dp), and how small an arriving child starts. */
  static final long MOVE_MILLIS = 300;
  static final int DIP_DP = 14;
  static final float ARRIVAL_SCALE = .8f;
  /** How many of a container's ancestors stop clipping, so the dip is not cut off. */
  static final int UNCLIPPED_ANCESTORS = 4;

  /**
   * Of two orders of the same children, the one child that travelled: the one whose removal
   * leaves the two orders equal (the furthest-moved, if several qualify). Null when none
   * moved or several did. The iPad host has the same rule (ChildMotion.traveller).
   */
  static String traveller(List<String> before, List<String> after) {
    List<String> old = new ArrayList<>(before), now = new ArrayList<>(after);
    old.retainAll(after);
    now.retainAll(before);
    if (old.equals(now))
      return null;
    String best = null;
    int furthest = 0;
    for (String id : old) {
      List<String> a = new ArrayList<>(old), b = new ArrayList<>(now);
      a.remove(id);
      b.remove(id);
      int distance = Math.abs(old.indexOf(id) - now.indexOf(id));
      if (a.equals(b) && distance > furthest) {
        best = id;
        furthest = distance;
      }
    }
    return best;
  }

  /**
   * Refills a container that sets animate_children with its node's children, in place, and
   * eases the change: children that kept their id slide from where they were, the one that
   * travelled dips below the row on its way, and a new one fades and grows in. With the
   * system's animations off the new arrangement simply shows.
   */
  void rearrange(LinearLayout group, Map<String, Object> node) {
    String id = s(node, "id");
    Map<String, Integer> was = new HashMap<>();
    List<String> before = new ArrayList<>();
    for (int i = 0; i < group.getChildCount(); i++) {
      View child = group.getChildAt(i);
      String tag = str(child.getTag());
      if (!tag.isEmpty()) {
        was.put(tag, child.getLeft());
        before.add(tag);
      }
    }
    // Built as a stack is, then its children brought across: spacing and sizes stay those
    // build gives.
    View built = build(node, 1);
    identified.put(id, group);
    scrolled.put(id, json(filled(node)));
    if (!(built instanceof LinearLayout))
      return;
    LinearLayout fresh = (LinearLayout) built;
    group.removeAllViews();
    List<String> after = new ArrayList<>();
    while (fresh.getChildCount() > 0) {
      View child = fresh.getChildAt(0);
      ViewGroup.LayoutParams layout = child.getLayoutParams();
      fresh.removeViewAt(0);
      group.addView(child, layout);
      if (!str(child.getTag()).isEmpty())
        after.add(str(child.getTag()));
    }
    if (!android.animation.ValueAnimator.areAnimatorsEnabled() || was.isEmpty())
      return;
    String travelled = traveller(before, after);
    ViewParent ancestor = group;
    for (int i = 0; i < UNCLIPPED_ANCESTORS && ancestor instanceof ViewGroup; i++) {
      ((ViewGroup) ancestor).setClipChildren(false);
      ((ViewGroup) ancestor).setClipToPadding(false);
      ancestor = ancestor.getParent();
    }
    group.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
      @Override
      public boolean onPreDraw() {
        group.getViewTreeObserver().removeOnPreDrawListener(this);
        android.view.animation.Interpolator ease =
            new android.view.animation.AccelerateDecelerateInterpolator();
        for (int i = 0; i < group.getChildCount(); i++) {
          View child = group.getChildAt(i);
          String tag = str(child.getTag());
          Integer left = was.get(tag);
          if (tag.isEmpty())
            continue;
          if (left == null) {
            float shown = child.getAlpha();
            child.setAlpha(0);
            child.setScaleX(ARRIVAL_SCALE);
            child.setScaleY(ARRIVAL_SCALE);
            child.animate().alpha(shown).scaleX(1).scaleY(1).setDuration(MOVE_MILLIS)
                .setInterpolator(ease).start();
            continue;
          }
          if (left != child.getLeft()) {
            child.setTranslationX(left - child.getLeft());
            child.animate().translationX(0).setDuration(MOVE_MILLIS).setInterpolator(ease).start();
          }
          if (tag.equals(travelled)) {
            // Down, across and up as one path: the slide above carries it across while
            // this carries it down and back, above the others.
            android.animation.ValueAnimator dip = android.animation.ValueAnimator.ofFloat(0, 1);
            dip.setDuration(MOVE_MILLIS);
            dip.setInterpolator(ease);
            float depth = dp(DIP_DP), lift = dp(8);
            child.setTranslationZ(lift);
            dip.addUpdateListener(a -> child.setTranslationY(
                depth * (float) Math.sin(Math.PI * a.getAnimatedFraction())));
            dip.addListener(new android.animation.AnimatorListenerAdapter() {
              @Override
              public void onAnimationEnd(android.animation.Animator animation) {
                child.setTranslationY(0);
                child.setTranslationZ(0);
              }
            });
            dip.start();
          }
        }
        return true;
      }
    });
  }

  /**
   * The rows at the end of a transcript that decide whether a change is at its end: the last
   * message and the spacer after it.
   */
  static final int TAIL_ROWS = 2;
  /** How near its end, in dp, a view anchored to its bottom counts as following the end. */
  static final int FOLLOW_WITHIN_DP = 24;
  /**
   * How much of the content, in dp, may be below the view before the module is told that its
   * bottom is not in view (on_end's at_end): no more than the blank room after the last row.
   */
  static final int BOTTOM_SHOWN_WITHIN_DP = 10;
  /** A scroll view's room for its content: its height less the padding it keeps clear. */
  static int scrollRoom(int height, int paddingTop, int paddingBottom) {
    return Math.max(0, height - paddingTop - paddingBottom);
  }
  /** Whether a view scrolled to scrollY is within threshold pixels of the end of its content. */
  static boolean nearBottom(int contentHeight, int viewport, int scrollY, int threshold) {
    return contentHeight - viewport - scrollY < threshold;
  }
  /** Builds a scroll node's children into its column and puts it where its anchor says. */
  void fillScroll(ScrollView scroll, LinearLayout group, Map<String, Object> n, int depth) {
    fillScroll(scroll, group, n, depth, null, null);
  }
  /**
   * What each identified child of an identified scroll was last filled from, as JSON: a child
   * whose node is the same again keeps its views at a refill.
   */
  final Map<String, Map<String, String>> filledFrom = new HashMap<>();
  /**
   * Fills a scroll's stack. At a refill, kept holds the views its identified children had, by
   * id, and previous the widgets before this update: a child whose node is unchanged is put back
   * as it was (its widgets known again by id), and the rest are built.
   */
  void fillScroll(ScrollView scroll, LinearLayout group, Map<String, Object> n, int depth,
      Map<String, View> kept, Map<String, View> previous) {
    int gap = dp(n(n, "spacing", 8));
    String id = s(n, "id");
    Map<String, String> was = kept == null ? null : filledFrom.get(id);
    Map<String, String> now = new HashMap<>();
    for (Object child : list(n.get("children"))) {
      Map<String, Object> node = obj(child);
      String childID = s(node, "id");
      String from = id.isEmpty() || childID.isEmpty() ? null : json(node);
      if (from != null)
        now.put(childID, from);
      View item = was != null && from != null && from.equals(was.get(childID)) ? kept.remove(childID) : null;
      if (item != null && item.getParent() == null)
        bindExisting(node, previous);
      else
        item = build(node, depth + 1);
      add(group, item, node, true);
      if (group.getChildCount() > 1)
        ((LinearLayout.LayoutParams) item.getLayoutParams()).topMargin = gap;
    }
    if (!id.isEmpty()) {
      filledFrom.put(id, now);
      scrolled.put(id, json(filled(n)));
    }
    if (s(n, "anchor").equals("bottom") && endFollower(scroll) == null) {
      EndFollower follower = new EndFollower(scroll, group);
      follower.gap = gap;
      follower.bindEnd(n);
      if (!id.isEmpty() && !follower.endRow.isEmpty() && follower.endRow.equals(readThrough.get(id)))
        follower.stand = Stand.AT_BOTTOM;
      follower.resume(reading.get(id));
      // on_end: the module is told, as <id>.end {at_end, following}, whenever either changes.
      follower.reportAs = yes(n.get("on_end")) && !id.isEmpty() ? id + ".end" : null;
      follower.bindPlace(n);
      scroll.setTag(R.id.end_follower, follower);
      if (scroll instanceof PanScrollView)
        ((PanScrollView) scroll).holdsPlace = true;
    }
    else if (endFollower(scroll) == null)
      scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> {
        if (x == oldX && y == oldY)
          return;
        Object tag = v.getTag();
        if (tag instanceof String && !((String) tag).isEmpty())
          session.surface.reportScroll((String) tag);
      });
  }

  /**
   * The follower of a scroll view anchored to its bottom edge (a transcript), or null. It is
   * kept on the view, not in a map keyed by the view: the follower holds its scroll view, so
   * an entry in a WeakHashMap was never dropped, and every transcript a sheet ever built
   * stayed in memory with all its messages until the app ran out.
   */
  static EndFollower endFollower(ScrollView scroll) {
    Object kept = scroll.getTag(R.id.end_follower);
    return kept instanceof EndFollower ? (EndFollower) kept : null;
  }
  /** The scroll views with an offset waiting to be set before their next frame. */
  final Map<ScrollView, Integer> settleOffsets = new WeakHashMap<>();

  /**
   * Where a bottom-anchored scroll view goes after a layout change, which is any change of its
   * content's height or of its own (the keyboard, a panel opening, new or growing messages):
   * the end of the new content if the reader was at the end before the change, else the offset
   * they had, held within the new height. Nothing changed: where it is.
   */
  static int followTarget(boolean wasAtEnd, int oldContent, int newContent, int oldViewport,
      int newViewport, int scrollY) {
    if (oldContent == newContent && oldViewport == newViewport)
      return scrollY;
    return wasAtEnd ? Math.max(0, newContent - newViewport)
        : restoredOffset(scrollY, newContent, newViewport);
  }

  /** How soon after the reader's touch a layout change counts as theirs. */
  static final long READER_CAUSED_MS = 1000;

  /**
   * Where a reader stands in a bottom-anchored scroll view. Its end, for following, is where the
   * newest message (end_row) is at the bottom of the view, or where that message's top is at the
   * top of the view when it is taller than the view.
   */
  enum Stand {
    /** At the end: what comes next is followed. */
    AT_END,
    /** At the bottom of a newest message taller than the view, read past its top: followed too. */
    AT_BOTTOM,
    /** Part way down that message, reading it. */
    WITHIN,
    /** Scrolled up, above the end. */
    AWAY;

    boolean follows() {
      return this == AT_END || this == AT_BOTTOM;
    }
  }

  /**
   * The end, as an offset: the bottom of the content, held back so that the newest message's top
   * (endRowTop, negative when there is none) never goes off the top of the view. gap is the
   * blank room kept above it.
   */
  static int endOffset(int content, int viewport, int endRowTop, int gap) {
    int bottom = Math.max(0, content - viewport);
    return endRowTop < 0 ? bottom : Math.max(0, Math.min(bottom, endRowTop - gap));
  }

  /**
   * The offset that puts a row's top (rowTop, in the content) below pixels below the top of the
   * view (negative: part way down the row), or as near as the content allows.
   */
  static int placeOffset(int rowTop, int below, int bottom) {
    return Math.max(0, Math.min(rowTop - below, bottom));
  }

  /** How long a reader's place must stay as it is before the module is told of it (on_place). */
  static final long PLACE_SETTLE_MS = 500;

  /** Where a reader at scrollY stands, given the end, the content's bottom and how near counts. */
  static Stand standAt(int scrollY, int end, int bottom, int threshold) {
    int toEnd = Math.abs(scrollY - end), toBottom = Math.max(0, bottom - scrollY);
    if (Math.min(toEnd, toBottom) < threshold)
      return end == bottom || toEnd <= toBottom ? Stand.AT_END : Stand.AT_BOTTOM;
    return scrollY > end ? Stand.WITHIN : Stand.AWAY;
  }

  /**
   * The one rule for where a bottom-anchored scroll view (a transcript) stands after any change
   * of its content or its own height: a message arriving, words growing, a reply folding, the
   * oldest message trimmed, the keyboard, the status line or the dictation bar coming or going,
   * a fold of the device, a bundle reload.
   *
   * <ul>
   *   <li>A reader at the end stays at the end (endOffset), whatever changed and wherever it
   *       changed: a reply that grows past the view's height stops with its top in view.
   *   <li>A reader who went on to the bottom of a message taller than the view stays at the
   *       bottom, until another message is the newest (newRow): then the end is that one's.
   *   <li>A reader who has scrolled away, or is part way down that message, keeps what they were
   *       reading: the row at the top of their view (anchorTop, where it is now; anchorOffset,
   *       how far below the view's top it was) stays where it was on screen, even when rows
   *       above it grow, fold or go. Part way down the newest message, though, one that pulls
   *       (end_row_pulls: the reader's own) is followed.
   *   <li>One exception to the first: a change the reader made themselves (a fold they opened
   *       in an earlier reply, readerCaused) that leaves the end as it was (aboveEndOnly) keeps
   *       the row they touched in place, so what they opened is not scrolled away under them.
   * </ul>
   *
   * anchorTop is negative when the row is gone; the offset is then held as it was.
   *
   * <p>A reader a few dp short of the end counts as at it. Until the conversation itself changes
   * they stay short of it by as much (shortBy; 0 when it has changed): a row redrawn as tall as it
   * was, or the view alone resized (the keyboard, the strip of topics), took them those few dp down.
   */
  static int settleTarget(Stand stand, boolean newRow, boolean pulls, boolean readerCaused,
      boolean aboveEndOnly, int shortBy, int end, int bottom, int scrollY, int anchorTop,
      int anchorOffset) {
    if (shortBy != 0 && !newRow && stand.follows())
      return Math.max(0, Math.min((stand == Stand.AT_BOTTOM ? bottom : end) - shortBy, bottom));
    boolean follow = stand.follows() || (stand == Stand.WITHIN && newRow && pulls);
    if (follow && !(readerCaused && aboveEndOnly))
      return stand == Stand.AT_BOTTOM && !newRow ? bottom : end;
    return Math.max(0, Math.min(anchorTop >= 0 ? anchorTop - anchorOffset : scrollY, bottom));
  }

  /**
   * How far down the screen a scroll view's top edge was pushed by what is above it (the strip of
   * topics growing a line, a notice coming or going): its top moved and its bottom did not. A
   * reader away from the end keeps their row where it was on the screen, so the row's place below
   * the view's top changes by as much. 0 when the whole view moved or was resized from below (the
   * keyboard, a sheet sliding in, the device unfolding).
   */
  static int topPushed(int oldTop, int oldBottom, int newTop, int newBottom) {
    return oldBottom == newBottom ? newTop - oldTop : 0;
  }

  /**
   * The newest message each scroll was last read to the bottom of, by the scroll's id, when that
   * message is taller than the view: a transcript the host builds again (the device unfolded)
   * goes back to its bottom, not to its top.
   */
  final Map<String, String> readThrough = new HashMap<>();

  /** Where a reader away from the end stands: the row at the top of their view, and how far below it. */
  static final class Reading {
    final String row;
    final int offset;
    Reading(String row, int offset) {
      this.row = row;
      this.offset = offset;
    }
  }

  /**
   * The place of each scroll whose reader is away from the end, by the scroll's id. A transcript
   * built again (the structure around it changed) opens there, never at its end: nothing but the
   * reader's own act takes them to the end.
   */
  final Map<String, Reading> reading = new HashMap<>();

  /** Where a reader who stands so is to be put if the view is built again; null: at the end. */
  static Reading readingAt(Stand stand, String row, int offset) {
    return stand.follows() || row.isEmpty() ? null : new Reading(row, offset);
  }

  /**
   * The one mechanism that holds a transcript at its end. The invariant: if the reader was at
   * the end (within FOLLOW_WITHIN_DP) before a layout change, they are at the end after it.
   * stand is recorded from the last settled state, updated by the reader's own scrolling
   * and after each settle: by the time a change is seen the view has been laid out, and the
   * scroll view may have clamped its offset to the new size, so the present offset says
   * nothing about where the reader was. The scroll view's layout listener sees the viewport
   * change; its content's sees the content change. The move is made before the frame is drawn.
   */
  final class EndFollower implements View.OnLayoutChangeListener {
    final ScrollView scroll;
    final LinearLayout group;
    Stand stand = Stand.AT_END;
    /** The newest message's row, by id (end_row), whether it pulls (end_row_pulls), and the row at the last settle. */
    String endRow = "", settledRow = "";
    boolean endRowPulls;
    /** The blank room kept above that row when it is taller than the view: the rows' spacing. */
    int gap;
    int contentHeight, viewportHeight;
    /** The view's top and bottom edges in the window as of the last settled layout. */
    int edgeTop, edgeBottom;
    /** How far short of the end (or past it) a reader who counts as at it stands. */
    int shortBy;
    boolean pending;
    /** The rows as of the last settled layout: how many, and the heights of the last few. */
    int rowCount;
    final int[] tailHeights = new int[TAIL_ROWS];
    /** The row at the top of the reader's view, by id, and how far below the view's top. */
    String anchorTag = "";
    int anchorOffset;
    /** The offset before a refill that is still to be settled, or -1. */
    int heldOffset = -1;
    /** The action to tell the module where the reader is (on_end), or null; and what it was last told. */
    String reportAs;
    Map<String, Object> reported;

    /** The last on_end_token: a new one is a module that has not been told (a bundle that took over). */
    Object toldToken;
    /** The action to tell the module the reader's place (on_place), or null; and what it was last told. */
    String placeAs;
    Map<String, Object> placeSaid;
    /** The place the module asked for (place) that is still to be carried out, or null. */
    Map<String, Object> asked;
    final Runnable placeDue = () -> sayPlace(false);

    void bindEnd(Map<String, Object> node) {
      endRow = s(node, "end_row");
      endRowPulls = yes(node.get("end_row_pulls"));
      Object token = node.get("on_end_token");
      if (reported != null && !java.util.Objects.equals(token, toldToken)) {
        reported = null;
        placeSaid = null;
        if (!pending) {
          scroll.post(this::reportEnd);
          scroll.post(() -> notePlace(true));
        }
      }
      toldToken = token;
    }

    /**
     * on_place: the module is told, as &lt;id&gt;.place, where the reader stands once it has stayed so
     * for PLACE_SETTLE_MS: {row: the first identified row still in view, offset: dp from the top
     * of the view down to that row's top}, or {at_end: true}, at once, where what comes next is
     * followed from the end. Never at every frame of a scroll.
     *
     * <p>place = {row, offset, token}: an ask to put that row there, carried out once for each
     * token (PadSession.placed, so a rebuilt screen does not scroll again) when the rows are next
     * laid out, the first time included: a transcript built with an ask opens at the place, not
     * at its end. The host only scrolls: with no such row nothing moves. Either way the module
     * is then told where the reader stands.
     */
    void bindPlace(Map<String, Object> node) {
      String id = s(node, "id");
      placeAs = yes(node.get("on_place")) && !id.isEmpty() ? id + ".place" : null;
      if (id.isEmpty() || !(node.get("place") instanceof Map))
        return;
      Map<String, Object> ask = obj(node.get("place"));
      if (!ask.containsKey("token"))
        return;
      long token = (long) n(ask, "token", 0);
      Long done = session.placed.get(id);
      if ((done != null && done == token) || (asked != null && (long) n(asked, "token", 0) == token))
        return;
      asked = ask;
      // (A scroll still being built is settled by its first layout.)
      if (scroll.isAttachedToWindow()) {
        settleBeforeDraw(-1);
        scroll.invalidate();
      }
    }

    /** Asks for the reader's place to be said: now, or once it has stayed as it is. */
    void notePlace(boolean now) {
      if (placeAs == null)
        return;
      scroll.removeCallbacks(placeDue);
      if (now || stand == Stand.AT_END)
        sayPlace(now);
      else
        scroll.postDelayed(placeDue, PLACE_SETTLE_MS);
    }

    /** Says where the reader stands, when it is not what was last said (or always: again). */
    void sayPlace(boolean again) {
      if (placeAs == null || (stand != Stand.AT_END && anchorTag.isEmpty()))
        return;
      Map<String, Object> now = stand == Stand.AT_END ? map("at_end", true)
          : map("row", anchorTag, "offset", (double) Math.round(anchorOffset / density()));
      if (!again && now.equals(placeSaid))
        return;
      placeSaid = now;
      session.action(placeAs, now);
    }

    int bottom() {
      return Math.max(0, group.getHeight() - viewport());
    }

    int end() {
      return endOffset(group.getHeight(), viewport(), topOf(endRow), gap);
    }

    /** Takes up the place of the view this one replaces, to be settled at its first layout. */
    void resume(Reading kept) {
      if (kept == null)
        return;
      stand = Stand.AWAY;
      anchorTag = kept.row;
      anchorOffset = kept.offset;
      resumed = true;
    }

    /** Whether the place was taken up from a view before this one and not yet settled. */
    boolean resumed;

    /** Keeps the reader's place for the view that may replace this one. */
    void keepReading() {
      String id = str(scroll.getTag());
      Reading now = readingAt(stand, anchorTag, anchorOffset);
      if (now == null)
        reading.remove(id);
      else
        reading.put(id, now);
    }

    /** Notes where the reader stands now. */
    void noteStand() {
      stand = standAt(scroll.getScrollY(), end(), bottom(), dp(FOLLOW_WITHIN_DP));
      shortBy = !stand.follows() ? 0
          : (stand == Stand.AT_BOTTOM ? bottom() : end()) - scroll.getScrollY();
      String id = str(scroll.getTag());
      if (stand == Stand.AT_BOTTOM)
        readThrough.put(id, endRow);
      else
        readThrough.remove(id);
    }

    /**
     * Tells the module, when either changes, whether the bottom of the content is in view
     * (at_end) and whether what comes next is followed (following). Stopped at the top of a
     * message taller than the view, the second holds and the first does not.
     */
    void reportEnd() {
      if (reportAs == null)
        return;
      Map<String, Object> now = map("at_end",
          nearBottom(group.getHeight(), viewport(), scroll.getScrollY(), dp(BOTTOM_SHOWN_WITHIN_DP)),
          "following", stand.follows());
      if (now.equals(reported))
        return;
      reported = now;
      session.action(reportAs, now);
    }

    EndFollower(ScrollView scroll, LinearLayout group) {
      this.scroll = scroll;
      this.group = group;
      scroll.addOnLayoutChangeListener(this);
      group.addOnLayoutChangeListener(this);
      scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> {
        // Only the reader's own scrolling, not a clamp that comes with a layout change.
        if (pending || changed() || (x == oldX && y == oldY))
          return;
        noteStand();
        noteAnchor();
        keepReading();
        reportEnd();
        notePlace(false);
        Object tag = scroll.getTag();
        if (tag instanceof String && !((String) tag).isEmpty())
          session.surface.reportScroll((String) tag);
      });
    }

    /**
     * The room the content scrolls in: the scroll view's height less its own padding. A
     * ScrollView stops at content minus that, not content minus its full height, so a target
     * worked out from the full height stopped short by the padding and left the newest
     * message's last lines under the status line (the Fold's cover screen).
     */
    int viewport() {
      return scrollRoom(scroll.getHeight(), scroll.getPaddingTop(), scroll.getPaddingBottom());
    }

    boolean changed() {
      return group.getHeight() != contentHeight || viewport() != viewportHeight;
    }

    /** Notes the first identified row still in view and how far it is below the view's top. */
    void noteAnchor() {
      int y = scroll.getScrollY();
      for (int i = 0; i < group.getChildCount(); i++) {
        View row = group.getChildAt(i);
        String tag = str(row.getTag());
        if (!tag.isEmpty() && row.getBottom() > y) {
          anchorTag = tag;
          anchorOffset = row.getTop() - y;
          return;
        }
      }
      anchorTag = "";
    }

    /** Where a row is now, by its id, or -1 when it is not there. */
    int topOf(String id) {
      if (id.isEmpty())
        return -1;
      for (int i = 0; i < group.getChildCount(); i++)
        if (id.equals(str(group.getChildAt(i).getTag())))
          return group.getChildAt(i).getTop();
      return -1;
    }

    /** Whether the reader touched the transcript just now. A plain ScrollView keeps no clock. */
    boolean readerCaused() {
      return !(scroll instanceof PanScrollView) || android.os.SystemClock.uptimeMillis()
          - ((PanScrollView) scroll).touchedAt < READER_CAUSED_MS;
    }

    /** Notes the row count and the heights of the last TAIL_ROWS rows. */
    void remember() {
      rowCount = group.getChildCount();
      for (int i = 0; i < TAIL_ROWS; i++) {
        int at = rowCount - 1 - i;
        tailHeights[i] = at >= 0 ? group.getChildAt(at).getHeight() : -1;
      }
    }

    /** Whether the last TAIL_ROWS rows are as tall as when last noted. */
    boolean tailUnchanged() {
      for (int i = 0; i < TAIL_ROWS; i++) {
        int at = group.getChildCount() - 1 - i;
        if ((at >= 0 ? group.getChildAt(at).getHeight() : -1) != tailHeights[i])
          return false;
      }
      return true;
    }

    @Override
    public void onLayoutChange(View v, int left, int top, int right, int bottom, int oldLeft,
        int oldTop, int oldRight, int oldBottom) {
      if (!changed())
        return;
      settleBeforeDraw(-1);
    }

    /**
     * Puts the transcript where the rule says before the next frame is drawn. Asked for by a
     * layout change, and by a refill whether or not anything changed size: a refill takes rows
     * out and puts others in, and when the one that had the focus goes (a reply that was long
     * pressed, rebuilt with its reaction) the focus passes to the first row and the scroll view
     * goes to it, the top of the transcript. A reaction keeps its reply's height, so no layout
     * change followed and nothing brought the reader back (the owner, 19 Dec: a tap on a
     * reaction "jumped up several screens"). from is the offset the reader had before a refill
     * (the present one says nothing by then), or -1.
     */
    void settleBeforeDraw(int from) {
      if (from >= 0 && heldOffset < 0)
        heldOffset = from;
      if (pending)
        return;
      pending = true;
      scroll.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
        @Override
        public boolean onPreDraw() {
          scroll.getViewTreeObserver().removeOnPreDrawListener(this);
          // A row above the end grew or shrank (a fold opened in an earlier message): the
          // reader keeps what they were looking at, so what they opened stays in view,
          // instead of the end being brought back under them and the row's start with it
          // scrolled away. A change at the end (a message arriving, the newest growing)
          // still follows it.
          // A change that arrived, though, follows the end even when it was above it (an
          // earlier reply folding as a new one opens): held there, the end slid below the view,
          // the reader no longer counted as at the end, and every reply after it stayed
          // below the view too (the owner, 18 Dec: "I don't actually notice that there's new
          // content coming in").
          boolean aboveEnd = viewport() == viewportHeight && rowCount == group.getChildCount()
              && tailUnchanged();
          // A row that was being read and is not in the view built again: the end.
          if (resumed && topOf(anchorTag) < 0)
            stand = Stand.AT_END;
          resumed = false;
          int[] at = new int[2];
          scroll.getLocationInWindow(at);
          int nowBottom = at[1] + scroll.getHeight();
          if (contentHeight > 0)
            anchorOffset -= topPushed(edgeTop, edgeBottom, at[1], nowBottom);
          edgeTop = at[1];
          edgeBottom = nowBottom;
          int target = settleTarget(stand, !endRow.equals(settledRow), endRowPulls,
              readerCaused(), aboveEnd, group.getHeight() == contentHeight ? shortBy : 0, end(), bottom(),
              heldOffset >= 0 ? heldOffset : scroll.getScrollY(), topOf(anchorTag), anchorOffset);
          settledRow = endRow;
          heldOffset = -1;
          // An ask for a place (place) is carried out here, with the rows laid out: instead of
          // the rule above, once. Where the reader then stands is read from where it landed.
          boolean placed = asked != null;
          if (placed) {
            int top = topOf(s(asked, "row"));
            if (top >= 0)
              target = placeOffset(top, dp(n(asked, "offset", 0)), bottom());
            session.placed.put(str(scroll.getTag()), (long) n(asked, "token", 0));
            asked = null;
          }
          // scrollTo, not fullScroll: fullScroll also moves the focus into the scroll view,
          // which took it from the chat's draft at every change and lost what was typed next.
          if (target != scroll.getScrollY())
            scroll.scrollTo(0, target);
          contentHeight = group.getHeight();
          viewportHeight = viewport();
          remember();
          pending = false;
          noteStand();
          noteAnchor();
          keepReading();
          reportEnd();
          notePlace(placed);
          return true;
        }
      });
    }
  }

  /**
   * Restores a scroll view's offset (a refilled list that is not anchored to its end) once
   * its children are laid out and before the frame is drawn. A post()ed move ran before the
   * new children had a height or after a frame had been drawn (the list flashed at the top).
   */
  void settleScroll(ScrollView scroll, LinearLayout group, int offset) {
    boolean waiting = settleOffsets.containsKey(scroll);
    settleOffsets.put(scroll, offset);
    if (waiting)
      return;
    scroll.getViewTreeObserver().addOnPreDrawListener(new ViewTreeObserver.OnPreDrawListener() {
      @Override
      public boolean onPreDraw() {
        scroll.getViewTreeObserver().removeOnPreDrawListener(this);
        Integer kept = settleOffsets.remove(scroll);
        // (None: a row asked for in the same pass took it, and moves on from there: revealRow.)
        if (kept != null)
          scroll.scrollTo(0, restoredOffset(kept, group.getHeight(),
              scrollRoom(scroll.getHeight(), scroll.getPaddingTop(), scroll.getPaddingBottom())));
        return true;
      }
    });
  }

  /**
   * host.keyboard(on): typing goes to the module's on_key while it is on, with the soft
   * keyboard up on a device that has no other. What is typed is drawn by the module on the
   * canvas, as on the iPad; no text field of the host's holds it.
   */
  @Override
  public void keyboard(boolean shown) {
    InputMethodManager method = activity.getSystemService(InputMethodManager.class);
    if (shown) {
      if (typingSecret())
        return;
      keys.requestFocus();
      // Once the focus has settled: the keyboard is not shown for a view the input method
      // has not been told of yet.
      keys.post(() -> {
        if (keys.hasFocus())
          method.showSoftInput(keys, InputMethodManager.SHOW_IMPLICIT);
      });
    } else if (keys.hasFocus()) {
      method.hideSoftInputFromWindow(keys.getWindowToken(), 0);
      keys.clearFocus();
    }
  }

  void typed(Map<String, Object> event) {
    if (typingSecret())
      return;
    session.call("on_key", event);
    session.update();
  }

  /**
   * A key pressed on a hardware keyboard, or sent as a key by a soft one: true when it was
   * taken. While the module is taking text it is text; otherwise Delete and Ctrl or Meta with a
   * letter are shortcuts (app.on_key, kind "command").
   */
  boolean key(KeyEvent event) {
    // Nothing that reaches here types nothing (SecretKeys), so nothing is taken.
    if (typingSecret())
      return false;
    int code = event.getKeyCode();
    boolean typing = keys.hasFocus();
    if (code == KeyEvent.KEYCODE_ESCAPE) {
      typed(map("kind", "escape"));
      return true;
    }
    if (code == KeyEvent.KEYCODE_DEL || code == KeyEvent.KEYCODE_FORWARD_DEL) {
      if (typing)
        typed(map("kind", event.isAltPressed() || event.isCtrlPressed() ? "delete_word" : "delete"));
      else
        typed(map("kind", "command", "key", "delete", "shift", event.isShiftPressed(), "alt",
            event.isAltPressed()));
      return true;
    }
    if (event.isCtrlPressed() || event.isMetaPressed()) {
      if (typing || code < KeyEvent.KEYCODE_A || code > KeyEvent.KEYCODE_Z)
        return false;
      typed(map("kind", "command", "key",
          String.valueOf((char) ('a' + code - KeyEvent.KEYCODE_A)), "shift",
          event.isShiftPressed(), "alt", event.isAltPressed()));
      return true;
    }
    int character = event.getUnicodeChar();
    if (character == 0)
      return false;
    typed(map("kind", "insert", "text", new String(Character.toChars(character))));
    return true;
  }

  /** The invisible view the keyboard types into while the module is taking text. */
  final class KeyCapture extends View {
    KeyCapture(Context context) {
      super(context);
      setFocusable(true);
      setFocusableInTouchMode(true);
    }
    @Override
    public boolean onCheckIsTextEditor() {
      return true;
    }
    @Override
    public InputConnection onCreateInputConnection(EditorInfo out) {
      // Letter by letter: a keyboard that composed whole words would show nothing on the
      // canvas until each word was finished.
      out.inputType = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
          | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS;
      out.imeOptions = EditorInfo.IME_FLAG_NO_FULLSCREEN | EditorInfo.IME_FLAG_NO_EXTRACT_UI
          | EditorInfo.IME_ACTION_NONE;
      return new BaseInputConnection(this, false) {
        @Override
        public boolean commitText(CharSequence text, int cursor) {
          if (text.length() > 0)
            typed(map("kind", "insert", "text", text.toString()));
          return true;
        }
        // A keyboard that composes anyway: its word arrives when it commits.
        @Override
        public boolean setComposingText(CharSequence text, int cursor) {
          return true;
        }
        @Override
        public boolean deleteSurroundingText(int before, int after) {
          // The draft is the module's: this view holds no text to count.
          for (int i = 0; i < Math.max(1, before); i++) typed(map("kind", "delete"));
          return true;
        }
        @Override
        public boolean performEditorAction(int action) {
          typed(map("kind", "insert", "text", "\n"));
          return true;
        }
        @Override
        public boolean sendKeyEvent(KeyEvent event) {
          if (event.getAction() == KeyEvent.ACTION_DOWN)
            key(event);
          return true;
        }
      };
    }
    @Override
    public boolean onKeyDown(int code, KeyEvent event) {
      return key(event) || super.onKeyDown(code, event);
    }
  }

  // How many of the nodes being built around this one hand their touches on: a passthrough
  // node lets them fall through, and a button's content leaves them to the button.
  int handsOn;

  // A bundle can replace the entire tree on any tick. Keep only positions,
  // never widgets, in this host. An anonymous form is its slot under the
  // nearest identified ancestor, scoped to its window.
  final Map<String, Integer> formPositions = new HashMap<>();

  final class FormScroll extends ScrollView {
    String key;

    FormScroll() {
      super(activity);
    }

    @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
      super.onLayout(changed, left, top, right, bottom);
      if (key != null || !isAttachedToWindow() || bottom <= top)
        return;
      String slot = "";
      for (View child = this; child.getParent() instanceof ViewGroup; ) {
        if (child.getTag() instanceof String) {
          slot = "#" + child.getTag() + slot;
          break;
        }
        ViewGroup parent = (ViewGroup) child.getParent();
        slot = "/" + parent.indexOfChild(child) + slot;
        if (parent == root || parent.getId() == android.R.id.content)
          break;
        child = parent;
      }
      key = (getRootView() == root.getRootView() ? "root" : "sheet:" + sheetID) + slot;
      scrollTo(0, formPositions.getOrDefault(key, 0)); // clamps to the new contents
    }

    @Override protected void onScrollChanged(int x, int y, int oldX, int oldY) {
      super.onScrollChanged(x, y, oldX, oldY);
      if (key != null && isAttachedToWindow()) {
        if (y <= 0)
          formPositions.remove(key);
        else
          formPositions.put(key, y);
      }
    }
  }

  View build(Map<String, Object> n, int depth) {
    boolean handing = yes(n.get("passthrough")) || s(n, "type").matches("button|menu");
    if (handing)
      handsOn++;
    try {
      return built(n, depth);
    } finally {
      if (handing)
        handsOn--;
    }
  }

  View built(Map<String, Object> n, int depth) {
    if (depth > 32)
      return new View(activity);
    String type = s(n, "type"), id = s(n, "id");
    View view;
    List<Object> children = list(n.get("children"));
    switch (type) {
      case "level_meter": {
        float side = (float) Math.max(1, n(n, "width", 48));
        view = new LevelMeterView(activity, session.loudness, (int) n(n, "bars", 7),
            color(n.get("tint"), ACCENT), n(n, "over", 1.5), n(n, "full", 0.45),
            (float) n(n, "inner", 12) / side, (float) n(n, "dot", 4) / side,
            (float) n(n, "reach", 11.5) / side, Math.round(n(n, "period", 3) * 1000),
            yes(n.get("counting")));
        break;
      }
      case "drawing": {
        // Start a staged picture's fetch when the node is built. A drawing that
        // has not been through onDraw yet would otherwise stay blank.
        for (Object op : list(n.get("ops")))
          artwork.sessionImage(obj(op));
        ImageView image = new ImageView(activity);
        image.setImageDrawable(drawingDrawable(n));
        image.setScaleType(ImageView.ScaleType.FIT_CENTER);
        view = image;
        break;
      }
      case "navigation": {
        LinearLayout column = column();
        LinearLayout bar = new LinearLayout(activity);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        for (Object item : list(n.get("leading"))) bar.addView(build(obj(item), depth + 1));
        TextView title = new TextView(activity);
        title.setText(s(n, "title"));
        title.setTextSize(20);
        title.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        title.setGravity(Gravity.CENTER_VERTICAL);
        title.setTextColor(INK);
        bar.setPadding(dp(12), dp(6), dp(12), dp(6));
        bar.addView(title, new LinearLayout.LayoutParams(0, dp(48), 1));
        for (Object item : list(n.get("trailing"))) bar.addView(build(obj(item), depth + 1));
        column.addView(bar, new LinearLayout.LayoutParams(-1, -2));
        for (Object child : children) {
          View content = build(obj(child), depth + 1);
          add(column, content, obj(child), true);
          // A navigation view's content has all the room under its bar, as on the iPad: a
          // stack left to its own height put the chat's draft row under the transcript's last
          // line instead of at the bottom of the sheet.
          if (takesTheRest(obj(child))) {
            LinearLayout.LayoutParams fill = (LinearLayout.LayoutParams) content.getLayoutParams();
            fill.height = 0;
            fill.weight = 1;
          }
        }
        view = column;
        break;
      }
      case "form":
      case "list": {
        // A grouped list: sections as cards down a scrolling column, each as wide as the
        // column.
        LinearLayout group = column();
        group.setPadding(dp(FORM_INSET), dp(FORM_GAP), dp(FORM_INSET), dp(FORM_GAP));
        for (Object child : children) {
          View item = build(obj(child), depth + 1);
          LinearLayout.LayoutParams row = new LinearLayout.LayoutParams(-1, -2);
          if (group.getChildCount() > 0)
            row.topMargin = dp(n(n, "spacing", FORM_GAP));
          group.addView(item, row);
        }
        ScrollView scroll = new FormScroll();
        scroll.setFillViewport(true);
        scroll.setBackgroundColor(FORM);
        scroll.addView(group);
        revealRow(scroll, group, n);
        view = scroll;
        break;
      }
      case "section": {
        // A header, the rows on one card with hairlines between them, and a footer.
        LinearLayout group = column();
        if (!s(n, "header").isEmpty()) {
          TextView header = new TextView(activity);
          header.setText(s(n, "header").toUpperCase(Locale.ROOT));
          header.setTextSize(12);
          header.setTypeface(Typeface.create(Typeface.SANS_SERIF, 500, false));
          header.setTextColor(MUTED);
          header.setLetterSpacing(.03f);
          header.setPadding(dp(SECTION_INSET), 0, dp(SECTION_INSET), dp(6));
          group.addView(header, new LinearLayout.LayoutParams(-1, -2));
        }
        LinearLayout card = column();
        // `card_tint`: the card washed with a translucent colour (a part of a page a link named).
        int paper = n.containsKey("card_tint")
            ? androidx.core.graphics.ColorUtils.compositeColors(color(n.get("card_tint"), Color.TRANSPARENT), Color.WHITE)
            : Color.WHITE;
        card.setBackground(surface(paper, SECTION_CORNER, false));
        card.setPadding(dp(SECTION_INSET), dp(2), dp(SECTION_INSET), dp(2));
        for (Object child : children) {
          if (card.getChildCount() > 0) {
            View line = new View(activity);
            line.setBackgroundColor(BORDER);
            card.addView(line, new LinearLayout.LayoutParams(-1, dp(DIVIDER)));
          }
          View item = build(obj(child), depth + 1);
          // A row's words start at its leading edge, a button's too.
          if (item instanceof Button && !(item instanceof Switch)) {
            ((Button) item).setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
            item.setPadding(0, item.getPaddingTop(), 0, item.getPaddingBottom());
            item.setBackground(ripple(Color.TRANSPARENT, 0));
          } else if (item instanceof TextView && !(item instanceof EditText))
            ((TextView) item).setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
          item.setMinimumHeight(dp(CONTROL_HEIGHT));
          card.addView(item, new LinearLayout.LayoutParams(-1, -2));
        }
        group.addView(card, new LinearLayout.LayoutParams(-1, -2));
        if (!s(n, "footer").isEmpty()) {
          TextView footer = new TextView(activity);
          footer.setText(s(n, "footer"));
          footer.setTextSize(12);
          footer.setTextColor(MUTED);
          footer.setPadding(dp(SECTION_INSET), dp(6), dp(SECTION_INSET), 0);
          group.addView(footer, new LinearLayout.LayoutParams(-1, -2));
        }
        view = group;
        break;
      }
      case "hstack":
      case "vstack":
      case "grid": {
        boolean horizontal = type.equals("hstack");
        LinearLayout group = new Stack(activity);
        group.setOrientation(horizontal ? LinearLayout.HORIZONTAL : LinearLayout.VERTICAL);
        group.setGravity(
            gravity(s(n, "frame_align").isEmpty() ? s(n, "align") : s(n, "frame_align")));
        int gap = dp(n(n, "spacing", type.equals("grid") ? 4 : 8));
        // A spacer's `min` is kept as a margin on the child beside it, not as the spacer's
        // own size: a stack that holds a spacer sizes its other children as if they had the
        // whole of it, and takes the overflow back out of the spacer, so a long chat bubble
        // ran the full width. A child's own margin is always counted when it is sized.
        int owed = 0; // a leading spacer's min, for the child after it
        for (Object child : children) {
          Map<String, Object> childNode = obj(child);
          View item = build(childNode, depth + 1);
          add(group, item, childNode, !horizontal);
          LinearLayout.LayoutParams layout = (LinearLayout.LayoutParams) item.getLayoutParams();
          if (group.getChildCount() > 1) {
            if (horizontal)
              layout.setMarginStart(gap);
            else
              layout.topMargin = gap;
          }
          int least = s(childNode, "type").equals("spacer") ? dp(n(childNode, "min", 0)) : 0;
          if (least > 0) {
            if (horizontal)
              layout.width = 0;
            else
              layout.height = 0;
            if (group.getChildCount() > 1) {
              LinearLayout.LayoutParams before = (LinearLayout.LayoutParams) group
                  .getChildAt(group.getChildCount() - 2).getLayoutParams();
              if (horizontal)
                before.setMarginEnd(before.getMarginEnd() + least);
              else
                before.bottomMargin += least;
            } else
              owed = least;
          } else if (owed > 0) {
            if (horizontal)
              layout.setMarginStart(layout.getMarginStart() + owed);
            else
              layout.topMargin += owed;
            owed = 0;
          }
          item.setLayoutParams(layout);
        }
        if (yes(n.get("animate_children")) && !id.isEmpty())
          scrolled.put(id, json(filled(n)));
        // A fast sideways swipe over the whole of it, as the module defines one: the report is
        // the stack's own action "<id>.swipe", {dir, dx, dy, ms} (points, ms). The decision of
        // what it means, and of how it looks, is the module's.
        Map<String, Object> swipe = obj(n.get("on_swipe"));
        if (!swipe.isEmpty() && group instanceof Stack && !id.isEmpty()) {
          String allowed = s(swipe, "dir");
          SwipeWatch watch = new SwipeWatch((float) (n(swipe, "min_dx", 200) * density()),
              (long) n(swipe, "max_ms", 300), (float) n(swipe, "ratio", 3),
              !allowed.equals("right"), !allowed.equals("left"));
          ((Stack) group).swipe = watch;
          ((Stack) group).swiped = verdict -> session.action(id + ".swipe",
              map("dir", verdict == SwipeWatch.Verdict.LEFT ? "left" : "right",
                  "dx", (double) Math.abs(watch.dx) / density(), "dy", (double) Math.abs(watch.dy) / density(),
                  "ms", (double) watch.ms));
        }
        view = group;
        break;
      }
      case "zstack": {
        FrameLayout frame = new FrameLayout(activity);
        for (Object child : children) {
          Map<String, Object> m = obj(child);
          View item = build(m, depth + 1);
          FrameLayout.LayoutParams p = new FrameLayout.LayoutParams(
              size(m, "width",
                  m.containsKey("max_width") ? -1 : -2),
              size(m, "height",
                  m.containsKey("max_height") ? -1 : -2));
          p.gravity = gravity(s(m, "frame_align").isEmpty() ? s(n, "align") : s(m, "frame_align"));
          frame.addView(item, p);
        }
        view = frame;
        break;
      }
      case "scroll": {
        if (s(n, "axis").equals("horizontal")) {
          // A row that scrolls sideways (the tool rail on a screen narrower than it).
          LinearLayout row = column();
          row.setOrientation(LinearLayout.HORIZONTAL);
          row.setGravity(Gravity.CENTER_VERTICAL);
          int gap = dp(n(n, "spacing", 8));
          for (Object child : children) {
            View item = build(obj(child), depth + 1);
            add(row, item, obj(child), false);
            if (row.getChildCount() > 1)
              ((LinearLayout.LayoutParams) item.getLayoutParams()).setMarginStart(gap);
          }
          HorizontalScrollView sideways = new HorizontalScrollView(activity);
          sideways.setHorizontalScrollBarEnabled(!yes(n.get("hide_indicators")));
          // The rail's shadow is drawn outside its own bounds.
          sideways.setClipChildren(false);
          sideways.setClipToPadding(false);
          sideways.addView(row);
          view = sideways;
          break;
        }
        LinearLayout group = column();
        ScrollView scroll;
        if (yes(n.get("on_pan"))) {
          // A sideways drag is the module's to read (a transcript's rows slide to show their
          // times). The scroll view clips as any other: the rows slide within it, and the views
          // between a sliding row and it stop clipping only while it slides (unclipPanPaths).
          PanScrollView panning = new PanScrollView(activity);
          panning.listener = (phase, leftPx) ->
              session.action(id, map("dx", (double) leftPx / density(), "phase", phase));
          scroll = panning;
        } else
          scroll = new ScrollView(activity);
        scroll.setFillViewport(true);
        scroll.setVerticalScrollBarEnabled(!yes(n.get("hide_indicators")));
        scroll.addView(group);
        fillScroll(scroll, group, n, depth);
        // A token met first is taken as shown: recorded, no scroll.
        revealRow(scroll, group, n);
        easeToEnd(scroll, group, n);
        view = scroll;
        break;
      }
      case "text_field": {
        EditText editor = editors.get(id);
        if (editor == null) {
          FieldEditText field = new FieldEditText(activity);
          editor = field;
          boolean multiline = yes(n.get("multiline")) || n.containsKey("lines");
          editor.setSingleLine(!multiline);
          editor.setMaxLines((int) n(n, "lines", 5));
          // The platform's own options, as the node gives them.
          editor.setInputType(inputType(n, multiline)
              | (Boolean.FALSE.equals(n.get("spellcheck")) ? InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS : 0));
          if (s(n, "style").equals("plain"))
            editor.setBackground(null);
          editor.setImeOptions(imeAction(n, id)
              | (yes(n.get("no_personalised_learning"))
                      ? EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING
                      : 0));
          List<Object> locales = list(n.get("ime_hints"));
          if (!locales.isEmpty()) {
            StringBuilder tags = new StringBuilder();
            for (Object tag : locales)
              tags.append(tags.length() > 0 ? "," : "").append(str(tag));
            editor.setImeHintLocales(android.os.LocaleList.forLanguageTags(tags.toString()));
          }
          if (Boolean.FALSE.equals(n.get("autofill")))
            editor.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
          else if (n.get("autofill") instanceof String)
            editor.setAutofillHints(s(n, "autofill"));
          editors.put(id, editor);
          final String key = id;
          // The full event set, for a field whose node asks for it (events = true): focus,
          // blur, selection, and a hardware key in the field, which the module may take.
          editor.setOnFocusChangeListener((v, focused) -> {
            if (fieldEvents.contains(key) && focusIsOwners(key, focused))
              session.main.post(() -> session.action(key + (focused ? ".focus" : ".blur"), null));
          });
          // Every move is reported, a module's own write included, with the offsets as they
          // are in the text as it stands: a module that follows the caret by these is never
          // left with where it was before the write.
          field.selection = (start, end) -> {
            if (!fieldEvents.contains(key) || measuring || !selectionIsOwners(key))
              return;
            Editable now = field.getText();
            double from = FieldEdit.bytes(now, start), to = FieldEdit.bytes(now, end);
            session.main.post(() -> session.action(key + ".selection", map("start", from, "end", to, "unit", FIELD_UNIT)));
          };
          editor.setOnKeyListener((v, code, event) -> {
            if (!fieldEvents.contains(key))
              return false;
            boolean taken = yes(session.call("on_action", key + ".key", HostSurface.keyData(event)));
            session.update();
            return taken;
          });
          editor.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            public void onTextChanged(CharSequence s, int start, int before, int count) {
              if (!binding) {
                String edited = s.toString();
                unsent.merge(key, 1, Integer::sum);
                session.main.post(() -> {
                  if (unsent.merge(key, -1, Integer::sum) <= 0)
                    unsent.remove(key);
                  EditText current = editors.get(key);
                  if (current != null && current.getText().toString().equals(edited))
                    session.typed(key, edited);
                });
              }
            }
            public void afterTextChanged(Editable e) {}
          });
          // A finger on a text field is counted while it is down (editorInUse), and so are the
          // field's editing menus. On the message box, and on a field a module asked for events
          // from (fieldEvents), the finger is also reported as "<id>.tap" (the touch itself
          // carries on as ever): a module that is dictating into the box takes that as the owner
          // wanting to edit it (voice.luau).
          editor.setOnTouchListener((v, event) -> {
            int action = event.getActionMasked();
            if (action == MotionEvent.ACTION_DOWN) {
              editorTouches++;
              if (key.equals("chat.draft") || fieldEvents.contains(key))
                session.main.post(() -> session.action(key + ".tap", null));
            } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
              editorTouches = Math.max(0, editorTouches - 1);
              editorReleased();
            }
            return false;
          });
          editor.setCustomSelectionActionModeCallback(editorMenu);
          editor.setCustomInsertionActionModeCallback(editorMenu);
          // Enter on a hardware keyboard sends the message (Shift+Enter writes a new line); on the
          // soft keyboard, whose Enter key is a new line, the send button sends.
          if (key.equals("chat.draft"))
            editor.setOnKeyListener((v, keyCode, event) -> {
              if (keyCode != KeyEvent.KEYCODE_ENTER || event.isShiftPressed())
                return false;
              // A real keyboard only: a device the system knows, not virtual, with letter keys. An
              // input method's own key events never qualify and stay a new line.
              InputDevice device = event.getDevice();
              if (device == null || device.isVirtual()
                  || device.getKeyboardType() != InputDevice.KEYBOARD_TYPE_ALPHABETIC)
                return false;
              if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0)
                session.action(key + ".submit", null);
              return true;
            });
          editor.setOnEditorActionListener((v, action, event) -> {
            if (action == EditorInfo.IME_ACTION_SEND || action == EditorInfo.IME_ACTION_DONE
                || action == EditorInfo.IME_ACTION_GO || action == EditorInfo.IME_ACTION_SEARCH
                || action == EditorInfo.IME_ACTION_NEXT) {
              session.action(key + ".submit", null);
              return true;
            }
            return false;
          });
        }
        detach(editor);
        // `accepts`: the MIME patterns the field takes as content. Declaring them is what makes
        // the keyboard offer a new screenshot or a copied image, and its tap, a paste and a drop
        // all arrive here. Images are reported as "<id>.content"; whatever else the content
        // holds (text) is left to the field. Set whenever it changes, not only when the field
        // is made: the chat's draft exists before the chat knows it may take images, and a
        // field that declared nothing was told "does not support image pasting here".
        // content_tag: the module's own name for what the field is for now (the conversation). It
        // is read when content arrives, and goes back with the images, so that they are not taken
        // for whatever the field is for by the time they have been read.
        if (n.get("content_tag") instanceof String tag)
          contentTags.put(id, tag);
        else
          contentTags.remove(id);
        List<Object> accepts = list(n.get("accepts"));
        String[] types = accepts.isEmpty() ? null : Media.mimeTypes(accepts);
        if (!Arrays.equals(types, contentTypes.get(id))) {
          contentTypes.put(id, types);
          final String key = id;
          final Map<String, Object> limits = map("max_pixels", n(n, "content_max_pixels", 0),
              "max_area", n(n, "content_max_area", 0), "clean", true);
          editor.setOnReceiveContentListener(types, types == null ? null : (v, payload) -> {
            // Only what is an image is taken. Everything else in the content (plain text, rich
            // text, a file that is not an image) is handed back, and the field does with it
            // what it always did: text is pasted as text.
            ClipData clip = payload.getClip();
            List<String> kinds = new ArrayList<>();
            for (int i = 0; i < clip.getItemCount(); i++) {
              android.net.Uri uri = clip.getItemAt(i).getUri();
              String kind = uri == null ? null : activity.getContentResolver().getType(uri);
              kinds.add(uri == null ? null : kind == null ? "" : kind);
            }
            boolean[] image = Media.imageItems(kinds, clip.getDescription().hasMimeType("image/*"));
            List<android.net.Uri> uris = new ArrayList<>();
            List<ClipData.Item> rest = new ArrayList<>();
            for (int i = 0; i < clip.getItemCount(); i++) {
              if (image[i])
                uris.add(clip.getItemAt(i).getUri());
              else
                rest.add(clip.getItemAt(i));
            }
            if (uris.isEmpty())
              return payload;
            final String tag = contentTags.get(key);
            session.mediaRequests.receiveImages(
                uris, limits, images -> session.action(key + ".content", Media.tagged(images, tag)));
            if (rest.isEmpty())
              return null;
            ClipData left = new ClipData(clip.getDescription(), rest.get(0));
            for (ClipData.Item item : rest.subList(1, rest.size())) left.addItem(item);
            return new ContentInfo.Builder(payload).setClip(left).build();
          });
          // The keyboard learns what a field takes when input starts on it.
          activity.getSystemService(InputMethodManager.class).restartInput(editor);
        }
        if (yes(n.get("events")))
          fieldEvents.add(id);
        else
          fieldEvents.remove(id);
        if (!unsent.containsKey(id) && !session.typed.ahead(id))
          writeField(editor, s(n, "value"), n.get("selection"));
        if (!measuring)
          declareSelection(id, n.get("selection"));
        editor.setHint(s(n, "placeholder"));
        if (editor instanceof FieldEditText) {
          final String key = id;
          ((FieldEditText) editor).tapWhileDisabled = key.equals("chat.draft") || yes(n.get("events"))
              ? () -> {
                // The module owns focus. This only reports a completed tap.
                if (!measuring)
                  session.main.post(() -> session.action(key + ".tap", null));
              }
              : null;
        }
        view = editor;
        break;
      }
      case "secret_field": {
        // A value an agent asked the owner for (SecretAnswer). The text stays in this view: the
        // module hears only whether the field is filled. No suggestions, no keyboard learning,
        // no autofill; masked unless the agent said the field is not secret.
        EditText editor = measuring ? null : editors.get(id);
        if (editor == null || !secretIds.contains(id)) {
          editor = new SecretEditText(activity, id);
          editor.setSingleLine(true);
          boolean masked = !Boolean.FALSE.equals(n.get("secret"));
          editor.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
              | (masked ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD));
          editor.setImeOptions(EditorInfo.IME_ACTION_DONE | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING
              | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
          editor.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
          editor.setImportantForContentCapture(View.IMPORTANT_FOR_CONTENT_CAPTURE_NO_EXCLUDE_DESCENDANTS);
          editor.setTypeface(Typeface.MONOSPACE);
          if (!measuring) {
            editors.put(id, editor);
            secretIds.add(id);
            final String key = id;
            final EditText field = editor;
            // It starts empty. The module may think it filled: a fold, a rotation or a change
            // of appearance made the screen again, and what was typed went with the old one.
            session.main.post(() -> {
              if (editors.get(key) == field && SecretAnswer.blank(field.getText()))
                session.action(key, false);
            });
            // The keyboard's Done, for a field with one thing to do next (submit = true).
            if (yes(n.get("submit")))
              editor.setOnEditorActionListener((v, code, event) -> {
                if (code == EditorInfo.IME_ACTION_DONE || (event != null && event.getAction() == KeyEvent.ACTION_DOWN))
                  session.action(key + ".submit", null);
                return true;
              });
            editor.addTextChangedListener(new TextWatcher() {
              boolean filled;
              public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
              public void onTextChanged(CharSequence s, int start, int before, int count) {}
              public void afterTextChanged(Editable e) {
                boolean now = !SecretAnswer.blank(e);
                if (now != filled && editors.get(key) == field) {
                  filled = now;
                  session.main.post(() -> session.action(key, now));
                }
              }
            });
            editor.setOnTouchListener((v, event) -> {
              int action = event.getActionMasked();
              if (action == MotionEvent.ACTION_DOWN)
                editorTouches++;
              else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                editorTouches = Math.max(0, editorTouches - 1);
                editorReleased();
              }
              return false;
            });
          }
        }
        detach(editor);
        view = editor;
        break;
      }
      case "button":
      case "menu": {
        boolean selected = yes(n.get("selected")) || s(n, "tint").equals("accent");
        Map<String, Object> artwork = obj(n.getOrDefault("content", n.get("icon")));
        String title = s(n, "title");
        if (title.isEmpty())
          title = s(n, "label");
        String style = s(n, "style");
        // What the button's own text and plain background are, by style and role
        //; a node's background, corner and colour
        // override them below, as on any node.
        // (Prominent first: a prominent destructive button's fill is the destructive colour, so
        // that colour on it would leave no label to read.)
        int ink = style.equals("prominent")          ? Color.WHITE
            : s(n, "role").equals("destructive")     ? DESTRUCTIVE
            : s(n, "tint").equals("secondary")       ? INK
                                                     : color(n.get("tint"), ACCENT);
        int fill = style.equals("prominent")
            ? (s(n, "role").equals("destructive") ? DESTRUCTIVE : ACCENT)
            : style.equals("bordered") ? CONTROL : Color.TRANSPARENT;
        View button;
        if (!artwork.isEmpty() && s(n, "title").isEmpty() && artworkOnly(artwork)) {
          ImageButton image = new ImageButton(activity);
          image.setImageDrawable(drawingDrawable(artwork));
          image.setScaleType(ImageView.ScaleType.FIT_CENTER);
          image.setPadding(dp(10), dp(10), dp(10), dp(10));
          image.setMinimumWidth(dp(44));
          image.setMinimumHeight(dp(44));
          image.setBackground(ripple(fill, BUTTON_CORNER));
          if (!yes(n.get("on_long_press")))
            image.setTooltipText(title);
          button = image;
        } else if (!artwork.isEmpty() && s(n, "title").isEmpty()) {
          // Content that is more than artwork (an icon beside words): built as views, and
          // the whole of it is the button.
          FrameLayout frame = new FrameLayout(activity);
          frame.addView(build(artwork, depth + 1), new FrameLayout.LayoutParams(-2, -2, Gravity.CENTER));
          frame.setMinimumHeight(dp(44));
          frame.setBackground(ripple(fill, BUTTON_CORNER));
          frame.setClickable(true);
          button = frame;
        } else {
          Button text = new Button(activity);
          text.setSingleLine(false);
          text.setAllCaps(false);
          text.setText(title);
          font(text, n, 15, 500);
          text.setTextColor(color(inherited(n), ink));
          text.setMinWidth(dp(44));
          text.setMinimumWidth(dp(44));
          text.setMinHeight(dp(44));
          text.setMinimumHeight(dp(44));
          text.setStateListAnimator(null);
          text.setPadding(dp(16), dp(8), dp(16), dp(8));
          text.setBackground(ripple(fill, BUTTON_CORNER));
          if (!artwork.isEmpty()) {
            text.setCompoundDrawables(drawingDrawable(artwork), null, null, null);
            text.setCompoundDrawablePadding(dp(8));
          }
          button = text;
        }
        button.setSelected(selected);
        boolean approval = yes(n.get("fingerprint"));
        button.setOnClickListener(v -> {
          // The owner's tap on an approval button, which alone lets an approval begin, and only
          // by what this click runs (StepUp.clicked).
          if (approval)
            StepUp.clicked();
          try {
            if (type.equals("menu"))
              menu(n, id);
            else
              session.button(id);
          } finally {
            if (approval)
              StepUp.clickDone();
          }
        });
        if (yes(n.get("on_long_press")))
          button.setOnLongClickListener(v -> {
            session.button(id + ".long_press");
            return true;
          });
        view = button;
        break;
      }
      case "picker": {
        List<Object> options = list(n.get("options"));
        if (Set.of("segmented", "inline").contains(s(n, "style"))) {
          // Every choice in view at once, the chosen one raised.
          LinearLayout segments = column();
          segments.setOrientation(LinearLayout.HORIZONTAL);
          segments.setBackground(surface(CONTROL, SEGMENT_CORNER + SEGMENT_INSET, false));
          segments.setPadding(dp(SEGMENT_INSET), dp(SEGMENT_INSET), dp(SEGMENT_INSET), dp(SEGMENT_INSET));
          for (Object option : options) {
            Map<String, Object> m = obj(option);
            Object value = m.isEmpty() ? option : m.getOrDefault("value", m.get("id"));
            boolean chosen = str(value).equals(str(n.get("selected")));
            TextView segment = new TextView(activity);
            segment.setText(
                m.isEmpty() ? str(option) : str(m.getOrDefault("title", m.getOrDefault("label", value))));
            segment.setTextSize(14);
            segment.setTypeface(Typeface.create(Typeface.SANS_SERIF, chosen ? 600 : 400, false));
            segment.setTextColor(INK);
            segment.setGravity(Gravity.CENTER);
            segment.setSingleLine(false);
            segment.setPadding(dp(10), 0, dp(10), 0);
            segment.setMinHeight(dp(SEGMENT_HEIGHT));
            segment.setBackground(chosen ? surface(Color.WHITE, SEGMENT_CORNER, true)
                                         : ripple(Color.TRANSPARENT, SEGMENT_CORNER));
            segment.setSelected(chosen);
            segment.setContentDescription(segment.getText());
            if (!yes(n.get("disabled")))
              segment.setOnClickListener(v -> session.action(id, value));
            segments.addView(segment, new LinearLayout.LayoutParams(0, -2, 1));
          }
          view = segments;
          break;
        }
        Spinner picker = new Spinner(activity);
        List<String> titles = new ArrayList<>();
        List<String> keys = new ArrayList<>();
        for (Object option : options) {
          Map<String, Object> m = obj(option);
          String key = m.isEmpty() ? str(option) : str(m.getOrDefault("value", m.get("id")));
          keys.add(key);
          titles.add(
              m.isEmpty() ? key : str(m.getOrDefault("title", m.getOrDefault("label", key))));
        }
        picker.setAdapter(new ArrayAdapter<String>(
            activity, android.R.layout.simple_list_item_1, titles) {
          @Override
          public View getDropDownView(int position, View recycled, android.view.ViewGroup parent) {
            TextView option = (TextView) super.getDropDownView(position, recycled, parent);
            option.setSingleLine(false);
            option.setEllipsize(null);
            option.setLayoutParams(new android.widget.AbsListView.LayoutParams(-1, -2));
            return option;
          }
          @Override
          public View getView(int position, View recycled, android.view.ViewGroup parent) {
            TextView text = (TextView) super.getView(position, recycled, parent);
            text.setSingleLine(false);
            text.setEllipsize(null);
            String label = s(n, "title");
            text.setText((label.isEmpty() ? "" : label + "  ·  ") + titles.get(position));
            text.setTextSize(14);
            text.setTextColor(INK);
            text.setMinHeight(dp(44));
            text.setGravity(Gravity.CENTER_VERTICAL);
            text.setCompoundDrawables(null, null, drawingDrawable(obj(n.get("accessory"))), null);
            return text;
          }
        });
        picker.setMinimumHeight(dp(44));
        picker.setBackground(surface(0xffeef3f8, 12, false));
        picker.setPadding(dp(12), dp(4), dp(12), dp(4));
        int selected = keys.indexOf(str(n.get("selected")));
        picker.setSelection(Math.max(0, selected));
        picker.setOnItemSelectedListener(new AdapterView.OnItemSelectedListener() {
          boolean first = true;
          public void onItemSelected(AdapterView<?> parent, View v, int index, long row) {
            if (first) {
              first = false;
              return;
            }
            session.action(id, keys.get(index));
          }
          public void onNothingSelected(AdapterView<?> parent) {}
        });
        view = picker;
        break;
      }
      case "toggle": {
        Switch toggle = new Switch(activity);
        toggle.setText(s(n, "title"));
        toggle.setTextSize(15);
        toggle.setTextColor(INK);
        toggle.setMinHeight(dp(CONTROL_HEIGHT));
        toggle.setChecked(yes(n.get("value")));
        toggle.setOnCheckedChangeListener((b, checked) -> {
          if (!binding)
            session.action(id, checked);
        });
        view = toggle;
        break;
      }
      case "slider": {
        SeekBar slider = new SeekBar(activity);
        slider.setProgressTintList(ColorStateList.valueOf(ACCENT));
        slider.setThumbTintList(ColorStateList.valueOf(ACCENT));
        slider.setMinimumHeight(dp(CONTROL_HEIGHT));
        double min = n(n, "min", 0), max = n(n, "max", 1);
        slider.setMax(1000);
        slider.setProgress((int) ((n(n, "value", min) - min) / Math.max(.001, max - min) * 1000));
        slider.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
          public void onProgressChanged(SeekBar s, int p, boolean user) {
            if (user)
              session.action(id, min + (max - min) * p / 1000);
          }
          // Held from the first touch to the lift: the tree is not rebuilt under it
          // (changed()).
          public void onStartTrackingTouch(SeekBar s) {
            draggingID = id;
          }
          public void onStopTrackingTouch(SeekBar s) {
            released();
          }
        });
        view = slider;
        break;
      }
      case "stepper": {
        LinearLayout group = column();
        group.setOrientation(LinearLayout.HORIZONTAL);
        TextView label = new TextView(activity);
        label.setText(s(n, "title"));
        label.setTextColor(INK);
        label.setGravity(Gravity.CENTER_VERTICAL);
        group.setGravity(Gravity.CENTER_VERTICAL);
        group.addView(label, new LinearLayout.LayoutParams(0, dp(44), 1));
        for (int sign : new int[] {-1, 1}) {
          Button button = new Button(activity);
          button.setText(sign < 0 ? "−" : "+");
          button.setTextColor(ACCENT);
          button.setTextSize(20);
          button.setPadding(0, 0, 0, 0);
          button.setMinWidth(0);
          button.setMinimumWidth(0);
          button.setStateListAnimator(null);
          button.setBackground(ripple(0xffeef3f8, 12));
          button.setOnClickListener(v
              -> session.action(id,
                  Math.max(n(n, "min", -Double.MAX_VALUE),
                      Math.min(n(n, "max", Double.MAX_VALUE),
                          n(n, "value", 0) + sign * n(n, "step", 1)))));
          LinearLayout.LayoutParams step = new LinearLayout.LayoutParams(dp(44), dp(44));
          step.setMarginStart(dp(8));
          group.addView(button, step);
        }
        view = group;
        break;
      }
      case "progress": {
        ProgressBar progress;
        if (n.get("value") instanceof Number) {
          // A known share of a total: a bar. Otherwise a spinner.
          progress = new ProgressBar(activity, null, android.R.attr.progressBarStyleHorizontal);
          progress.setMax(PROGRESS_STEPS);
          progress.setProgress(
              (int) (n(n, "value", 0) / Math.max(1e-9, n(n, "total", 1)) * PROGRESS_STEPS));
          progress.setProgressTintList(ColorStateList.valueOf(ACCENT));
        } else {
          progress = new ProgressBar(activity);
          progress.setIndeterminateTintList(ColorStateList.valueOf(ACCENT));
        }
        if (s(n, "title").isEmpty()) {
          view = progress;
          break;
        }
        LinearLayout row = column();
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER);
        TextView title = new TextView(activity);
        title.setText(s(n, "title"));
        title.setTextColor(MUTED);
        row.addView(progress);
        row.addView(title);
        ((LinearLayout.LayoutParams) title.getLayoutParams()).setMarginStart(dp(8));
        view = row;
        break;
      }
      case "divider": {
        view = new View(activity);
        view.setBackgroundColor(0xffdddddd);
        break;
      }
      case "spacer": {
        view = new Space(activity);
        break;
      }
      case "link": {
        TextView link = new TextView(activity);
        String url = s(n, "url");
        link.setText(s(n, "title").isEmpty() ? url : s(n, "title"));
        link.setTextColor(ACCENT);
        // A node marked https_only carries an address an agent gave (secrets.luau); other
        // links, such as a topic's, may be plain http.
        if (yes(n.get("https_only")) ? SecretAnswer.safeLink(url)
                                     : url.startsWith("https://") || url.startsWith("http://"))
          link.setOnClickListener(v -> {
            try {
              activity.startActivity(new Intent(Intent.ACTION_VIEW, android.net.Uri.parse(url)));
            } catch (ActivityNotFoundException nothingOpensIt) {
              HostLog.w("PadViews", "No app opens " + url);
            }
          });
        // Held, the module's link menu (linkmenu.luau).
        if (yes(n.get("on_long_press")))
          link.setOnLongClickListener(v -> {
            session.button(id + ".long_press");
            return true;
          });
        view = link;
        break;
      }
      case "map": {
        if (measuring) {
          view = new View(activity);
          break;
        }
        MapNode map = lastMap.get();
        if (map == null || !id.equals(map.identity)) {
          map = new MapNode(activity);
          map.identity = id;
          lastMap = new java.lang.ref.WeakReference<>(map);
        }
        detach(map);
        map.update(n);
        view = map;
        break;
      }
      case "camera": {
        if (measuring) {
          view = new View(activity);
          break;
        }
        CameraNode camera = lastCamera.get();
        if (camera == null || !id.equals(camera.identity)) {
          camera = new CameraNode(activity, session);
          camera.identity = id;
          lastCamera = new java.lang.ref.WeakReference<>(camera);
        }
        detach(camera);
        camera.update(n);
        view = camera;
        break;
      }
      case "image":
      case "label":
      case "text":
      default: {
        boolean selectable = yes(n.get("selectable"));
        // Selectable message text must not ask for the keyboard. A long press
        // focuses it; Back then clears the selection and used to leave the
        // keyboard up with nothing focused, so keys went nowhere.
        TextView text = selectable ? new MessageText(activity) : new TextView(activity);
        String shown = type.equals("image") ? s(n, "label")
            : type.equals("label")          ? s(n, "title")
                                            : s(n, "text");
        showText(text, n, shown);
        text.setTextColor(color(inherited(n), 0xff202124));
        String align = s(n, "align");
        text.setGravity(align.equals("center") ? Gravity.CENTER
                : align.equals("right") || align.equals("trailing")
                ? Gravity.END | Gravity.CENTER_VERTICAL
                : Gravity.START | Gravity.CENTER_VERTICAL);
        text.setTextIsSelectable(selectable);
        // setTextIsSelectable builds the editor, and that editor asks for the
        // keyboard unless told not to after it exists.
        if (text instanceof MessageText)
          text.setShowSoftInputOnFocus(false);
        // After setTextIsSelectable, which sets a movement method of its own.
        if (yes(n.get("markdown")) || yes(n.get("selection_press")))
          linkTouches(text, shown, yes(n.get("selection_press")), id);
        view = text;
        break;
      }
    }
    if (view instanceof TextView && !(view instanceof Button)) {
      TextView text = (TextView) view;
      font(text, n, 16, 400);
      text.setIncludeFontPadding(false);
      if (s(n, "type").equals("label") && !obj(n.get("icon")).isEmpty()) {
        text.setCompoundDrawables(drawingDrawable(obj(n.get("icon"))), null, null, null);
        text.setCompoundDrawablePadding(dp(8));
      }
    }
    if (n.get("min_height") instanceof Number)
      view.setMinimumHeight(dp(n(n, "min_height", 0)));
    if (!id.isEmpty()) {
      view.setTag(id);
      view.setContentDescription(s(n, "label").isEmpty() ? id : s(n, "label"));
      identified.put(id, view);
    }
    if (yes(n.get("on_pointer"))) {
      view.setTag(R.id.consumes_touch, true);
      view.setOnTouchListener((target, event) -> {
        // phase says where in the drag a report is, so a module that follows
        // the pointer's travel knows a new drag from a continued one.
        int action = event.getActionMasked();
        boolean over = action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL;
        if (action == MotionEvent.ACTION_DOWN) {
          // The drag is this drawing's: a scrolling parent must not take it over once the
          // finger has moved a little, and the tree is not rebuilt under it (changed()).
          if (target.getParent() != null)
            target.getParent().requestDisallowInterceptTouchEvent(true);
          draggingID = id;
        }
        // A cancelled drag ends where it last was: its own coordinates are not to be trusted.
        if (action != MotionEvent.ACTION_CANCEL) {
          dragX = event.getX() / Math.max(1, target.getWidth());
          dragY = event.getY() / Math.max(1, target.getHeight());
        }
        Map<String, Object> report = map("x", dragX, "y", dragY, "phase",
            action == MotionEvent.ACTION_DOWN ? "began" : over ? "ended" : "moved");
        if (yes(n.get("multi_touch")))
          report.put("touches", touches(target, event));
        session.action(id, report);
        if (over)
          released();
        return true;
      });
    }
    guardBack(view, n);
    if (yes(n.get("hidden")))
      view.setVisibility(View.GONE);
    view.setEnabled(!yes(n.get("disabled")));
    // A disabled control looks it, as the iPad's do, unless the tree set its own opacity.
    view.setAlpha((float) n(n, "opacity",
        yes(n.get("disabled")) && !s(n, "type").matches("text|text_field") ? DISABLED_OPACITY : 1));
    if (n.get("min_width") instanceof Number)
      view.setMinimumWidth(dp(n(n, "min_width", 0)));
    applyPadding(view, n);
    Map<String, Object> border = obj(n.get("border"));
    if (n.containsKey("background") || !border.isEmpty()) {
      boolean material = Set.of("thin", "material", "thick", "bar").contains(s(n, "background"));
      int colour = !n.containsKey("background") ? Color.TRANSPARENT
          : material                            ? SURFACE
                                                : color(n.get("background"), 0xfff4f4f4);
      float corner = (float) n(n, "corner", 0);
      GradientDrawable shape = surface(colour, corner, material && corner > 0);
      if (!border.isEmpty())
        shape.setStroke(dp(n(border, "width", 1)), color(border.get("color"), BORDER));
      view.setBackground(view.isClickable()
              ? new RippleDrawable(ColorStateList.valueOf(0x242563eb), shape, surface(Color.WHITE, corner, false))
              : shape);
      // A shadow is cast by the background's outline, so only a node with one has it.
      Object shadow = n.get("shadow");
      double radius = shadow instanceof Number ? num(shadow, 0) : n(obj(shadow), "radius", 0);
      if (radius > 0)
        view.setElevation(dp(radius));
      if (yes(n.get("clip")) || (corner > 0 && view instanceof android.view.ViewGroup
              && !(view instanceof ScrollView)))
        view.setClipToOutline(true);
      // A stack covers what it paints over: a touch that misses the controls of a panel stays
      // on the panel. It used to go on to the canvas under it, where a tap that missed a
      // slider deselected the object and took its panel away.
      if (n.containsKey("background") && type.matches("hstack|vstack|zstack|grid") && handsOn == 0
          && !view.isClickable() && !n.containsKey("on_tap") && !yes(n.get("on_pointer"))) {
        view.setOnTouchListener((covered, event) -> true);
        // Android has no way to ask a view this; hit reports do (HostSurface.takesTouches).
        view.setTag(R.id.consumes_touch, true);
      }
    }
    Map<String, Object> offset = obj(n.get("offset"));
    view.setTranslationX(dp(n(offset, "x", 0)) - (yes(n.get("pan_move")) ? (float) (panShift * density()) : 0));
    if (yes(n.get("pan_move")))
      panMoves.add(view);
    view.setTranslationY(dp(n(offset, "y", 0)));
    if (n.get("scale") instanceof Number) {
      view.setScaleX((float) n(n, "scale", 1));
      view.setScaleY((float) n(n, "scale", 1));
    }
    if (n.get("rotate") instanceof Number)
      view.setRotation((float) Math.toDegrees(n(n, "rotate", 0)));
    if (yes(n.get("on_press")) && !id.isEmpty()) {
      view.setOnTouchListener((target, event) -> {
        switch (event.getActionMasked()) {
          case MotionEvent.ACTION_DOWN -> session.action(id + ".press", true);
          case MotionEvent.ACTION_UP ->
              // View posts its click after this listener returns. Give it
              // that turn before a strip reorder can detach the target.
              target.post(() -> target.post(() -> session.action(id + ".press", false)));
          case MotionEvent.ACTION_CANCEL -> target.post(() -> session.action(id + ".press", false));
        }
        return false;
      });
    }
    if (n.containsKey("on_tap"))
      view.setOnClickListener(v -> session.action(id, null));
    // `on_long_press = true` on a node that is not a button or a link (they have their own
    // above): a hold on it fires "<id>.long_press", and the lift that ends it is no tap.
    if (yes(n.get("on_long_press")) && !id.isEmpty() && !type.matches("button|menu|link|text"))
      view.setOnLongClickListener(v -> {
        session.button(id + ".long_press");
        return true;
      });
    return view;
  }
  /**
   * `multi_touch = true` on an on_pointer node: every finger still down on it, first down first,
   * as {x, y} from 0 to 1 across it. A finger that lifts while others stay is a "moved" without
   * it; the drag ends with none.
   */
  static List<Object> touches(View target, MotionEvent event) {
    List<Object> out = new ArrayList<>();
    int action = event.getActionMasked();
    if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL)
      return out;
    int lifted = action == MotionEvent.ACTION_POINTER_UP ? event.getActionIndex() : -1;
    for (int i = 0; i < event.getPointerCount(); i++)
      if (i != lifted)
        out.add(map("x", (double) event.getX(i) / Math.max(1, target.getWidth()), "y",
            (double) event.getY(i) / Math.max(1, target.getHeight())));
    return out;
  }
  /**
   * `back_guard = {{x, y, w, h}, ...}`: the parts of a node, in its own points, where a drag from
   * the screen's edge is the node's and not the system's back gesture. (The system allows 200 dp
   * along each edge.)
   */
  void guardBack(View view, Map<String, Object> node) {
    if (!node.containsKey("back_guard"))
      return;
    List<android.graphics.Rect> out = new ArrayList<>();
    for (Object raw : list(node.get("back_guard"))) {
      Map<String, Object> r = obj(raw);
      int x = dp(n(r, "x", 0)), y = dp(n(r, "y", 0));
      out.add(new android.graphics.Rect(x, y, x + dp(n(r, "w", 0)), y + dp(n(r, "h", 0))));
    }
    view.setSystemGestureExclusionRects(out);
  }
  // Named text styles: size in points and weight.
  static final Map<String, int[]> FONT_STYLES = Map.ofEntries(
      Map.entry("largeTitle", new int[] {34, 400}), Map.entry("title", new int[] {28, 400}),
      Map.entry("title2", new int[] {22, 400}), Map.entry("title3", new int[] {20, 400}),
      Map.entry("headline", new int[] {17, 600}), Map.entry("subheadline", new int[] {15, 400}),
      Map.entry("body", new int[] {17, 400}), Map.entry("callout", new int[] {16, 400}),
      Map.entry("footnote", new int[] {13, 400}), Map.entry("caption", new int[] {12, 400}),
      Map.entry("caption2", new int[] {11, 400}));
  static final Map<String, Integer> WEIGHTS = Map.of("ultralight", 200, "thin", 100, "light",
      300, "regular", 400, "medium", 500, "semibold", 600, "bold", 700, "heavy", 800, "black",
      900);

  /**
   * Sets a text view's type from its node: `font` as a style name or {style, size, weight,
   * design, italic}, and `weight`, `mono`, `design` and `font_size` on the node itself. A node
   * that says nothing gets the size and weight given here.
   */
  void font(TextView text, Map<String, Object> n, int size, int weight) {
    Map<String, Object> spec = obj(n.get("font"));
    String style = n.get("font") instanceof String ? s(n, "font") : s(spec, "style");
    int[] base = FONT_STYLES.getOrDefault(style, new int[] {size, weight});
    String heavy = s(spec, "weight").isEmpty() ? s(n, "weight") : s(spec, "weight");
    String design = !s(spec, "design").isEmpty() ? s(spec, "design")
        : !s(n, "design").isEmpty()             ? s(n, "design")
        : yes(n.get("mono"))                    ? "mono"
                                                : "";
    Typeface family = design.equals("mono") ? Typeface.MONOSPACE
        : design.equals("serif")            ? Typeface.SERIF
                                            : Typeface.SANS_SERIF;
    text.setTypeface(
        Typeface.create(family, WEIGHTS.getOrDefault(heavy, base[1]), yes(spec.get("italic"))));
    text.setTextSize((float) n(spec, "size", n(n, "font_size", base[0])));
  }

  /** A node's own colour: `color`, or `foreground`. */
  static Object inherited(Map<String, Object> n) {
    return n.getOrDefault("color", n.get("foreground"));
  }

  /**
   * The colour of a link in a node's words, or null for the platform's own. Words given a light
   * colour are on a dark surface (the owner's blue bubble), where the platform's blue link is
   * invisible: their links take the words' colour, marked by the underline alone.
   */
  static Integer linkColor(Map<String, Object> n) {
    int words = color(inherited(n), INK);
    int light = 299 * (words >> 16 & 0xff) + 587 * (words >> 8 & 0xff) + 114 * (words & 0xff);
    return light > 750 * 255 ? words : null;
  }

  /** A view colour: the tree's names for the platform's roles, a named colour, or "#…". */
  static int color(Object v, int fallback) {
    switch (str(v)) {
      case "primary":
        return INK;
      case "secondary":
        return MUTED;
      case "tertiary":
        return 0xff9aa6b6;
      case "accent":
        return ACCENT;
      case "separator":
        return BORDER;
      case "secondary_background":
        return 0xffeef3f8;
      case "green":
        return 0xff1f9d55;
      case "blue":
        return ACCENT;
      case "yellow":
        return 0xffd69e00;
      case "gray":
      case "grey":
        return MUTED;
      case "clear":
        return Color.TRANSPARENT;
      default:
        return DisplayList.color(v, fallback);
    }
  }

  static final java.util.regex.Pattern MARKDOWN = java.util.regex.Pattern.compile(
      // (An underscore inside a word is the word's own: snake_case_name.)
      "(\\*\\*\\*[^*]+\\*\\*\\*|\\*\\*[^*]+\\*\\*|(?<!\\w)__[^_]+__(?!\\w)|\\*[^*]+\\*|(?<!\\w)_[^_]+_(?!\\w)|~~[^~]+~~|`[^`]+`|\\[[^\\]]+\\]\\([^)\\s]+\\))");

  /**
   * A text node's words, again: Markdown as spans whose links reach the bundle.
   * setText clears a selection the editor just placed. The finger-up after a
   * long press updates the same words and must leave that selection.
   */
  void showText(TextView text, Map<String, Object> n, String shown) {
    List<Object> spans = list(n.get("spans"));
    Object previous = text.getTag(R.id.text_spans);
    if (!spans.isEmpty()) {
      if (spans.equals(previous))
        return;
      SpannableStringBuilder styled = new SpannableStringBuilder();
      for (Object raw : spans) {
        Map<String, Object> span = obj(raw);
        int start = styled.length();
        styled.append(s(span, "text"));
        int end = styled.length();
        if (start == end)
          continue;
        if (span.containsKey("color"))
          styled.setSpan(new ForegroundColorSpan(color(span.get("color"), INK)), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
        if (yes(span.get("strike")))
          styled.setSpan(new StrikethroughSpan(), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
      }
      text.setTag(R.id.text_spans, spans);
      text.setText(styled);
      return;
    }
    text.setTag(R.id.text_spans, null);
    // (Underlined by the span itself; unset, the theme's blue.)
    Integer onWords = linkColor(n);
    if (onWords != null)
      text.setLinkTextColor(onWords);
    CharSequence next = yes(n.get("markdown")) ? markdown(shown, this::link) : shown;
    if (previous == null && TextUtils.equals(text.getText(), next))
      return;
    text.setText(next);
    if (yes(n.get("markdown")))
      linkTouches(text, shown, yes(n.get("selection_press")), s(n, "id"));
  }

  /**
   * Assistant message text. It can be selected and copied, and it is not an
   * editor: the keyboard must not come up for it. Dismissing a selection
   * never leaves a keyboard up without a focused field. Back used to clear
   * the selection and leave the keyboard showing, with keys going nowhere.
   */
  final class MessageText extends TextView {
    boolean hadSelection;

    MessageText(android.content.Context context) {
      super(context);
      setShowSoftInputOnFocus(false);
    }

    @Override
    public boolean onCheckIsTextEditor() {
      return false;
    }

    @Override
    public InputConnection onCreateInputConnection(EditorInfo outAttrs) {
      return null;
    }

    @Override
    protected void onSelectionChanged(int start, int end) {
      super.onSelectionChanged(start, end);
      boolean selected = start >= 0 && end >= 0 && start != end;
      // The selection action mode can ask for the keyboard as it starts.
      // Hide that without dropping the focus the selection needs.
      if (selected && !hadSelection) {
        hideSoftInputUnlessEditing();
        // The action mode may show the keyboard after this callback returns.
        post(PadViews.this::hideSoftInputUnlessEditing);
      }
      if (hadSelection && !selected) {
        hideImeUnlessEditing();
        // The action mode may show the keyboard again as it finishes.
        post(PadViews.this::hideImeUnlessEditing);
      }
      hadSelection = selected;
    }
  }

  /**
   * The selected text is under something else in this window. End the
   * selection so its handles leave the screen. A strip beside the text does
   * not cover it, and the selection stays.
   *
   * <p>Judged at the middle of the part of the text that is on screen: the middle of a
   * paragraph taller than the transcript is out of view, under the composer or off the screen.
   */
  void releaseCoveredSelection() {
    if (dialog == null || !dialog.isShowing() || dialog.getWindow() == null)
      return;
    View focus = dialog.getCurrentFocus();
    if (!(focus instanceof TextView text) || !text.hasSelection() || !text.isShown())
      return;
    View decor = dialog.getWindow().getDecorView();
    android.graphics.Rect seen = new android.graphics.Rect();
    if (!text.getGlobalVisibleRect(seen))
      return;
    int[] window = new int[2];
    decor.getLocationOnScreen(window);
    View hit = coveringAt(decor, window[0] + seen.centerX(), window[1] + seen.centerY());
    if (hit == null || hit == text || descendant(text, hit))
      return;
    endTextSelection();
  }

  /**
   * What is on top at a screen point: the deepest visible view there that draws something of
   * its own or takes the touch, or null when none contains it.
   *
   * <p>The rule: a layout that draws nothing and takes no touch covers nothing, only what it
   * holds can. A bundle keeps such layers in the tree, as large as what they sit over, so
   * their contents can come and go without a rebuild (the scroll-to-bottom button's slot, the
   * topic card's scrim slot). On 24 Dec the slot was made as large as the transcript: every
   * reply was then "covered" by the empty slot, and each selection a long press started was
   * ended on the next frame, under the emoji rail (the owner: "it tries to activate it, but
   * something turns it off immediately").
   */
  static View coveringAt(View view, int x, int y) {
    if (view.getVisibility() != View.VISIBLE || view.getAlpha() == 0f)
      return null;
    int[] at = new int[2];
    view.getLocationOnScreen(at);
    int w = view.getWidth(), h = view.getHeight();
    if (w <= 0 || h <= 0 || x < at[0] || y < at[1] || x >= at[0] + w || y >= at[1] + h)
      return null;
    if (view instanceof ViewGroup group) {
      for (int i = group.getChildCount() - 1; i >= 0; i--) {
        View found = coveringAt(group.getChildAt(i), x, y);
        if (found != null)
          return found;
      }
      if (!drawsItself(group) && !HostSurface.takesTouches(group))
        return null;
    }
    return view;
  }

  /** Whether a view paints anything of its own: a background or foreground that is not clear. */
  static boolean drawsItself(View view) {
    return paints(view.getBackground()) || paints(view.getForeground());
  }

  private static boolean paints(android.graphics.drawable.Drawable d) {
    if (d == null)
      return false;
    if (d instanceof android.graphics.drawable.ColorDrawable color)
      return Color.alpha(color.getColor()) != 0 && color.getAlpha() != 0;
    return d.getAlpha() != 0;
  }

  static boolean descendant(View parent, View child) {
    for (View v = child; v != null; v = v.getParent() instanceof View up ? up : null)
      if (v == parent)
        return true;
    return false;
  }

  /**
   * Back closed a layer instead of the window. Selected message text is what
   * back ends, and the keyboard must not stay up once that selection is gone.
   */
  @Override
  public void endTextSelection() {
    View focus = focused();
    if (focus instanceof TextView text && text.hasSelection() && text.getText() instanceof Spannable spannable)
      Selection.removeSelection(spannable);
    hideImeUnlessEditing();
  }

  View focused() {
    return dialog != null && dialog.isShowing() ? dialog.getCurrentFocus() : activity.getCurrentFocus();
  }

  /** Hides the keyboard unless a text field is focused. A selection keeps its focus. */
  void hideSoftInputUnlessEditing() {
    if (focused() instanceof EditText)
      return;
    hideSoftInput();
  }

  /** Hides the keyboard. A selection that is still in progress keeps its focus. */
  void hideSoftInput() {
    View token = focused();
    if (token == null && dialog != null && dialog.getWindow() != null)
      token = dialog.getWindow().getDecorView();
    if (token == null)
      token = root;
    InputMethodManager imm = activity.getSystemService(InputMethodManager.class);
    if (imm != null && token != null)
      imm.hideSoftInputFromWindow(token.getWindowToken(), 0);
  }

  /**
   * Hides the keyboard when the focus is not a text field, and clears that focus, unless it is
   * text that holds a selection.
   *
   * <p>The rule: a selection keeps its focus, whoever is tidying up. This runs when another
   * text's selection ends (MessageText.onSelectionChanged, and again a moment later), and by then
   * the focus may be a different text, with a selection the owner has just made: a long press
   * on one reply while another still had words selected. Clearing that focus hid the new
   * selection as it began, with the emoji rail open beside it, and the next long press on the
   * same reply selected nothing either (the owner, 24 Dec: "Long pressing a word mostly works,
   * the exception is small messages": the ones pressed second). Without focus Android draws
   * neither the highlight nor the handles.
   */
  void hideImeUnlessEditing() {
    View focus = focused();
    if (focus instanceof EditText)
      return;
    hideSoftInput();
    if (focus != null && !holdsSelection(focus))
      focus.clearFocus();
  }

  /** Whether the view is text with words selected in it. */
  static boolean holdsSelection(View view) {
    return view instanceof TextView text && text.hasSelection();
  }

  /** Who hears a link in Markdown text tapped (hold false) or held (hold true). */
  interface LinkTap {
    void link(String href, boolean hold);
  }

  /** A web link in Markdown text: the bundle hears its tap (LinkTap). */
  static final class LinkSpan extends android.text.style.ClickableSpan {
    final String href;
    final LinkTap tap;
    LinkSpan(String href, LinkTap tap) {
      this.href = href;
      this.tap = tap;
    }
    @Override
    public void onClick(View widget) {
      tap.link(href, false);
    }
  }

  /** Set by a hold on a link, so the lift that ends it does not also tap it. */
  private boolean linkHeld;

  /**
   * A link in text was tapped or held. A bundle with app.on_link decides what happens
   * (links.luau: only web links open; a hold copies). An older bundle gets what the host
   * always did: a tap opens a web link, a hold selects text.
   */
  void link(String href, boolean hold) {
    if (!hold && linkHeld) {
      linkHeld = false;
      return;
    }
    if (session.takesLinks()) {
      session.emit("on_link", map("url", href, "hold", hold));
      return;
    }
    if (hold || !(href.startsWith("https://") || href.startsWith("http://")))
      return;
    try {
      activity.startActivity(new Intent(Intent.ACTION_VIEW, android.net.Uri.parse(href)));
    } catch (ActivityNotFoundException nothingOpensIt) {
      HostLog.w("PadViews", "No app opens a link");
    }
  }

  /**
   * Text with links: a tap on one is the link's (LinkMovementMethod), and a hold on one is
   * the link's too when the bundle takes links (else it selects, as any text). After
   * setTextIsSelectable, which sets a movement method of its own.
   */
  void linkTouches(TextView text, String shown, boolean selectionPress, String id) {
    boolean links = shown.contains("](");
    if (!links && !selectionPress)
      return;
    float[] down = new float[2];
    if (links) {
      text.setMovementMethod(android.text.method.LinkMovementMethod.getInstance());
      text.setOnTouchListener((v, event) -> {
        if (event.getActionMasked() == MotionEvent.ACTION_DOWN) {
          down[0] = event.getX();
          down[1] = event.getY();
          linkHeld = false;
        }
        return false;
      });
    }
    // A hold on a link keeps today's consume-and-copy. Any other hold is
    // reported and not consumed, so the system's selection handles still appear.
    text.setOnLongClickListener(v -> {
      if (links && session.takesLinks() && text.getText() instanceof Spanned) {
        int at = text.getOffsetForPosition(down[0], down[1]);
        LinkSpan[] spans = ((Spanned) text.getText()).getSpans(at, at, LinkSpan.class);
        if (spans.length > 0) {
          linkHeld = true;
          link(spans[0].href, true);
          return true;
        }
      }
      if (selectionPress && !id.isEmpty())
        session.action(id + ".long_press",
            map("phase", "recognized", "gesture", session.surface.pointerGesture()));
      return false;
    });
  }

  /** Inline Markdown as spans: bold, italics, code and web links (URLSpan: the system's). */
  static CharSequence markdown(String text) {
    return markdown(text, null);
  }

  /**
   * Inline Markdown as spans: bold, italics, code and links. Anything else is kept as typed.
   * A web link is tap's when given (LinkSpan), else the system's (URLSpan).
   */
  static CharSequence markdown(String text, LinkTap tap) {
    SpannableStringBuilder out = new SpannableStringBuilder();
    java.util.regex.Matcher found = MARKDOWN.matcher(text);
    int last = 0;
    while (found.find()) {
      out.append(text, last, found.start());
      String t = found.group();
      int start = out.length();
      Object span;
      // Code is as typed; any other span's words may hold spans of their own.
      if (t.startsWith("~~")) {
        out.append(markdown(t.substring(2, t.length() - 2), tap));
        span = new StrikethroughSpan();
      } else if (!t.startsWith("***") && (t.startsWith("**") || t.startsWith("__"))) {
        out.append(markdown(t.substring(2, t.length() - 2), tap));
        span = new android.text.style.StyleSpan(Typeface.BOLD);
      } else if (t.startsWith("`")) {
        out.append(t, 1, t.length() - 1);
        span = new android.text.style.TypefaceSpan("monospace");
      } else if (t.startsWith("[")) {
        int close = t.indexOf("](");
        out.append(markdown(t.substring(1, close), tap));
        String href = t.substring(close + 2, t.length() - 1);
        boolean web = href.startsWith("https://") || href.startsWith("http://");
        span = !web ? null : tap != null ? new LinkSpan(href, tap) : new android.text.style.URLSpan(href);
      } else {
        out.append(markdown(t.substring(1, t.length() - 1), tap));
        span = new android.text.style.StyleSpan(Typeface.ITALIC);
      }
      if (span != null)
        out.setSpan(span, start, out.length(), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE);
      last = found.end();
    }
    out.append(text, last, text.length());
    return out;
  }

  Map<String, Object> popover(Map<String, Object> n) {
    Map<String, Object> found = obj(n.get("popover"));
    if (!found.isEmpty())
      return found;
    for (Object child : list(n.get("children"))) {
      found = popover(obj(child));
      if (!found.isEmpty())
        return found;
    }
    return map();
  }
  /** The keyboard a text field asks for: its kind, and how it capitalises and corrects. */
  static int inputType(Map<String, Object> n, boolean multiline) {
    int kind;
    switch (s(n, "keyboard")) {
      case "number":
        return InputType.TYPE_CLASS_NUMBER | InputType.TYPE_NUMBER_FLAG_SIGNED;
      case "decimal":
        return InputType.TYPE_CLASS_NUMBER | InputType.TYPE_NUMBER_FLAG_SIGNED
            | InputType.TYPE_NUMBER_FLAG_DECIMAL;
      case "phone":
        return InputType.TYPE_CLASS_PHONE;
      case "email":
        kind = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS;
        break;
      case "url":
        kind = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI;
        break;
      default:
        kind = InputType.TYPE_CLASS_TEXT;
    }
    if (yes(n.get("secure")))
      return InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD;
    Object capitals = n.get("autocapitalize");
    if (yes(capitals) || "sentences".equals(capitals))
      kind |= InputType.TYPE_TEXT_FLAG_CAP_SENTENCES;
    else if ("words".equals(capitals))
      kind |= InputType.TYPE_TEXT_FLAG_CAP_WORDS;
    else if ("characters".equals(capitals))
      kind |= InputType.TYPE_TEXT_FLAG_CAP_CHARACTERS;
    if (yes(n.get("autocorrect")))
      kind |= InputType.TYPE_TEXT_FLAG_AUTO_CORRECT;
    else if (Boolean.FALSE.equals(n.get("autocorrect")))
      kind |= InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS;
    return multiline ? kind | InputType.TYPE_TEXT_FLAG_MULTI_LINE : kind;
  }

  /** Whether a node is artwork alone: a drawing, or drawings laid over one another. */
  static boolean artworkOnly(Map<String, Object> node) {
    if (s(node, "type").equals("drawing"))
      return true;
    if (!s(node, "type").equals("zstack"))
      return false;
    for (Object child : list(node.get("children")))
      if (!artworkOnly(obj(child)))
        return false;
    return true;
  }

  /**
   * A stack. A vertical one whose width is not fixed is as wide as its widest child, counting the
   * children that fill it (a nested stack fills its column by default), and those children then
   * take that width: the rule SwiftUI's stacks follow on the iPad. A plain LinearLayout leaves
   * filling children out of a wrapping column's width, so a chat reply's bubble took the width of
   * its top-level paragraphs and squeezed the tables, lists and code under its headings into it.
   */
  static final class Stack extends LinearLayout {
    /** What a node's {@code on_swipe} asks for, and who hears of one (null when it asks for none). */
    SwipeWatch swipe;
    java.util.function.Consumer<SwipeWatch.Verdict> swiped;
    /** Set from the move that completed a swipe until the finger lifts: the rest of that touch is the swipe's. */
    private boolean swiping;

    Stack(android.content.Context context) {
      super(context);
    }

    /**
     * Watches every touch on this stack and what it holds, taking none of it until a swipe is
     * complete: the one that completes it cancels whatever the finger was on (a field that had
     * begun to place its caret), says so, and keeps the rest of that touch to itself.
     */
    @Override
    public boolean dispatchTouchEvent(MotionEvent ev) {
      if (swipe == null)
        return super.dispatchTouchEvent(ev);
      switch (ev.getActionMasked()) {
        case MotionEvent.ACTION_DOWN:
          swiping = false;
          swipe.down(ev.getRawX(), ev.getRawY());
          break;
        case MotionEvent.ACTION_POINTER_DOWN:
          swipe.abandon();
          break;
        case MotionEvent.ACTION_MOVE:
          if (swiping)
            return true;
          SwipeWatch.Verdict verdict = swipe.move(ev.getRawX(), ev.getRawY(), ev.getEventTime() - ev.getDownTime());
          if (verdict == SwipeWatch.Verdict.LEFT || verdict == SwipeWatch.Verdict.RIGHT) {
            swiping = true;
            MotionEvent cancel = MotionEvent.obtain(ev);
            cancel.setAction(MotionEvent.ACTION_CANCEL);
            super.dispatchTouchEvent(cancel);
            cancel.recycle();
            if (swiped != null)
              swiped.accept(verdict);
            return true;
          }
          break;
        case MotionEvent.ACTION_UP:
        case MotionEvent.ACTION_CANCEL:
          if (swiping) {
            swiping = false;
            return true;
          }
          swipe.abandon();
          break;
        default:
          break;
      }
      return super.dispatchTouchEvent(ev);
    }
    @Override
    protected void onMeasure(int widthSpec, int heightSpec) {
      if (getOrientation() != VERTICAL || MeasureSpec.getMode(widthSpec) == MeasureSpec.EXACTLY) {
        super.onMeasure(widthSpec, heightSpec);
        return;
      }
      boolean fills = false;
      for (int i = 0; i < getChildCount(); i++) {
        View child = getChildAt(i);
        if (child.getVisibility() != GONE
            && ((LayoutParams) child.getLayoutParams()).width == LayoutParams.MATCH_PARENT) {
          fills = true;
          break;
        }
      }
      if (!fills) {
        super.onMeasure(widthSpec, heightSpec);
        return;
      }
      int across = getPaddingLeft() + getPaddingRight(), widest = 0;
      int free = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED);
      for (int i = 0; i < getChildCount(); i++) {
        View child = getChildAt(i);
        if (child.getVisibility() == GONE)
          continue;
        LayoutParams lp = (LayoutParams) child.getLayoutParams();
        int margins = lp.leftMargin + lp.rightMargin;
        child.measure(getChildMeasureSpec(widthSpec, across + margins, lp.width), free);
        widest = Math.max(widest, child.getMeasuredWidth() + margins);
      }
      int width = widest + across;
      if (MeasureSpec.getMode(widthSpec) == MeasureSpec.AT_MOST)
        width = Math.min(width, MeasureSpec.getSize(widthSpec));
      width = Math.max(width, getSuggestedMinimumWidth());
      super.onMeasure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY), heightSpec);
    }
  }
  LinearLayout column() {
    LinearLayout result = new LinearLayout(activity);
    result.setOrientation(LinearLayout.VERTICAL);
    return result;
  }
  GradientDrawable surface(int color, float radius, boolean border) {
    GradientDrawable drawable = new GradientDrawable();
    drawable.setColor(color);
    drawable.setCornerRadius(dp(radius));
    if (border)
      drawable.setStroke(dp(1), BORDER);
    return drawable;
  }
  Drawable ripple(int color, float radius) {
    return new RippleDrawable(ColorStateList.valueOf(0x242563eb), surface(color, radius, false),
        surface(Color.WHITE, radius, false));
  }
  Drawable drawingDrawable(Map<String, Object> node) {
    Drawable result = new Drawable() {
      @Override
      public void draw(android.graphics.Canvas target) {
        int saved = target.save();
        target.translate(getBounds().left, getBounds().top);
        target.scale(getBounds().width() / (float) n(node, "width", 24),
            getBounds().height() / (float) n(node, "height", 24));
        drawNode(target, node);
        target.restoreToCount(saved);
      }
      @Override
      public void setAlpha(int alpha) {}
      @Override
      public void setColorFilter(android.graphics.ColorFilter filter) {}
      @Override
      public int getOpacity() {
        return android.graphics.PixelFormat.TRANSLUCENT;
      }
      @Override
      public int getIntrinsicWidth() {
        return dp(n(node, "width", 24));
      }
      @Override
      public int getIntrinsicHeight() {
        return dp(n(node, "height", 24));
      }
    };
    result.setBounds(0, 0, result.getIntrinsicWidth(), result.getIntrinsicHeight());
    return result;
  }
  void drawNode(android.graphics.Canvas target, Map<String, Object> node) {
    if (s(node, "type").equals("drawing")) {
      artwork.draw(target, list(node.get("ops")), 0);
    } else {
      for (Object child : list(node.get("children"))) {
        Map<String, Object> item = obj(child);
        int saved = target.save();
        target.translate((float) (n(node, "width", 24) - n(item, "width", 24)) / 2,
            (float) (n(node, "height", 24) - n(item, "height", 24)) / 2);
        drawNode(target, item);
        target.restoreToCount(saved);
      }
    }
  }
  /** Sets a view's padding from a node's: a number, [vertical, horizontal], [t, h, b, l...] or a map. */
  void applyPadding(View view, Map<String, Object> n) {
    // A group clips what it draws to its padding, and a shadow is drawn by the group that holds the
    // view casting it: a button at the corner of a padded stack had its shadow cut off square at
    // the button's own edge. Only a group that scrolls needs the clip.
    if (n.containsKey("padding") && view instanceof android.view.ViewGroup && !(view instanceof ScrollView)
        && !(view instanceof HorizontalScrollView) && !(view instanceof AbsListView))
      ((android.view.ViewGroup) view).setClipToPadding(false);
    if (n.get("padding") instanceof Number) {
      int p = dp(num(n.get("padding"), 0));
      view.setPadding(p, p, p, p);
    } else if (n.get("padding") instanceof List) {
      List<Object> p = list(n.get("padding"));
      if (p.size() == 2)
        view.setPadding(
            dp(num(p.get(1), 0)), dp(num(p.get(0), 0)), dp(num(p.get(1), 0)), dp(num(p.get(0), 0)));
      if (p.size() == 4)
        view.setPadding(
            dp(num(p.get(1), 0)), dp(num(p.get(0), 0)), dp(num(p.get(3), 0)), dp(num(p.get(2), 0)));
    } else if (n.get("padding") instanceof Map) {
      Map<String, Object> p = obj(n.get("padding"));
      double v = n(p, "v", 0), h = n(p, "h", 0);
      view.setPadding(dp(n(p, "leading", h)), dp(n(p, "top", v)), dp(n(p, "trailing", h)),
          dp(n(p, "bottom", v)));
    }
  }

  /**
   * Whether a navigation view's child shares out the room under the bar. One that states its
   * height keeps it: the secret card on the chat was given half the sheet whatever it asked
   * for, which cut off its Save, and with the keyboard up left its field no height at all.
   */
  static boolean takesTheRest(Map<String, Object> child) {
    return s(child, "type").matches("hstack|vstack|zstack|scroll|form|list")
        && !(child.get("height") instanceof Number);
  }

  int size(Map<String, Object> n, String key, int fallback) {
    return n.get(key) instanceof Number ? dp(num(n.get(key), 0)) : fallback;
  }
  /** A divider's thickness, in points. */
  static final int DIVIDER = 1;

  void add(LinearLayout group, View child, Map<String, Object> n, boolean vertical) {
    int width = size(n, "width",
            vertical
                    && (s(n, "type").matches(
                            "hstack|vstack|zstack|scroll|form|list|navigation")
                        || "infinity".equals(n.get("max_width")))
                ? -1
                : -2),
        height = size(n, "height", -2);
    if (vertical && !(n.get("width") instanceof Number)
        && (child instanceof Spinner || child instanceof SeekBar
            || s(n, "type").matches("stepper|picker|toggle")))
      width = -1;
    if (child instanceof ImageButton) {
      if (width > 0)
        width = Math.max(width, dp(44));
      if (height > 0)
        height = Math.max(height, dp(44));
    }
    // A plain View asked to wrap its content takes all the room it is offered, so a divider
    // left to that took the whole sheet: the chat's transcript got no height and its draft row
    // was pushed off the bottom. A divider is a hairline across its stack.
    if (s(n, "type").equals("divider")) {
      width = vertical ? -1 : dp(DIVIDER);
      height = vertical ? dp(DIVIDER) : -1;
    }
    boolean fill =
        vertical ? "infinity".equals(n.get("max_height")) : "infinity".equals(n.get("max_width"));
    if (s(n, "type").equals("spacer"))
      fill = true;
    // In a row, a segmented picker takes the room its neighbours leave.
    if (!vertical && s(n, "type").equals("picker") && !(n.get("width") instanceof Number)
        && Set.of("segmented", "inline").contains(s(n, "style")))
      fill = true;
    // A spacer is never smaller than its `min`: it starts at that and takes a share of what is
    // left over, where a size of nothing could be squeezed out by a long neighbour.
    int least = s(n, "type").equals("spacer") ? dp(n(n, "min", 0)) : 0;
    LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(
        fill && !vertical ? least : width, fill && vertical ? least : height, fill ? 1 : 0);
    if (!s(n, "frame_align").isEmpty())
      params.gravity = gravity(s(n, "frame_align"));
    group.addView(child, params);
  }
  int gravity(String s) {
    switch (s) {
      case "leading":
        return Gravity.START | Gravity.CENTER_VERTICAL;
      case "trailing":
        return Gravity.END | Gravity.CENTER_VERTICAL;
      case "top":
        return Gravity.TOP | Gravity.CENTER_HORIZONTAL;
      case "topLeading":
        return Gravity.TOP | Gravity.START;
      case "topTrailing":
        return Gravity.TOP | Gravity.END;
      case "bottomLeading":
        return Gravity.BOTTOM | Gravity.START;
      case "bottomTrailing":
        return Gravity.BOTTOM | Gravity.END;
      case "bottom":
        return Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL;
      default:
        return Gravity.CENTER;
    }
  }
  void menu(Map<String, Object> node, String id) {
    List<Object> options = list(node.getOrDefault("options", node.get("children")));
    String[] titles = new String[options.size()];
    for (int i = 0; i < titles.length; i++)
      titles[i] = str(obj(options.get(i)).getOrDefault("title", obj(options.get(i)).get("label")));
    // Not over an approval's screen (StepUp.showing).
    if (StepUp.showing())
      return;
    if (menu != null)
      menu.dismiss();
    AlertDialog shown = new AlertDialog.Builder(activity)
        .setTitle(s(node, "title"))
        .setItems(titles, (d, index) -> session.action(id, obj(options.get(index)).get("id")))
        .create();
    shown.setOnDismissListener(d -> {
      if (menu == d)
        menu = null;
    });
    menu = shown;
    shown.show();
  }
  /** The open menu, while it is up: taken down with the window (dismiss), not left to leak. */
  private AlertDialog menu;
}
