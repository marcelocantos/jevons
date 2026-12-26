// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.content.Context;
import android.content.Intent;
import android.media.AudioAttributes;
import android.speech.tts.TextToSpeech;
import android.speech.tts.UtteranceProgressListener;
import android.speech.tts.Voice;
import java.util.*;

/**
 * host.speak and host.stop_speaking: the system's text-to-speech engine, with a voice
 * that is synthesised on the device. One utterance at a time; a new one stops the one before it.
 */
final class Speaker extends UtteranceProgressListener implements TextToSpeech.OnInitListener {
  /** The rate the engine calls normal; host.speak's rate multiplies it. */
  static final float NORMAL_RATE = 1f;
  static final float MIN_RATE = 0.5f, MAX_RATE = 2f;

  final PadSession session;
  TextToSpeech engine;
  boolean ready;
  /** What is being said, or waits for the engine to start: its id, options and answer. */
  String speaking;
  Map<String, Object> options;
  PadSession.Answer answer;
  int utterances;
  /** host.voices calls waiting for the engine to start. */
  final List<PadSession.Answer> listing = new ArrayList<>();
  /** The current utterance's lead-in (LeadIn), while it runs. */
  android.media.AudioTrack lead;
  /** The voice the current utterance uses, which its answer carries. */
  Map<String, Object> using = Collections.emptyMap();
  /** Voice quality tiers as a module reads them, from the engine's 100 to 500 scale. */
  static String tier(int quality) {
    return quality >= Voice.QUALITY_VERY_HIGH ? "premium"
        : quality >= Voice.QUALITY_HIGH ? "enhanced" : "compact";
  }
  /** A voice as a module sees it. The engine's names are codes ("en-gb-x-rjs-local"). */
  static Map<String, Object> row(Voice v, boolean usual) {
    Map<String, Object> row = map("id", v.getName(), "name", v.getName(),
        "language", v.getLocale().toLanguageTag(), "quality", tier(v.getQuality()));
    if (usual)
      row.put("usual", true);
    return row;
  }

  /**
   * host.voices(cb): the on-device voices for the system's language and for English, best tier
   * first: {language, voices = {{id, name, language, quality, usual?}}}.
   */
  void voices(PadSession.Answer reply) {
    if (!available(session.context)) {
      reply.error(PadSession.UNAVAILABLE);
      return;
    }
    listing.add(reply);
    if (engine == null) {
      ready = false;
      engine = new TextToSpeech(session.context, this);
    } else if (ready) {
      list();
    }
  }
  private void list() {
    List<Map<String, Object>> rows = new ArrayList<>();
    String system = Locale.getDefault().getLanguage();
    try {
      Voice usual = engine.getVoice();
      List<Voice> voices = new ArrayList<>(engine.getVoices());
      voices.sort((a, b) -> b.getQuality() != a.getQuality() ? b.getQuality() - a.getQuality()
              : a.getName().compareTo(b.getName()));
      for (Voice v : voices) {
        String language = v.getLocale().getLanguage();
        if (v.isNetworkConnectionRequired() || !(language.equals(system) || language.equals("en")))
          continue;
        rows.add(row(v, usual != null && usual.getName().equals(v.getName())));
      }
    } catch (RuntimeException problem) {
      // Some engines throw instead of answering null: no voices to choose from.
    }
    Map<String, Object> result = map("language", Locale.getDefault().toLanguageTag(), "voices", rows);
    for (PadSession.Answer reply : listing) reply.send(result);
    listing.clear();
  }

  Speaker(PadSession session) {
    this.session = session;
  }
  static boolean available(Context context) {
    return !context.getPackageManager()
                .queryIntentServices(new Intent(TextToSpeech.Engine.INTENT_ACTION_TTS_SERVICE), 0)
                .isEmpty();
  }
  /** host.speak's rate (1 is normal) as the engine's, kept within what stays intelligible. */
  static float rate(double requested) {
    if (!(requested > 0))
      return NORMAL_RATE;
    return (float) Math.max(MIN_RATE, Math.min(MAX_RATE, requested));
  }
  /** At most what the engine takes in one utterance. */
  static String bounded(String text, int limit) {
    return text.length() <= limit ? text : text.substring(0, limit);
  }

  void speak(Map<String, Object> request, PadSession.Answer reply) {
    stop();
    if (!available(session.context)) {
      reply.error(PadSession.UNAVAILABLE);
      return;
    }
    if (s(request, "text").trim().isEmpty()) {
      reply.error("nothing to say");
      return;
    }
    speaking = "speak-" + ++utterances;
    options = request;
    answer = reply;
    if (engine == null) {
      ready = false;
      engine = new TextToSpeech(session.context, this);
    } else if (ready) {
      start();
    }
  }
  @Override
  public void onInit(int status) {
    session.main.post(() -> {
      if (engine == null)
        return;
      if (status != TextToSpeech.SUCCESS) {
        close();
        finish(speaking, map("error", PadSession.UNAVAILABLE));
        for (PadSession.Answer reply : listing) reply.error(PadSession.UNAVAILABLE);
        listing.clear();
        return;
      }
      ready = true;
      engine.setOnUtteranceProgressListener(this);
      if (!listing.isEmpty())
        list();
      if (speaking != null)
        start();
    });
  }
  private void start() {
    String locale = Speech.languageTag(s(options, "locale"));
    if (!locale.isEmpty())
      engine.setLanguage(Locale.forLanguageTag(locale));
    keepOnDevice();
    choose(s(options, "voice"));
    // "This device" means on this device: a voice that needs the network, or one that
    // cannot be told apart from it, says nothing. The text is never sent anywhere.
    if (!onDevice()) {
      finish(speaking, map("error", NO_LOCAL_VOICE));
      return;
    }
    // The engine can outlive the hands-free session in either direction.
    // Like AudioHost, let navigation prompts lower ordinary media.
    AudioAttributes attributes = new AudioAttributes.Builder()
        .setUsage((session.backgroundAudio() || PadCallService.onCall()) ? AudioAttributes.USAGE_VOICE_COMMUNICATION : AudioAttributes.USAGE_MEDIA)
        .setContentType(AudioAttributes.CONTENT_TYPE_UNKNOWN).build();
    engine.setAudioAttributes(attributes);
    engine.setSpeechRate(rate(n(options, "rate", NORMAL_RATE)));
    String text = bounded(s(options, "text").trim(), TextToSpeech.getMaxSpeechInputLength());
    String id = speaking;
    Runnable say = () -> {
      if (!id.equals(speaking) || engine == null)
        return;
      if (engine.speak(text, TextToSpeech.QUEUE_FLUSH, null, id) != TextToSpeech.SUCCESS)
        finish(id, map("error", "the text could not be spoken"));
    };
    // A lead-in (LeadIn) runs first on the voice's own stream; the words start once it has.
    // (The engine's own silent utterance writes no audio, so it would not wake the output.)
    long leadMs = LeadIn.millis(n(options, "lead", 0));
    if (leadMs > 0 && (lead = LeadIn.start(attributes, leadMs)) != null)
      session.main.postDelayed(say, leadMs);
    else
      say.run();
  }
  /** What a speak answers when the engine has no voice installed for its language. */
  static final String NO_LOCAL_VOICE = "no voice for this language is installed on this device";

  /** Whether a voice may speak: it is known, and it does not need the network. */
  static boolean local(boolean known, boolean needsNetwork) {
    return known && !needsNetwork;
  }
  /** Whether the engine's current voice is synthesised on the device. */
  private boolean onDevice() {
    try {
      Voice v = engine.getVoice();
      return local(v != null, v != null && v.isNetworkConnectionRequired());
    } catch (RuntimeException problem) {
      return false;
    }
  }

  /** Takes the voice a module named, if it is installed and on the device, and notes the one in use. */
  private void choose(String name) {
    using = new LinkedHashMap<>();
    try {
      if (!name.isEmpty())
        for (Voice v : engine.getVoices())
          if (v.getName().equals(name) && !v.isNetworkConnectionRequired())
            engine.setVoice(v);
      Voice v = engine.getVoice();
      if (v != null) {
        using.put("voice", v.getName());
        using.put("quality", tier(v.getQuality()));
        using.put("language", v.getLocale().toLanguageTag());
      }
    } catch (RuntimeException problem) {
      // The engine's usual voice speaks.
    }
  }

  /** A voice that needs the network is swapped for one of the same language that does not. */
  private void keepOnDevice() {
    Voice current;
    Set<Voice> voices;
    try {
      current = engine.getVoice();
      voices = engine.getVoices();
    } catch (RuntimeException problem) {
      return; // some engines throw instead of answering null
    }
    if (current == null || !current.isNetworkConnectionRequired() || voices == null)
      return;
    Voice best = null;
    for (Voice v : voices) {
      if (v.isNetworkConnectionRequired() || !v.getLocale().equals(current.getLocale()))
        continue;
      if (best == null || v.getQuality() > best.getQuality())
        best = v;
    }
    if (best != null)
      engine.setVoice(best);
  }

  /** Stops what is being said; its call answers {stopped = true}. */
  void stop() {
    if (speaking == null)
      return;
    if (engine != null && ready)
      engine.stop();
    finish(speaking, map("stopped", true));
  }
  void close() {
    if (engine != null)
      engine.shutdown();
    engine = null;
    ready = false;
  }
  /** Answers the utterance named, once, if it is still the current one. */
  private void finish(String id, Map<String, Object> result) {
    if (id == null || !id.equals(speaking))
      return;
    PadSession.Answer reply = answer;
    speaking = null;
    LeadIn.release(lead);
    lead = null;
    session.busyState.speaking(false);
    options = null;
    answer = null;
    Map<String, Object> full = new LinkedHashMap<>(using);
    full.putAll(result);
    reply.send(full);
  }
  private void ended(String id, Map<String, Object> result) {
    session.main.post(() -> finish(id, result));
  }

  @Override
  public void onStart(String id) {
    session.main.post(() -> {
      if (!id.equals(speaking))
        return;
      session.busyState.speaking(true);
      session.playbackStarted(s(options, "playback"));
    });
  }
  // Count synthesised audio on a muted lab emulator. No speech is saved.
  private long labBytes, labNonzero;
  @Override public synchronized void onAudioAvailable(String id, byte[] data) {
    if (!BuildConfig.LAB) return;
    labBytes += data.length;
    for (byte sample : data) if (sample != 0) labNonzero++;
  }
  @Override
  public synchronized void onDone(String id) {
    if (BuildConfig.LAB) {
      HostLog.i("Speaker", "lab spoken bytes=" + labBytes + " nonzero=" + labNonzero);
      labBytes = labNonzero = 0;
    }
    ended(id, map("finished", true));
  }
  @Override
  public void onStop(String id, boolean interrupted) {
    ended(id, map("stopped", true));
  }
  @Override
  public void onError(String id) {
    ended(id, map("error", "the text could not be spoken"));
  }
  @Override
  public void onError(String id, int code) {
    onError(id);
  }
}
