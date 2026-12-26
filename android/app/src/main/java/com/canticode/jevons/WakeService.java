// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.app.KeyguardManager;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.os.SystemClock;
import java.io.File;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.function.Supplier;

/**
 * host.phrases(spec): the phrases a module registered are listened for all the time, the app in
 * front or not and the screen on or off, under a microphone foreground service with the
 * system's notification and microphone indicator ({@link WakeEars} does the listening, on the
 * device). A phrase heard reaches the module as app.on_phrase({id, said, rest, text,
 * background}).
 *
 * <p>While the app is not in front only the phrases marked anywhere are heard, whatever the
 * module's list says. One of those opens the app, and the module hears of it once it is in
 * front. What is said that carries no registered phrase is dropped where it was written down:
 * it is not kept, logged or handed to anyone.
 *
 * <p>A near-miss (the module's own list, {@code near}) is not a wake and does not open the app.
 * The module is told ({@code app.on_phrase} with {@code near}, no words), screen on or off, and
 * may ask while it is being told for the start of that stretch, once. The host sends it nowhere
 * until asked, and lets it go when not asked ({@link NearMiss}).
 *
 * <p>A phrase marked busy is heard while the app's own listen or voice has the microphone too, as
 * soon as the recogniser's partial words carry it; one marked stay reaches the module where the
 * app is, and never opens it.
 *
 * <p>The host gives the phrases no meaning and words no notice of its own. The spec is the
 * module's: {phrases = {{id, say = {...}, like?, confirm?, near?, more?, within?, anywhere?, busy?, stay?, sound?}},
 * language?, alone?, account?,
 * notice = {channel, title, text, shared?}, prompt = {channel, title, text}, paused = {title,
 * text}}; alone: nothing is heard while another app records, which host.phrases() reports as
 * other_recording, app.on_phrase({other_recording}) tells of as it changes, and the notice says
 * in its shared words. account: while it is set, the module is told of every stretch once it is
 * over, words and all (app.on_phrase({stretch}): {@link StretchNote}'s account with match, matched,
 * said, near), a phrase heard in it or not; nothing is kept here and no word is logged. paused is
 * said when the system stopped the listening, so it travels with the service's start and is there
 * before any module has run. host.phrases(nil) stops listening.
 */
public final class WakeService extends Service {
  static final String TAG = "WakeService";
  static final String CHANNEL = "jevons-listening", PROMPT_CHANNEL = "jevons-heard";
  static final int NOTICE = 7401, PROMPT = 7402, PAUSED = 7403;
  static final String EXTRA_WAKE = "com.canticode.jevons.wake";
  /** The paused notice was tapped: bring the app forward and start listening again. */
  static final String EXTRA_RESUME = "com.canticode.jevons.resume_listening";
  /** The module's words carried by the start intent, for a process that has no module yet. */
  private static final String EXTRA_PAUSED_TITLE = "paused_title", EXTRA_PAUSED_TEXT = "paused_text";
  /** How long a phrase heard behind the app waits for the app to come to the front. */
  static final long PENDING_MS = 45_000;
  /** How long the app has to come to the front by itself before the owner is asked to tap. */
  static final long PROMPT_AFTER_MS = 2500;
  /** How long after the app's own audio ends the ears open again. */
  static final long AFTER_BUSY_MS = 400;
  /** How long the ears stay off for a listen that was asked for and has not yet begun. */
  static final long STEP_ASIDE_MS = 3000;

  /** What the session does with what the ears heard. */
  interface Listener {
    /** A registered phrase; false when no module could take it now. */
    boolean phrase(Map<String, Object> ev);
    /**
     * A registered phrase marked stay, wherever the app is (behind, the screen off); false when
     * no module is there to take it. The app is never brought forward for one.
     */
    boolean stay(Map<String, Object> ev);
    /** The ears cannot hear (why), or can again (""). */
    void trouble(String why);
    /** Another app began (true) or stopped (false) recording. */
    void otherRecording(boolean on);
    /**
     * A near-miss, not a wake. False when no module can hear it now: the stretch is then
     * dropped, and the app is not opened.
     */
    boolean near(Map<String, Object> ev);
    /** The account of one stretch, for a module that asked for them (account). It holds words. */
    void stretch(Map<String, Object> account);
  }

  static final class Config {
    List<PhraseMatch.Phrase> phrases = new ArrayList<>();
    String language = "", title = "", text = "", promptTitle = "", promptText = "";
    String channel = "", promptChannel = "", pausedTitle = "", pausedText = "", shared = "";
    boolean alone, account;
  }

  private static final Handler main = new Handler(Looper.getMainLooper());
  private static Config config;
  private static Listener listener;
  private static boolean inFront, busy;
  /**
   * Whether what the app records or plays is its own, in this process (hosted recognition, its
   * voice): the ears may then keep their microphone beside it for a busy phrase. The platform's
   * recogniser records in another process, which the system silences while ours records.
   */
  private static boolean shareable = true;
  private static Map<String, Object> pending;
  private static long pendingAt, since;
  private static String trouble = "";
  private static boolean elsewhere;
  private static WakeService running;
  private static final NearMiss nearMisses = new NearMiss();
  /** A cold start may reserve a service until the first host.phrases decision. */
  private static boolean preparing;
  private static boolean awaitingWindow;

  // BOOT_COMPLETED cannot start a microphone service. A package replacement
  // is no grant of while-in-use access either. One silent notice survives
  // process eviction, and the module's normal stop/start clears it.
  static void recover(Context app, Supplier<List<Map<String, Object>>> choice) {
    awaitingWindow = true;
    if (!mayPrepare(choice))
      return;
    channels(app, null);
    paused(app, new Intent().putExtra(EXTRA_PAUSED_TITLE, "Hey Jevons is off")
        .putExtra(EXTRA_PAUSED_TEXT, "Tap to resume listening."));
  }

  /** Android has accepted a start but has not delivered onStartCommand yet. */
  private static boolean starting;
  private static final Runnable unhold = () -> {
    if (running != null && running.ears != null && !busy)
      running.ears.hold(false, true);
  };

  private WakeEars ears;
  private boolean needsRestartWords;

  // MARK: What the session asks

  /** host.phrases(spec): starts, changes or (nil, or no phrases) stops the listening. */
  static Map<String, Object> apply(Context context, Object spec) {
    Context app = context.getApplicationContext();
    Config wanted;
    try {
      wanted = spec instanceof Map ? parse(obj(spec)) : null;
    } catch (IllegalArgumentException badPattern) {
      return map("error", str(badPattern.getMessage()));
    }
    preparing = false;
    if (wanted == null || wanted.phrases.isEmpty()) {
      config = null;
      pending = null;
      nearMisses.drop();
      trouble = "";
      app.getSystemService(NotificationManager.class).cancel(PAUSED);
      app.getSystemService(NotificationManager.class).cancel(PROMPT);
      if (running != null && running.ears != null) {
        running.ears.stop();
        running.ears = null;
      }
      running = null;
      // Android still requires a queued foreground start to be promoted.
      // Its callback sees no config and stops before opening the microphone.
      if (!starting)
        app.stopService(new Intent(app, WakeService.class));
      return state();
    }
    if (app.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED)
      return map("error", PadSession.DENIED);
    if (!WakeEars.available(app))
      return map("error", PadSession.UNAVAILABLE);
    config = wanted;
    if (BuildConfig.LAB) {
      int confirm = 0;
      for (PhraseMatch.Phrase p : wanted.phrases)
        if (!p.confirm.isEmpty())
          confirm++;
      HostLog.i(TAG, "lab phrases applied: " + wanted.phrases.size() + " phrases, " + confirm + " with confirm");
    }
    if (running != null) {
      running.ensureEars();
      running.refresh();
      return state();
    }
    Map<String, Object> started = start(app);
    if (started.containsKey("error"))
      return started;
    return state();
  }

  /** A missing row is the module's default on. A failed read is not a missing row. */
  static boolean mayPrepare(Supplier<List<Map<String, Object>>> choice) {
    try {
      List<Map<String, Object>> rows = choice.get();
      return rows != null && (rows.isEmpty()
          || (rows.get(0).get("listening") instanceof Number n && n.doubleValue() == 1));
    } catch (RuntimeException unread) {
      HostLog.w(TAG, "waiting for the module to read the listening choice: " + unread);
      return false;
    }
  }

  /** Reserve foreground eligibility only. Audio always requires the module's phrases. */
  static void prepare(Context context, Supplier<List<Map<String, Object>>> choice) {
    if (config != null || running != null)
      return;
    preparing = mayPrepare(choice);
    retry(context);
  }

  /** Focus and resume can retry a refusal, never override host.phrases(nil). */
  static void retry(Context context) {
    if (running != null || (!preparing && config == null))
      return;
    Context app = context.getApplicationContext();
    if (app.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
        && WakeEars.available(app))
      start(app);
  }

  private static Intent startIntent(Context app) {
    return new Intent(app, WakeService.class)
        .putExtra(EXTRA_PAUSED_TITLE, config == null ? "" : config.pausedTitle)
        .putExtra(EXTRA_PAUSED_TEXT, config == null ? "" : config.pausedText);
  }

  /** Starts the microphone service, or records that it must wait until the app is eligible. */
  private static Map<String, Object> start(Context app) {
    if (awaitingWindow) {
      trouble = "listening is not running";
      if (config != null) {
        channels(app, config);
        paused(app, null);
      }
      return map("error", trouble);
    }
    if (starting)
      return map();
    try {
      if (BuildConfig.LAB && new File(app.getFilesDir(), "lab-refuse-listening").exists())
        throw new IllegalStateException("lab: refused microphone service");
      app.startForegroundService(startIntent(app));
      starting = true;
      if (BuildConfig.LAB)
        HostLog.i(TAG, "lab microphone service requested");
      return map();
    } catch (RuntimeException refused) {
      // Android starts a microphone service only while the app is eligible.
      HostLog.w(TAG, "could not start listening: " + refused);
      trouble = "listening is not running";
      // apply() can be on the Luau stack. Return the failure without re-entering it.
      if (config != null) {
        channels(app, config);
        paused(app, null);
      }
      return map("error", trouble);
    }
  }

  static Config parse(Map<String, Object> spec) {
    Config c = new Config();
    c.phrases = PhraseMatch.parse(spec.get("phrases"));
    c.language = str(spec.get("language")).replace('_', '-');
    c.alone = yes(spec.get("alone"));
    c.account = yes(spec.get("account"));
    Map<String, Object> notice = obj(spec.get("notice")), prompt = obj(spec.get("prompt"));
    Map<String, Object> paused = obj(spec.get("paused"));
    c.channel = s(notice, "channel");
    c.title = s(notice, "title");
    c.text = s(notice, "text");
    c.shared = s(notice, "shared");
    c.promptChannel = s(prompt, "channel");
    c.promptTitle = s(prompt, "title");
    c.promptText = s(prompt, "text");
    c.pausedTitle = s(paused, "title");
    c.pausedText = s(paused, "text");
    return c;
  }

  /**
   * host.phrases(): {on, in_front, patterns, busy, other_recording?, trouble?, since?, stretches,
   * recogniser_ms, sound_ms?}. sound_ms: how long ago sound last reached the ears. patterns: a phrase may give its words as patterns (like). busy: a phrase may
   * be marked busy and stay (PhraseMatch).
   */
  static Map<String, Object> state() {
    // startForegroundService returns before the service is running. Until that start is
    // refused, a wanted listen is reported as on, so the module does not treat the gap as a stop.
    boolean on = config != null && (running != null || (starting && trouble.isEmpty()));
    Map<String, Object> m = map("on", on, "in_front", inFront, "patterns", true, "busy", true);
    if (!on && config != null && trouble.isEmpty())
      m.put("trouble", "listening is not running");
    else if (!trouble.isEmpty())
      m.put("trouble", trouble);
    if (elsewhere)
      m.put("other_recording", true);
    if (running != null && running.ears != null) {
      m.put("since", since / 1000.0);
      if (running.ears.heardAt > 0)
        m.put("sound_ms", (double) (SystemClock.elapsedRealtime() - running.ears.heardAt));
      m.put("stretches", (double) running.ears.stretches);
      m.put("recogniser_ms", (double) running.ears.recogniserMs);
    }
    return m;
  }

  /** Whether another app has a microphone open, listening for phrases or not. */
  static int recordingSession() {
    return running == null || running.ears == null ? -1 : running.ears.own;
  }

  static boolean otherRecording(Context context) {
    return WakeEars.othersRecording(context, recordingSession());
  }

  /** What a module registered, or null while nothing is listened for (a take is heard against it). */
  static Config registered() {
    return config;
  }

  /** The app came to the front with a module to hear phrases (on), or left it. */
  static void front(Listener who, boolean on) {
    if (on) {
      awaitingWindow = false;
      listener = who;
    } else if (listener != who)
      return; // an older session leaving does not speak for the one in front
    inFront = on;
    if (running != null)
      running.refresh();
    if (on)
      main.post(WakeService::deliverPending);
  }

  /** The session ended: nothing of it is called again. */
  static void forget(Listener who) {
    if (listener == who) {
      listener = null;
      inFront = false;
      if (running != null)
        running.refresh();
    }
  }

  /** A module is ready to hear what was heard before it was. */
  static void ready() {
    main.post(WakeService::deliverPending);
  }

  /**
   * The app's own listen or voice has the audio (on), or has finished. ownAudio: all of it is
   * recorded in this process, so the ears may keep listening beside it for a busy phrase.
   */
  static void busy(boolean on, boolean ownAudio) {
    if (Looper.myLooper() != main.getLooper()) {
      main.post(() -> busy(on, ownAudio));
      return;
    }
    busy = on;
    shareable = ownAudio;
    if (on)
      nearMisses.drop();
    main.removeCallbacks(unhold);
    if (running == null || running.ears == null)
      return;
    if (on)
      running.ears.hold(true, shareable);
    else
      main.postDelayed(unhold, AFTER_BUSY_MS);
  }

  /**
   * A listen of the app's own is about to open the microphone: the ears let go now, and take it
   * back by themselves if that listen never starts. ownAudio: the listen records in this process
   * (hosted recognition), so the ears may keep listening beside it for a busy phrase.
   */
  static void stepAside(boolean ownAudio) {
    nearMisses.drop();
    if (running == null || running.ears == null)
      return;
    running.ears.hold(true, ownAudio);
    main.removeCallbacks(unhold);
    main.postDelayed(unhold, STEP_ASIDE_MS);
  }

  // onResume runs before the queued phrase reaches the module and starts dictation.
  static boolean phrasePending() {
    return pending != null && SystemClock.elapsedRealtime() - pendingAt <= PENDING_MS;
  }

  private static void deliverPending() {
    if (pending == null)
      return;
    if (SystemClock.elapsedRealtime() - pendingAt > PENDING_MS) {
      pending = null;
      clearPrompt();
      return;
    }
    if (!inFront || listener == null)
      return;
    Map<String, Object> ev = pending;
    if (listener.phrase(ev)) {
      pending = null;
      clearPrompt();
    }
  }

  private static void clearPrompt() {
    if (running != null)
      running.getSystemService(NotificationManager.class).cancel(PROMPT);
  }

  // MARK: The service

  @Override
  public IBinder onBind(Intent intent) {
    return null;
  }

  @Override
  public int onStartCommand(Intent intent, int flags, int startId) {
    starting = false;
    Config c = config;
    channels(this, c);
    boolean cancelled = c == null && !preparing;
    try {
      // Even a stop overtaking the request must meet Android's foreground deadline.
      startForeground(NOTICE, notice(c), ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
      // Simulate a delayed denial only after Android has processed the call.
      // Skipping it causes a separate foreground-start timeout in the lab.
      if (BuildConfig.LAB && new File(getFilesDir(), "lab-refuse-foreground").exists())
        throw new IllegalStateException("lab: refused foreground promotion");
    } catch (RuntimeException refused) {
      HostLog.w(TAG, "not allowed the microphone now: " + refused);
      if (!cancelled) {
        trouble = "listening is not running";
        if (listener != null)
          listener.trouble(trouble);
        paused(this, intent);
      }
      cancelled = true;
    }
    if (cancelled) {
      // A fresh process has no module to hear phrases until the activity opens.
      if (c == null && (flags & START_FLAG_REDELIVERY) != 0)
        paused(this, intent);
      stopForeground(STOP_FOREGROUND_REMOVE);
      stopSelf(startId);
      return START_NOT_STICKY;
    }
    running = this;
    needsRestartWords = intent == null || str(intent.getStringExtra(EXTRA_PAUSED_TITLE)).isEmpty();
    if (c == null) {
      // Eligible now, but the module has not yet said what to listen for. Keep the service
      // so a slow load cannot miss this moment; ears start when the phrases arrive.
      HostLog.i(TAG, "microphone service ready, waiting for the phrases");
      return START_REDELIVER_INTENT;
    }
    ensureEars();
    refresh();
    // Brought back with the same intent, so a replaced process still has the module's words.
    return START_REDELIVER_INTENT;
  }

  /** Opens the microphone once the module has named the phrases. */
  private void ensureEars() {
    if (config == null || ears != null)
      return;
    if (needsRestartWords) {
      // The early intent had no module words. Deliver them for a process restart.
      try {
        startService(startIntent(this));
      } catch (RuntimeException refused) {
        HostLog.w(TAG, "could not update the restart notice: " + refused);
      }
    }
    channels(this, config);
    since = System.currentTimeMillis();
    ears = new WakeEars(this, new WakeEars.Words() {
      @Override
      public void heard(String readings, boolean busy, boolean partial) {
        WakeService.this.heard(readings, busy, partial);
      }
      @Override
      public boolean continuing(String readings) {
        Config c = config;
        if (c == null) return false;
        PhraseMatch.Hit hit = PhraseMatch.first(c.phrases, readings, inFront && listener != null);
        return hit != null && !hit.rest.isBlank();
      }
      @Override
      public boolean carries(String readings, boolean first) {
        Config c = config;
        boolean front = inFront && listener != null;
        return c != null && (PhraseMatch.first(c.phrases, readings, front) != null
            || (first && PhraseMatch.near(c.phrases, readings, front) != null));
      }
      @Override
      public void noted(Map<String, Object> account) {
        account.putAll(verdict);
        verdict = NOT_LOOKED_AT;
        Config c = config;
        if (c != null && c.account && listener != null)
          listener.stretch(account);
      }
    }, WakeService::troubled, this::crowded);
    ears.hold(busy, shareable);
    ears.start();
    getSystemService(NotificationManager.class).cancel(PAUSED);
    if (!trouble.isEmpty()) {
      trouble = "";
      main.post(() -> {
        if (listener != null && running == this && trouble.isEmpty())
          listener.trouble("");
      });
    }
  }

  @Override
  public void onDestroy() {
    nearMisses.drop();
    if (ears != null)
      ears.stop();
    ears = null;
    boolean wanted = running == this && config != null;
    if (running == this)
      running = null;
    elsewhere = false;
    // Stopped by the system, not by the module: no screen may go on inviting the phrase.
    if (wanted)
      troubled("listening is not running");
    super.onDestroy();
  }

  /** The config or the app's place changed: the recogniser leans to what is heard now. */
  private void refresh() {
    Config c = config;
    if (c == null || ears == null)
      return;
    boolean front = inFront && listener != null;
    ears.note(c.account);
    ears.expect(PhraseMatch.forms(c.phrases, front, 100), c.language, c.alone,
        !PhraseMatch.busy(c.phrases).isEmpty(), !front && PhraseMatch.sounded(c.phrases));
    getSystemService(NotificationManager.class).notify(NOTICE, notice(c));
  }

  private static void troubled(String why) {
    trouble = why;
    if (!why.isEmpty())
      HostLog.w(TAG, "cannot hear: " + why);
    if (listener != null)
      listener.trouble(why);
  }

  /** Another app began or stopped recording: the notice and the module say so. */
  private void crowded(boolean on) {
    elsewhere = on;
    if (config != null && running == this)
      getSystemService(NotificationManager.class).notify(NOTICE, notice(config));
    if (listener != null)
      listener.otherRecording(on);
  }

  /** What became of the words last looked at, for the stretch's account (match: matched, near, none or ""). */
  private Map<String, Object> verdict = NOT_LOOKED_AT;
  private static final Map<String, Object> NOT_LOOKED_AT = Map.of("match", "", "matched", "", "said", "", "near", "");

  private static Map<String, Object> verdict(String match, PhraseMatch.Hit hit, String near) {
    return map("match", match, "matched", hit == null ? "" : hit.id, "said", hit == null ? "" : hit.said, "near", near);
  }

  /**
   * What one stretch of speech was written down as, one reading a line. busy: the app listened or
   * spoke during it, so only the phrases marked busy are heard in it. partial: the recogniser's
   * words so far: only a busy phrase is taken from them, at once, and the rest of the stretch is
   * given up so that it is not heard twice.
   */
  private void heard(String readings, boolean busy, boolean partial) {
    Config c = config;
    if (c == null)
      return;
    boolean front = inFront && listener != null;
    List<PhraseMatch.Phrase> phrases = busy || partial ? PhraseMatch.busy(c.phrases) : c.phrases;
    // A lab build only: what a test said, so its phrases can be checked. Never the owner's words.
    if (BuildConfig.LAB && !partial)
      HostLog.d(TAG, "lab readings" + (busy ? " (busy)" : "") + ": " + readings.replace('\n', '|'));
    if (phrases.isEmpty())
      return;
    PhraseMatch.Hit hit = PhraseMatch.first(phrases, readings, front);
    if (hit != null || !partial)
      verdict = verdict(hit != null ? "matched" : "none", hit, "");
    if (hit != null && partial) {
      if (BuildConfig.LAB)
        HostLog.d(TAG, "lab partial hit: " + hit.id + ": " + readings.replace('\n', '|'));
      if (ears != null)
        ears.cut();
      // A partial hit has no sound of its own stretch yet (WakeEars.sound is the last whole one):
      // no pitch, and the module does not judge whose voice it was.
      deliver(hit, readings, null);
    } else if (hit != null)
      checked(hit, readings, ears == null ? null : ears.sound());
    else if (!busy && !partial)
      near(c, readings, front);
  }

  /** The near-miss the module is being told of, once, for hearing again; or null. */
  static NearMiss.Miss takeNear() {
    return nearMisses.take();
  }

  /** The second hearing of a near-miss has been answered, whatever it said. */
  static void reheard(NearMiss.Miss miss) {
    nearMisses.done(miss);
  }

  /**
   * The words a second hearing wrote. True when they are the phrase that was nearly heard: it is
   * then delivered like one heard on the device, carrying the device's own words for the whole
   * stretch (the second hearing is only of its start, and only says which phrase it was). Words
   * for no near-miss being heard again, or that are not its phrase, do nothing.
   */
  static boolean confirm(NearMiss.Miss source, String text) {
    WakeService service = running;
    Config c = config;
    NearMiss.Miss miss = nearMisses.confirm(source, SystemClock.elapsedRealtime());
    if (service == null || c == null || miss == null || text == null)
      return false;
    if (!PhraseMatch.says(c.phrases, miss.hit.id, text, inFront && listener != null)) {
      if (BuildConfig.LAB)
        HostLog.d(TAG, "lab rehear not the phrase");
      return false;
    }
    if (BuildConfig.LAB)
      HostLog.d(TAG, "lab rehear confirmed");
    service.checked(miss.hit, miss.readings, miss.sound);
    return true;
  }

  /** A near-miss: the module is told, and the app stays where it is. */
  private void near(Config c, String readings, boolean front) {
    PhraseMatch.Hit found = PhraseMatch.near(c.phrases, readings, front);
    if (found == null)
      return;
    byte[] clip = ears == null ? null : ears.takeClip();
    NearMiss.Miss miss = clip == null || listener == null ? null
        : new NearMiss.Miss(found, readings, clip, Takes.listens() ? ears.sound() : null);
    boolean took = false;
    if (miss != null && nearMisses.offer(miss, SystemClock.elapsedRealtime())) {
      try {
        took = listener.near(map("near", true, "id", found.id));
      } finally {
        nearMisses.told(miss);
      }
    }
    String dropped = clip == null ? "no sound of it was kept" : listener == null ? "no module was there to ask"
        : miss != null && nearMisses.beingHeard() ? "another near miss was still being checked" : "the module could not take it";
    verdict = verdict("near", found, took ? "asked" : dropped);
    // Nothing to hear, no module to ask, or one already being heard. A lab build says so.
    if (!took && BuildConfig.LAB)
      HostLog.d(TAG, "lab rehear dropped");
  }

  /** A phrase heard, through the module's own check of the sound when it has one (Takes). */
  private void checked(PhraseMatch.Hit hit, String readings, byte[] sound) {
    // A module may have asked for the stretch's sound, to keep it or to check the phrase against
    // it. Until one does, nothing of the sound is held.
    // How high the voice was (VoicePitch): the module turns away a phrase another voice said.
    double[] pitch = sound != null && sound.length > 0 ? VoicePitch.of(sound) : null;
    if (Takes.listens())
      Takes.stretch(this, hit.id, sound, () -> deliver(hit, readings, pitch));
    else
      deliver(hit, readings, pitch);
  }

  /** A registered phrase was heard: the module is told, or the app is brought to the front. */
  private void deliver(PhraseMatch.Hit hit, String readings, double[] pitch) {
    if (config == null || running != this)
      return;
    // A phrase was heard: a second hearing still on its way is of older words.
    nearMisses.drop();
    boolean front = inFront && listener != null;
    int end = readings.indexOf('\n');
    Map<String, Object> ev = map("id", hit.id, "said", hit.said, "rest", hit.rest, "text",
        (end < 0 ? readings : readings.substring(0, end)).trim(), "background", !front, "t",
        SystemClock.elapsedRealtime() / 1000.0);
    if (pitch != null && pitch[0] > 0) {
      ev.put("hz", Math.round(pitch[0] * 10) / 10.0);
      ev.put("voiced", Math.round(pitch[1] * 100) / 100.0);
    }
    HostLog.i(TAG, "heard a registered phrase: " + hit.id + (front ? "" : " (behind)")
        + (pitch != null && pitch[0] > 0 ? " hz=" + Math.round(pitch[0]) : ""));
    PhraseMatch.Phrase phrase = PhraseMatch.named(config.phrases, hit.id);
    if (phrase != null && phrase.stay) {
      // Done where the app is: nothing is brought forward, and nothing waits for the front.
      if (listener == null || !listener.stay(ev))
        HostLog.w(TAG, "no module to take " + hit.id + ": dropped");
      return;
    }
    // A lab measurement with the screen off: the phrase is logged and nothing is brought forward.
    if (BuildConfig.LAB && new File(getFilesDir(), "lab-wake-quiet").exists())
      return;
    if (front && listener.phrase(ev))
      return;
    pending = ev;
    pendingAt = SystemClock.elapsedRealtime();
    open();
  }

  /** Brings the app to the front, the screen on; asks for a tap when the system will not. */
  @SuppressWarnings("deprecation")
  private void open() {
    PowerManager power = getSystemService(PowerManager.class);
    if (!power.isInteractive()) {
      PowerManager.WakeLock screen = power.newWakeLock(
          PowerManager.SCREEN_BRIGHT_WAKE_LOCK | PowerManager.ACQUIRE_CAUSES_WAKEUP, "jevons:heard");
      screen.acquire(5000);
    }
    try {
      startActivity(launch());
    } catch (RuntimeException refused) {
      HostLog.w(TAG, "could not open the app: " + refused);
    }
    long mine = pendingAt;
    main.postDelayed(() -> {
      if (pending != null && pendingAt == mine && running == this)
        prompt();
    }, PROMPT_AFTER_MS);
    main.postDelayed(() -> {
      if (pending != null && pendingAt == mine) {
        pending = null;
        clearPrompt();
      }
    }, PENDING_MS);
  }

  private Intent launch() {
    return launch(this);
  }

  private static Intent launch(Context app) {
    return new Intent(app, MainActivity.class)
        .setAction(Intent.ACTION_MAIN)
        .addCategory(Intent.CATEGORY_LAUNCHER)
        .putExtra(EXTRA_WAKE, true)
        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_REORDER_TO_FRONT);
  }

  private PendingIntent tap() {
    return PendingIntent.getActivity(this, 0, launch(),
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
  }

  /** Open the activity directly. A service trampoline could leave a cold process without a module. */
  private static PendingIntent resumeTap(Context app) {
    return PendingIntent.getActivity(app, 1, launch(app).putExtra(EXTRA_RESUME, true),
        PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
  }

  /** The two channels, named as the module names them; a name not known is left as it is. */
  private static void channels(Context app, Config c) {
    channel(app, CHANNEL, c == null ? "" : c.channel, NotificationManager.IMPORTANCE_LOW);
    channel(app, PROMPT_CHANNEL, c == null ? "" : c.promptChannel, NotificationManager.IMPORTANCE_HIGH);
  }

  private static void channel(Context app, String id, String name, int importance) {
    NotificationManager manager = app.getSystemService(NotificationManager.class);
    if (name.isEmpty() && manager.getNotificationChannel(id) != null)
      return;
    NotificationChannel made =
        new NotificationChannel(id, name.isEmpty() ? BuildConfig.APP_NAME : name, importance);
    made.setShowBadge(false);
    manager.createNotificationChannel(made);
  }

  private Notification notice(Config c) {
    Notification.Builder b = new Notification.Builder(this, CHANNEL)
                                 .setSmallIcon(android.R.drawable.ic_btn_speak_now)
                                 .setOngoing(true)
                                 .setOnlyAlertOnce(true)
                                 .setCategory(Notification.CATEGORY_SERVICE)
                                 .setContentIntent(tap());
    String title = c == null || c.title.isEmpty() ? BuildConfig.APP_NAME : c.title;
    b.setContentTitle(title);
    String text = c == null ? "" : noticeText(c, trouble, elsewhere);
    if (!text.isEmpty())
      b.setContentText(text);
    return b.build();
  }

  /** The ongoing notice's line: why nothing is heard, else what is listened for. */
  static String noticeText(Config c, String trouble, boolean elsewhere) {
    if (c.text.isEmpty())
      return "";
    if (!trouble.isEmpty())
      return trouble;
    return elsewhere && !c.shared.isEmpty() ? c.shared : c.text;
  }

  /** The app did not come to the front by itself: a tap on this brings it. */
  private void prompt() {
    Config c = config;
    Notification.Builder b = new Notification.Builder(this, PROMPT_CHANNEL)
                                 .setSmallIcon(android.R.drawable.ic_btn_speak_now)
                                 .setAutoCancel(true)
                                 .setCategory(Notification.CATEGORY_CALL)
                                 .setContentTitle(c == null || c.promptTitle.isEmpty() ? BuildConfig.APP_NAME : c.promptTitle)
                                 .setContentIntent(tap())
                                 .setTimeoutAfter(PENDING_MS);
    if (c != null && !c.promptText.isEmpty())
      b.setContentText(c.promptText);
    KeyguardManager keyguard = getSystemService(KeyguardManager.class);
    if (keyguard != null && keyguard.isKeyguardLocked())
      b.setVisibility(Notification.VISIBILITY_PUBLIC);
    getSystemService(NotificationManager.class).notify(PROMPT, b.build());
  }

  /** Listening ended without the owner ending it: said, in the module's words, where they will see it. */
  private static void paused(Context app, Intent from) {
    HostLog.w(TAG, "listening stopped until the app is opened");
    String title = from == null ? "" : str(from.getStringExtra(EXTRA_PAUSED_TITLE));
    String text = from == null ? "" : str(from.getStringExtra(EXTRA_PAUSED_TEXT));
    if (title.isEmpty())
      title = config == null ? "" : config.pausedTitle;
    if (text.isEmpty())
      text = config == null ? "" : config.pausedText;
    if (title.isEmpty() && text.isEmpty()) {
      HostLog.w(TAG, "no module has worded that: nothing is shown");
      return;
    }
    Notification.Builder b = new Notification.Builder(app, CHANNEL)
                                 .setSmallIcon(android.R.drawable.ic_btn_speak_now)
                                 .setOnlyAlertOnce(true)
                                 .setContentTitle(title)
                                 .setContentIntent(resumeTap(app));
    if (!text.isEmpty())
      b.setContentText(text);
    b.setVisibility(Notification.VISIBILITY_PUBLIC);
    app.getSystemService(NotificationManager.class).notify(PAUSED, b.build());
  }
}
