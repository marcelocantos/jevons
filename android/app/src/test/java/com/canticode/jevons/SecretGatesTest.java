// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;
import static org.junit.Assert.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ContentResolver;
import android.content.Context;
import android.net.Uri;
import android.text.Editable;
import android.view.KeyEvent;
import android.view.View;
import android.widget.EditText;
import java.lang.reflect.Field;
import java.util.*;
import java.util.concurrent.ExecutorService;
import org.junit.After;
import org.junit.Test;

/**
 * The host's own gates around a secret_field, on the real methods: each stands where a module is
 * reached, or where a module reaches the focus or the clipboard, so taking one out fails here.
 */
public class SecretGatesTest {
  private static final String FIRST = "secrets.field.t/i.1", SECOND = "secrets.field.t/i.2";

  private final Activity activity = mock(Activity.class);
  private final PadSession session = mock(PadSession.class);
  private final PadViews views = mock(PadViews.class, CALLS_REAL_METHODS);
  private final EditText secret = field(), other = field(), draft = field();
  private final Set<String> focusWhenEnabled = new HashSet<>();

  public SecretGatesTest() throws Exception {
    set(views, "activity", activity);
    set(views, "session", session);
    set(views, "editors", new HashMap<>(Map.of(FIRST, secret, SECOND, other, "chat.draft", draft)));
    set(views, "secretIds", new HashSet<>(Set.of(FIRST, SECOND)));
    set(views, "focusWhenEnabled", focusWhenEnabled);
    set(views, "declaredSelections", new HashMap<>());
    set(views, "keys", mock(PadViews.KeyCapture.class));
    set(session, "ui", views);
    when(session.moduleMayHave(anyInt())).thenCallRealMethod();
  }

  @After
  public void noFieldOnScreen() {
    SecretShots.SHARED.fields(false);
  }

  private static EditText field() {
    EditText editor = mock(EditText.class);
    Editable text = mock(Editable.class);
    when(editor.getText()).thenReturn(text);
    when(editor.isEnabled()).thenReturn(true);
    return editor;
  }

  private static void set(Object on, String name, Object value) throws Exception {
    Class<?> type = on.getClass();
    while (type != null) {
      for (Field f : type.getDeclaredFields())
        if (f.getName().equals(name)) {
          f.setAccessible(true);
          f.set(on, value);
          return;
        }
      type = type.getSuperclass();
    }
    throw new NoSuchFieldException(name);
  }

  private void focused(View view) {
    when(activity.getCurrentFocus()).thenReturn(view);
  }

  private static KeyEvent press(int code) {
    KeyEvent event = mock(KeyEvent.class);
    when(event.getKeyCode()).thenReturn(code);
    return event;
  }

  // MARK: host.field

  @Test
  public void noFieldCommandReachesASecretField() {
    for (View focus : new View[] {null, secret, other, draft}) {
      focused(focus);
      for (String command : new String[] {"focus", "blur", "insert", "replace", "select", ""})
        assertNull(command, views.fieldCommand(FIRST, map("command", command, "text", "x")));
    }
    verify(secret, never()).requestFocus();
    verify(secret, never()).clearFocus();
    verify(secret, never()).getText();
  }

  @Test
  public void noModuleFocusOrBlurMovesAwayFromASecretField() {
    focused(secret);
    views.fieldCommand("chat.draft", map("command", "focus"));
    views.fieldCommand("chat.draft", map("command", "blur"));
    verify(draft, never()).requestFocus();
    verify(draft, never()).clearFocus();
    // Nor is one kept for when the field is enabled.
    when(draft.isEnabled()).thenReturn(false);
    views.fieldCommand("chat.draft", map("command", "focus"));
    assertEquals(Set.of(), focusWhenEnabled);
  }

  @Test
  public void withNoSecretFieldFocusedTheModuleMovesFocusAsBefore() {
    focused(draft);
    views.fieldCommand("chat.draft", map("command", "focus"));
    verify(draft).requestFocus();
    views.fieldCommand("chat.draft", map("command", "blur"));
    verify(draft).clearFocus();
  }

  @Test
  public void restoredFocusWaitsForAnAttachedEditor() throws Exception {
    set(views, "identified", new HashMap<>());
    views.editors.remove("chat.draft");
    views.fieldCommand("chat.draft", map("command", "focus", "restore", true));
    assertEquals(Set.of("chat.draft"), focusWhenEnabled);
    views.editors.put("chat.draft", draft);
    views.fieldCommand("chat.draft", map("command", "focus", "restore", true));
    views.applyPendingFocus();
    verify(draft, never()).requestFocus();
    when(draft.isAttachedToWindow()).thenReturn(true);
    views.applyPendingFocus();
    views.applyPendingFocus();
    verify(draft).requestFocus();
    assertTrue(focusWhenEnabled.isEmpty());
  }

  @Test
  public void aPendingRestoreCannotFocusAnEditorThatAppearsAsSecret() throws Exception {
    set(views, "identified", new HashMap<>());
    views.editors.remove(FIRST);
    views.secretIds.remove(FIRST);
    views.fieldCommand(FIRST, map("command", "focus", "restore", true));
    assertEquals(Set.of(FIRST), focusWhenEnabled);
    when(secret.isAttachedToWindow()).thenReturn(true);
    views.editors.put(FIRST, secret);
    views.secretIds.add(FIRST);
    views.applyPendingFocus();
    verify(secret, never()).requestFocus();
    assertTrue(focusWhenEnabled.isEmpty());
  }

  // MARK: keys, in the activity's window

  @Test
  public void aWatchedKeyThatTypesIsNotGivenWhileASecretFieldHasTheKeys() throws Exception {
    HostSurface surface = mock(HostSurface.class, CALLS_REAL_METHODS);
    set(surface, "session", session);
    set(surface, "watching", new HashSet<>(Set.of("key")));
    doReturn(true).when(surface).system(eq("key"), any(), any());
    focused(secret);
    assertFalse(surface.key(press(KeyEvent.KEYCODE_A)));
    verify(surface, never()).system(any(), any(), any());
    assertTrue("volume types nothing", surface.key(press(KeyEvent.KEYCODE_VOLUME_DOWN)));
    focused(draft);
    assertTrue(surface.key(press(KeyEvent.KEYCODE_A)));
  }

  @Test
  public void noTextIsGivenToTheModuleWhileASecretFieldHasTheKeys() {
    focused(secret);
    views.typed(map("kind", "insert", "text", "x"));
    verify(session, never()).call(any(), any());
    focused(draft);
    views.typed(map("kind", "insert", "text", "x"));
    verify(session).call(eq("on_key"), any());
  }

  @Test
  public void noKeyIsTakenForTheModuleWhileASecretFieldHasTheKeys() {
    focused(secret);
    assertFalse(views.key(press(KeyEvent.KEYCODE_ESCAPE)));
    assertFalse(views.key(press(KeyEvent.KEYCODE_DEL)));
    verify(session, never()).call(any(), any());
    focused(draft);
    assertTrue(views.key(press(KeyEvent.KEYCODE_ESCAPE)));
  }

  // MARK: keys that walk focus

  @Test
  public void aKeyInASecretFieldFindsOnlyItsCardsOtherSecretFields() {
    PadViews.SecretEditText first = views.new SecretEditText(activity, FIRST),
        last = views.new SecretEditText(activity, SECOND);
    assertSame(other, first.focusSearch(View.FOCUS_FORWARD));
    assertSame("Enter asks downwards", other, first.focusSearch(View.FOCUS_DOWN));
    assertSame(secret, last.focusSearch(View.FOCUS_BACKWARD));
    assertNull("past the last: nowhere, not chat.draft", last.focusSearch(View.FOCUS_FORWARD));
    assertNull(last.focusSearch(View.FOCUS_DOWN));
    assertNull(first.focusSearch(View.FOCUS_UP));
    assertNull(first.focusSearch(View.FOCUS_LEFT));
    assertNull(first.focusSearch(View.FOCUS_RIGHT));
    assertTrue("up and down stay in the field", first.onKeyDown(KeyEvent.KEYCODE_DPAD_DOWN, press(0)));
    assertTrue(first.onKeyDown(KeyEvent.KEYCODE_DPAD_UP, press(0)));
    when(other.isEnabled()).thenReturn(false);
    assertNull(first.focusSearch(View.FOCUS_FORWARD));
  }

  @Test
  public void anIdWithNoPlaceHasNoNeighbour() {
    assertEquals("secrets.field.t/a.b.3", SecretKeys.neighbour("secrets.field.t/a.b.2", 1));
    assertNull(SecretKeys.neighbour("secrets.field", 1));
    assertNull(SecretKeys.neighbour("secrets.field.t/i.x", 1));
    assertNull(SecretKeys.neighbour(FIRST, 0));
  }

  // MARK: clipboard

  private static final class Clipboard {
    final Context context = mock(Context.class);
    final ContentResolver resolver = mock(ContentResolver.class);
    final ClipData.Item item = mock(ClipData.Item.class);
    final PadSession.Answer answer = mock(PadSession.Answer.class);
    final MediaRequests requests = mock(MediaRequests.class, CALLS_REAL_METHODS);
    final ClipboardManager manager = mock(ClipboardManager.class);
    final android.content.ClipDescription description = mock(android.content.ClipDescription.class);

    Clipboard(PadSession session) throws Exception {
      ClipData clip = mock(ClipData.class);
      when(context.getSystemService(ClipboardManager.class)).thenReturn(manager);
      when(context.getContentResolver()).thenReturn(resolver);
      when(manager.hasPrimaryClip()).thenReturn(true);
      when(manager.getPrimaryClip()).thenReturn(clip);
      when(clip.getItemCount()).thenReturn(1);
      when(clip.getItemAt(0)).thenReturn(item);
      when(clip.getDescription()).thenReturn(description);
      when(manager.getPrimaryClipDescription()).thenReturn(description);
      when(item.coerceToText(context)).thenReturn("SYNTHETIC-clip-5d1e");
      ExecutorService now = mock(ExecutorService.class);
      doAnswer(run -> {
        ((Runnable) run.getArgument(0)).run();
        return null;
      }).when(now).execute(any());
      set(session, "media", now);
      set(requests, "context", context);
      set(requests, "session", session);
    }
  }

  @Test
  public void clipboardTextIsWithheldWhileASecretFieldIsOnScreen() throws Exception {
    Clipboard c = new Clipboard(session);
    // On screen, whether or not it has the focus.
    focused(draft);
    SecretShots.SHARED.fields(true);
    c.requests.readClipboard(map(), c.answer);
    verify(c.answer).send(map("error", SecretShots.REFUSED));
    verify(c.item, never()).coerceToText(any());
    // The clip is not even fetched.
    verify(c.manager, never()).getPrimaryClip();
    SecretShots.SHARED.fields(false);
    c.requests.readClipboard(map(), c.answer);
    verify(c.answer).send(map("text", "SYNTHETIC-clip-5d1e"));
  }

  @Test
  public void aClipboardImageIsStillReadWhileASecretFieldIsOnScreen() throws Exception {
    Clipboard c = new Clipboard(session);
    Uri uri = mock(Uri.class);
    when(c.item.getUri()).thenReturn(uri);
    when(c.resolver.getType(uri)).thenReturn("image/png");
    when(c.description.hasMimeType("image/*")).thenReturn(true);
    when(c.resolver.openInputStream(uri)).thenReturn(new java.io.ByteArrayInputStream(new byte[] {1}));
    SecretShots.SHARED.fields(true);
    c.requests.readClipboard(map(), c.answer);
    verify(c.resolver).openInputStream(uri);
    verify(c.answer, never()).send(map("error", SecretShots.REFUSED));
  }
}
