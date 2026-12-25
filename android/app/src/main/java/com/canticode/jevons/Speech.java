// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.media.AudioManager;
import android.os.Bundle;
import android.speech.*;
import java.util.*;

/**
 * host.listen and host.stop_listening; results arrive as app.on_speech({text, final}).
 * on_device prefers the device's own recogniser; require_on_device refuses any other.
 *
 * Android's recogniser ends its session about half a second after the speaker pauses. With
 * continuous = true that is not the end of the listen: the next session starts at once on the
 * same recogniser, what it hears follows what the last one heard, and the one final arrives
 * when the module calls host.stop_listening. The recogniser's start and stop tones are muted
 * for as long as such a listen lasts, so the sessions inside it make no sound.
 */
final class Speech implements RecognitionListener {
  /** require_on_device was asked for and this device has no recogniser of its own. */
  static final String NOT_ON_DEVICE = "this device cannot recognise speech without the network";
  /** How long a stop waits for the recogniser's last words before ending without them. */
  static final long STOP_GRACE_MILLIS = 1000;
  /** How soon a session that failed to start is tried again, and how many times in a row. */
  static final long RETRY_MILLIS = 250;
  static final int MAX_RETRIES = 8;
  /**
   * The streams the recogniser's tones have been heard on across Android versions and
   * recogniser services; which one this device's recogniser uses is not known. The first two
   * are muted while a continuous listen lasts. The media stream carries the owner's music,
   * so it is muted only when the module asks (mute_media = true, the owner's choice in the
   * voice settings), and never otherwise.
   */
  static final int[] TONE_STREAMS = {AudioManager.STREAM_NOTIFICATION, AudioManager.STREAM_SYSTEM};
  static final int MEDIA_STREAM = AudioManager.STREAM_MUSIC;
  /** Where the streams this app muted are noted, so a crash cannot leave them muted. */
  static final String MUTED_PREFS = "jevons.speech", MUTED_KEY = "muted_streams";

  final PadSession session;
  SpeechRecognizer recognizer;
  Intent intent;
  /** The listen under way restarts its sessions, and what its finished sessions heard. */
  boolean continuous;
  String heard = "";
  /** The module asked for the end: the next result or error is the final. */
  boolean stopping;
  /** A recogniser session is under way: between two of them nothing is being recognised. */
  boolean inSession;
  /** The session under way has given words it has not yet made final. */
  boolean provisional;
  int retries;
  /** Counts listens, so a delayed restart or stop of an old one does nothing. */
  int generation;
  /** How long a session is asked to wait in silence before it ends, in a continuous listen. */
  static final long SESSION_SILENCE_MILLIS = 3000;
  /** The most hints passed to a recogniser. */
  static final int MAX_HINTS = 100;
  /** How many recogniser sessions the listen under way has been through (its joins + 1). */
  int sessions;
  /** How many segments the recogniser handed over inside sessions (segmented mode). */
  int segments;
  /** The session under way has handed over a segment: its closing result is not new words. */
  boolean segmented;
  /** Where the listen under way is recognised, as every event it sends says. */
  static final String ENGINE_DEVICE = "device", ENGINE_NETWORK = "network";
  String engine = ENGINE_DEVICE;
  /** Whether this run has already reported which recogniser and language packs it has. */
  boolean reported;

  /** The module's hints as the recogniser takes them: non-empty strings, at most MAX_HINTS. */
  static ArrayList<String> hints(Object raw) {
    ArrayList<String> out = new ArrayList<>();
    for (Object item : list(raw)) {
      String hint = str(item).trim();
      if (!hint.isEmpty() && out.size() < MAX_HINTS && !out.contains(hint))
        out.add(hint);
    }
    return out;
  }

  /**
   * Tells the daemon's activity log, once a run, which recogniser listens and which language
   * packs the device has for it, so a poor transcription can be traced to a missing pack.
   * Languages only: nothing of what is said.
   */
  private void report(Recogniser choice, String language) {
    if (reported || recognizer == null)
      return;
    reported = true;
    String engine = choice == Recogniser.ON_DEVICE ? "on-device" : "default service";
    try {
      recognizer.checkRecognitionSupport(intent, session.context.getMainExecutor(),
          new RecognitionSupportCallback() {
            @Override
            public void onSupportResult(RecognitionSupport support) {
              List<String> installed = support.getInstalledOnDeviceLanguages();
              session.event("client.speech",
                  "speech recogniser: " + engine + ", asked for "
                      + (language.isEmpty() ? "the device's language" : language) + ", "
                      + (installed.contains(language) ? "pack installed" : "pack not among the installed"),
                  map("engine", engine, "asked", language, "installed", installed, "pending",
                      support.getPendingOnDeviceLanguages(), "supported",
                      support.getSupportedOnDeviceLanguages(), "online",
                      support.getOnlineLanguages()));
            }
            @Override
            public void onError(int error) {
              session.event("client.speech",
                  "speech recogniser: " + engine + "; it would not say which languages it has",
                  map("engine", engine, "asked", language, "error", error));
            }
          });
    } catch (RuntimeException problem) {
      session.event("client.speech", "speech recogniser: " + engine, map("engine", engine));
    }
  }
  /**
   * Counts requests to listen, stops and closes. A listen that is still asking for the
   * microphone when the owner stops, the app leaves the foreground or another listen is asked
   * for must not start once the answer comes.
   */
  int asks;

  /** Which recogniser a listen gets. */
  enum Recogniser { ON_DEVICE, DEFAULT, NONE }
  /**
   * The recogniser for a listen, decided when it starts. A listen that requires the device's
   * own never gets another: without one it gets none.
   */
  static Recogniser recogniser(boolean required, boolean preferred, boolean onDeviceAvailable) {
    if (onDeviceAvailable && (required || preferred))
      return Recogniser.ON_DEVICE;
    return required ? Recogniser.NONE : Recogniser.DEFAULT;
  }
  /**
   * The recogniser for a module's listen: the device's own unless the module passed
   * network = true (the owner's choice in the voice settings), and none when the device has
   * none of its own. Nothing else a module says or leaves out reaches the default service.
   */
  static Recogniser recogniserFor(boolean network, boolean onDeviceAvailable) {
    return recogniser(!network, !network, onDeviceAvailable);
  }

  Speech(PadSession session) {
    this.session = session;
    unmute(session.context); // a listen the app died in
    // A crash while a listen has streams muted gives them back before the app dies.
    Context context = session.context;
    Thread.UncaughtExceptionHandler next = Thread.getDefaultUncaughtExceptionHandler();
    if (!(next instanceof Unmuting))
      Thread.setDefaultUncaughtExceptionHandler(new Unmuting(context, next));
  }
  /** Unmutes what this app muted, then hands the crash on. */
  static final class Unmuting implements Thread.UncaughtExceptionHandler {
    final Context context;
    final Thread.UncaughtExceptionHandler next;
    Unmuting(Context context, Thread.UncaughtExceptionHandler next) {
      this.context = context;
      this.next = next;
    }
    @Override
    public void uncaughtException(Thread thread, Throwable problem) {
      try {
        unmute(context);
      } catch (RuntimeException ignored) {
        // The crash is reported either way.
      }
      if (next != null)
        next.uncaughtException(thread, problem);
    }
  }
  static boolean available(Context context) {
    return SpeechRecognizer.isRecognitionAvailable(context);
  }
  /**
   * One of the recogniser's callbacks threw: the listen ends as a failure, the module
   * is told once and keeps the words it has as an unsent draft, and the activity log says why.
   */
  void failed(RuntimeException problem) {
    HostLog.e("Jevons", "listen failed", problem);
    try {
      close();
      // The exception's class, not its message: this line reaches the Mac's log, and a
      // callback's message can carry what the owner said.
      String kind = problem.getClass().getSimpleName();
      session.event("client.speech", "listen failed: " + kind, map("error", kind));
      session.emit("on_speech", map("error", FAILED));
    } catch (RuntimeException again) {
      // Telling the module failed too: the recogniser is closed regardless.
    }
  }
  /** What the module is told when the host's own handling of a listen fails. */
  static final String FAILED = "speech recognition failed on this device";

  /** What a recognizer error means to a module: the contract's words where they apply. */
  static String error(int code) {
    switch (code) {
      case SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS:
        return PadSession.DENIED;
      case SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED:
      case SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE:
      case SpeechRecognizer.ERROR_CANNOT_CHECK_SUPPORT:
        return PadSession.UNAVAILABLE;
      case SpeechRecognizer.ERROR_NO_MATCH:
        return "no speech was recognised";
      case SpeechRecognizer.ERROR_SPEECH_TIMEOUT:
        return "no speech was heard";
      case SpeechRecognizer.ERROR_NETWORK:
      case SpeechRecognizer.ERROR_NETWORK_TIMEOUT:
      case SpeechRecognizer.ERROR_SERVER:
      case SpeechRecognizer.ERROR_SERVER_DISCONNECTED:
        return "speech recognition needs a network connection";
      case SpeechRecognizer.ERROR_RECOGNIZER_BUSY:
      case SpeechRecognizer.ERROR_TOO_MANY_REQUESTS:
        return "speech recognition is busy";
      case SpeechRecognizer.ERROR_AUDIO:
        return "the microphone could not be read";
      default:
        return "speech recognition failed";
    }
  }
  /** Whether a continuous listen goes on after this error: the session heard nothing, or was not ready. */
  static boolean passing(int code) {
    switch (code) {
      case SpeechRecognizer.ERROR_NO_MATCH:
      case SpeechRecognizer.ERROR_SPEECH_TIMEOUT:
      case SpeechRecognizer.ERROR_RECOGNIZER_BUSY:
      case SpeechRecognizer.ERROR_CLIENT:
        return true;
      default:
        return false;
    }
  }
  /** "en_AU" or "en-AU" as the BCP 47 tag the recognizer expects. */
  static String languageTag(String locale) {
    return locale == null ? "" : locale.trim().replace('_', '-');
  }
  /** What a later session heard, after what the earlier ones did. */
  static String joined(String before, String after) {
    if (before.isEmpty())
      return after;
    return after.isEmpty() ? before : before + " " + after;
  }

  void listen(Map<String, Object> options) {
    if (!available(session.context)) {
      session.emit("on_speech", map("error", PadSession.UNAVAILABLE));
      return;
    }
    // A listen stays on the device unless the module says, in so many words, that the owner
    // chose the network recogniser (network = true). There is no other way to the default
    // service: leaving out require_on_device does not open it.
    boolean network = yes(options.get("network"));
    boolean required = !network;
    boolean onDevice = required;
    if (required && !SpeechRecognizer.isOnDeviceRecognitionAvailable(session.context)) {
      session.emit("on_speech", map("error", NOT_ON_DEVICE));
      return;
    }
    String language = languageTag(s(options, "locale"));
    boolean restarts = yes(options.get("continuous"));
    boolean muteMedia = yes(options.get("mute_media"));
    int asked = ++asks;
    session.requests.permissions(new String[] {Manifest.permission.RECORD_AUDIO}, granted -> {
      // The owner stopped, the app left the foreground, or another listen was asked for
      // while the permission prompt was up: this one does not start.
      // A refusal is a fact whatever the app is doing, and whatever has happened to this listen
      // meanwhile (the prompt takes the foreground, and the module puts the listen away when
      // that happens): it is always reported, so that what the owner is told never outlives it.
      if (!granted.contains(Manifest.permission.RECORD_AUDIO)) {
        session.emit("on_speech", map("error", PadSession.DENIED));
        return;
      }
      if (asked != asks || !session.active || !session.audioAllowed())
        return;
      close();
      asks = asked; // close() counted itself; this listen is still the one asked for
      // Decided now, once: availability may have changed while the prompt was up, and a
      // listen that requires the device's own recogniser never gets another.
      Recogniser choice =
          recogniserFor(network, SpeechRecognizer.isOnDeviceRecognitionAvailable(session.context));
      if (choice == Recogniser.NONE) {
        session.emit("on_speech", map("error", NOT_ON_DEVICE));
        return;
      }
      generation++;
      continuous = restarts;
      heard = "";
      stopping = false;
      retries = 0;
      segments = 0;
      segmented = false;
      engine = choice == Recogniser.ON_DEVICE ? ENGINE_DEVICE : ENGINE_NETWORK;
      recognizer = choice == Recogniser.ON_DEVICE
          ? SpeechRecognizer.createOnDeviceSpeechRecognizer(session.context)
          : SpeechRecognizer.createSpeechRecognizer(session.context);
      int mine = generation;
      recognizer.setRecognitionListener(new GuardedRecognition(this, this::failed,
          () -> generation == mine && session.audioAllowed()));
      intent = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
                   .putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL,
                       RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                   .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true);
      if (onDevice)
        intent.putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true);
      if (!language.isEmpty())
        intent.putExtra(RecognizerIntent.EXTRA_LANGUAGE, language);
      // The owner's own words (names, project terms), for a recogniser that takes hints.
      ArrayList<String> hints = hints(options.get("hints"));
      if (!hints.isEmpty())
        intent.putExtra(RecognizerIntent.EXTRA_BIASING_STRINGS, hints);
      if (continuous) {
        // Each session that ends costs the words spoken while the next one starts. A
        // recogniser that honours these waits longer before it ends one, so a pause for
        // breath is not a join. One that ignores them behaves as before.
        intent.putExtra(RecognizerIntent.EXTRA_SPEECH_INPUT_COMPLETE_SILENCE_LENGTH_MILLIS,
            SESSION_SILENCE_MILLIS);
        intent.putExtra(
            RecognizerIntent.EXTRA_SPEECH_INPUT_POSSIBLY_COMPLETE_SILENCE_LENGTH_MILLIS,
            SESSION_SILENCE_MILLIS);
        // One session for the whole listen, where the recogniser can: it hands over what it
        // hears a segment at a time and goes on listening, so there is no join to lose words
        // in. One that cannot ignores this and ends its sessions as before; either way the
        // next session starts when one ends.
        intent.putExtra(RecognizerIntent.EXTRA_SEGMENTED_SESSION,
            RecognizerIntent.EXTRA_SPEECH_INPUT_COMPLETE_SILENCE_LENGTH_MILLIS);
        mute(muteMedia);
      }
      sessions = 0;
      report(choice, language);
      inSession = true;
      provisional = false;
      recognizer.startListening(intent);
    });
  }
  /**
   * Ends listening; the final result still follows. Every final says whether the recogniser
   * confirmed it (confirmed): it answered the stop with its last words, or with there being
   * none. A final given because the recogniser failed, or did not answer in time, is not
   * confirmed: the last words are not known, and the module does not send such a turn itself.
   */
  void stop() {
    if (recognizer == null) {
      asks++; // a listen still asking for the microphone does not start
      return;
    }
    if (!continuous) {
      stopping = true;
      recognizer.stopListening();
      return;
    }
    if (stopping)
      return;
    stopping = true;
    if (!inSession) {
      // Between two sessions nothing is being recognised and nothing will answer. Every
      // session so far handed its words over, so what was heard is all there is.
      end("", true);
      return;
    }
    recognizer.stopListening();
    int mine = generation;
    session.main.postDelayed(() -> {
      // No answer to the stop in time: whatever the recogniser was still working on is lost.
      if (mine == generation && stopping && recognizer != null)
        end("", false);
    }, STOP_GRACE_MILLIS);
  }
  void close() {
    asks++;
    generation++;
    if (recognizer != null)
      recognizer.destroy();
    recognizer = null;
    session.busyState.listening(false);
    session.loudness.ended();
    inSession = false;
    unmute(session.context);
  }
  /**
   * The listen's one final: everything heard, with the last session's words. confirmed: the
   * recogniser itself said these are its last words.
   */
  private void end(String last, boolean confirmed) {
    String all = joined(heard, last);
    if (continuous)
      session.event("client.speech",
          "listen ended after " + (sessions + 1) + " recogniser sessions, " + segments
              + " segments, " + engine,
          map("sessions", sessions + 1, "segments", segments, "engine", engine, "chars",
              all.length()));
    close();
    session.emit("on_speech",
        map("text", all, "final", true, "confirmed", confirmed, "engine", engine));
  }
  /**
   * Whether an error that answers a stop is the recogniser saying it heard nothing more (no
   * match, or silence), and not a failure: only when the session had given no words it had
   * not yet made final, since those would be lost with it.
   */
  static boolean endsInSilence(int code, boolean provisional) {
    return !provisional
        && (code == SpeechRecognizer.ERROR_NO_MATCH || code == SpeechRecognizer.ERROR_SPEECH_TIMEOUT);
  }
  /** The next session of a continuous listen, on the same recogniser. */
  private void again(long delay) {
    int mine = generation;
    session.main.postDelayed(() -> {
      if (mine == generation && recognizer != null && !stopping) {
        inSession = true;
        provisional = false;
        recognizer.startListening(intent);
      }
    }, delay);
  }

  /** The streams a listen mutes: the media stream only when the owner chose that. */
  static int[] streams(boolean media) {
    if (!media)
      return TONE_STREAMS;
    int[] all = Arrays.copyOf(TONE_STREAMS, TONE_STREAMS.length + 1);
    all[TONE_STREAMS.length] = MEDIA_STREAM;
    return all;
  }
  /** Mutes the streams the recogniser's tones play on, noting which were not already muted. */
  private void mute(boolean media) {
    AudioManager audio = session.context.getSystemService(AudioManager.class);
    SharedPreferences notes = session.context.getSharedPreferences(MUTED_PREFS, Context.MODE_PRIVATE);
    Set<String> muted = new HashSet<>(notes.getStringSet(MUTED_KEY, Collections.emptySet()));
    for (int stream : streams(media)) {
      try {
        if (audio.isStreamMute(stream))
          continue;
        // Noted before it is muted: an app that dies between the two unmutes a stream that
        // was never muted, which does nothing.
        muted.add(Integer.toString(stream));
        notes.edit().putStringSet(MUTED_KEY, muted).commit();
        audio.adjustStreamVolume(stream, AudioManager.ADJUST_MUTE, 0);
      } catch (RuntimeException refused) {
        // Do Not Disturb forbids changing some streams; that stream keeps its tone.
      }
    }
  }
  /**
   * Gives back every stream this app muted, in this run or one that died. A stream whose
   * unmute is refused stays on the record, to be tried again at the next close or launch.
   */
  static void unmute(Context context) {
    SharedPreferences notes = context.getSharedPreferences(MUTED_PREFS, Context.MODE_PRIVATE);
    Set<String> muted = notes.getStringSet(MUTED_KEY, Collections.emptySet());
    if (muted.isEmpty())
      return;
    AudioManager audio = context.getSystemService(AudioManager.class);
    Set<String> still = new HashSet<>();
    for (String stream : muted) {
      try {
        audio.adjustStreamVolume(Integer.parseInt(stream), AudioManager.ADJUST_UNMUTE, 0);
      } catch (RuntimeException refused) {
        still.add(stream);
      }
    }
    if (still.isEmpty())
      notes.edit().remove(MUTED_KEY).commit();
    else
      notes.edit().putStringSet(MUTED_KEY, still).commit();
  }

  private static String best(Bundle results) {
    ArrayList<String> texts =
        results == null ? null : results.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
    return texts == null || texts.isEmpty() ? "" : texts.get(0);
  }

  @Override
  public void onPartialResults(Bundle partial) {
    String text = best(partial);
    if (text.isEmpty())
      return;
    retries = 0;
    provisional = true;
    session.emit("on_speech", map("text", joined(heard, text), "final", false, "engine", engine));
  }
  /** Segmented mode: the words of one stretch of speech, final; the session goes on. */
  @Override
  public void onSegmentResults(Bundle results) {
    String text = best(results);
    segmented = true;
    provisional = false; // what the session had heard is final now
    retries = 0;
    if (text.isEmpty())
      return;
    segments++;
    heard = joined(heard, text);
    session.emit("on_speech", map("text", heard, "final", false, "engine", engine));
  }
  /** Segmented mode: the session is over (a long silence, or the stop that was asked for). */
  @Override
  public void onEndOfSegmentedSession() {
    sessionEnded("");
  }
  @Override
  public void onResults(Bundle results) {
    // A session that handed its words over in segments has nothing new in its closing result.
    sessionEnded(segmented ? "" : best(results));
  }
  private void sessionEnded(String text) {
    segmented = false;
    inSession = false;
    if (!continuous || stopping) {
      // The recogniser's own closing result: these are its last words.
      end(text, true);
      return;
    }
    retries = 0;
    sessions++;
    heard = joined(heard, text);
    if (!text.isEmpty())
      session.emit("on_speech", map("text", heard, "final", false, "engine", engine));
    again(0);
  }
  @Override
  public void onError(int code) {
    inSession = false;
    if (stopping && endsInSilence(code, provisional)) {
      // The recogniser answered the stop: it had nothing more to give.
      end("", true);
    } else if (continuous && stopping) {
      // It failed instead of answering: its last words are not known.
      end("", false);
    } else if (continuous && passing(code) && retries < MAX_RETRIES) {
      // Silence is not a failure, and a recogniser not yet ready is tried again; a listen
      // that hears nothing for long is ended by the module, not here.
      if (code != SpeechRecognizer.ERROR_NO_MATCH && code != SpeechRecognizer.ERROR_SPEECH_TIMEOUT)
        retries++;
      again(RETRY_MILLIS);
    } else {
      close();
      session.emit("on_speech", map("error", error(code)));
    }
  }
  @Override
  public void onReadyForSpeech(Bundle params) {
    if (recognizer == null)
      return;
    session.busyState.listening(true);
    // The recogniser has the microphone open: only now is the owner being listened to.
    session.emit("on_speech", map("started", true));
  }
  @Override
  public void onBeginningOfSpeech() {}
  @Override
  public void onRmsChanged(float rms) {
    if (recognizer != null && !stopping)
      session.loudness.heard(Loudness.fromRecogniser(rms), android.os.SystemClock.uptimeMillis());
  }
  @Override
  public void onBufferReceived(byte[] buffer) {}
  @Override
  public void onEndOfSpeech() {}
  @Override
  public void onEvent(int type, Bundle params) {}
}
