// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import android.view.KeyEvent;
import java.util.*;
import org.junit.Test;

/** While a secret field has the keys, in any window, a module is given only what types nothing. */
public class SecretKeysTest {
  private static final int[] TYPING = {KeyEvent.KEYCODE_A, KeyEvent.KEYCODE_V, KeyEvent.KEYCODE_1,
      KeyEvent.KEYCODE_SPACE, KeyEvent.KEYCODE_DEL, KeyEvent.KEYCODE_FORWARD_DEL,
      KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_TAB, KeyEvent.KEYCODE_ESCAPE,
      KeyEvent.KEYCODE_SHIFT_LEFT, KeyEvent.KEYCODE_CTRL_LEFT, KeyEvent.KEYCODE_ALT_RIGHT,
      KeyEvent.KEYCODE_META_LEFT, KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_PASTE,
      // A characters event (ACTION_MULTIPLE) carries no code and no one character.
      KeyEvent.KEYCODE_UNKNOWN};

  private final Object secret = new Object(), composer = new Object();
  private Object activityFocus, sheetFocus;
  private final List<Map<String, Object>> got = new ArrayList<>();
  /** A module that captures these, gated as PadSession gates it. */
  private final HardwareKeys keys = new HardwareKeys(ev -> got.add(ev),
      code -> SecretKeys.moduleMayHave(
          code, SecretKeys.inField(List.of(secret), activityFocus, sheetFocus)));

  private boolean press(int code, boolean down, int repeat) {
    return keys.press(code, "key_" + code, down, repeat, 1, false, null);
  }

  private void captureEverything() {
    List<Object> names = new ArrayList<>();
    for (int code : TYPING) names.add("key_" + code);
    names.add("key_" + KeyEvent.KEYCODE_VOLUME_DOWN);
    keys.capture(names);
  }

  @Test
  public void aModuleCapturingCharacterKeysSeesNothingWhileASheetsSecretFieldHasTheKeys() {
    captureEverything();
    // The card is in the chat sheet: the activity's window focuses something else, or nothing.
    for (Object behind : new Object[] {null, composer}) {
      activityFocus = behind;
      sheetFocus = secret;
      for (int code : TYPING) {
        assertFalse("taken: " + code, press(code, true, 0));
        assertFalse("taken: " + code, press(code, true, 1));
        assertFalse("taken: " + code, press(code, false, 0));
      }
      assertEquals(List.of(), got);
    }
  }
  @Test
  public void theSameOnTheActivitysOwnWindow() {
    captureEverything();
    activityFocus = secret;
    for (int code : TYPING) assertFalse(press(code, true, 0));
    assertEquals(List.of(), got);
  }
  @Test
  public void keysThatTypeNothingStayTheModules() {
    captureEverything();
    sheetFocus = secret;
    assertTrue(press(KeyEvent.KEYCODE_VOLUME_DOWN, true, 0));
    assertTrue(press(KeyEvent.KEYCODE_VOLUME_DOWN, false, 0));
    assertEquals(2, got.size());
    for (int code : new int[] {KeyEvent.KEYCODE_VOLUME_UP, KeyEvent.KEYCODE_VOLUME_MUTE,
             KeyEvent.KEYCODE_HEADSETHOOK, KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE,
             KeyEvent.KEYCODE_MEDIA_NEXT})
      assertTrue("held back: " + code, SecretKeys.moduleMayHave(code, true));
  }
  @Test
  public void withNoSecretFieldFocusedTheModuleHasItsKeys() {
    captureEverything();
    sheetFocus = composer;
    assertTrue(press(KeyEvent.KEYCODE_A, true, 0));
    assertTrue(press(KeyEvent.KEYCODE_A, false, 0));
    assertEquals(2, got.size());
  }
  @Test
  public void aKeyHeldAsTheSecretFieldTakesTheKeysIsToldUpCancelled() {
    captureEverything();
    assertTrue(press(KeyEvent.KEYCODE_A, true, 0));
    sheetFocus = secret;
    assertFalse("the repeat is the field's", press(KeyEvent.KEYCODE_A, true, 1));
    assertEquals(2, got.size());
    assertEquals("up", got.get(1).get("phase"));
    assertEquals(true, got.get(1).get("canceled"));
    assertFalse(press(KeyEvent.KEYCODE_A, false, 0));
    assertEquals(2, got.size());
  }
}
