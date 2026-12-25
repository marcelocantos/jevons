// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package com.canticode.jevons;

import static com.canticode.jevons.Values.map;

import android.content.Context;
import android.content.pm.PackageManager;
import android.hardware.biometrics.BiometricManager;
import android.hardware.biometrics.BiometricPrompt;
import android.os.CancellationSignal;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyPermanentlyInvalidatedException;
import android.security.keystore.KeyProperties;
import android.security.keystore.StrongBoxUnavailableException;
import java.nio.ByteBuffer;
import java.nio.CharBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.Signature;
import java.security.cert.Certificate;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import java.util.Map;
import java.util.concurrent.Executor;
import java.util.function.Consumer;
import java.util.regex.Pattern;

/**
 * Step-up (docs/design/step-up.md): the owner's fingerprint on one especially unsafe action.
 * The host adds two things and nothing else. host.step_up_key(cb) answers this device's
 * step-up public key, made on first use. host.step_up_sign(challenge, cb) shows the system's
 * biometric prompt and, on a match, signs the challenge.
 *
 * <p>The key is a P-256 key in the Android Keystore that signs only inside the device's secure
 * hardware, and only after a class 3 biometric match made for that one signature: no time
 * window, no PIN or pattern in its place. Enrolling a new fingerprint invalidates it. Luau
 * never holds it; nothing of it is stored outside the Keystore.
 *
 * <p>The key signs nothing but a step-up challenge: {@link Challenge#parse} accepts the one
 * form the service accepts and refuses everything else, and the prompt's words are read out of
 * the very bytes that are signed, so what the owner is shown is what they approve, whatever
 * the bundle that asked says.
 */
final class StepUp {
  static final String MAGIC = "jevons-step-up/1";
  /** The most a challenge may be, in UTF-8 bytes. */
  static final int MAX_BYTES = 2048;
  static final int MAX_SUBJECT = 512, MAX_SUMMARY = 200;
  /** The Keystore alias of this device's step-up key. */
  static final String ALIAS = "jevons.step_up.1";
  /** Why a key or a signature could not be had, as Luau reads it. */
  static final String NO_BIOMETRIC = "no_biometric", UNAVAILABLE = "unavailable", REKEYED = "rekeyed",
      INVALID = "invalid", LAPSED = "lapsed", BUSY = "busy", LOCKED = "lockout", FAILED = "failed", CLOCK = "clock", UNTAPPED = "untapped",
      COVERED = "covered", WINDOWED = "windowed", TURNED = "turned", CRAMPED = "cramped";

  private static final Pattern ACTION = Pattern.compile("[a-z][a-z0-9-]{0,31}");
  private static final Pattern NONCE = Pattern.compile("[A-Za-z0-9_-]{1,64}");
  private static final Pattern EXPIRES = Pattern.compile("[1-9][0-9]{0,18}");
  private static final Pattern DIGEST = Pattern.compile("[0-9a-f]{64}");
  /** What the service asks a key to be made for: its own random words. */
  private static final Pattern ASKED = Pattern.compile("[A-Za-z0-9_-]{16,64}");
  /** The key attestation extension of a Keystore key's own certificate. */
  private static final String ATTESTATION = "1.3.6.1.4.1.11129.2.1.17";
  private static final String[] FIELDS = {"action", "subject", "summary", "detail", "nonce", "expires"};

  /** One prompt at a time: the challenge whose prompt is up, or null. */
  private static CancellationSignal showing;
  /** Ends the approval that is up as cancelled, its screen and its prompt: null with showing. */
  private static Runnable leaving;
  /** Whether the fingerprint prompt of the approval that is up has been asked for. Main thread. */
  private static boolean prompting;
  /** Why nothing else is opened while an approval is up, as Luau reads it. */
  static final String APPROVING = "an approval is waiting for a fingerprint";

  /**
   * How long after an approval ends no other's prompt comes, whatever touch began it: a finger
   * still on the sensor, or a tap made to get away from what ended it. The screen is up and can
   * be cancelled meanwhile.
   */
  static final long QUIET_MS = 3000;

  /**
   * One tap, one prompt (docs/design/step-up.md, "One tap, one prompt"). An approval is shown,
   * and its prompt comes, only when the owner's tap on an approval button began it: the click of
   * a pad button the module marked as one that asks for the fingerprint (stepup.button), and the
   * host.step_up_sign made while that click is being handled. A finger, a keyboard's Enter and a
   * screen reader's press all make a click, and a module can make none; nor can it spend a click
   * later, or one of another button's. A click that follows a touch made through another app's
   * window covering that point is not counted, and says so (down, cover, lift, gestureDone). One
   * that starts within QUIET_MS of another's end has its prompt wait out the quiet. Times are the
   * uptime clock's. Held apart so it can be tested whole.
   */
  static final class Touches {
    private static final long NONE = Long.MIN_VALUE;
    /** begin's answers for an approval no tap of the owner's on an approval button began, and one whose tap was covered. */
    static final long UNTAPPED = -1, WAS_COVERED = -2;
    private long ended = NONE;
    /** The click being handled: the owner's tap on an approval button, or one that was covered. */
    private boolean armed, refused;
    /** Whether the gesture that is under way was made through a window covering one of its points. */
    private boolean covered;
    private int gesture;

    /** The first finger went down. */
    void down(boolean coveredPoint) {
      gesture++;
      covered = coveredPoint;
    }
    /** Another finger went down or up, or a finger moved, in the same gesture. */
    void cover(boolean coveredPoint) {
      covered |= coveredPoint;
    }
    /** The last finger lifted: the gesture's number, for gestureDone. A click it makes comes after. */
    int lift(boolean coveredPoint) {
      covered |= coveredPoint;
      return gesture;
    }
    /**
     * The gesture's click, if it made one, has run: a later click (a keyboard's, a screen
     * reader's) is not from that touch. Nothing for a gesture another has followed.
     */
    void gestureDone(int done) {
      if (done == gesture)
        covered = false;
    }
    /** An approval button was clicked: what its click runs may begin an approval, until clickDone. */
    void click() {
      armed = !covered;
      refused = covered;
    }
    /** The click has been handled: what was not begun in it is not begun by it. */
    void clickDone() {
      armed = refused = false;
    }
    /** An approval ended at `at`, however it ended. */
    void end(long at) {
      ended = at;
      armed = refused = false;
    }
    /**
     * An approval begins at `now`: the earliest time its prompt may come, or UNTAPPED when no
     * click of the owner's on an approval button is being handled, or WAS_COVERED when the one
     * that is was covered. The click is spent either way, so one begins at most one approval.
     */
    long begin(long now) {
      boolean tap = armed, hidden = refused;
      armed = refused = false;
      if (hidden)
        return WAS_COVERED;
      if (!tap)
        return UNTAPPED;
      return ended == NONE ? now : Math.max(now, ended + QUIET_MS);
    }
  }
  private static final Touches touches = new Touches();
  /** Whether the touch under way was made with another app's window elsewhere on the screen. Said in the log. */
  private static boolean tapUnderAnother;
  private static android.os.Handler main;

  /**
   * A touch on one of this host's windows that a pad button can be in (the activity's, a
   * sheet's: HostSurface.observePointer), seen before the views get it. Only whether it was made
   * through another app's window covering one of its points is kept, for the click it may make:
   * every finger and every event of the gesture counts, not the first finger alone. A window
   * that covers some other part of the screen (a dictation app's bubble, a floating button) says
   * nothing about the tap: Android marks every touch PARTIALLY_OBSCURED while one is up, and
   * counting that as no tap would refuse every approval.
   */
  static void touched(android.view.MotionEvent event) {
    int action = event.getActionMasked();
    boolean down = action == android.view.MotionEvent.ACTION_DOWN;
    boolean lifted = action == android.view.MotionEvent.ACTION_UP || action == android.view.MotionEvent.ACTION_CANCEL;
    if (!down && !lifted && action != android.view.MotionEvent.ACTION_POINTER_DOWN && action != android.view.MotionEvent.ACTION_POINTER_UP
        && action != android.view.MotionEvent.ACTION_MOVE)
      return;
    boolean coveredPoint = !ownersTap(event.getFlags());
    int done;
    synchronized (StepUp.class) {
      if (down) {
        touches.down(coveredPoint);
        tapUnderAnother = false;
        return;
      }
      if (!lifted) {
        touches.cover(coveredPoint);
        return;
      }
      done = touches.lift(coveredPoint);
      tapUnderAnother = (event.getFlags() & android.view.MotionEvent.FLAG_WINDOW_IS_PARTIALLY_OBSCURED) != 0;
    }
    if (main == null)
      main = new android.os.Handler(android.os.Looper.getMainLooper());
    // The click this lift makes is posted by the button as the event goes on to it, after this.
    // Posted twice over, so the gesture is over only once that click has run.
    main.post(() -> main.post(() -> {
      synchronized (StepUp.class) {
        touches.gestureDone(done);
      }
    }));
  }

  /**
   * An approval button was clicked (PadViews): the owner's tap. Called only from such a button's
   * own click listener, which touch, a keyboard and a screen reader run and a module cannot, with
   * clickDone after what the click runs. None counts while an approval is up.
   */
  static synchronized void clicked() {
    if (showing == null)
      touches.click();
  }

  /** The approval button's click has been handled. */
  static synchronized void clickDone() {
    touches.clickDone();
  }

  /**
   * The tap for an approval being asked for now, spent by asking: what sign is given. Call as
   * host.step_up_sign is called, inside the click that made the call, not after it.
   */
  static synchronized long claim() {
    return touches.begin(android.os.SystemClock.uptimeMillis());
  }

  /** Whether a touch with these MotionEvent flags can be the owner's tap. */
  static boolean ownersTap(int flags) {
    return (flags & android.view.MotionEvent.FLAG_WINDOW_IS_OBSCURED) == 0;
  }

  /**
   * Whether an approval is up: its screen, with or without the prompt over it. While it is,
   * this app opens nothing over it (host.open, a request for a result or a permission, the
   * installer, the key's window, a menu).
   */
  static synchronized boolean showing() {
    return showing != null;
  }

  private StepUp() {}

  /** What a challenge says, read out of the bytes that are signed. */
  static final class Challenge {
    /**
     * The longest, in milliseconds, a challenge for this action may still have to live when it is
     * drawn or signed: the longest the service makes one for, and thirty seconds for the two
     * clocks. A tap on this device makes one that lives ninety seconds, and the service and the
     * Signal sender take none that claims more than two minutes, so the actions a pad makes from
     * a tap (run-on-mac, dismiss-warning, send-message, verify-contact, signal-approvers) are
     * held to 150 seconds: one that ends further ahead was not made by a tap here, and would
     * outlive the screen it was read on. The ones the service makes itself, publish,
     * enrol-key, pair-device and forget-key, live up to fifteen minutes (stepUpMaxTTL), so they are held to that and the
     * allowance. Zero for an action this host has no life for, which nothing is drawn or signed
     * for. The table is internal/service/testdata/step-up-lives.json, which the service's test
     * holds to its own and this host's test holds this to.
     */
    static long maxAheadMs(String action) {
      switch (action) {
        case "publish":
        case "enrol-key":
        case "pair-device":
        case "forget-key":
          return 930_000;
        case "run-on-mac":
        case "dismiss-warning":
        case "send-message":
        case "verify-contact":
        case "signal-approvers":
          return 150_000;
        default:
          return 0;
      }
    }

    final String action, subject, summary, detail, nonce;
    final long expires;
    final byte[] bytes;

    private Challenge(String[] values, long expires, byte[] bytes) {
      action = values[0];
      subject = values[1];
      summary = values[2];
      detail = values[3];
      nonce = values[4];
      this.expires = expires;
      this.bytes = bytes;
    }

    /**
     * Reads a challenge, or answers null for anything that is not exactly the form the service
     * writes (internal/service/stepup.go, ParseStepUp): the magic line, then action, subject,
     * summary, detail, nonce and expires, in that order, each on a line ended by a line feed,
     * and nothing else. Both parsers are held to internal/service/testdata/step-up-vectors.json.
     */
    static Challenge parse(String text) {
      if (text == null)
        return null;
      byte[] bytes;
      try {
        // A string that is not well-formed (a lone surrogate) has no UTF-8 form to sign.
        ByteBuffer encoded = StandardCharsets.UTF_8.newEncoder().onMalformedInput(CodingErrorAction.REPORT)
            .onUnmappableCharacter(CodingErrorAction.REPORT).encode(CharBuffer.wrap(text));
        bytes = new byte[encoded.remaining()];
        encoded.get(bytes);
      } catch (CharacterCodingException malformed) {
        return null;
      }
      if (bytes.length > MAX_BYTES)
        return null;
      String[] lines = text.split("\n", -1);
      if (lines.length != FIELDS.length + 2 || !lines[0].equals(MAGIC) || !lines[lines.length - 1].isEmpty())
        return null;
      String[] values = new String[FIELDS.length];
      for (int i = 0; i < FIELDS.length; i++) {
        String prefix = FIELDS[i] + "=";
        if (!lines[i + 1].startsWith(prefix))
          return null;
        values[i] = lines[i + 1].substring(prefix.length());
      }
      if (!ACTION.matcher(values[0]).matches() || heading(values[0]) == null || !value(values[1], MAX_SUBJECT) || !value(values[2], MAX_SUMMARY)
          || !DIGEST.matcher(values[3]).matches() || !NONCE.matcher(values[4]).matches() || !EXPIRES.matcher(values[5]).matches())
        return null;
      long expires;
      try {
        expires = Long.parseLong(values[5]);
      } catch (NumberFormatException tooLarge) {
        return null;
      }
      return new Challenge(values, expires, bytes);
    }

    /** Whether, at now (Unix milliseconds), this challenge still lives and ends no further ahead than maxAheadMs(action). */
    boolean timely(long now) {
      return expires > now && expires - now <= maxAheadMs(action);
    }

    /**
     * Whether, at now, this challenge ends further ahead than its action's life allows. A tap's
     * lives ninety seconds and is taken up to 150 ahead, so a clock more than sixty seconds slow
     * makes this of what this device made itself: the owner is told to check the clock.
     */
    boolean tooFarAhead(long now) {
      return expires - now > maxAheadMs(action);
    }

    /**
     * Whether shown is the detail this challenge was made over: the text of the lines the owner
     * was shown beside the summary, exactly as the service wrote them (the step_up row's detail
     * column). The challenge holds their SHA-256, so what is shown is inside what is signed.
     */
    boolean shows(String shown) {
      if (shown == null)
        return false;
      try {
        byte[] sum = java.security.MessageDigest.getInstance("SHA-256").digest(shown.getBytes(StandardCharsets.UTF_8));
        StringBuilder hex = new StringBuilder();
        for (byte b : sum)
          hex.append(Character.forDigit((b >> 4) & 0xF, 16)).append(Character.forDigit(b & 0xF, 16));
        return java.security.MessageDigest.isEqual(hex.toString().getBytes(StandardCharsets.US_ASCII), detail.getBytes(StandardCharsets.US_ASCII));
      } catch (java.security.NoSuchAlgorithmException none) {
        return false;
      }
    }

    /**
     * Whether a value can stand on one line of a challenge: not empty, within its limit in
     * UTF-8 bytes, no control or format character (a bidirectional override would change what
     * the owner reads at the prompt), no line or paragraph separator, no replacement
     * character, and no white space at either end.
     */
    static boolean value(String v, int limit) {
      if (v.isEmpty() || v.getBytes(StandardCharsets.UTF_8).length > limit)
        return false;
      if (space(v.codePointAt(0)) || space(v.codePointBefore(v.length())))
        return false;
      for (int i = 0; i < v.length();) {
        int cp = v.codePointAt(i);
        int type = Character.getType(cp);
        if (type == Character.CONTROL || type == Character.FORMAT || cp == 0x2028 || cp == 0x2029 || cp == 0xFFFD || StepUpConfirm.hidden(cp))
          return false;
        i += Character.charCount(cp);
      }
      return true;
    }

    /** Unicode White_Space, as the service's trim reads it. */
    private static boolean space(int cp) {
      return (cp >= 0x09 && cp <= 0x0D) || cp == 0x20 || cp == 0x85 || cp == 0xA0 || cp == 0x1680 || (cp >= 0x2000 && cp <= 0x200A)
          || cp == 0x2028 || cp == 0x2029 || cp == 0x202F || cp == 0x205F || cp == 0x3000;
    }
  }

  /**
   * What the prompt says above the challenge's own summary, by its action, or null for an
   * action this host does not know. Only these are challenges: a slug made to look like one
   * (pub1ish) has no heading of its own to pass under, and is never signed.
   */
  static String heading(String action) {
    switch (action) {
      case "publish":
        return "Approve publishing";
      case "run-on-mac":
        return "Run this on the Mac";
      case "enrol-key":
        return "Trust a new fingerprint key";
      case "dismiss-warning":
        return "Dismiss a fingerprint warning";
      case "pair-device":
        return "Give a device chat";
      case "forget-key":
        return "Forget a fingerprint key";
      case "send-message":
        return "Send this message";
      case "verify-contact":
        return "Trust this person";
      case "signal-approvers":
        return "Change who approves Signal messages";
      default:
        return null;
    }
  }

  /** Why this device cannot approve with a biometric now: a code, or null when it can. */
  private static String unable(Context context) {
    BiometricManager manager = context.getSystemService(BiometricManager.class);
    if (manager == null)
      return UNAVAILABLE;
    switch (manager.canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG)) {
      case BiometricManager.BIOMETRIC_SUCCESS:
        return null;
      case BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED:
        return NO_BIOMETRIC;
      default:
        return UNAVAILABLE;
    }
  }

  private static Map<String, Object> problem(String code) {
    String words;
    switch (code) {
      case NO_BIOMETRIC:
        words = "No fingerprint or face is set up on this device.";
        break;
      case REKEYED:
        words = "This device's fingerprints changed, so its key no longer signs. It makes a new key, which has to be trusted before this device can approve again.";
        break;
      case INVALID:
        words = "That is not a request this device can approve.";
        break;
      case LAPSED:
        words = "That request has lapsed.";
        break;
      case CLOCK:
        words = "That request ends too far ahead of this device's clock. Check this device's clock (it may be slow) and try again.";
        break;
      case BUSY:
        words = "Another approval is waiting for your fingerprint.";
        break;
      case LOCKED:
        words = "Too many attempts. Unlock the device and try again.";
        break;
      case UNTAPPED:
        words = "Tap the button again to approve.";
        break;
      case COVERED:
        words = "Another app's window is over that button. Move or close it, then tap the button again.";
        break;
      case WINDOWED:
        words = "Make Jevons full screen, then tap again. In a split or pop-up window the prompt could cover the words.";
        break;
      case TURNED:
        words = "Turn the device upright, then tap again. Turned this way the fingerprint prompt would cover the words.";
        break;
      case CRAMPED:
        words = "This screen has no room for the words above the fingerprint prompt. Use a taller screen or smaller text, then tap again.";
        break;
      case FAILED:
        words = "The fingerprint approval did not finish. Try again.";
        break;
      default:
        words = "This device cannot approve with a fingerprint.";
    }
    return map("problem", words, "code", code);
  }

  private static KeyStore store() throws Exception {
    KeyStore store = KeyStore.getInstance("AndroidKeyStore");
    store.load(null);
    return store;
  }

  /**
   * Makes the key: in StrongBox when the device has one, else in the TEE. asked goes into the
   * key's attestation, the certificate chain the secure hardware signs for it, which says the
   * key was made there, for this, and what it takes to use it. The service enrols a first key
   * on that chain and nothing less.
   */
  private static void generate(Context context, String asked) throws Exception {
    boolean strongBox = context.getPackageManager().hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE);
    for (;;) {
      KeyGenParameterSpec.Builder spec = new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
          .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1"))
          .setDigests(KeyProperties.DIGEST_SHA256)
          // Every signature needs its own biometric match: no validity window, and no
          // device credential (PIN, pattern) in a fingerprint's place.
          .setUserAuthenticationRequired(true)
          .setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
          .setInvalidatedByBiometricEnrollment(true)
          .setAttestationChallenge(asked.getBytes(StandardCharsets.UTF_8))
          .setIsStrongBoxBacked(strongBox);
      KeyPairGenerator generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore");
      try {
        generator.initialize(spec.build());
        generator.generateKeyPair();
        return;
      } catch (StrongBoxUnavailableException none) {
        if (!strongBox)
          throw none;
        strongBox = false;
      }
    }
  }

  /**
   * host.step_up_key: this device's step-up key, made for what the service asked, or
   * {problem, code}. asked is the host's own reading of the service's row (PadSession,
   * stepUpAsked), never a bundle's word: a key made for anything else is replaced here. The answer is the host's fact for the service, which the host writes
   * itself (pad_state, step_up_key): {public_key} base64 of the key's DER SubjectPublicKeyInfo,
   * {challenge} what it was made for, {attestation} the hardware's certificate chain for it,
   * each base64 DER with the key's own first, and {platform}.
   *
   * <p>A key made for something else is replaced: the service asks for a new one only when it
   * holds none for this device (the first time, and after the owner forgets it on the Mac).
   */
  static synchronized Map<String, Object> key(Context context, String asked) {
    if (asked == null || !ASKED.matcher(asked).matches())
      return problem(INVALID);
    String unable = unable(context);
    if (unable != null)
      return problem(unable);
    try {
      KeyStore store = store();
      if (!store.containsAlias(ALIAS) || !madeFor(store.getCertificate(ALIAS), asked) || dead(store)) {
        store.deleteEntry(ALIAS);
        generate(context, asked);
      }
      Certificate[] chain = store().getCertificateChain(ALIAS);
      if (chain == null || chain.length == 0)
        return problem(UNAVAILABLE);
      java.util.List<Object> attestation = new java.util.ArrayList<>();
      for (Certificate certificate : chain)
        attestation.add(Base64.getEncoder().encodeToString(certificate.getEncoded()));
      return map("public_key", Base64.getEncoder().encodeToString(chain[0].getPublicKey().getEncoded()), "challenge", asked,
          "attestation", attestation, "platform", "android");
    } catch (Exception failed) {
      return problem(UNAVAILABLE);
    }
  }

  /**
   * Whether the key was made for asked: its own certificate's attestation holds the challenge
   * it was made for, so nothing is kept beside the key to say so. This only decides whether a
   * new key is made; the service reads the attestation for itself.
   */
  static boolean madeFor(Certificate certificate, String asked) {
    if (!(certificate instanceof java.security.cert.X509Certificate))
      return false;
    byte[] attestation = ((java.security.cert.X509Certificate) certificate).getExtensionValue(ATTESTATION);
    return attestation != null && holdsChallenge(attestation, asked);
  }

  /** Whether an attestation's DER holds asked as an OCTET STRING, as its challenge is. */
  static boolean holdsChallenge(byte[] attestation, String asked) {
    byte[] want = asked.getBytes(StandardCharsets.UTF_8);
    if (want.length == 0 || want.length > 127)
      return false;
    for (int i = 0; i + 2 + want.length <= attestation.length; i++) {
      if (attestation[i] != 0x04 || attestation[i + 1] != want.length)
        continue;
      int j = 0;
      while (j < want.length && attestation[i + 2 + j] == want[j])
        j++;
      if (j == want.length)
        return true;
    }
    return false;
  }

  /** Whether the key can no longer sign: a fingerprint was added, or all were removed. */
  private static boolean dead(KeyStore store) {
    try {
      PrivateKey key = (PrivateKey) store.getKey(ALIAS, null);
      if (key == null)
        return true;
      Signature.getInstance("SHA256withECDSA").initSign(key);
      return false;
    } catch (KeyPermanentlyInvalidatedException changed) {
      return true;
    } catch (Exception other) {
      // Not known to be dead: it is kept, and signing says what is wrong.
      return false;
    }
  }

  /** The name of this device's step-up key (the SHA-256 of its DER, hex), or null when it has none. */
  static String keyName() {
    try {
      Certificate certificate = store().getCertificate(ALIAS);
      if (certificate == null)
        return null;
      byte[] sum = java.security.MessageDigest.getInstance("SHA-256").digest(certificate.getPublicKey().getEncoded());
      StringBuilder hex = new StringBuilder();
      for (byte b : sum)
        hex.append(Character.forDigit((b >> 4) & 0xF, 16)).append(Character.forDigit(b & 0xF, 16));
      return hex.toString();
    } catch (Exception none) {
      return null;
    }
  }

  /**
   * host.step_up_sign, the one way any approval on this device reaches the fingerprint: shows
   * this host's own screen of what the challenge says (its summary and every line of its
   * detail: StepUpConfirm), then the biometric prompt over it, with no Confirm between, and answers
   * {signature} (base64 of the DER ECDSA signature over the challenge's bytes),
   * {cancelled = true}, or {problem, code}. shown is the text of the detail's lines: a
   * challenge whose digest is not of exactly that text is not signed, and neither is one
   * whose lines this host cannot draw whole. The system's prompt holds a title and a short
   * line only, so the host's screen is up before it and behind it, for every action. window is
   * the activity that screen is shown in, and notBefore is what claim answered as the call was
   * made. Call on the main thread; done is called on the main executor, once.
   */
  static void sign(Context context, android.app.Activity window, long notBefore, String text, String shown, Executor main,
      Consumer<Map<String, Object>> done) {
    Challenge challenge = Challenge.parse(text);
    java.util.List<StepUpConfirm.Line> lines = challenge == null || !challenge.shows(shown) ? null : StepUpConfirm.lines(shown);
    if (lines == null) {
      done.accept(problem(INVALID));
      return;
    }
    long now = System.currentTimeMillis();
    if (challenge.expires <= now) {
      done.accept(problem(LAPSED));
      return;
    }
    if (!challenge.timely(now)) {
      // Not made by a tap here, or this clock is slow: not drawn, not signed.
      done.accept(problem(challenge.tooFarAhead(now) ? CLOCK : INVALID));
      return;
    }
    String unable = unable(context);
    if (unable != null) {
      done.accept(problem(unable));
      return;
    }
    synchronized (StepUp.class) {
      if (showing != null) {
        done.accept(problem(BUSY));
        return;
      }
    }
    if (notBefore == Touches.UNTAPPED) {
      // Nothing is shown and nothing asked: a prompt never comes to an owner who did not ask.
      HostLog.i("StepUp", "refused: not begun by a fresh tap of the owner's");
      done.accept(problem(UNTAPPED));
      return;
    }
    if (notBefore == Touches.WAS_COVERED) {
      HostLog.i("StepUp", "refused: a tap with another app's window over it is not counted for an approval");
      done.accept(problem(COVERED));
      return;
    }
    CancellationSignal cancel = new CancellationSignal();
    synchronized (StepUp.class) {
      showing = cancel;
      if (tapUnderAnother)
        HostLog.i("StepUp", "the tap was made with another app's window elsewhere on the screen");
    }
    boolean[] answered = {false};
    // Takes the host's screen down, once it is up.
    Runnable[] close = {null};
    Consumer<Map<String, Object>> finish = result -> {
      synchronized (StepUp.class) {
        if (answered[0])
          return;
        answered[0] = true;
        if (showing == cancel) {
          showing = null;
          leaving = null;
          prompting = false;
          touches.end(android.os.SystemClock.uptimeMillis());
        }
      }
      // What a module asked to show while the approval was up is shown now (Notifications.post).
      Notifications.release();
      // The screen was up behind the prompt until the fingerprint answered: it goes now.
      if (close[0] != null)
        close[0].run();
      done.accept(result);
    };
    // The screen went with no answer yet (Cancel, back, the lapse): that is the answer, and a
    // prompt that is up over it goes too. Once there is an answer the screen's going says nothing.
    Consumer<Map<String, Object>> left = result -> {
      boolean first;
      synchronized (StepUp.class) {
        first = !answered[0];
      }
      if (first) {
        finish.accept(result);
        cancel.cancel();
      }
    };
    synchronized (StepUp.class) {
      leaving = () -> left.accept(map("cancelled", true));
    }
    // What is about to be signed, all of it, on the host's own screen before the fingerprint
    // and behind it.
    boolean up = StepUpConfirm.show(window, heading(challenge.action), challenge.summary, lines, challenge.expires, notBefore, stop -> {
      close[0] = stop;
          cancel.setOnCancelListener(stop::run);
        }, () -> prompt(context, challenge, cancel, main, finish), () -> left.accept(map("cancelled", true)), () -> left.accept(problem(LAPSED)),
        where -> left.accept(problem(where == StepUpConfirm.TURNED ? TURNED : where == StepUpConfirm.CRAMPED ? CRAMPED : WINDOWED)));
    if (!up)
      finish.accept(problem(window == null ? UNAVAILABLE : INVALID));
  }

  /**
   * The fingerprint, once the host's screen has shown all of what is signed. The screen stays
   * up behind the prompt.
   */
  private static void prompt(Context context, Challenge challenge, CancellationSignal cancel, Executor main, Consumer<Map<String, Object>> finish) {
    Consumer<Map<String, Object>> done = finish;
    cancel.setOnCancelListener(null);
    prompting = true;
    if (!challenge.timely(System.currentTimeMillis())) {
      done.accept(problem(LAPSED));
      return;
    }
    Signature signature;
    try {
      KeyStore store = store();
      PrivateKey key = (PrivateKey) store.getKey(ALIAS, null);
      if (key == null) {
        // The key is gone (the app's data was cleared): a new one has to be made and trusted.
        done.accept(problem(REKEYED));
        return;
      }
      signature = Signature.getInstance("SHA256withECDSA");
      try {
        signature.initSign(key);
      } catch (KeyPermanentlyInvalidatedException changed) {
        // A fingerprint was added or all were removed: the key is dead. The bundle asks for a
        // new one (step_up_key), which the service enrols only once another device has
        // approved it, or the owner has forgotten the old one on the Mac.
        store.deleteEntry(ALIAS);
        done.accept(problem(REKEYED));
        return;
      }
    } catch (Exception failed) {
      done.accept(problem(UNAVAILABLE));
      return;
    }
    BiometricPrompt prompt = new BiometricPrompt.Builder(context)
        .setTitle(heading(challenge.action))
        // The words are the challenge's own, out of the bytes about to be signed: the line
        // the owner has just read at the top of this host's screen, with all of the detail.
        .setDescription(challenge.summary)
        .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
        // A face is matched without an act, the moment the prompt is up, and the pause before
        // it does not change that: it is asked to be confirmed. A fingerprint is its own act and
        // is not affected, so it stays one step.
        .setConfirmationRequired(true)
        .setNegativeButton("Cancel", main, (dialog, which) -> finish.accept(map("cancelled", true)))
        .build();
    try {
      prompt.authenticate(new BiometricPrompt.CryptoObject(signature), cancel, main, new BiometricPrompt.AuthenticationCallback() {
        @Override
        public void onAuthenticationSucceeded(BiometricPrompt.AuthenticationResult result) {
          try {
            Signature unlocked = result.getCryptoObject().getSignature();
            unlocked.update(challenge.bytes);
            finish.accept(map("signature", Base64.getEncoder().encodeToString(unlocked.sign())));
          } catch (Exception failed) {
            finish.accept(problem(FAILED));
          }
        }

        @Override
        public void onAuthenticationError(int code, CharSequence words) {
          switch (code) {
            case BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED:
            case BiometricPrompt.BIOMETRIC_ERROR_CANCELED:
              finish.accept(map("cancelled", true));
              break;
            case BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT:
            case BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT:
              finish.accept(problem(LOCKED));
              break;
            case BiometricPrompt.BIOMETRIC_ERROR_NO_BIOMETRICS:
              finish.accept(problem(NO_BIOMETRIC));
              break;
            default:
              finish.accept(problem(FAILED));
          }
        }
        // onAuthenticationFailed: a finger that did not match. The prompt stays up and says so.
      });
    } catch (RuntimeException failed) {
      finish.accept(problem(FAILED));
    }
  }

  /**
   * A window of this app's is about to open over whatever is up (a sheet the module asked for).
   * Nothing of the module's is drawn over the host's screen: the approval ends, before the
   * prompt or under it (where the screen could not even say it is not in front, the prompt
   * having the focus). The owner taps the card again, and a module that asks again by itself
   * is refused (Touches).
   */
  static void covered() {
    dismiss();
  }

  /**
   * Ends an approval that is up, as cancelled: its screen comes down and a prompt over it
   * goes, at once and not by a message, so nothing is left to be taken down from a window that
   * is gone. For whenever the screen stops being what the owner sees: the app was left
   * (MainActivity.onStop), its window is going (onDestroy), a sheet of the app's opened over it, or the
   * session that asked has closed. Nothing is signed after it. On the main thread; from
   * another it is sent there.
   */
  static void dismiss() {
    if (android.os.Looper.myLooper() != android.os.Looper.getMainLooper()) {
      new android.os.Handler(android.os.Looper.getMainLooper()).post(StepUp::dismiss);
      return;
    }
    Runnable leave;
    synchronized (StepUp.class) {
      leave = leaving;
    }
    if (leave == null)
      return;
    HostLog.i("StepUp", "an approval was ended " + (prompting ? "under the prompt" : "before the prompt") + ": its screen is no longer what is in front");
    leave.run();
  }
}
