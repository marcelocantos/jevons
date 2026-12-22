// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import android.os.Bundle;
import android.speech.RecognitionListener;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;

/**
 * A recogniser's callbacks, with a failure in any of them handed to failed and not thrown.
 * Android calls them on the main thread: an exception that left one would end the app in the
 * middle of a listen. The listen ends instead, and the module is told.
 */
final class GuardedRecognition implements RecognitionListener {
  final RecognitionListener to;
  final Consumer<RuntimeException> failed;
  private final BooleanSupplier current;

  GuardedRecognition(RecognitionListener to, Consumer<RuntimeException> failed, BooleanSupplier current) {
    this.to = to;
    this.failed = failed;
    this.current = current;
  }

  private void guard(Runnable callback) {
    try {
      if (current.getAsBoolean())
        callback.run();
    } catch (RuntimeException problem) {
      failed.accept(problem);
    }
  }

  @Override
  public void onReadyForSpeech(Bundle params) {
    guard(() -> to.onReadyForSpeech(params));
  }
  @Override
  public void onBeginningOfSpeech() {
    guard(to::onBeginningOfSpeech);
  }
  @Override
  public void onRmsChanged(float rms) {
    guard(() -> to.onRmsChanged(rms));
  }
  @Override
  public void onBufferReceived(byte[] buffer) {
    guard(() -> to.onBufferReceived(buffer));
  }
  @Override
  public void onEndOfSpeech() {
    guard(to::onEndOfSpeech);
  }
  @Override
  public void onError(int code) {
    guard(() -> to.onError(code));
  }
  @Override
  public void onResults(Bundle results) {
    guard(() -> to.onResults(results));
  }
  @Override
  public void onPartialResults(Bundle partial) {
    guard(() -> to.onPartialResults(partial));
  }
  @Override
  public void onSegmentResults(Bundle results) {
    guard(() -> to.onSegmentResults(results));
  }
  @Override
  public void onEndOfSegmentedSession() {
    guard(to::onEndOfSegmentedSession);
  }
  @Override
  public void onLanguageDetection(Bundle results) {
    guard(() -> to.onLanguageDetection(results));
  }
  @Override
  public void onEvent(int type, Bundle params) {
    guard(() -> to.onEvent(type, params));
  }
}
