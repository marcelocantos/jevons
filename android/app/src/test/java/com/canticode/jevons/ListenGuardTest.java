// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import android.os.Bundle;
import android.speech.RecognitionListener;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.Test;

/**
 * 🎯T158: a failure in the host's own handling of a listen ends that listen, not the app. Each
 * place the audio and recognition path runs after listen() returns (the capture thread, a
 * step posted to the main thread, a recogniser callback) is entered here with something that
 * throws, on a thread whose uncaught-exception handler would be the one that ends the process.
 */
public final class ListenGuardTest {
  /** Runs work on a thread of its own and returns what reached its uncaught-exception handler. */
  private static Throwable uncaught(Runnable work) throws InterruptedException {
    AtomicReference<Throwable> reached = new AtomicReference<>();
    Thread thread = new Thread(work);
    thread.setUncaughtExceptionHandler((t, problem) -> reached.set(problem));
    thread.start();
    thread.join(5000);
    assertFalse("the work did not finish", thread.isAlive());
    return reached.get();
  }

  @Test
  public void theGuardIsWhatKeepsAThrowFromTheHandler() throws Exception {
    // The oracle itself: unguarded, the same throw does reach the handler.
    assertNotNull(uncaught(() -> {
      throw new IllegalStateException("unguarded");
    }));
  }

  @Test
  public void aReadThatThrowsOnTheCaptureThreadIsAFailedMicrophone() throws Exception {
    AtomicReference<Boolean> failed = new AtomicReference<>();
    Throwable reached = uncaught(() -> failed.set(HostedSpeech.capture((buffer, offset, length) -> {
      throw new IllegalStateException("recorder released under the read");
    }, () -> true, frame -> {})));
    assertNull(reached);
    assertEquals(Boolean.TRUE, failed.get());
  }

  @Test
  public void aFrameThatCannotBeSentOnTheCaptureThreadIsAFailedMicrophone() throws Exception {
    AtomicReference<Boolean> failed = new AtomicReference<>();
    Throwable reached = uncaught(() -> failed.set(HostedSpeech.capture((buffer, offset, length) -> length,
        () -> true, frame -> {
          throw new IllegalStateException("the socket would not take the frame");
        })));
    assertNull(reached);
    assertEquals(Boolean.TRUE, failed.get());
  }

  @Test
  public void captureThatEndsBecauseItWasSwitchedOffIsNotAFailure() {
    boolean[] on = {true};
    assertFalse(HostedSpeech.capture((buffer, offset, length) -> {
      on[0] = false; // Stop arrives during the read
      return length;
    }, () -> on[0], frame -> fail("a frame read across Stop is not sent")));
  }

  @Test
  public void aStepOfTheListenThatThrowsIsHandedOverOnce() throws Exception {
    List<RuntimeException> handed = new ArrayList<>();
    IllegalStateException thrown = new IllegalStateException("a socket callback failed");
    Throwable reached = uncaught(HostedSpeech.guarded(() -> {
      throw thrown;
    }, handed::add));
    assertNull(reached);
    assertEquals(List.of(thrown), handed);
  }

  @Test
  public void aStepThatDoesNotThrowHandsNothingOver() {
    List<RuntimeException> handed = new ArrayList<>();
    int[] ran = {0};
    HostedSpeech.guarded(() -> ran[0]++, handed::add).run();
    assertEquals(1, ran[0]);
    assertTrue(handed.isEmpty());
  }

  /** A recogniser listener every one of whose callbacks throws. */
  private static final class Throwing implements RecognitionListener {
    private static RuntimeException boom(String where) {
      return new IllegalStateException(where);
    }
    @Override
    public void onReadyForSpeech(Bundle params) {
      throw boom("onReadyForSpeech");
    }
    @Override
    public void onBeginningOfSpeech() {
      throw boom("onBeginningOfSpeech");
    }
    @Override
    public void onRmsChanged(float rms) {
      throw boom("onRmsChanged");
    }
    @Override
    public void onBufferReceived(byte[] buffer) {
      throw boom("onBufferReceived");
    }
    @Override
    public void onEndOfSpeech() {
      throw boom("onEndOfSpeech");
    }
    @Override
    public void onError(int code) {
      throw boom("onError");
    }
    @Override
    public void onResults(Bundle results) {
      throw boom("onResults");
    }
    @Override
    public void onPartialResults(Bundle partial) {
      throw boom("onPartialResults");
    }
    @Override
    public void onSegmentResults(Bundle results) {
      throw boom("onSegmentResults");
    }
    @Override
    public void onEndOfSegmentedSession() {
      throw boom("onEndOfSegmentedSession");
    }
    @Override
    public void onLanguageDetection(Bundle results) {
      throw boom("onLanguageDetection");
    }
    @Override
    public void onEvent(int type, Bundle params) {
      throw boom("onEvent");
    }
  }

  @Test
  public void everyRecogniserCallbackThatThrowsIsHandedOverAndNotThrown() throws Exception {
    List<String> handed = new ArrayList<>();
    RecognitionListener guarded =
        new GuardedRecognition(new Throwing(), problem -> handed.add(problem.getMessage()), () -> true);
    Throwable reached = uncaught(() -> {
      guarded.onReadyForSpeech(null);
      guarded.onBeginningOfSpeech();
      guarded.onRmsChanged(0);
      guarded.onBufferReceived(new byte[0]);
      guarded.onEndOfSpeech();
      guarded.onError(0);
      guarded.onResults(null);
      guarded.onPartialResults(null);
      guarded.onSegmentResults(null);
      guarded.onEndOfSegmentedSession();
      guarded.onLanguageDetection(null);
      guarded.onEvent(0, null);
    });
    assertNull(reached);
    assertEquals(List.of("onReadyForSpeech", "onBeginningOfSpeech", "onRmsChanged",
        "onBufferReceived", "onEndOfSpeech", "onError", "onResults", "onPartialResults",
        "onSegmentResults", "onEndOfSegmentedSession", "onLanguageDetection", "onEvent"), handed);
  }

  @Test
  public void failedTurnCannotRestartAudioAfterAnotherGesture() {
    Luau.AudioAccess audio = new Luau.AudioAccess();
    Luau.Fn late = new Luau.Fn(1), fromError = new Luau.Fn(2), nested = new Luau.Fn(3);
    audio.remember(new Object[] {0.5, late});
    assertTrue(audio.allowed());
    audio.invalidate();
    assertFalse(audio.allowed());
    audio.remember(new Object[] {fromError});
    audio.userGesture();
    assertTrue(audio.allowed());
    audio.invoke(late, () -> {
      assertFalse(audio.allowed());
      audio.remember(new Object[] {nested});
      return null;
    });
    assertEquals(false, audio.invoke(nested, audio::allowed));
    assertEquals(false, audio.invoke(fromError, audio::allowed));
    Luau.Fn fresh = new Luau.Fn(4);
    audio.remember(new Object[] {fresh});
    assertEquals(true, audio.invoke(fresh, audio::allowed));
    assertThrows(IllegalStateException.class, () -> audio.invoke(late, () -> {
      throw new IllegalStateException("delayed failure");
    }));
    assertTrue(audio.allowed());
  }

  @Test
  public void oldRecognizerCannotDeliverWordsOrStopAReplacement() {
    List<String> handed = new ArrayList<>();
    int[] generation = {1};
    RecognitionListener old = new GuardedRecognition(new Throwing(),
        problem -> handed.add(problem.getMessage()), () -> generation[0] == 1);
    old.onPartialResults(null);
    generation[0]++;
    old.onResults(null);
    old.onError(0);
    old.onEndOfSegmentedSession();
    assertEquals(List.of("onPartialResults"), handed);
  }

  @Test
  public void theGuardedListenerCoversEveryCallbackTheRecogniserHas() {
    // A callback added to RecognitionListener later has a default body that the guard would
    // not wrap: this fails until the guard declares it.
    for (java.lang.reflect.Method callback : RecognitionListener.class.getMethods()) {
      try {
        GuardedRecognition.class.getDeclaredMethod(callback.getName(), callback.getParameterTypes());
      } catch (NoSuchMethodException missing) {
        fail("GuardedRecognition does not guard " + callback.getName());
      }
    }
  }
}
