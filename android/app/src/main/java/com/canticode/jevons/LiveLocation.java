// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.hardware.Sensor;
import android.hardware.SensorManager;
import android.hardware.TriggerEvent;
import android.hardware.TriggerEventListener;
import android.location.Location;
import android.location.LocationManager;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.os.ResultReceiver;
import android.os.SystemClock;
import android.provider.ContactsContract;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;
import okhttp3.MediaType;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;

/**
 * Live location on the Fold (docs/design/live-location.md).
 *
 * <p>The host holds the share secret, the write token and the link. Luau
 * starts, stops, offers the share sheet, and sees results: a public id, a
 * deadline, and whether sharing is on. The create key never reaches the
 * phone: the Mac mints each share (POST /v1/location/create) and keeps the
 * write token so any device can stop it. A lost phone therefore cannot
 * start a new share. Only a version-bound self-update may carry the
 * publishing credential across process death. No link or location is kept.
 *
 * <p>Fixes go sealed from this host to the public relay. They are not
 * sqlpipe rows. Luau may hear a fix as an event; it never seals or
 * publishes.
 */
final class LiveLocation {
  static final String CREATE_PATH = "/v1/location/create";
  static final String LAB_FIX_FILE = "lab-location.json";
  static final String FAMILY_ORIGIN = "https://share-relay.open-share-host.workers.dev";
  static final String SHARE_WORDS = "My live location: ";
  private static final long CALL_MS = 15_000;
  /** close() is on the main thread; a missed DELETE is recovered on the next start. */
  private static final long CLOSE_MS = 3_000;
  /** How often the tick looks at what is due. Nothing goes out unless something is. */
  private static final long TICK_MS = 5_000;
  private static final String WAKE_TAG = "Jevons:live-location";
  private static final MediaType JSON = MediaType.get("application/json");

  interface Events {
    void fix(Map<String, Object> ev);
    void share(Map<String, Object> ev);
  }

  private final PadSession session;
  private final Events events;
  private final Handler main = new Handler(Looper.getMainLooper());
  private final ExecutorService worker = Executors.newSingleThreadExecutor(task -> {
    Thread thread = new Thread(task, "live-location");
    thread.setDaemon(true);
    return thread;
  });
  /** Relay calls carry no pad token. */
  private final OkHttpClient relayHttp = new OkHttpClient.Builder()
      .callTimeout(CALL_MS, java.util.concurrent.TimeUnit.MILLISECONDS)
      .followRedirects(false)
      .followSslRedirects(false)
      .build();
  private final LocationRate rate = new LocationRate();
  private final Runnable tick = this::onTick;
  private final Runnable labTick = this::onLabTick;

  private volatile LiveLocSeal.Share share;
  private volatile String origin, link, recipient;
  private String requestId = "";
  private volatile long until, seq;
  private volatile boolean running, publishing, starting;
  /** Incremented on the main thread for every start and stop, so a mint that returns late cannot publish. */
  private volatile int shareGen;
  private int fixesGen;
  private Location last;
  /** What the platform is asked for now, so an unchanged ask is not made again. */
  private double askedS;
  private boolean sending;
  /** Steady seconds: when the relay last answered for this share, and when it was last asked. */
  private double heardAt, askedAt;
  /**
   * The first of a run of failures is logged, not each one. It is also the fact the owner sees
   * (status): uploads are failing now, and uploadedAt is when the relay last answered, in wall
   * clock milliseconds, 0 before it has. Neither holds a position, a token or the link.
   */
  private volatile boolean failing;
  private volatile long uploadedAt;
  /**
   * Held while fixes run. With the CPU asleep neither the tick nor a request in flight would
   * run, and the relay forgets a share it does not hear about (LocationRate.KEEP_ALIVE_S).
   */
  private PowerManager.WakeLock awake;
  private Sensor motion;
  private boolean armed;
  private final TriggerEventListener setOff = new TriggerEventListener() {
    @Override
    public void onTrigger(TriggerEvent event) {
      armed = false;
      if (!running)
        return;
      rate.setOff(now());
      look();
    }
  };

  LiveLocation(PadSession session, Events events) {
    this.session = session;
    this.events = events;
  }

  // A self-update is the only process boundary a publisher can cross.
  // Give the next APK only the publishing key and write capability, never
  // the link secret or a fix. A normal startup cannot resume a share.
  private static final String HANDOFF = "location-update";
  private static final long RELAY_LIFETIME_MS = 70_000;

  String updateHold() {
    if (starting)
      return "starting a location share";
    if (publishing
        && session.context.checkSelfPermission(Manifest.permission.ACCESS_BACKGROUND_LOCATION)
            != PackageManager.PERMISSION_GRANTED)
      return "location share needs the foreground";
    return null;
  }

  void clearHandoff() {
    if (session.secrets.has(HANDOFF))
      session.secrets.set(HANDOFF, null);
  }

  void handoff(long version) {
    if (!publishing)
      return;
    session.secrets.set(HANDOFF,
        json(map("version", version, "at", System.currentTimeMillis(), "until", until, "origin", origin,
            "recipient", recipient, "request", requestId, "id", share.id, "key",
            LiveLocSeal.B64.encodeToString(share.key), "write", share.write, "seq", seq)));
  }

  void discardMissedHandoff() {
    if (!session.secrets.has(HANDOFF) || session.apk.committing())
      return;
    clearHandoff();
    session.event("client.apk", "Android update: window opened before location handoff", map());
    session.apk.shareStopped();
  }

  void resumeHandoff() {
    if (!session.secrets.has(HANDOFF))
      return;
    try {
      var h = obj(decode(session.secrets.get(HANDOFF)));
      clearHandoff();
      long now = System.currentTimeMillis(), age = now - (long) n(h, "at", 0);
      long end = (long) n(h, "until", 0);
      if ((long) n(h, "version", 0) != BuildConfig.VERSION_CODE || age < 0 || age >= RELAY_LIFETIME_MS
          || end <= now || !allowedOrigin(s(h, "origin")) || !session.secrets.has("pad-token"))
        throw new IllegalStateException();
      origin = s(h, "origin");
      share = new LiveLocSeal.Share(null, s(h, "id"), s(h, "write"), LiveLocSeal.B64D.decode(s(h, "key")));
      HostLog.secret(share.write);
      HostLog.secret(s(h, "key"));
      recipient = s(h, "recipient");
      requestId = s(h, "request");
      until = end;
      seq = (long) n(h, "seq", 0);
      publishing = true;
      heardAt = askedAt = now();
      int gen = ++shareGen;
      String denied = beginFixes(error -> {
        if (gen != shareGen)
          return;
        if (error != null)
          resumeFailed();
        else
          events.share(status());
      });
      if (denied != null)
        resumeFailed();
    } catch (Exception bad) {
      resumeFailed();
    }
  }

  private void resumeFailed() {
    session.event("client.apk", "Android update: could not resume location", map());
    session.apk.shareStopped();
    stopShare(null);
  }

  void close() {
    stopShare(null);
    worker.shutdown();
    try {
      if (!worker.awaitTermination(CLOSE_MS, java.util.concurrent.TimeUnit.MILLISECONDS))
        worker.shutdownNow();
    } catch (InterruptedException interrupted) {
      worker.shutdownNow();
      Thread.currentThread().interrupt();
    }
  }

  // Read from the authenticated replica here. A bundle cannot choose an
  // arbitrary recipient for the read key.
  List<Object> readers() {
    List<Object> out = new ArrayList<>();
    if (!publishing || share == null || session.chatReplica == null || until <= System.currentTimeMillis())
      return out;
    try {
      for (var row : session.chatReplica.query("SELECT public_key FROM location_viewer", new Object[0])) {
        String reader = s(row, "public_key");
        if (!grants.containsKey(reader))
          grants.put(reader, LiveLocSeal.wrapReader(share, until, reader));
        out.add(map("reader", reader, "envelope", grants.get(reader), "id", share.id));
      }
    } catch (Exception unavailable) {
      // Older services have no viewers. Publication and Stop are independent.
      return null;
    }
    return out;
  }

  private final Map<String, String> grants = new java.util.HashMap<>();
  private LiveLocSeal.Message published;

  Map<String, Object> status() {
    Map<String, Object> out = map("on", publishing, "signal_self", true, "signal_wife", true,
        "until", until, "every", rate.sampleS(now()),
        "uploaded_at", uploadedAt, "failing", failing);
    out.put("request_id", requestId);
    if (share != null)
      out.put("id", share.id);
    if (recipient != null)
      out.put("recipient", recipient);
    return out;
  }

  // Only the foreground card needs this. Never include the fix in a
  // lifecycle event or the status used to schedule background work.
  Map<String, Object> publishedPosition(String id) {
    if (!publishing || published == null || share == null || !share.id.equals(id)
        || !PadSession.ACTIVE.equals(session.lifecycle) || System.currentTimeMillis() >= until)
      return null;
    return map("lat", published.lat, "lon", published.lon, "acc", published.accuracy,
        "at", published.at, "every", published.every, "seq", published.seq);
  }

  /** host.random_bytes(n): n cryptographically random bytes, as a list of 0–255. */
  List<Object> randomBytes(Object n) {
    int count = (int) num(n, 0);
    byte[] bytes = LiveLocSeal.randomBytes(count);
    List<Object> out = new ArrayList<>(bytes.length);
    for (byte b : bytes)
      out.add(b & 0xff);
    return out;
  }

  /**
   * host.location_start({until_ms}): fixes while a share runs. Luau does
   * not choose the rate (LocationRate does).
   */
  Map<String, Object> startFixes(Map<String, Object> options) {
    long end = (long) n(options, "until_ms", 0);
    if (end > 0)
      until = end;
    String why = beginFixes(error -> {
      if (error != null)
        events.fix(map("error", error));
    });
    return why == null ? map("starting", true) : map("error", why);
  }

  void stopFixes() {
    fixesGen++;
    running = false;
    last = null;
    rate.reset();
    main.removeCallbacks(tick);
    main.removeCallbacks(labTick);
    askedS = 0;
    sending = failing = false;
    uploadedAt = 0;
    if (armed)
      session.context.getSystemService(SensorManager.class).cancelTriggerSensor(setOff, motion);
    armed = false;
    if (awake != null && awake.isHeld())
      awake.release();
    session.sampler.share(0, null);
    session.context.stopService(new Intent(session.context, LocationService.class));
    android.app.NotificationManager notes = session.context.getSystemService(android.app.NotificationManager.class);
    if (notes != null)
      notes.cancel(LocationService.NOTICE);
  }

  /**
   * host.live_location_start({recipient, until_ms}, cb): mint on the Mac,
   * start publishing, answer {id, until} with no secret.
   */
  void startShare(Map<String, Object> options, PadSession.Answer answer) {
    // The two roles the Mac can send a link to. Empty: the owner hands the
    // link on through the share sheet. Wife only when the owner asked here.
    String role = Boolean.TRUE.equals(options.get("signal_self")) ? "self"
        : Boolean.TRUE.equals(options.get("signal_wife")) ? "wife" : "";
    String request = s(options, "request_id");
    String who = s(options, "recipient").trim();
    long now = System.currentTimeMillis();
    long end = request.isEmpty() ? (long) n(options, "until_ms", 0)
                                 : now + (long) n(options, "duration_ms", 0);
    if (!request.isEmpty() && !"self".equals(role)) {
      // A request from the Mac is for Note to Self only. A share with the
      // owner's wife starts only from the owner's words on this phone.
      answer.error("A requested share goes to your Note to Self.");
      return;
    }
    if (who.isEmpty() || who.length() > 200) {
      answer.send(map("error", "Name who this share is for."));
      return;
    }
    if (end < now + 5 * 60_000L || end > now + 24 * 60 * 60_000L) {
      answer.send(map("error", "A share lasts from five minutes to a day."));
      return;
    }
    if (publishing || starting) {
      answer.send(map("error", "A share is already running."));
      return;
    }
    // The previous share's last fix and its cadence die with it.
    last = null;
    rate.reset();
    // A replicated request may already be cancelled. Wait for the Mac's
    // authenticated mint before collecting any fixes for it.
    if (!permitted()) {
      // Luau asks before it starts (liveloc.luau); this is only the backstop. Without
      // location at all, the owner's next step is to open Jevons and answer its prompt,
      // not the Allow-all-the-time page, which Settings offers only after this.
      if (!request.isEmpty())
        LocationService.askToOpen(session.context);
      answer.send(map("error", PadSession.DENIED));
      return;
    }
    LocationService.clearOpenNotice(session.context);
    until = end;
    recipient = who;
    requestId = request;
    starting = true;
    final int gen = ++shareGen;
    worker.execute(() -> {
      LiveLocSeal.Share made = null;
      String relay = null;
      try {
        made = LiveLocSeal.create();
        HostLog.secret(made.write);
        HostLog.secret(LiveLocSeal.B64.encodeToString(made.secret));
        byte[] wait = LiveLocSeal.seal(made, LiveLocSeal.Message.waiting(end));
        Map<String, Object> minted = mint(made, end, wait, request, role);
        relay = s(minted, "origin");
        if (relay.isEmpty())
          throw new IOException(s(minted, "problem").isEmpty()
              ? "The Mac could not start the share." : s(minted, "problem"));
        if (!allowedOrigin(relay))
          throw new IOException("The location host is not the agreed HTTPS address.");
        final LiveLocSeal.Share mintedShare = made;
        final String mintedOrigin = relay;
        String sealed = role.isEmpty() ? "" : LiveLocSeal.signalSecret(made, role, end, LiveLocSeal.randomBytes(12));
        main.post(() -> finishStart(gen, mintedShare, mintedOrigin, end, sealed, answer));
      } catch (Exception problem) {
        final LiveLocSeal.Share failed = made;
        final String failedOrigin = relay;
        final String message = problem.getMessage();
        main.post(() -> failStart(gen, failed, failedOrigin, message, answer));
      }
    });
  }

  private void finishStart(int gen, LiveLocSeal.Share made, String relay, long end,
      String sealed, PadSession.Answer answer) {
    if (gen != shareGen) {
      dropLater(relay, made);
      answer.send(map("error", "The share was stopped."));
      return;
    }
    // Android accepts the start and promotes the service in separate
    // calls. Neither a position nor a Signal envelope may leave before
    // promotion succeeds, for a local share or a requested one.
    String denied = beginFixes(error -> {
      if (error != null || gen != shareGen)
        failStart(gen, made, relay, error, answer);
      else
        publishShare(made, relay, end, sealed, answer);
    });
    if (denied != null)
      failStart(gen, made, relay, denied, answer);
  }

  private void publishShare(LiveLocSeal.Share made, String relay, long end, String sealed,
      PadSession.Answer answer) {
    share = made;
    origin = relay;
    link = made.link(relay);
    HostLog.secret(link);
    seq = 0;
    publishing = true;
    starting = false;
    // The mint has just put this share on the relay.
    heardAt = askedAt = now();
    uploadedAt = System.currentTimeMillis();
    failing = false;
    sendWhatIsDue();
    answer.send(map("id", made.id, "until", end, "sealed_secret", sealed));
    events.share(status());
  }

  private void failStart(int gen, LiveLocSeal.Share made, String relay, String message,
      PadSession.Answer answer) {
    dropLater(relay, made);
    if (gen != shareGen) {
      answer.send(map("error", message == null ? "The share could not start." : message));
      return;
    }
    boolean background = REFUSED.equals(message) && !requestId.isEmpty()
        && !PadSession.ACTIVE.equals(session.lifecycle)
        && session.context.checkSelfPermission(Manifest.permission.ACCESS_BACKGROUND_LOCATION)
            != PackageManager.PERMISSION_GRANTED;
    if (background)
      LocationService.askForLocation(session.context);
    starting = false;
    stopFixes();
    requestId = "";
    share = null;
    link = null;
    origin = null;
    publishing = false;
    answer.send(map("error", message == null ? "The share could not start." : message,
        "refused", REFUSED.equals(message), "background_location", background));
  }

  private void dropLater(String relay, LiveLocSeal.Share made) {
    if (made == null || !allowedOrigin(relay))
      return;
    try {
      worker.execute(() -> dropShare(relay, made));
    } catch (RuntimeException closed) {
      // close() already bounded the wait; the Mac still holds the write token.
    }
  }

  void stopShare(PadSession.Answer answer) {
    clearHandoff();
    shareGen++;
    requestId = "";
    starting = false;
    grants.clear();
    published = null;
    LiveLocSeal.Share had = share;
    String host = origin;
    publishing = false;
    share = null;
    link = null;
    origin = null;
    recipient = null;
    seq = 0;
    last = null;
    rate.reset();
    stopFixes();
    worker.execute(() -> {
      if (had != null && host != null)
        dropShare(host, had);
      if (answer != null)
        main.post(() -> answer.send(map("stopped", true)));
      main.post(() -> events.share(status()));
    });
  }

  private void dropShare(String host, LiveLocSeal.Share had) {
    if (had == null || !allowedOrigin(host))
      return;
    try {
      relay("DELETE", host, had.id, had.write, null, null);
    } catch (IOException | RuntimeException ignored) {
      // The Mac retries the stop from the fact; a failed DELETE is not silent there.
    }
  }

  /**
   * host.live_location_notice(kind): "open" posts the notice that sends the owner into Jevons
   * to answer its location prompt, for a request that arrived while the app was behind.
   * "clear" takes it down.
   */
  void notice(String kind) {
    if ("open".equals(kind))
      LocationService.askToOpen(session.context);
    else if ("clear".equals(kind))
      LocationService.clearOpenNotice(session.context);
  }

  /** host.live_location_offer(cb): Android's share sheet, with the host-held link. */
  void offer(PadSession.Answer answer) {
    String held = link;
    if (held == null) {
      answer.send(map("error", "No share is running."));
      return;
    }
    session.mediaRequests.share(map("items", List.of(map("text", SHARE_WORDS + held))), answer);
  }

  /** host.contacts_match(name): display names that contain the spoken name, if contacts are allowed. */
  Map<String, Object> contactsMatch(String name) {
    if (session.context.checkSelfPermission(Manifest.permission.READ_CONTACTS)
        != PackageManager.PERMISSION_GRANTED)
      return map("error", PadSession.DENIED);
    String want = name == null ? "" : name.trim();
    if (want.isEmpty())
      return map("matches", List.of());
    List<Object> matches = new ArrayList<>();
    try (Cursor cursor = session.context.getContentResolver().query(
        ContactsContract.Contacts.CONTENT_URI,
        new String[] {ContactsContract.Contacts.DISPLAY_NAME_PRIMARY},
        ContactsContract.Contacts.DISPLAY_NAME_PRIMARY + " LIKE ?",
        new String[] {"%" + want + "%"},
        ContactsContract.Contacts.DISPLAY_NAME_PRIMARY + " ASC")) {
      if (cursor != null) {
        while (cursor.moveToNext() && matches.size() < 8) {
          String display = cursor.getString(0);
          if (display != null && !display.isBlank())
            matches.add(display);
        }
      }
    } catch (RuntimeException problem) {
      return map("error", PadSession.UNAVAILABLE);
    }
    return map("matches", matches);
  }

  private boolean permitted() {
    return session.context.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION)
        == PackageManager.PERMISSION_GRANTED
        || session.context.checkSelfPermission(Manifest.permission.ACCESS_COARSE_LOCATION)
            == PackageManager.PERMISSION_GRANTED;
  }

  private static final String REFUSED = "Open Jevons on the phone and try sharing again.";

  private String beginFixes(Consumer<String> done) {
    if (!permitted())
      return PadSession.DENIED;
    int gen = ++fixesGen;
    ResultReceiver result = new ResultReceiver(main) {
      @Override
      protected void onReceiveResult(int code, Bundle ignored) {
        if (gen != fixesGen) {
          done.accept("The share was stopped.");
          return;
        }
        String error = code == LocationService.READY ? collectFixes() : REFUSED;
        if (error != null)
          stopFixes();
        done.accept(error);
      }
    };
    try {
      session.context.startForegroundService(new Intent(session.context, LocationService.class)
          .putExtra(LocationService.RESULT, result));
      return null;
    } catch (RuntimeException refused) {
      HostLog.w("LiveLocation", "location start refused: " + refused.getClass().getSimpleName());
      return REFUSED;
    }
  }

  private String collectFixes() {
    if (!permitted())
      return PadSession.DENIED;
    running = true;
    stayAwake();
    main.removeCallbacks(tick);
    main.postDelayed(tick, TICK_MS);
    if (labFix() != null) {
      main.removeCallbacks(labTick);
      main.post(labTick);
      return null;
    }
    LocationManager lm = session.context.getSystemService(LocationManager.class);
    if (lm == null)
      return PadSession.UNAVAILABLE;
    look();
    return null;
  }

  private static double now() {
    return SystemClock.elapsedRealtime() / 1000.0;
  }

  private void stayAwake() {
    if (awake == null) {
      PowerManager power = session.context.getSystemService(PowerManager.class);
      if (power == null)
        return;
      awake = power.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, WAKE_TAG);
      awake.setReferenceCounted(false);
    }
    // A share lasts a day at most; the bound covers one whose end was missed.
    awake.acquire(until > 0 ? Math.max(1, until - System.currentTimeMillis()) + 60_000L
                            : 24 * 60 * 60_000L);
  }

  /** Ask the platform for fixes as often as the rule wants them, and watch for setting off. */
  private void look() {
    LocationManager lm = session.context.getSystemService(LocationManager.class);
    if (!running || lm == null)
      return;
    double want = rate.sampleS(now());
    // Each new ask restarts the provider's clock, so a small change is not worth one.
    if (askedS == 0 || want < askedS / 1.3 || want > askedS * 1.3
        || want != askedS && want == LocationRate.SAMPLE_MAX_S) {
      askedS = want;
      if (!session.sampler.share(want, this::onFix)) askedS = 0;
    }
    if (armed || want < LocationRate.SAMPLE_MAX_S)
      return;
    SensorManager sensors = session.context.getSystemService(SensorManager.class);
    if (motion == null && sensors != null)
      motion = sensors.getDefaultSensor(Sensor.TYPE_SIGNIFICANT_MOTION);
    if (motion != null)
      armed = sensors.requestTriggerSensor(setOff, motion);
  }

  private void onTick() {
    if (!running || ended())
      return;
    look();
    sendWhatIsDue();
    keepAlive();
    main.postDelayed(tick, TICK_MS);
  }

  private boolean ended() {
    if (until <= 0 || System.currentTimeMillis() < until)
      return false;
    stopShare(null);
    return true;
  }

  private void onLabTick() {
    if (!running || ended())
      return;
    Location fake = labFix();
    if (fake != null)
      onFix(fake);
    main.postDelayed(labTick, (long) (rate.sampleS(now()) * 1000));
  }

  private void onFix(Location location) {
    if (!running || !rate.note(location.getLatitude(), location.getLongitude(),
        location.getAccuracy(), location.getElapsedRealtimeNanos() / 1e9))
      return;
    last = location;
    Map<String, Object> ev = map(
        "lat", location.getLatitude(),
        "lon", location.getLongitude(),
        "acc", (double) location.getAccuracy(),
        "at", location.getTime() > 0 ? location.getTime() : System.currentTimeMillis(),
        "every", rate.sampleS(now()));
    events.fix(ev);
    look();
    sendWhatIsDue();
  }

  /** One send at a time. One that fails is still due, so the next look sends the newest fix. */
  private void sendWhatIsDue() {
    LiveLocSeal.Share held = share;
    String host = origin;
    if (session.apk.committing() || sending || !publishing || held == null || host == null || last == null || !rate.due(now()))
      return;
    Location location = last;
    long next = seq + 1;
    seq = next;
    sending = true;
    int every = rate.every(now());
    // What is sent now is what the next distance is measured from, even if a newer fix
    // arrives while it is on its way.
    LocationRate.Mark mark = rate.mark(now());
    var fix = LiveLocSeal.Message.fix(next,
        location.getLatitude(), location.getLongitude(), location.getAccuracy(),
        location.getTime() > 0 ? location.getTime() : System.currentTimeMillis(), until, every);
    ask(held, host, "PUT", () -> LiveLocSeal.seal(held, fix),
        took -> {
          sending = false;
          if (took) {
            rate.sent(mark);
            published = fix;
            if (PadSession.ACTIVE.equals(session.lifecycle))
              events.share(status());
          }
        });
  }

  /**
   * The relay holds shares in memory only and is dropped after 70 quiet seconds, which ends
   * the share. Between sends the phone reads its own blob back: no position and no token.
   */
  private void keepAlive() {
    LiveLocSeal.Share held = share;
    String host = origin;
    double now = now();
    if (sending || !publishing || held == null || host == null
        || now - heardAt < LocationRate.KEEP_ALIVE_S || now - askedAt < LocationRate.KEEP_ALIVE_RETRY_S)
      return;
    ask(held, host, "GET", () -> null, took -> {});
  }

  private interface Body {
    byte[] bytes() throws Exception;
  }

  private void ask(LiveLocSeal.Share held, String host, String method, Body body, Consumer<Boolean> done) {
    final int gen = shareGen;
    askedAt = now();
    worker.execute(() -> {
      if (gen != shareGen)
        return;
      int answer = 0;
      try {
        answer = relay(method, host, held.id, "GET".equals(method) ? null : held.write, body.bytes(), null);
      } catch (Exception problem) {
        // Reported below, once for a run of them.
      }
      final int status = answer;
      main.post(() -> {
        if (gen != shareGen)
          return;
        boolean took = status >= 200 && status < 300;
        if (took) {
          heardAt = now();
          uploadedAt = System.currentTimeMillis();
        }
        if (!took && !failing)
          HostLog.w("LiveLocation", "the location host did not answer a " + method + " (" + status + "); trying again");
        boolean was = failing;
        failing = !took;
        // The owner's icon follows this, so it is said when it changes and not at each try.
        if (was != failing && status != 404)
          events.share(status());
        done.accept(took);
        if (status == 404) {
          stopShare(null);
          events.share(map("on", false, "ended_id", held.id, "reason", "gone"));
        }
      });
    });
  }

  private Map<String, Object> mint(LiveLocSeal.Share made, long end, byte[] blob, String requestId, String role)
      throws IOException {
    Request request;
    try {
      String body = json(map(
          "request_id", requestId,
          "to", role,
          "id", made.id,
          "write", made.write,
          "write_hash", made.writeHash(),
          "until", end,
          "blob", LiveLocSeal.B64.encodeToString(blob)));
      request = session.requestBuilder(CREATE_PATH).post(RequestBody.create(body, JSON)).build();
    } catch (RuntimeException problem) {
      throw new IOException("This device is not paired.");
    }
    try (Response response = DirectVoice.call(session, request, CALL_MS)) {
      byte[] raw = PadSession.readCapped(response.body(), 4096);
      Map<String, Object> got;
      try {
        got = obj(decode(new String(raw, StandardCharsets.UTF_8)));
      } catch (Exception unreadable) {
        got = map();
      }
      if (!response.isSuccessful()) {
        String why = s(got, "problem");
        throw new IOException(!why.isEmpty() ? why
            : response.code() == 403 ? "Chat is off for this device."
            : "The Mac refused to start the share (" + response.code() + ").");
      }
      return got;
    }
  }

  private int relay(String method, String origin, String id, String token, byte[] body,
      Map<String, String> headers) throws IOException {
    Request.Builder request = new Request.Builder()
        .url(origin.replaceAll("/$", "") + "/b/" + id);
    if (token != null)
      request.header("Authorization", "Bearer " + token);
    if (headers != null)
      headers.forEach(request::header);
    RequestBody payload = body == null ? null : RequestBody.create(body);
    if (payload == null && (method.equals("POST") || method.equals("PUT")))
      payload = RequestBody.create(new byte[0]);
    try (Response response = relayHttp.newCall(request.method(method, payload).build()).execute()) {
      return response.code();
    }
  }

  static boolean allowedOrigin(String origin) {
    if (origin == null || origin.isEmpty())
      return false;
    String trimmed = origin.endsWith("/") ? origin.substring(0, origin.length() - 1) : origin;
    if (FAMILY_ORIGIN.equals(trimmed))
      return true;
    if (!BuildConfig.LAB)
      return false;
    try {
      Uri uri = Uri.parse(trimmed);
      return "http".equals(uri.getScheme())
          && ("127.0.0.1".equals(uri.getHost()) || "localhost".equals(uri.getHost()));
    } catch (RuntimeException bad) {
      return false;
    }
  }

  private Location labFix() {
    if (!BuildConfig.LAB)
      return null;
    java.io.File file = new java.io.File(session.context.getFilesDir(), LAB_FIX_FILE);
    if (!file.isFile())
      return null;
    try {
      Map<String, Object> got = obj(decode(new String(java.nio.file.Files.readAllBytes(file.toPath()),
          StandardCharsets.UTF_8)));
      Location fake = new Location("lab");
      fake.setLatitude(n(got, "lat", 0));
      fake.setLongitude(n(got, "lon", 0));
      fake.setAccuracy((float) n(got, "acc", 12));
      fake.setTime(System.currentTimeMillis());
      fake.setElapsedRealtimeNanos(SystemClock.elapsedRealtimeNanos());
      return fake;
    } catch (Exception unreadable) {
      return null;
    }
  }
}
