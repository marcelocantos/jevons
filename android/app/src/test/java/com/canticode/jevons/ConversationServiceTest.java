// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static android.media.AudioManager.*;
import static android.media.MediaRecorder.AudioSource.*;
import static com.canticode.jevons.ConversationService.unavailable;
import static org.junit.Assert.*;
import static org.mockito.Mockito.*;

import android.Manifest;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Context;
import android.content.Intent;
import android.media.AudioRecordingConfiguration;
import java.util.Map;
import java.util.List;
import org.junit.Test;

public final class ConversationServiceTest {
  private static final int DICTATION = 23, WAKE = 31, OTHER = 42;

  private static AudioRecordingConfiguration recorder(int session, int source) {
    AudioRecordingConfiguration c = mock(AudioRecordingConfiguration.class);
    when(c.getClientAudioSessionId()).thenReturn(session);
    when(c.getClientAudioSource()).thenReturn(source);
    return c;
  }

  private static void set(Object object, String field, Object value) throws Exception {
    var f = object.getClass().getDeclaredField(field);
    f.setAccessible(true);
    f.set(object, value);
  }

  @Test public void theNoticeSaysLiveOnlyWhileTheAudioIsOursAndTheModuleSaysSo() {
    assertFalse(ConversationService.paused(false, Map.of("title", "live")));
    assertFalse(ConversationService.paused(false, Map.of("live", true)));
    assertTrue(ConversationService.paused(false, Map.of("live", false)));
    assertTrue(ConversationService.paused(true, Map.of("live", true)));
    assertTrue(ConversationService.paused(true, Map.of()));
  }

  @Test public void onlyAVisibleGrantKeepsThePadRunningThroughStop() throws Exception {
    var pad = mock(PadSession.class);
    var context = mock(Context.class);
    var requests = mock(ActivityRequests.class);
    var manager = mock(NotificationManager.class);
    var channel = mock(NotificationChannel.class);
    var hosted = mock(HostedSpeech.class);
    var ahead = mock(DirectVoice.Ahead.class);
    set(pad, "context", context);
    set(pad, "requests", requests);
    set(pad, "hosted", hosted);
    set(hosted, "ahead", ahead);
    when(pad.backgroundAudio()).thenCallRealMethod();
    when(pad.blockTouch()).thenCallRealMethod();
    doCallRealMethod().when(pad).stop();
    when(pad.audioAllowed()).thenReturn(true);
    when(context.getSystemService(NotificationManager.class)).thenReturn(manager);
    when(manager.getNotificationChannel(anyString())).thenReturn(channel);
    when(channel.getImportance()).thenReturn(NotificationManager.IMPORTANCE_LOW);
    Map<String, Object> spec = Map.of("channel", "test");
    pad.lifecycle = PadSession.ACTIVE;
    pad.active = true;
    assertFalse(ConversationService.begin(pad, spec));
    when(requests.granted(Manifest.permission.RECORD_AUDIO)).thenReturn(true);
    assertFalse(ConversationService.begin(pad, spec));
    when(manager.areNotificationsEnabled()).thenReturn(true);
    pad.lifecycle = PadSession.INACTIVE;
    assertFalse(ConversationService.begin(pad, spec));
    pad.lifecycle = PadSession.ACTIVE;
    try (var ignored = mockConstruction(Intent.class, withSettings().defaultAnswer(RETURNS_SELF))) {
      assertTrue(ConversationService.begin(pad, spec));
      pad.lifecycle = PadSession.BACKGROUND;
      // While the grant is held the module says again what the notice shows,
      // from behind the keyguard too: never a second service.
      Map<String, Object> paused = Map.of("channel", "test", "live", false);
      assertTrue(ConversationService.begin(pad, paused));
      var notice = ConversationService.class.getDeclaredField("notice");
      notice.setAccessible(true);
      assertSame(paused, notice.get(null));
      assertTrue(ConversationService.paused(false, paused));
      pad.stop();
      assertTrue(pad.active);
      assertTrue(pad.blockTouch());
      verify(hosted, never()).close();
      verify(ahead).pause();
      verify(context).startForegroundService(any(Intent.class));
    } finally {
      ConversationService.end(pad);
    }
    assertFalse(pad.backgroundAudio());
    verify(pad).backgroundAudioEnded();
  }

  @Test public void eitherFocusOrCallModeKeepsTheConversationPaused() {
    for (int mode : List.of(MODE_IN_CALL, MODE_IN_COMMUNICATION))
      assertTrue(unavailable(false, false, mode, List.of(), false, -1, -1));
    assertTrue(unavailable(true, false, MODE_NORMAL, List.of(), false, -1, -1));
    assertFalse(unavailable(false, false, MODE_NORMAL, List.of(), false, -1, -1));
    assertFalse(unavailable(false, true, MODE_IN_COMMUNICATION, List.of(), false, -1, -1));
    assertTrue(unavailable(false, true, MODE_IN_CALL, List.of(), false, -1, -1));
  }

  @Test public void onlyOurOwnRecordersAndNonMicrophoneSourcesAreExempt() {
    var mine = recorder(DICTATION, VOICE_RECOGNITION);
    var ears = recorder(WAKE, MIC);
    var screen = recorder(OTHER, REMOTE_SUBMIX);
    assertFalse(unavailable(false, false, MODE_NORMAL, List.of(mine, ears, screen), false, DICTATION, WAKE));
    assertTrue(unavailable(false, false, MODE_NORMAL, List.of(mine, recorder(OTHER, MIC)), false, DICTATION, WAKE));
    when(mine.isClientSilenced()).thenReturn(true);
    assertTrue(unavailable(false, false, MODE_NORMAL, List.of(mine), false, DICTATION, WAKE));
  }

  // The microphone kept open through hands-free, replies included (Mic), is this app's own
  // recorder: the barge-in watch before it, taken for another app's, paused the conversation and
  // cut the reply it was listening through (2026-12-22, the Fold, a second into every reply).
  @Test public void theAppsOwnMicrophoneIsNotAnotherAppRecording() {
    var watch = recorder(OTHER, MIC);
    assertTrue(unavailable(false, false, MODE_NORMAL, List.of(watch), false, DICTATION, WAKE));
    Mic.session = OTHER;
    try {
      assertFalse(unavailable(false, false, MODE_NORMAL, List.of(watch), false, DICTATION, WAKE));
      assertTrue(unavailable(false, false, MODE_NORMAL, List.of(watch, recorder(OTHER + 1, MIC)), false, DICTATION, WAKE));
    } finally {
      Mic.session = -1;
    }
  }

  @Test public void platformRecognitionMayAccountForOnlyOneRecorder() {
    var recognizer = recorder(DICTATION, VOICE_RECOGNITION);
    assertFalse(unavailable(false, false, MODE_NORMAL, List.of(recognizer), true, -1, -1));
    assertTrue(unavailable(false, false, MODE_NORMAL, List.of(recognizer, recorder(OTHER, VOICE_RECOGNITION)), true, -1, -1));
    assertTrue(unavailable(false, false, MODE_NORMAL, List.of(recorder(OTHER, MIC)), true, -1, -1));
  }
}
