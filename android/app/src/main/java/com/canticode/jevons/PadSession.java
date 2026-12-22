// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.app.Activity;
import android.content.*;
import android.content.res.Configuration;
import android.graphics.Bitmap;
import android.os.*;
import android.provider.Settings;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;
import okhttp3.*;

/** Main-thread Luau host; network and image decoding run outside the UI thread. */
final class PadSession implements AutoCloseable {
  static String origin() { return BuildConfig.ORIGIN; }
  // Downloading a bundle never occupies a chat worker.
  private final ExecutorService downloads = Executors.newFixedThreadPool(2);
  /** How long stopping waits for credentials still being written to the Keystore. */
  static final long SECRETS_FLUSH_MS = 3000;
  static final String[] HOSTS = {"request", "refresh", "after", "cancel", "invalidate", "event",
      "keyboard", "pref", "set_pref", "legacy_composer", "open_connection", "now", "log",
      "connection", "retry", "screen", "clipboard", "clipboard_peek",
      "measure_text",
      "set_pad_token", "keychain_get", "keychain_set", "keychain_delete", "keyed_hash",
      // Device capabilities.
      "set_clipboard", "take_photo", "pick_photo", "scan_document", "share", "save_file",
      // Screenshots to attach.
      "read_image", "capture_view", "latest_screenshot", "read_screenshot", "screenshot_access",
      "open_file", "haptic", "play_audio", "stop_audio", "listen",
      "stop_listening", "prepare_listen", "background_audio", "speak", "stop_speaking", "voices", "notify", "power", "allow_notifications",
      // The chat replica: the topics.
      "apk_update", "chat_info", "chat_query", "pad_state", "request_id",
      // This device's own facts (the device database), declared by the bundle.
      "device_schema", "device_exec", "device_query",
      // Hardware keys.
      "capture_keys", "adjust_volume",
      // An inverter's own Wi-Fi and its module, and the search for modules at home (LocalWifi).
      "wifi_network", "wifi_credential", "wifi_join", "wifi_module", "wifi_leave", "wifi_find",
      // Live location: fixes, random bytes, and a share whose secrets stay here.
      "region_watch", "fix_burst", "fix_watch", "location_start", "location_stop", "random_bytes", "live_location_start",
      "live_location_stop", "live_location_offer", "live_location", "live_location_position", "live_location_readers", "live_location_notice",
      "contacts_match",
      // An agent's secret prompt, answered from fields only this host reads (SecretAnswer).
      "secret_answer"};
  /** The contract's error words for device capabilities. */
  static final String UNAVAILABLE = "unavailable", DENIED = "denied", TOO_LARGE = "too_large";
  static final String ACTIVE = "active", INACTIVE = "inactive", BACKGROUND = "background";
  static final String LIGHT = "light", DARK = "dark";
  interface UI {
    /** A picture an image op named has loaded: the tree's drawings that name it repaint. */
    default void imagesArrived() {}
    void changed();
    void keyboard(boolean shown);
    /** A taken back still ends selected text. Selection is not the window. */
    default void endTextSelection() {}
  }
  final Context context;
  final Handler main = new Handler(Looper.getMainLooper());
  final ExecutorService network = Executors.newFixedThreadPool(3);
  /** Decoding and encoding device media, off the main thread. */
  final ExecutorService media = Executors.newSingleThreadExecutor();
  /** Whether the app is recording or playing, for Spyder's unattended installs (spyder T315). */
  BusyState busyState;
  /**
   * The daemon's client. It carries the pad token, so it never follows a redirect: the
   * token must reach only the service it was issued for, and a redirect comes back as the
   * response it is.
   */
  final OkHttpClient http = new OkHttpClient.Builder()
                                .callTimeout(120, TimeUnit.SECONDS)
                                .followRedirects(false)
                                .followSslRedirects(false)
                                .build();
  // Only held reads exceed OkHttp's ordinary read timeout. A lost
  // response must reach ChatSync so it can converge from local rows.
  final OkHttpClient heldHttp = http.newBuilder().readTimeout(110, TimeUnit.SECONDS)
      .retryOnConnectionFailure(false).build();
  final PowerMeter meter;
  final SecureStore secrets;
  final SharedPreferences preferences;
  final String base, padID;
  record PendingTimer(Luau owner, Luau.Fn callback, Runnable task) {}
  final Map<Integer, PendingTimer> timers = new HashMap<>();
  /** Pictures drawn, by what named them: the least lately drawn go when they are many. */
  final Map<String, Object> imageCache = new LinkedHashMap<>(16, .75f, true) {
    private long held;
    private long bytes(Object v) {
      return v instanceof Bitmap ? ((Bitmap) v).getAllocationByteCount() : 0;
    }
    @Override
    public Object put(String key, Object value) {
      Object before = super.put(key, value);
      held += bytes(value) - bytes(before);
      for (Iterator<Map.Entry<String, Object>> i = entrySet().iterator(); held > MAX_IMAGES && i.hasNext();) {
        Map.Entry<String, Object> e = i.next();
        if (e.getValue() instanceof Bitmap && !e.getKey().equals(key)) {
          held -= bytes(e.getValue());
          i.remove();
        }
      }
      return before;
    }
    @Override
    public Object remove(Object key) {
      Object gone = super.remove(key);
      held -= bytes(gone);
      return gone;
    }
  };
  static final long MAX_IMAGES = 128L << 20;
  UI ui;
  Luau vm;
  Map<String, Object> tree = map(), status = map("state", "connecting");
  String bundleHash = "", error = "", pendingURL;
  double width = 800, height = 600;
  boolean active, refreshing, connected, closed;
  int nextTimer = 1, generation;
  final ActivityRequests requests;
  final MediaRequests mediaRequests;
  final Screenshots screenshots;
  final HardwareKeys keys = new HardwareKeys(this::hardwareKey, this::moduleMayHave);
  final Power power;
  final LocalWifi localWifi;
  final FixSampler sampler;
  final RegionWatch regions;
  final FixWatch fixes;
  final LiveLocation liveLocation;
  final ApkUpdate apk;
  final AudioHost audio;
  final Speech speech;
  final HostedSpeech hosted;
  final Speaker speaker;
  final Notifications notifications;
  /** The topics' sqlpipe replica, null where it cannot open. */
  final ChatSync chatReplica;
  final DeviceSync device;
  /** The platform by its own names: events, facts, permissions, intents, the window. */
  final HostSurface surface;
  /** Whether the host call now running asked for file handles in place of base64 media. */
  private boolean wantsHandles;
  /** The calls whose first argument may carry media as {file = handle} in place of {data}. */
  static final Set<String> TAKES_MEDIA = Set.of("share", "save_file", "set_clipboard", "play_audio");
  /** How earlier processes ended, and which build this is. */
  final ExitReporter exits;
  private long lastExitSend = 0;
  /**
   * The text field that had the focus when the activity was recreated for a change of
   * configuration (light/dark, fold, rotation, font size), for the next one to give it back:
   * which field, where its cursor was, and whether the keyboard was up. Held in memory with the
   * session, which the change carries over; never kept past that.
   */
  static final class KeptFocus {
    final String id;
    final int start, end;
    final boolean keyboard;
    KeptFocus(String id, int start, int end, boolean keyboard) {
      this.id = id;
      this.start = start;
      this.end = end;
      this.keyboard = keyboard;
    }
  }
  KeptFocus keptFocus;
  /**
   * Where each vertical scroll view that is not at its end was scrolled to (by the node's id,
   * in pixels) when the activity was recreated, for the next one to scroll back to.
   */
  Map<String, Integer> keptScroll;
  String lifecycle = "", appearance, pendingNotification, lastPower = "";
  Map<String, Object> pendingNotificationEvent;
  private final ComponentCallbacks configuration = new ComponentCallbacks() {
    @Override
    public void onConfigurationChanged(Configuration changed) {
      String now = appearance(changed);
      if (!now.equals(appearance)) {
        appearance = now;
        emit("on_appearance", now);
      }
    }
    @Override
    @SuppressWarnings("deprecation")
    public void onLowMemory() {}
  };
  // Local foreground journal maintenance. No status or replica timer.
  private final Runnable maintenance = new Runnable() {
    public void run() {
      if (!active || closed) return;
      if (vm == null) bootstrap();
      shipLogs();
      sendExits();
      main.postDelayed(this, vm == null ? 1000 : 30_000);
    }
  };

  void reconnect() {
    if (closed || !secrets.has("pad-token")) return;
    device.reconnect();
    if (chatReplica != null) chatReplica.reconnect();
    if (active) refresh();
  }

  PadSession(Context context) {
    this.context = context.getApplicationContext();
    preferences = this.context.getSharedPreferences("jevons_preferences", Context.MODE_PRIVATE);
    secrets = new SecureStore(this.context);
    requests = new ActivityRequests(this.context);
    mediaRequests = new MediaRequests(this);
    screenshots = new Screenshots(this);
    power = new Power(this);
    localWifi = new LocalWifi(this);
    sampler = new FixSampler(context);
    regions = new RegionWatch(this);
    fixes = new FixWatch(this);
    liveLocation = new LiveLocation(this, new LiveLocation.Events() {
      @Override
      public void fix(Map<String, Object> ev) {
        if (vm != null && !closed)
          emit("on_location", ev);
      }
      @Override
      public void share(Map<String, Object> ev) {
        if (vm != null && !closed)
          emit("on_location_share", ev);
      }
    });
    busyState = new BusyState(this.context, main);
    audio = new AudioHost(this);
    speech = new Speech(this);
    // Dictation audio is never kept on the device: the clips earlier builds saved go now.
    media.execute(() -> SavedClips.purge(this.context));
    hosted = new HostedSpeech(this);
    speaker = new Speaker(this);
    notifications = new Notifications(this);
    surface = new HostSurface(this);
    chatReplica = ChatSync.open(this);
    exits = ExitReporter.get(this.context);
    appearance = appearance(this.context.getResources().getConfiguration());
    this.context.registerComponentCallbacks(configuration);
    media.execute(() -> SharedFiles.prune(this.context));
    padID = "android-"
        + Settings.Secure.getString(context.getContentResolver(), Settings.Secure.ANDROID_ID);
    base = origin();
    device = new DeviceSync(this);
    apk = new ApkUpdate(this);
    busyState.changed = this::followServedBundle;
    meter = new PowerMeter(this);
  }

  // Earlier builds saved the whole interface on Home. Only the composer can
  // still belong to the owner. Never restore the transcript or UI, and leave
  // the originals intact until the bundle has kept the words in its rows.
  private static final String OLD_DRAFT = "jevonsChatDraft";
  private Map<String, Object> legacyComposer;
  private void readLegacyComposer() {
    if (legacyComposer != null || (!secrets.has("session") && !preferences.contains(OLD_DRAFT)))
      return;
    try {
      String saved = secrets.get("session");
      Map<String, Object> chat = saved == null ? Map.of() : obj(obj(decode(saved)).get("chat"));
      Map<String, Object> turn = obj(chat.get("turn_state"));
      legacyComposer = map("pref", decode(preferences.getString(OLD_DRAFT, "null")),
          "session", chat.containsKey("draft_rev") ? null : map("thread", chat.get("thread_id"), "text", chat.get("draft"),
              "editing", chat.get("editing"), "attachments", chat.get("attachments"),
              "rev", turn.get("live_rev"), "drafts", turn.get("drafts"),
              "outbox", chat.get("outbox"), "seq", turn.get("seq")));
    } catch (org.json.JSONException malformed) {
      throw new IllegalStateException("Could not read the previous composer's saved draft");
    }
  }

  // A startup limit can interrupt the first view after verification. Retain
  // these bytes only until acceptance so the next poll need not read, hash
  // and write the entire installed interface again.
  private BundleFollow.Verified starting;
  private void bootstrap() {
    if (vm != null || closed)
      return;
    try {
      if (starting == null) {
        readLegacyComposer();
        List<Map<String, Object>> rows = device.runningBundle(padID);
        // The old cached bundle could overwrite the single draft before migration.
        if (legacyComposer == null && !rows.isEmpty()) {
          try {
            starting = cached(s(obj(decode(s(rows.get(0), "value"))), "hash"));
          } catch (org.json.JSONException malformed) {
            HostLog.e("PadSession", "Unreadable running bundle selector");
          }
        }
        if (starting == null)
          starting = packaged();
      }
      if (!load(starting)) {
        // A time limit cannot replace the last good selector with the pairing UI.
        if (BundleFollow.timedOut(loadError))
          return;
        starting = packaged();
        if (!load(starting))
          return;
      }
    } catch (Exception problem) {
      fail("restore", problem);
    }
  }
  void attach(UI ui) {
    this.ui = ui;
    changed();
  }
  /** A replacement or boot has no window. Restore the same replica work
   * as a stopped activity while Android lets this process run. */
  void recover() {
    if (!secrets.has("pad-token"))
      return;
    lifecycle = BACKGROUND;
    WakeService.recover(context, device::listeningChoice);
    recoverReplica();
  }

  void recoverReplica() {
    if (!secrets.has("pad-token") || vm != null) return;
    lifecycle = BACKGROUND;
    bootstrap();
    device.reconnect();
    syncChat();
  }

  private boolean windowStarted;

  void start() {
    windowStarted = true;
    if (closed) return;
    if (active) {
      hosted.ahead.resume();
      return;
    }
    active = true;
    // Start the microphone service before the bundle loads. A locked relaunch is eligible
    // only briefly, and a slow load (🎯T1476) can miss that moment (🎯T1488).
    if (vm == null)
      WakeService.prepare(context, device::listeningChoice);
    // The window and the delivered pairing URL are both available by onStart.
    bootstrap();
    main.post(maintenance);
    refresh();
    power.start();
    powerChanged();
    device.reconnect();
    if (chatReplica != null) chatReplica.reconnect();
    hosted.ahead.resume();
  }
  void stop() {
    windowStarted = false;
    hosted.ahead.pause();
    if (!closed && backgroundAudio()) return;
    active = false;
    connected = false;
    state("connecting");
    generation++;
    refreshing = false;
    main.removeCallbacks(maintenance);
    if (!closed && chatReplica != null) chatReplica.background();
    power.stop();
    speech.close();
    hosted.close();
    speaker.stop();
    shipLogs();
    // The process may be taken away now: what the Keystore has still to write is written first.
    secrets.flush(SECRETS_FLUSH_MS);
  }
  @Override
  public void close() {
    closed = true;
    ConversationService.end(this);
    meter.close();
    stop();
    apk.reset();
    WakeService.forget(heardPhrases);
    cancelDownload();
    audio.stop();
    speaker.close();
    secrets.close();
    localWifi.close();
    regions.close();
    fixes.stop();
    liveLocation.close();
    context.unregisterComponentCallbacks(configuration);
    surface.close();
    main.removeCallbacksAndMessages(null);
    if (vm != null)
      vm.close();
    device.close();
    downloads.shutdownNow();
    network.shutdownNow();
    media.shutdownNow();
    http.dispatcher().cancelAll();
    if (chatReplica != null)
      chatReplica.close();
  }
  /** The owner's words the module has not taken: given before any other event is. */
  final TypedText typed = new TypedText((field, text) -> {
    if (closed || vm == null)
      return false;
    try {
      vm.call("on_action", field, text);
      return true;
    } catch (RuntimeException problem) {
      fail("on_action", problem);
      return false;
    }
  });
  Object call(String name, Object... args) {
    if (closed || vm == null)
      return null;
    if (!name.equals("view"))
      typed.settle();
    try {
      return vm.call(name, args);
    } catch (RuntimeException problem) {
      // A VM exception can contain its input. No diagnostic from this
      // handler may include even part of a fix.
      fail(name, name.equals("on_region") || name.equals(FixWatch.EVENT) ? new IllegalStateException("Observation failed") : problem);
      return null;
    }
  }
  void fail(String handler, Exception problem) {
    abortAudio();
    error = handler + ": " + problem.getMessage();
    HostLog.e("PadSession", error);
    reportFailure(handler, str(problem.getMessage()), false, "");
    changed();
  }
  // True while app.on_module_failure runs, so a failure inside it is not reported to itself.
  boolean reportingFailure;

  /**
   * Tells the running bundle that a handler of its own threw, or that a newer bundle was refused
   * (app.on_module_failure): the bundle shows it to the owner.
   */
  void reportFailure(String handler, String message, boolean rejected, String refused) {
    if (reportingFailure || vm == null || closed || !vm.defines("on_module_failure"))
      return;
    reportingFailure = true;
    try {
      Map<String, Object> info = map("message", message, "handler", handler, "rejected", rejected,
          "running", bundleHash);
      if (!refused.isEmpty())
        info.put("bundle", refused);
      vm.call("on_module_failure", info);
    } catch (RuntimeException alsoFailed) {
      abortAudio();
      HostLog.e("PadSession", "on_module_failure: " + alsoFailed.getMessage());
    } finally {
      reportingFailure = false;
    }
  }
  void changed() {
    if (ui != null)
      ui.changed();
  }
  /** Where the main thread's time goes, for the log (UiTiming). */
  final UiTiming timing = UiTiming.forHost();

  void update() {
    if (vm == null) {
      changed();
      return;
    }
    // The voice clock continues ticking while locked. Rebuild the window
    // once on return instead of laying it out behind the keyguard.
    if (BACKGROUND.equals(lifecycle) && backgroundAudio()) return;
    tree = obj(call("view"));
    changed();
    timing.endUpdate();
  }
  void button(String id) {
    if (vm != null && active && ACTIVE.equals(lifecycle))
      vm.audio.userGesture();
    action(id, null);
  }
  void action(String id, Object value) {
    // What the owner pressed is for the words on screen. The failure has been said if not.
    if (vm == null || typed.settle())
      call("on_action", id, value);
    update();
  }
  /** The owner changed a field's text. */
  void typed(String id, String text) {
    typed.typed(id, text);
    update();
  }
  void state(String name) {
    if (name.equals(s(status, "state")))
      return;
    status = map("state", name, "url", origin());
    call("on_status", status);
    update();
  }
  void openURL(String url) {
    if (vm == null)
      pendingURL = url;
    else {
      call("on_open_url", url);
      update();
    }
  }
  private String stage, loadError;
  private boolean load(BundleFollow.Verified bundle) {
    stage = "";
    loadError = "";
    String hash = bundle.hash;
    if (!hash.isEmpty() && hash.equals(bundleHash))
      return true;
    Object saved;
    try {
      // What the owner wrote and sent is rows, which the new bundle reads. What rides here is
      // what is only in memory: what is open, and requests on their way.
      saved = vm == null ? null : vm.call("save");
    } catch (RuntimeException problem) {
      fail("save", problem);
      return false;
    }
    String[] names = Arrays.copyOf(HOSTS, HOSTS.length + HostSurface.NAMES.length);
    System.arraycopy(HostSurface.NAMES, 0, names, HOSTS.length, HostSurface.NAMES.length);
    Luau previous = vm, fresh = new Luau(this::host, names);
    fresh.timing = timing;
    try {
      vm = fresh;
      stage = "load";
      if (BuildConfig.LAB) HostLog.d("Bundle", "compiling " + hash);
      fresh.load(bundle.modules, "jevons");
      if (BuildConfig.LAB) HostLog.d("Bundle", "starting " + hash);
      stage = "init";
      // What the old bundle captured, watched or held is not the new one's: it asks again if it
      // wants them, and gets the old one's back if it fails (HostSurface, StateHolds).
      surface.bundleChanged();
      fresh.call("init",
          map("pad_id", padID, "platform", "android", "device_name", Build.MODEL, "read_only",
              false, "host_version", "android-0.1", "application_id", BuildConfig.APPLICATION_ID,
              // What this host can do; the bundle decides what to offer.
              "capabilities", capabilitiesHere(), "appearance", appearance));
      stage = "restore";
      fresh.call("restore", saved);
      stage = "view";
      Map<String, Object> first = obj(fresh.call("view"));
      if (!obj(first.get("root")).containsKey("type"))
        throw new IllegalStateException("Module view has no root");
      // The old bundle's timers go; the ones the new bundle's restore just set (its next
      // chat read, a listen it resumes) stay. They used to be cancelled with the rest, which
      // stalled the conversation at a swap.
      for (int token : new ArrayList<>(timers.keySet())) {
        PendingTimer timer = timers.get(token);
        if (timer != null && timer.owner() != fresh)
          cancelTimer(token);
      }
      bundleHash = hash;
      starting = null;
      if (BuildConfig.LAB) HostLog.d("Bundle", "accepted " + hash);
      records.accepted(bundle, System.currentTimeMillis());
      reportRunning();
      error = "";
      call("on_status", status);
      update();
      if (pendingURL != null) {
        String url = pendingURL;
        pendingURL = null;
        openURL(url);
      }
      lastPower = json(power.snapshot());
      if (!lifecycle.isEmpty())
        emitLifecycle();
      if (pendingNotification != null) {
        String id = pendingNotification;
        Map<String, Object> ev = pendingNotificationEvent;
        pendingNotification = null;
        pendingNotificationEvent = null;
        notificationOpened(id, ev);
      }
      // A phrase heard before this module could take it (host.phrases).
      WakeService.ready();
      device.log("bundle", map("pad", padID, "bundle", hash, "ok", true));
      if (previous != null) {
        if (backgroundAudio() && !fresh.defines("on_audio_session")) ConversationService.end(this);
        previous.close();
        // A listen the old module began ends, silently, hosted or the platform's: the
        // microphone is never left open for a module that did not ask for it, and the new
        // module's reset relistens. A listen the new module asked for in init is posted
        // (postAudio) and starts after this, as its own.
        hosted.close();
        speech.close();
      }
      return true;
    } catch (RuntimeException problem) {
      vm = previous;
      for (int token : new ArrayList<>(timers.keySet())) {
        PendingTimer timer = timers.get(token);
        if (timer != null && timer.owner() == fresh)
          cancelTimer(token);
      }
      fresh.close();
      loadError = str(problem.getMessage());
      HostLog.e("PadSession", "bundle " + stage + ": " + loadError);
      if (vm == null) {
        error = "bundle: " + loadError;
        changed();
      }
      return false;
    }
  }
  private final BundleFollow.Hold hold = new BundleFollow.Hold();
  private BundleFollow.Verified candidate;
  private final BundleFollow.Records records = new BundleFollow.Records();
  private String inFlight = "", pairedHash = "";
  private Call download;
  private long pairingSince, labSince;
  private int pairingRequests;
  private String labReason = "";

  /** Only the lab can stand in for a stream. A near-expiry stream began before this event. */
  void labHold(String reason) {
    if (!BuildConfig.LAB)
      return;
    labReason = "expiring".equals(reason) ? "audio" : reason;
    labSince = android.os.SystemClock.elapsedRealtime() - ("expiring".equals(reason) ? BundleFollow.AUDIO_HOLD_MS - 4000 : 0);
    followServedBundle();
  }

  private void observeHold() {
    long audio = busyState.streamingSince();
    long offset = System.currentTimeMillis() - android.os.SystemClock.elapsedRealtime();
    if (BuildConfig.LAB && ("audio".equals(labReason) || "pairing".equals(labReason)))
      hold.observe(labReason, labSince, offset);
    else if (pairingSince != 0)
      hold.observe("pairing", pairingSince, offset);
    else
      hold.observe(audio == 0 ? "" : "audio", audio, offset);
  }

  /** The installed app contains the Luau UI needed to pair. No network bytes are used here. */
  private BundleFollow.Verified packaged() {
    Map<String, Object> modules = new HashMap<>();
    try {
      int remaining = BundleFollow.MAX_BYTES;
      for (String name : context.getAssets().list("")) {
        if (!name.endsWith(".luau"))
          continue;
        try (InputStream stream = context.getAssets().open(name)) {
          byte[] source = BundleFollow.read(stream, remaining);
          remaining -= source.length;
          modules.put(name.substring(0, name.length() - 5), BundleFollow.utf8(source));
        }
      }
      String hash = BundleFollow.digest(modules);
      BundleFollow.Verified builtIn = BundleFollow.verify(hash, map("hash", hash, "entry", "jevons", "modules", modules));
      if (builtIn == null)
        throw new IOException("missing packaged interface");
      try {
        cache(builtIn);
      } catch (IOException problem) {
        HostLog.e("PadSession", "Cannot cache packaged bundle: " + problem.getMessage());
      }
      return builtIn;
    } catch (IOException e) {
      throw new IllegalStateException("Cannot read the packaged interface", e);
    }
  }

  private File cacheFile(String hash) {
    return new File(context.getNoBackupFilesDir(), "bundle-" + hash + ".json");
  }

  private BundleFollow.Verified cached(String expected) {
    if (!BundleFollow.validHash(expected))
      return null;
    File file = cacheFile(expected);
    if (!file.isFile())
      return null;
    try (InputStream input = java.nio.file.Files.newInputStream(file.toPath())) {
      return BundleFollow.load(expected, input);
    } catch (Exception bad) {
      HostLog.e("PadSession", "Cannot read cached bundle: " + bad.getMessage());
      return null;
    }
  }

  private void cache(BundleFollow.Verified verified) throws IOException {
    File file = cacheFile(verified.hash);
    File next = File.createTempFile("bundle-", ".next", file.getParentFile());
    try {
      java.nio.file.Files.write(next.toPath(), verified.encoded().getBytes(StandardCharsets.UTF_8));
      java.nio.file.Files.move(next.toPath(), file.toPath(), java.nio.file.StandardCopyOption.ATOMIC_MOVE);
    } finally {
      next.delete();
    }
  }

  private void pruneCache(String expected) {
    File file = cacheFile(expected);
    File[] files = file.getParentFile().listFiles();
    if (files != null)
      for (File old : files)
        if (old.getName().matches("bundle-[0-9a-f]{64}\\.json") && !old.equals(file) && !old.equals(cacheFile(bundleHash)))
          old.delete();
  }

  private void reportRunning() {
    try {
      records.report(device::replaceIfChanged);
    } catch (RuntimeException problem) {
      HostLog.e("PadSession", "Cannot record running bundle: " + problem.getMessage());
    }
  }

  private void writeFact(BundleFollow.Fact fact) {
    try {
      records.record(fact, device::replaceIfChanged);
    } catch (RuntimeException problem) {
      HostLog.e("PadSession", "Cannot record bundle gap: " + problem.getMessage());
    }
  }

  /** A sync, a physical operation change or a completed fetch can change the answer.
   * Re-read the publication and the operation immediately before entering the VM. */
  private final Runnable checkBundle = this::followServedBundle;
  private long bundleRetry = 1000;
  void followServedBundle() {
    if (closed)
      return;
    apk.follow();
    observeHold();
    reportRunning();
    if (chatReplica == null || !secrets.has("pad-token"))
      return;
    try {
      String served = pairedHash;
      long at = 0;
      if (chatReplica.replica.live()) {
        List<Map<String, Object>> rows = chatReplica.query(
            "SELECT hash, at FROM served_bundle WHERE pk = 1", new Object[0]);
        if (!rows.isEmpty()) {
          served = s(rows.get(0), "hash");
          at = (long) n(rows.get(0), "at", 0);
          pairedHash = "";
        }
      }
      if (!BundleFollow.validHash(served))
        return;
      if (download != null && !served.equals(inFlight))
        cancelDownload();
      if (!served.equals(bundleHash))
        cleared = "";
      BundleFollow.Decision d = BundleFollow.decide(served, at, bundleHash, inFlight, candidate,
          hold, android.os.SystemClock.elapsedRealtime(), records.written);
      main.removeCallbacks(checkBundle);
      long left = hold.until - SystemClock.elapsedRealtime();
      if (!served.equals(bundleHash) && left > 0) main.postDelayed(checkBundle, left);
      if (d.fact() != null)
        writeFact(d.fact());
      if (d.action() == BundleFollow.Action.FETCH) {
        fetchBundle(served);
      } else if (d.action() == BundleFollow.Action.LOAD && !busyState.turnActive() && !load(candidate)) {
        BundleFollow.Fact failure = records.failure(candidate, at, stage, loadError);
        if (failure != null) {
          writeFact(failure);
          if (!failure.kind().equals("refused")) main.postDelayed(checkBundle, 1000);
          if (failure.kind().equals("refused")) {
            error = "bundle: " + loadError;
            reportFailure("bundle", loadError, true, candidate.hash);
            update();
          }
        }
      }
      if (served.equals(bundleHash) && !served.equals(cleared)) {
        device.replaceIfChanged("bundle_gap/" + served, null);
        records.written = null;
        cleared = served;
      }
    } catch (Exception problem) {
      HostLog.e("PadSession", "Cannot follow bundle: " + problem.getMessage());
    }
  }
  private String cleared = "";

  private void cancelDownload() {
    if (download != null)
      download.cancel();
    download = null;
    inFlight = "";
  }

  private void fetchBundle(String expected) {
    if (BuildConfig.LAB) HostLog.d("Bundle", "fetching " + expected);
    Call call = http.newCall(requestBuilder("/v1/pad/bundle").build());
    download = call;
    inFlight = expected;
    downloads.execute(() -> {
      BundleFollow.Verified verified = cached(expected);
      if (verified == null) {
        try (Response response = call.execute()) {
          if (response.code() == 200 && response.body() != null)
            verified = BundleFollow.load(expected, response.body().byteStream());
          if (verified != null) {
            if (BuildConfig.LAB) HostLog.d("Bundle", "verified " + expected);
            cache(verified);
          }
        } catch (Exception failure) {
          if (!call.isCanceled())
            HostLog.e("PadSession", "Cannot fetch or cache bundle: " + failure.getMessage());
          verified = null;
        }
      }
      BundleFollow.Verified result = verified;
      main.post(() -> {
        // Even A, B, A must discard the first completion. Only the current
        // request may evict files, keeping the VM that is running right now.
        if (closed || call != download)
          return;
        download = null;
        inFlight = "";
        if (result == null) {
          HostLog.e("PadSession", "No complete matching bundle for " + expected);
          main.postDelayed(checkBundle, bundleRetry);
          bundleRetry = Math.min(300_000, bundleRetry * 2);
          return;
        }
        bundleRetry = 1000;
        candidate = result;
        pruneCache(expected);
        followServedBundle();
      });
    });
  }

  /** Reads at most max bytes of body, or fails: a server cannot fill the device. */
  /**
   * host.secret_answer: reads the card's secret fields from the views (on the main thread, where
   * they live), posts them to the service, and clears them once the service took them. The
   * values are in the request's bytes for as long as the call takes, and are zeroed after it.
   */
  void answerSecret(SecretAnswer.Ask ask, Answer answer) {
    String why = ask.problem();
    if (why != null) {
      answer.send(map("problem", why));
      return;
    }
    PadViews views = ui instanceof PadViews ? (PadViews) ui : null;
    List<CharSequence> sent = new ArrayList<>();
    byte[] body = SecretAnswer.body(ask, id -> {
      CharSequence text = views == null ? null : views.secretText(id);
      if (text != null)
        sent.add(text);
      return text;
    });
    if (body == null) {
      answer.send(map("problem", "Fill in every field first."));
      return;
    }
    Request request;
    try {
      request = requestBuilder(SecretAnswer.PATH).post(RequestBody.create(body, MediaType.get("application/json"))).build();
    } catch (RuntimeException unpaired) {
      java.util.Arrays.fill(body, (byte) 0);
      answer.send(map("problem", "This device is not paired."));
      return;
    }
    network.execute(() -> {
      Map<String, Object> result;
      try (Response response = DirectVoice.call(this, request, SecretAnswer.CALL_MS)) {
        byte[] raw = readCapped(response.body(), SecretAnswer.MAX_REPLY_BYTES);
        result = SecretAnswer.outcome(response.code(), new String(raw, StandardCharsets.UTF_8), ask, sent);
      } catch (IOException unreachable) {
        result = map("problem", "Couldn't reach the Mac. Check the connection and try again.");
      } finally {
        java.util.Arrays.fill(body, (byte) 0);
      }
      Map<String, Object> told = result;
      main.post(() -> {
        if (told.containsKey("status") && views != null)
          views.clearSecrets(ask.fields.values());
        answer.send(told);
      });
    });
  }

  static byte[] readCapped(okhttp3.ResponseBody body, long max) throws IOException {
    if (body == null)
      return new byte[0];
    if (body.contentLength() > max)
      throw new IOException("larger than " + (max >> 20) + " MB");
    try (java.io.InputStream in = body.byteStream()) {
      java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
      byte[] buf = new byte[64 * 1024];
      long total = 0;
      for (int n; (n = in.read(buf)) > 0;) {
        total += n;
        if (total > max)
          throw new IOException("larger than " + (max >> 20) + " MB");
        out.write(buf, 0, n);
      }
      return out.toByteArray();
    }
  }
  /** Copies at most max bytes into file; on any failure the partial file is deleted. */
  static void copyCapped(java.io.InputStream in, File file, long max) throws IOException {
    boolean done = false;
    try (java.io.OutputStream out = new java.io.FileOutputStream(file)) {
      byte[] buf = new byte[64 * 1024];
      long total = 0;
      for (int n; (n = in.read(buf)) > 0;) {
        total += n;
        if (total > max)
          throw new IOException("larger than " + (max >> 20) + " MB");
        out.write(buf, 0, n);
      }
      done = true;
    } finally {
      if (!done)
        file.delete();
    }
  }
  Request.Builder requestBuilder(String path) {
    if (!path.startsWith("/v1/") || path.contains("..") || path.contains("\\"))
      throw new IllegalArgumentException("Invalid service path");
    // The service refuses pairing requests a web page could forge; this
    // header marks the native client.
    Request.Builder request = new Request.Builder().url(base + path).header("X-Jevons-Client", "android");
    String token = secrets.get("pad-token");
    if (token != null)
      request.header("X-Jevons-Pad-Token", token);
    return request;
  }
  private static final int MAX_BOOTSTRAP_BYTES = 256 << 10;
  record Reply(boolean ok, Object value, int status) {}
  /** The bytes at a service path, or null when it is not an image this call can use. */
  byte[] fetchBytes(String path) {
    try {
      try (Response response = http.newCall(requestBuilder(path).get().build()).execute()) {
        if (!response.isSuccessful() || response.body() == null) {
          HostLog.w("DisplayList", "attachment fetch HTTP " + response.code());
          return null;
        }
        String type = response.header("Content-Type", "");
        if (!type.startsWith("image/")) {
          HostLog.w("DisplayList", "attachment fetch type " + type);
          return null;
        }
        java.io.InputStream in = response.body().byteStream();
        java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int total = 0;
        for (int n; (n = in.read(buf)) >= 0; ) {
          total += n;
          if (total > Media.SEND_IMAGE_BYTES)
            return null;
          out.write(buf, 0, n);
        }
        return out.toByteArray();
      }
    } catch (Exception problem) {
      HostLog.w("DisplayList", "attachment fetch " + problem.getClass().getSimpleName());
      return null;
    }
  }
  Reply fetch(String method, String path, Object body) {
    RequestBody payload =
        body == null ? null : RequestBody.create(json(body), MediaType.get("application/json"));
    if (payload == null && (method.equals("POST") || method.equals("PUT")))
      payload = RequestBody.create("{}", MediaType.get("application/json"));
    try {
      Request.Builder request = requestBuilder(path);
      try (Response response = http.newCall(request.method(method, payload).build()).execute()) {
        String raw = BundleFollow.utf8(readCapped(response.body(), MAX_BOOTSTRAP_BYTES));
        Object result;
        try {
          result = raw.isEmpty()                                                   ? map()
              : response.header("Content-Type", "").startsWith("application/json") ? decode(raw)
                                                                                   : raw;
        } catch (Exception ignored) {
          result = raw;
        }
        return new Reply(response.isSuccessful(), result, response.code());
      }
    } catch (Exception problem) {
      return new Reply(false, unreachable(), 0);
    }
  }
  void request(String method, String path, Object body, Luau.Fn callback) {
    Luau owner = vm;
    boolean pairing = "/v1/pad/pair".equals(path) || "/v1/pad/pair/tailnet".equals(path);
    if (pairing && pairingRequests++ == 0) {
      pairingSince = android.os.SystemClock.elapsedRealtime();
      observeHold();
    }
    network.execute(() -> {
      Reply reply = "POST".equals(method) && pairing
          ? fetch(method, path, body) : new Reply(false, "Only pairing uses host.request", 400);
      main.post(() -> {
        if (closed)
          return;
        if (pairing && --pairingRequests == 0)
          pairingSince = 0;
        if (pairing && reply.ok && owner == vm)
          pairedHash = s(obj(reply.value), "bundle_hash");
        if (callback != null && owner == vm) {
          try {
            owner.invoke(callback, reply.ok, reply.value, reply.status);
          } catch (RuntimeException problem) {
            fail("callback", problem);
          } finally {
            owner.release(callback);
          }
        }
        update();
        if (pairing)
          followServedBundle();
      });
    });
  }
  static String unreachable() {
    return "Can't reach Jevons. Connect this device and your Mac to Tailscale. "
        + "Check that Jevons is running on the Mac.";
  }

  String bootstrapMessage() {
    if (!error.isEmpty())
      return "Jevons couldn’t load. Retry to download it again.";
    return "failed".equals(status.get("state")) ? unreachable() : "Connecting to " + BuildConfig.APP_NAME + "…";
  }

  void retryBootstrap() {
    error = "";
    state("connecting");
    refresh();
  }

  void refresh() {
    if (refreshing || !active)
      return;
    refreshing = true;
    int current = ++generation;
    network.execute(() -> {
      Reply remote = fetch("GET", "/v1/status", null);
      main.post(() -> {
        if (closed || current != generation || !active)
          return;
        refreshing = false;
        if (remote.status == 401) {
          connected = false;
          state("pairing_required");
          return;
        }
        if (!remote.ok) {
          connected = false;
          state("failed");
          return;
        }
        boolean first = !connected;
        connected = true;
        state("connected");
        sendExits();
        shipLogs();
        if (first) {
          if (pairedHash.isEmpty())
            pairedHash = s(obj(remote.value), "bundle_hash");
          syncChat();
          followServedBundle();
        }
      });
    });
  }
  /**
   * Sends the exits the platform recorded since the last report. They stay queued until
   * the daemon says it has them, and a failed send is tried again at most every 30 seconds.
   */
  void sendExits() {
    long now = SystemClock.elapsedRealtime();
    if (!exits.hasPending() || (lastExitSend != 0 && now - lastExitSend < 30_000))
      return;
    lastExitSend = now;
    network.execute(() -> {
      List<Object> batch = exits.queued();
      if (batch.isEmpty())
        return;
      if (device.importBatch("exit", batch))
        exits.sent(batch.size());
    });
  }
  /**
   * Import the journal into the bounded pad log. Only a committed local transaction advances
   * the journal. DeviceSync retries the replication independently of this session's UI.
   */
  void shipLogs() {
    if (!HostLog.pending() || !secrets.has("pad-token"))
      return;
    HostLog.ship("android", exits.app(), body -> {
      List<Object> lines = list(body.get("lines"));
      if (!device.importBatch("host", lines)) return -1;
      return lines.isEmpty() ? 0 : (long)n(obj(lines.get(lines.size()-1)), "seq", 0);
    });
  }
  // MARK: The replicas

  /** env.capabilities here: the device's, and the replicas this host keeps. */
  Map<String, Object> capabilitiesHere() {
    Map<String, Object> c = capabilities(context);
    if (chatReplica != null)
      c.put("chat_replica", true);
    c.put("device_schema_async", true);
    c.put("local_wifi", true);
    return c;
  }

  void syncChat() {
    if (!closed && chatReplica != null && secrets.has("pad-token"))
      chatReplica.sync();
  }
  /** The bundle last told about the replica. A bundle that was never told cannot post a question the replica already holds. */
  private Luau chatTold;

  void chatChanged() {
    if (chatReplica == null || vm == null || !vm.defines("on_chat"))
      return;
    chatTold = vm;
    emit("on_chat", chatReplica.info());
  }

  /** True when the running bundle has not yet heard about the replica. */
  boolean chatUntold() {
    return vm != null && vm != chatTold;
  }

  void event(String kind, String summary, Object detail) {
    device.log("event",
        map("kind", kind, "source", "pad", "summary", summary, "detail", detail));
  }
  /** Calls a module's callback once with these arguments, on the main thread, and releases it. */
  void answer(Luau owner, Luau.Fn callback, Object... args) {
    if (Looper.myLooper() != main.getLooper()) {
      main.post(() -> answer(owner, callback, args));
      return;
    }
    if (callback == null || closed)
      return;
    if (owner == vm) {
      typed.settle();
      try {
        owner.invoke(callback, args);
      } catch (RuntimeException problem) {
        fail("callback", problem);
      } finally {
        owner.release(callback);
      }
      update();
    }
  }
  void cancelTimer(int token) {
    PendingTimer timer = timers.remove(token);
    if (timer != null) {
      main.removeCallbacks(timer.task());
      timer.owner().release(timer.callback());
    }
  }
  double now() {
    return SystemClock.elapsedRealtime() / 1000.0;
  }
  /** Whether a module may be given a key of this code now (SecretKeys). */
  boolean moduleMayHave(int code) {
    return SecretKeys.moduleMayHave(code, ui instanceof PadViews && ((PadViews) ui).typingSecret());
  }
  /**
   * A captured hardware key for app.on_hardware_key: false when the module has no such handler
   * or it failed, which ends the capture (HardwareKeys), so the key is the system's again.
   */
  boolean hardwareKey(Map<String, Object> ev) {
    if (vm == null || closed || !vm.defines("on_hardware_key"))
      return false;
    if (active && ACTIVE.equals(lifecycle) && "down".equals(ev.get("phase"))
        && n(ev, "repeat", 0) == 0 && !yes(ev.get("canceled")))
      vm.audio.userGesture();
    try {
      vm.call("on_hardware_key", ev);
    } catch (RuntimeException problem) {
      fail("on_hardware_key", problem);
      return false;
    }
    update();
    return true;
  }
  /** Calls an optional app handler (absent ones do nothing) and refreshes the view. */
  /** Whether the bundle decides what a tapped link does (app.on_link, links.luau). */
  boolean takesLinks() {
    return vm != null && !closed && vm.defines("on_link");
  }

  void emit(String handler, Object... args) {
    if (vm == null || closed)
      return;
    call(handler, args);
    update();
  }

  /**
   * A module callback for an interactive call, answered exactly once on the main thread with
   * its result, {cancelled = true} or {error = ...}. A bundle that was swapped out meanwhile
   * is not called.
   */
  final class Answer {
    private final Luau owner = vm;
    private final Luau.Fn fn;
    /** The call asked for {handles = true}: media in the answer goes as file handles. */
    private final boolean handles = wantsHandles;
    private boolean answered;
    Answer(Object callback) {
      fn = callback instanceof Luau.Fn ? (Luau.Fn) callback : null;
    }
    void send(Map<String, Object> result) {
      // A callback always runs on its own, after the Luau call that asked has returned: never
      // inside it, where it and the redraw after it would share that call's time limit.
      if (Looper.myLooper() != main.getLooper() || owner.busy()) {
        main.post(() -> send(result));
        return;
      }
      if (answered)
        return;
      answered = true;
      if (fn == null || closed || owner != vm)
        return;
      try {
        owner.invoke(fn, handles ? surface.files.toHandles(result) : result);
      } catch (RuntimeException problem) {
        fail("callback", problem);
      } finally {
        owner.release(fn);
      }
      update();
    }
    void error(String reason) {
      send(map("error", reason));
    }
    void stopped() {
      send(map("stopped", true));
    }
    void cancel() {
      send(map("cancelled", true));
    }
    void failure(Exception problem) {
      if (problem instanceof Media.TooLarge)
        error(TOO_LARGE);
      else if (problem instanceof SecurityException)
        error(DENIED);
      else
        error(problem.getMessage() == null ? problem.getClass().getSimpleName()
                                           : problem.getMessage());
    }
  }

  /** env.capabilities: exactly what this device can try. */
  static Map<String, Object> capabilities(Context context) {
    Map<String, Object> c = map("clipboard", true, "clipboard_write", true);
    // host.clipboard_peek(): what the clipboard holds, without reading it.
    c.put("clipboard_peek", true);
    // A text field with `accepts` takes images from the keyboard, a paste or a drop.
    c.put("receive_content", true);
    if (MediaRequests.canTakePhoto(context))
      c.put("camera", true);
    if (MediaRequests.canPickPhoto(context))
      c.put("photo_library", true);
    if (MediaRequests.canShare(context))
      c.put("share", true);
    // host.capture_view: this app's window as a PNG.
    c.put("view_capture", true);
    // host.latest_screenshot / read_screenshot / screenshot_access: the newest screenshot
    // the system saved, from any app.
    c.put("recent_screenshot", true);
    if (MediaRequests.canSaveFile(context))
      c.put("save_file", true);
    if (MediaRequests.canOpenFile(context))
      c.put("open_file", true);
    if (Haptics.available(context))
      c.put("haptics", true);
    c.put("background_audio", true);
    c.put("audio_play", true);
    if (Speech.available(context))
      c.put("speech", true);
    // host.listen({require_on_device = true}) is a rule here, not a preference: without the
    // device's own recogniser the listen fails, and no other is used.
    if (Speech.available(context))
      c.put("speech_on_device", true);
    // host.listen({network = true}): the owner's choice of the platform's network recogniser;
    // every on_speech event says which was used (engine = "device" | "network").
    if (Speech.available(context))
      c.put("speech_network", true);
    // Every final says whether the recogniser confirmed it (confirmed = true), or the listen
    // ended without its last words being known.
    if (Speech.available(context) || HostedSpeech.available(context))
      c.put("speech_confirmed", true);
    // host.listen({continuous = true}): one listen across the recogniser's own sessions.
    if (Speech.available(context))
      c.put("speech_continuous", true);
    // on_speech({started = true}) says the microphone is open; a host without it is taken to be
    // listening as soon as it was asked to.
    if (Speech.available(context) || HostedSpeech.available(context))
      c.put("speech_started", true);
    // host.listen({hosted = true}): the microphone streamed to the daemon, which has it
    // transcribed by the service the owner chose.
    if (HostedSpeech.available(context)) {
      c.put("speech_hosted", true);
      // The hosted finals may carry doubts: the words the recogniser was unsure of.
      c.put("speech_doubts", true);
      // host.listen({hosted = true, direct = true, session = id}) streams to the provider itself
      // and host.play_audio({speech = ...}) fetches a spoken reply itself, each with a
      // credential only this host holds (DirectVoice). Finals say engine = "direct", or carry
      // relayed = why when the relay through the Mac stood in.
      c.put("speech_direct", true);
    }
    if (Speaker.available(context))
      c.put("speak", true);
    if (Speaker.available(context))
      c.put("voices", true);
    c.put("notifications", true);
    c.put("lifecycle", true);
    c.put("hardware_keys", true);
    // An image op in a drawing of the tree is drawn when its picture arrives
    // (PadViews.imagesArrived).
    c.put("drawing_images", true);
    // on_pointer nodes take multi_touch and back_guard.
    c.put("multi_touch", true);
    // The calls that hand over a picture take max_area, and host.read_image opens a shared one.
    c.put("image_area", true);
    c.put("power", true);
    c.put("appearance", true);
    c.put("location", true);
    c.put("live_location", true);
    HostSurface.capabilities(c);
    // host.takes: named recordings and a check fitted to them, where there is a microphone.
    if (Takes.available(context))
      c.put("takes", true);
    return c;
  }
  static String appearance(Configuration configuration) {
    return (configuration.uiMode & Configuration.UI_MODE_NIGHT_MASK)
            == Configuration.UI_MODE_NIGHT_YES
        ? DARK
        : LIGHT;
  }
  void attachActivity(Activity activity) {
    requests.activity = activity;
    surface.attach(activity);
  }
  void detachActivity(Activity activity) {
    if (requests.activity == activity)
      requests.activity = null;
    surface.detach(activity);
  }
  // UI work queued before a pause must not start after a quick return.
  private long audioEpoch;

  boolean dictating() {
    return hosted.live || speech.recognizer != null || busyState.recording()
        || (BuildConfig.LAB && "audio".equals(labReason));
  }
  boolean backgroundAudio() {
    return ConversationService.holds(this);
  }

  // End can arrive on the Luau stack. Defer the lifecycle work until it unwinds.
  void backgroundAudioEnded() {
    if (closed) return;
    main.post(() -> {
      if (closed || backgroundAudio()) return;
      if (!ACTIVE.equals(lifecycle)) stopAudio();
      if (!windowStarted && active) stop();
      if (ui == null && context.getApplicationContext() instanceof JevonsApp app)
        app.release(this);
    });
  }

  boolean blockTouch() {
    return backgroundAudio() && (!ACTIVE.equals(lifecycle)
        || context.getSystemService(android.app.KeyguardManager.class).isKeyguardLocked());
  }

  boolean audioAllowed() {
    return !apk.committing() && active && !closed && !ConversationService.interrupted(this)
        && (ACTIVE.equals(lifecycle) || backgroundAudio()) && vm != null && vm.audio.allowed();
  }

  private void abortAudio() {
    ConversationService.end(this);
    if (vm != null)
      vm.audio.invalidate();
    stopAudio();
  }

  private void stopAudio() {
    audioEpoch++;
    hosted.close();
    speech.close();
    speaker.stop();
    audio.stop();
    surface.takes.stop();
    surface.audio.releaseOutput();
    surface.outputReleased();
  }

  // From a Luau request to the main-loop callback, no recorder or player
  // exists yet. An intervening sync must not replace the process.
  private int queuedAudio;

  boolean startingAudio() {
    return queuedAudio != 0;
  }

  private void postAudio(Answer reply, Runnable start) {
    long epoch = audioEpoch;
    Luau owner = vm;
    boolean allowed = audioAllowed();
    queuedAudio++;
    main.post(() -> {
      try {
        if (allowed && owner == vm && epoch == audioEpoch && audioAllowed())
          start.run();
        else if (reply != null)
          reply.stopped();
      } finally {
        queuedAudio--;
      }
    });
  }

  /** host.phrases: a registered phrase was heard, or what the ears can hear changed (app.on_phrase). */
  private final WakeService.Listener heardPhrases = new WakeService.Listener() {
    @Override
    public boolean phrase(Map<String, Object> ev) {
      if (vm == null || closed || !vm.defines("on_phrase") || !ACTIVE.equals(lifecycle))
        return false;
      emit("on_phrase", ev);
      return true;
    }
    @Override
    public void trouble(String why) {
      if (vm != null && !closed && vm.defines("on_phrase"))
        emit("on_phrase", map("trouble", why));
    }
    @Override
    public void otherRecording(boolean on) {
      if (vm != null && !closed && vm.defines("on_phrase"))
        emit("on_phrase", map("other_recording", on));
    }
    @Override
    public boolean near(Map<String, Object> ev) {
      // The screen may be off. A near-miss does not open the app; the module asks, or it is dropped.
      if (vm == null || closed || !vm.defines("on_phrase"))
        return false;
      emit("on_phrase", ev);
      return true;
    }
  };
  // A late-loading module gets the same notice as one already running.
  private void emitLifecycle() {
    if (vm == null)
      return;
    emit("on_lifecycle", lifecycle);
    if (ACTIVE.equals(lifecycle)) {
      apk.activeDelivered();
      if (context.getApplicationContext() instanceof JevonsApp app) app.deliverHandsFree(this);
    }
  }

  /** app.on_lifecycle, once per change. */
  void lifecycle(String state) {
    if (state.equals(lifecycle))
      return;
    lifecycle = state;
    if (ACTIVE.equals(state)) apk.opened();
    emitLifecycle();
    if (!ACTIVE.equals(state) && !backgroundAudio())
      stopAudio();
    WakeService.front(heardPhrases, ACTIVE.equals(state));
    if (ACTIVE.equals(state))
      retryListen();
    followServedBundle();
  }

  /** The window has the keys again: a microphone start refused while it did not can run now. */
  void retryListen() {
    WakeService.retry(context);
  }

  /**
   * app.on_notification(id, ev): ev is {id}, with {action, text?} when a button was pressed or a
   * reply typed. The id comes first, as it always did, so an older bundle hears what it expects.
   */
  void notificationOpened(String id, Map<String, Object> ev) {
    if (vm == null) {
      pendingNotification = id;
      pendingNotificationEvent = ev;
    } else
      emit("on_notification", id, ev == null ? map("id", id) : ev);
  }
  void powerChanged() {
    if (vm == null)
      return;
    Map<String, Object> now = power.snapshot();
    String encoded = json(now);
    if (encoded.equals(lastPower))
      return;
    lastPower = encoded;
    emit("on_power", now);
  }
  Object host(String name, Object[] args) {
    // Media may travel as file handles either way.
    if (args.length > 0 && TAKES_MEDIA.contains(name))
      args[0] = surface.files.inflate(args[0]);
    wantsHandles = args.length > 0 && yes(obj(args[0]).get("handles"));
    Object a = args.length > 0 ? args[0] : null, b = args.length > 1 ? args[1] : null;
    switch (name) {
      case "legacy_composer":
        if (legacyComposer != null && "retire".equals(a)) {
          secrets.setLater("session", null, null);
          preferences.edit().remove(OLD_DRAFT).apply();
          legacyComposer = null;
        }
        return legacyComposer;
      case "pref":
        try {
          return decode(preferences.getString(str(a), "null"));
        } catch (Exception e) {
          return null;
        }
      case "set_pref":
        // set_pref(key, nil) forgets the key, as on iOS.
        if (b == null)
          preferences.edit().remove(str(a)).apply();
        else
          preferences.edit().putString(str(a), json(b)).apply();
        return null;
      case "now":
        return now();
      case "connection":
        return map("url", origin(), "failed", s(status, "state").equals("failed"),
            "has_pad_token", secrets.has("pad-token"));
      case "screen":
        return surface.ui.screen();
      case "invalidate":
        return null;
      case "keyboard":
        if (ui != null)
          main.post(() -> {
            if (ui != null)
              ui.keyboard(yes(a));
          });
        return null;
      case "request":
        request(str(a), str(b), args.length > 2 ? args[2] : null,
            args.length > 3 && args[3] instanceof Luau.Fn ? (Luau.Fn) args[3] : null);
        return null;
      case "refresh":
        main.post(this::refresh);
        return null;
      case "retry":
        connected = false;
        main.post(this::reconnect);
        return null;
      case "set_pad_token": {
        // host.set_pad_token(token, cb): the token is in use at once, and the Keystore write,
        // which takes about half a second on a wiped device where a handler has 250 ms, runs on
        // its own thread. cb({stored}) says whether it was kept; when it was not, the token
        // lasts until the app quits (🎯T1461).
        Answer answer = new Answer(b);
        secrets.setLater("pad-token", a == null ? null : str(a),
            kept -> answer.send(map("stored", kept)));
        // Unpaired or paired anew: what the old pairing fetched goes with it.
        apk.reset();
        localWifi.forget();
        if (a == null) regions.watch(Collections.emptyList());
        if (a == null) fixes.stop();
        generation++;
        cancelDownload();
        if (a == null) pairedHash = "";
        refreshing = false;
        main.post(() -> {
          if (chatReplica != null)
            chatReplica.reconnect();
          connected = false;
          refresh();
          device.reconnect();
          syncChat();
          followServedBundle();
        });
        return true;
      }
      case "keychain_get": {
        // host.keychain_get(name, cb): cb({value}). Without cb it waits for the Keystore, which
        // a handler must not: kept for modules written before the callback form.
        if (!(b instanceof Luau.Fn))
          return secrets.get("module." + str(a));
        Answer answer = new Answer(b);
        secrets.getLater("module." + str(a), found -> {
          if (found instanceof RuntimeException)
            answer.error(str(((RuntimeException) found).getMessage()));
          else
            answer.send(found == null ? map() : map("value", found));
        });
        return null;
      }
      case "keychain_set":
      case "keychain_delete": {
        // host.keychain_set(name, value, cb) and host.keychain_delete(name, cb): cb({stored}).
        boolean delete = name.equals("keychain_delete");
        Answer answer = new Answer(delete ? b : args.length > 2 ? args[2] : null);
        secrets.setLater("module." + str(a), delete || b == null ? null : str(b),
            kept -> answer.send(map("stored", kept)));
        return null;
      }
      case "open_connection":
        main.post(() -> action("connection.open", null));
        return null;
      case "event":
        event(str(a), str(b), args.length > 2 ? args[2] : map());
        return null;
      case "log":
        // The record is on the owner's own Mac; tokens are blanked by value (HostLog).
        HostLog.module(args);
        return null;
      case "after": {
        int token = nextTimer++;
        Luau owner = vm;
        Luau.Fn fn = (Luau.Fn) b;
        Runnable timer = () -> {
          timers.remove(token);
          if (owner == vm) {
            typed.settle();
            try {
              owner.invoke(fn);
            } catch (RuntimeException e) {
              fail("timer", e);
            } finally {
              owner.release(fn);
            }
            update();
          }
        };
        timers.put(token, new PendingTimer(owner, fn, timer));
        main.postDelayed(timer, delayMillis(num(a, 0)));
        return token;
      }
      case "cancel": {
        cancelTimer((int) num(a, 0));
        return null;
      }
      case "clipboard": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> mediaRequests.readClipboard(options, answer));
        return null;
      }
      case "clipboard_peek":
        return mediaRequests.peekClipboard();
      case "set_clipboard": {
        Answer answer = new Answer(b);
        Map<String, Object> content = obj(a);
        main.post(() -> mediaRequests.writeClipboard(content, answer));
        return null;
      }
      case "read_image": {
        Answer answer = new Answer(args.length > 2 ? args[2] : b);
        File file = surface.files.file(a);
        Map<String, Object> options = b instanceof Map ? obj(b) : map();
        mediaRequests.readImage(file, options, answer);
        return null;
      }
      case "take_photo": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> mediaRequests.takePhoto(options, answer));
        return null;
      }
      case "pick_photo": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> mediaRequests.pickPhoto(options, answer));
        return null;
      }
      case "capture_view": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> screenshots.captureView(options, answer));
        return null;
      }
      case "latest_screenshot": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> screenshots.latest(options, answer));
        return null;
      }
      case "read_screenshot": {
        Answer answer = new Answer(args.length > 2 ? args[2] : b);
        String id = str(a);
        Map<String, Object> options = obj(b);
        main.post(() -> screenshots.read(id, options, answer));
        return null;
      }
      case "screenshot_access": {
        Answer answer = new Answer(a);
        main.post(() -> screenshots.requestAccess(answer));
        return null;
      }
      case "scan_document":
        // No platform scanner without Google Play services' ML Kit (not a dependency).
      {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        main.post(() -> answer.error(UNAVAILABLE));
        return null;
      }
      case "share": {
        Answer answer = new Answer(b);
        Map<String, Object> options = obj(a);
        main.post(() -> mediaRequests.share(options, answer));
        return null;
      }
      case "save_file": {
        Answer answer = new Answer(b);
        Map<String, Object> file = obj(a);
        main.post(() -> mediaRequests.saveFile(file, answer));
        return null;
      }
      case "open_file": {
        Answer answer = new Answer(b instanceof Luau.Fn ? b : a);
        Map<String, Object> options = obj(a);
        main.post(() -> mediaRequests.openFile(options, answer));
        return null;
      }
      case "capture_keys":
        surface.captureKeys(list(a));
        return null;
      case "adjust_volume":
        HardwareKeys.adjustVolume(context, num(a, 0));
        return null;
      case "haptic":
        if (a instanceof Map)
          surface.haptic(obj(a));
        else if (requests.activity != null && Haptics.available(context))
          Haptics.play(requests.activity.getWindow().getDecorView(), str(a));
        return null;
      case "play_audio": {
        Answer answer = new Answer(b);
        Map<String, Object> source = obj(a);
        if (source.get("speech") instanceof Map) {
          // host.play_audio({speech = {thread, message} | {sample = true, voice}}): the reply's
          // first paragraph, fetched by this host from the speech provider with a credential the
          // service issues for it (DirectVoice). Luau never sees the credential or the request.
          Map<String, Object> what = obj(source.get("speech"));
          postAudio(answer, () -> audio.playFetched(() -> DirectVoice.speech(this, what), answer));
          return null;
        }
        postAudio(answer, () -> audio.play(source, answer));
        return null;
      }
      case "stop_audio":
        main.post(audio::stop);
        return null;
      case "listen": {
        if (apk.committing()) {
          main.post(() -> emit("on_speech", map("error", UNAVAILABLE)));
          return null;
        }
        // The always-open microphone (host.phrases) lets go before this listen opens its own.
        WakeService.stepAside();
        Map<String, Object> options = obj(a);
        if (yes(options.get("hosted"))) {
          // host.listen({hosted = true, topic?, thread?}): the daemon's hosted recognition, never the
          // platform's recogniser as a fallback.
          postAudio(null, () -> {
            if (!HostedSpeech.available(context)) {
              emit("on_speech", map("error", UNAVAILABLE));
              return;
            }
            speech.close();
            hosted.listen(options);
          });
          return null;
        }
        postAudio(null, () -> {
          hosted.close();
          speech.listen(options);
        });
        return null;
      }
      case "background_audio":
        if (args.length == 0)
          return map("held", backgroundAudio(), "interrupted", ConversationService.interrupted(this));
        if (a == null) {
          if (b instanceof String tone && backgroundAudio() && audioAllowed())
            AudioSession.finalTone(tone);
          ConversationService.end(this);
          return false;
        }
        return ConversationService.begin(this, obj(a));
      case "prepare_listen": {
        // host.prepare_listen(on): Luau says a direct dictation is likely now (the chat is
        // showing, hosted dictation chosen, nothing else using the microphone) or no longer is.
        // The host tells the service, which keeps a key ready on the Mac (DirectVoice.Ahead):
        // no key comes to the device ahead of a tap, and Luau never sees one.
        boolean on = yes(a);
        main.post(() -> hosted.ahead.want(on));
        return null;
      }
      case "stop_listening":
        main.post(() -> {
          speech.stop();
          hosted.stop();
        });
        return null;
      case "speak": {
        Answer answer = new Answer(b);
        Map<String, Object> options = obj(a);
        postAudio(answer, () -> speaker.speak(options, answer));
        return null;
      }
      case "stop_speaking":
        main.post(speaker::stop);
        return null;
      case "voices": {
        Answer answer = new Answer(a);
        main.post(() -> speaker.voices(answer));
        return null;
      }
      case "notify": {
        Answer answer = new Answer(b);
        Map<String, Object> options = obj(a);
        main.post(() -> notifications.notify(options, answer));
        return null;
      }
      case "allow_notifications": {
        Answer answer = new Answer(a);
        main.post(() -> notifications.allow(answer));
        return null;
      }
      case "power":
        return power.snapshot();
      case "wifi_network":
        localWifi.network(new Answer(a));
        return null;
      case "secret_answer": {
        Answer answer = new Answer(b);
        SecretAnswer.Ask ask = new SecretAnswer.Ask(obj(a));
        main.post(() -> answerSecret(ask, answer));
        return null;
      }
      case "wifi_credential":
        localWifi.credential(new Answer(a));
        return null;
      case "wifi_join": {
        Answer answer = new Answer(b);
        Map<String, Object> options = obj(a);
        main.post(() -> localWifi.join(options, answer));
        return null;
      }
      case "wifi_module":
        localWifi.module(obj(a), new Answer(b));
        return null;
      case "wifi_leave":
        // The passphrase now, on this thread; the network on main.
        localWifi.forget();
        main.post(localWifi::leave);
        return null;
      case "wifi_find":
        localWifi.find(obj(a), new Answer(b));
        return null;
      case "region_watch":
        return regions.watch(list(a));
      case "fix_burst":
        return regions.burst(num(a, 0));
      case "fix_watch":
        return fixes.watch(num(a, 0), num(b, 0));
      case "location_start":
        return liveLocation.startFixes(obj(a));
      case "location_stop":
        liveLocation.stopFixes();
        return null;
      case "random_bytes":
        return liveLocation.randomBytes(a);
      case "live_location_start": {
        Answer answer = new Answer(b);
        liveLocation.startShare(obj(a), answer);
        return null;
      }
      case "live_location_stop":
        liveLocation.stopShare(new Answer(a instanceof Luau.Fn ? a : b));
        return null;
      case "live_location_offer":
        liveLocation.offer(new Answer(a instanceof Luau.Fn ? a : b));
        return null;
      case "live_location_position":
        return liveLocation.publishedPosition(str(a));
      case "live_location_readers":
        return liveLocation.readers();
      case "live_location":
        return liveLocation.status();
      case "live_location_notice":
        liveLocation.notice(str(a));
        return null;
      case "contacts_match":
        return liveLocation.contactsMatch(str(a));
      case "request_id":
        return UUID.randomUUID().toString();
      case "keyed_hash":
        return KeyedHash.of(secrets, str(a));
      case "apk_update":
        if ("act".equals(a)) apk.act();
        return apk.info();
      case "pad_state":
        if (!(a instanceof String key) || key.isBlank())
          throw new IllegalArgumentException("Expected a pad state key");
        if (key.equals("dictating"))
          busyState.dictating(b != null);
        else if (!key.equals("permission") && !key.equals("visibility") && !key.startsWith("request/"))
          return false;
        device.state(key, b);
        return true;
      case "device_schema": {
        List<String> statements = new ArrayList<>();
        for (Object o : list(a))
          statements.add(str(o));
        if (!(b instanceof Luau.Fn done))
          return device.schema(statements);
        // Opening the database over new tables is never waited for inside a handler.
        Luau owner = vm;
        device.schemaLater(statements, why -> answer(owner, done, why == null, why));
        return true;
      }
      case "device_exec":
        return device.exec(str(a), b == null ? new Object[0] : list(b).toArray());
      case "device_query":
        return new ArrayList<Object>(device.query(str(a), b == null ? new Object[0] : list(b).toArray()));
      case "chat_info":
        return chatReplica == null ? null : chatReplica.info();
      case "chat_query": {
        if (chatReplica == null)
          throw new IllegalStateException("no chat replica on this host");
        try {
          return new ArrayList<Object>(chatReplica.query(str(a), list(b).toArray()));
        } catch (java.io.IOException problem) {
          throw new IllegalArgumentException("chat_query: " + problem.getMessage());
        }
      }
      case "measure_text": {
        // host.measure_text(text, style, max_width?): {width, height, lines, baseline}. As a
        // text op draws it; with style.node = true, as a `text` node of that style is laid out.
        Map<String, Object> style = obj(b);
        double room = args.length > 2 && args[2] instanceof Number ? num(args[2], 0) : n(style, "width", 0);
        if (yes(style.get("node")) && ui instanceof PadViews) {
          Map<String, Object> node = new LinkedHashMap<>(style);
          node.put("type", "text");
          node.put("text", str(a));
          return ((PadViews) ui).measure(node, room > 0 ? map("max_width", room) : map());
        }
        return DisplayList.measureText(str(a), style, room);
      }
      default:
        return surface.call(name, args);
    }
  }
}
