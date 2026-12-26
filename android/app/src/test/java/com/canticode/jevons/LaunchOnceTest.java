// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;
import static org.mockito.ArgumentMatchers.*;
import static org.mockito.Mockito.*;

import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import java.lang.reflect.Field;
import java.util.*;
import org.junit.*;
import org.mockito.MockedConstruction;
import org.mockito.MockedStatic;

/**
 * What a launch brought (a pairing link, a pairing code, a place in the app) is acted on once,
 * through the activity's real onCreate and onNewIntent. Android gives the same intent again to
 * every activity it rebuilds, for a fold, a rotation or a change to dark, and to one it restores
 * after ending the process, and Recents gives it again days later.
 */
public class LaunchOnceTest {
  private static final String CODE = "SYNTH-CODE", LINK = "jevons://pair?code=" + CODE, PLACE = "jevons://topic/lunch";

  private final PadSession session = mock(PadSession.class);
  private final JevonsApp app = mock(JevonsApp.class);
  private final Map<Intent, Map<String, Object>> held = new HashMap<>();
  /** What the module was offered, and the links it was given. */
  private final List<String> offered = new ArrayList<>(), opened = new ArrayList<>(), told = new ArrayList<>();
  private MockedStatic<Uri> uris;
  private MockedConstruction<PadViews> views;

  @Before public void launchParts() throws Exception {
    uris = mockStatic(Uri.class);
    uris.when(() -> Uri.parse(anyString())).thenAnswer(call -> uri(call.getArgument(0)));
    views = mockConstruction(PadViews.class);
    HostSurface surface = mock(HostSurface.class);
    doAnswer(call -> told.add(String.valueOf(call.<Intent>getArgument(0).getDataString()))).when(surface).received(any(), anyBoolean());
    Field field = PadSession.class.getDeclaredField("surface");
    field.setAccessible(true);
    field.set(session, surface);
    when(app.acquire()).thenReturn(session);
    doAnswer(call -> offered.add(call.getArgument(0) + ":" + call.getArgument(1))).when(session).offerPairing(anyString(), anyString());
    doAnswer(call -> opened.add(call.getArgument(0))).when(session).openURL(anyString());
  }

  @After public void restore() {
    views.close();
    uris.close();
  }

  private static Uri uri(String text) {
    Uri made = mock(Uri.class);
    when(made.toString()).thenReturn(text);
    when(made.getScheme()).thenReturn(text.substring(0, text.indexOf(':')));
    return made;
  }

  /** An intent that keeps what is put on it, as the one Android hands back does. */
  private Intent intent(String link, String code) {
    Intent intent = mock(Intent.class);
    Map<String, Object> has = new HashMap<>();
    held.put(intent, has);
    if (link != null) has.put("data", uri(link));
    if (code != null) has.put(MainActivity.PAIRING_CODE_ENV, code);
    when(intent.getData()).thenAnswer(call -> has.get("data"));
    when(intent.getDataString()).thenAnswer(call -> has.get("data") == null ? null : has.get("data").toString());
    when(intent.setData(any())).thenAnswer(call -> { has.put("data", call.getArgument(0)); return intent; });
    when(intent.getStringExtra(anyString())).thenAnswer(call -> has.get(call.<String>getArgument(0)));
    doAnswer(call -> has.remove(call.<String>getArgument(0))).when(intent).removeExtra(anyString());
    return intent;
  }

  /** A new activity on intent: retained is the session a rebuilt one takes over. */
  private MainActivity create(Intent intent, Bundle saved, PadSession retained) {
    MainActivity activity = mock(MainActivity.class, CALLS_REAL_METHODS);
    doReturn(intent).when(activity).getIntent();
    doReturn(app).when(activity).getApplication();
    doReturn(retained).when(activity).getLastNonConfigurationInstance();
    activity.onCreate(saved);
    return activity;
  }

  @Test public void aRebuiltActivityOffersAPairingLinkOnce() {
    Intent launch = intent(LINK, null);
    create(launch, null, null);
    assertEquals(List.of("link:" + CODE), offered);
    for (int fold = 0; fold < 3; fold++)
      create(launch, new Bundle(), session);
    assertEquals("a fold offers nothing again", List.of("link:" + CODE), offered);
    assertEquals(List.of(), opened);
  }

  @Test public void aLinkThatCameToAnOpenAppIsOfferedOnce() {
    Intent launch = intent(null, null), link = intent(LINK, null);
    create(launch, null, null).onNewIntent(link);
    assertEquals(List.of("link:" + CODE), offered);
    // Android rebuilds on the last intent set (setIntent).
    create(link, new Bundle(), session);
    assertEquals(List.of("link:" + CODE), offered);
    assertEquals(List.of(), opened);
  }

  @Test public void whatAnEndedProcessWasLaunchedWithIsNotTriedAgain() {
    // The system's own copy of the intent: whole, whatever this process took off its own.
    create(intent(LINK, null), new Bundle(), null);
    create(intent(null, CODE), new Bundle(), null);
    create(intent(PLACE, null), new Bundle(), null);
    assertEquals(List.of(), offered);
    assertEquals(List.of(), opened);
    assertFalse(told.toString(), told.toString().contains("pair"));
  }

  @Test public void recentsOffersNothing() {
    for (Intent old : List.of(intent(LINK, null), intent(null, CODE), intent(PLACE, null))) {
      when(old.getFlags()).thenReturn(Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY);
      create(old, null, null);
    }
    assertEquals(List.of(), offered);
    assertEquals(List.of(), opened);
  }

  @Test public void aPlaceInTheAppIsOpenedOnce() {
    Intent launch = intent(PLACE, null);
    create(launch, null, null);
    create(launch, new Bundle(), session);
    assertEquals(List.of(PLACE), opened);
  }

  @Test public void aNewLinkOnARebuiltActivityIsOffered() {
    MainActivity rebuilt = create(intent(LINK, null), new Bundle(), session);
    rebuilt.onNewIntent(intent(LINK, null));
    rebuilt.onNewIntent(intent(null, CODE));
    rebuilt.onNewIntent(intent(PLACE, null));
    assertEquals(List.of("link:" + CODE, "delivered:" + CODE), offered);
    assertEquals(List.of(PLACE), opened);
    assertFalse("the code is not in what the module is told", told.toString().contains(CODE));
  }
}
