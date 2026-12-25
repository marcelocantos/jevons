// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static org.junit.Assert.*;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;
import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;

/**
 * The step-up key signs nothing but a step-up challenge, and the prompt's words are read out
 * of the bytes that are signed: this host's parser accepts exactly what the service's does
 * (internal/service/testdata/step-up-vectors.json, which the service's own test also reads).
 */
public class StepUpTest {
  private static final String VECTORS = "../../internal/service/testdata/step-up-vectors.json";

  @Test
  public void theParserAgreesWithTheServicesVectors() throws Exception {
    JSONArray vectors = new JSONArray(new String(Files.readAllBytes(Paths.get(VECTORS)), StandardCharsets.UTF_8));
    int valid = 0, invalid = 0;
    for (int i = 0; i < vectors.length(); i++) {
      JSONObject v = vectors.getJSONObject(i);
      String text = v.getString("challenge");
      StepUp.Challenge got = StepUp.Challenge.parse(text);
      if (v.getBoolean("valid")) {
        valid++;
        assertNotNull(v.getString("name"), got);
        assertEquals(v.getString("name"), v.getString("action"), got.action);
        // What the prompt shows is the summary line of the very bytes that are signed.
        assertEquals(v.getString("name"), v.getString("summary"), got.summary);
        assertEquals(v.getString("name"), v.getString("detail"), got.detail);
        assertArrayEquals(v.getString("name"), text.getBytes(StandardCharsets.UTF_8), got.bytes);
      } else {
        invalid++;
        assertNull(v.getString("name"), got);
      }
    }
    assertTrue("too few vectors to hold the parser to", valid >= 3 && invalid >= 12);
  }

  @Test
  public void whatIsNotAChallengeIsNeverSigned() {
    String good = "jevons-step-up/1\naction=publish\nsubject=s\nsummary=Publish app\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=n1\nexpires=1800000600000\n";
    assertNotNull(StepUp.Challenge.parse(good));
    assertNull(StepUp.Challenge.parse(null));
    assertNull(StepUp.Challenge.parse(""));
    assertNull("a web request", StepUp.Challenge.parse("POST /v1/pad/pair HTTP/1.1\n"));
    assertNull("a lone surrogate has no bytes to sign", StepUp.Challenge.parse(good.replace("Publish app", "Publish \ud800app")));
    assertNull("a replacement character", StepUp.Challenge.parse(good.replace("Publish app", "Publish \ufffd")));
    assertNull("a no-break space at the end", StepUp.Challenge.parse(good.replace("Publish app", "Publish app\u00a0")));
    assertNull("a second summary line", StepUp.Challenge.parse(good.replace("summary=Publish app\n", "summary=Publish app\nsummary=Harmless\n")));
    StepUp.Challenge parsed = StepUp.Challenge.parse(good);
    assertEquals("s", parsed.subject);
    assertEquals("n1", parsed.nonce);
    assertEquals(1800000600000L, parsed.expires);
  }

  /** What the owner is shown beside the summary is inside what is signed: by its digest. */
  @Test
  public void aChallengeIsSignedOnlyOverTheDetailThatWasShown() {
    String none = "jevons-step-up/1\naction=publish\nsubject=s\nsummary=Publish app\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=n1\nexpires=1800000600000\n";
    StepUp.Challenge c = StepUp.Challenge.parse(none);
    String lines = "[{\"label\":\"README.md:3\",\"text\":\"a term\"}]";
    assertTrue("no detail", c.shows("[]"));
    assertFalse("other detail", c.shows(lines));
    assertFalse("nothing shown", c.shows(null));
    assertFalse("empty", c.shows(""));
    StepUp.Challenge with = StepUp.Challenge.parse(none.replace("4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", "d50929a5e4cebf025b82da39b5033cf54fa12326ccbf927a3e796725c2802229"));
    assertTrue("the lines it was made over", with.shows(lines));
    assertFalse("the lines with a word changed", with.shows(lines.replace("a term", "a typo")));
    assertFalse("no lines", with.shows("[]"));
  }

  @Test
  public void thePromptNamesTheKindOfAction() {
    assertEquals("Run this on the Mac", StepUp.heading("run-on-mac"));
    assertEquals("Give a device chat", StepUp.heading("pair-device"));
    assertEquals("Forget a fingerprint key", StepUp.heading("forget-key"));
    assertEquals("Send this message", StepUp.heading("send-message"));
    assertEquals("Trust this person", StepUp.heading("verify-contact"));
    assertEquals("Approve publishing", StepUp.heading("publish"));
    assertEquals("Change who approves Signal messages", StepUp.heading("signal-approvers"));
    // An action this host does not know has no heading, and is not a challenge.
    assertNull(StepUp.heading("deploy"));
    String good = "jevons-step-up/1\naction=publish\nsubject=s\nsummary=Publish app\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=n1\nexpires=1800000600000\n";
    for (String lookalike : new String[] {"deploy", "pub1ish", "publish-", "run-on-rnac", "enrol-key2", "publishh"})
      assertNull(lookalike, StepUp.Challenge.parse(good.replace("action=publish", "action=" + lookalike)));
  }

  /**
   * What the owner reads before the fingerprint is drawn by this host from the detail the
   * challenge holds the digest of. A detail it cannot draw whole is not signed.
   */
  @Test
  public void aDetailIsDrawnOnlyWhenEveryLineOfItCanBeShownWhole() {
    java.util.List<StepUpConfirm.Line> none = StepUpConfirm.lines("[]");
    assertNotNull(none);
    assertEquals(0, none.size());
    String picture = java.util.Base64.getEncoder().encodeToString(new byte[] {(byte) 0x89, 'P', 'N', 'G'});
    java.util.List<StepUpConfirm.Line> lines = StepUpConfirm.lines("[{\"label\":\"To\",\"text\":\"Imogen Example\"},"
        + "{\"label\":\"Message\",\"block\":\"Hello Imogen.\\nSee the file, caf\u00e9 \u2714\ufe0f\\tnow.\"},{\"label\":\"The picture\",\"image\":\"" + picture + "\"}]");
    assertNotNull(lines);
    assertEquals(3, lines.size());
    assertEquals("Imogen Example", lines.get(0).text);
    assertEquals("Hello Imogen.\nSee the file, caf\u00e9 \u2714\ufe0f\tnow.", lines.get(1).block);
    assertEquals(4, lines.get(2).image.length);
    assertNull(lines.get(2).text);
    String[] refused = {
        null, "", "{}", "[1]", "[\"line\"]", "[{}]", "[{\"label\":\"To\"}]", "[{\"text\":\"Imogen\"}]", "[{\"label\":7,\"text\":\"x\"}]",
        "[{\"label\":\"To\",\"text\":7}]", "[{\"label\":\"To\",\"text\":\"\"}]", "[{\"label\":\"To\",\"text\":\"a\\nb\"}]", "[{\"label\":\"a\\nb\",\"text\":\"x\"}]",
        "[{\"label\":\"To\",\"text\":\"x\",\"block\":\"y\"}]", "[{\"label\":\"To\",\"text\":\"x\",\"more\":\"y\"}]", "[{\"label\":\"M\",\"block\":\"\"}]",
        "[{\"label\":\"M\",\"block\":\" \\n\\t \"}]", "[{\"label\":\"M\",\"block\":\"Pay \u202eBob\"}]", "[{\"label\":\"M\",\"block\":\"pass\u200bword\"}]",
        "[{\"label\":\"M\",\"block\":\"a\\r\\nb\"}]", "[{\"label\":\"M\",\"block\":\"a\\u0000b\"}]", "[{\"label\":\"M\",\"text\":\"a\u2060b\"}]",
        "[{\"label\":\"M\",\"text\":\"a\u00adb\"}]", "[{\"label\":\"P\",\"image\":\"\"}]", "[{\"label\":\"P\",\"image\":\"not base64!\"}]",
        "[{\"label\":\"" + "l".repeat(65) + "\",\"text\":\"x\"}]", "[{\"label\":\"M\",\"text\":\"" + "x".repeat(513) + "\"}]",
        "[{\"label\":\"M\",\"block\":\"" + "x".repeat((64 << 10) + 1) + "\"}]",
        "[{\"label\":\"P\",\"image\":\"" + java.util.Base64.getEncoder().encodeToString(new byte[(256 << 10) + 1]) + "\"}]",
    };
    for (String detail : refused)
      assertNull(String.valueOf(detail).substring(0, Math.min(60, String.valueOf(detail).length())), StepUpConfirm.lines(detail));
    StringBuilder many = new StringBuilder("[");
    for (int i = 0; i < 17; i++)
      many.append(i == 0 ? "" : ",").append("{\"label\":\"l\",\"text\":\"t\"}");
    assertNull("seventeen lines", StepUpConfirm.lines(many + "]"));
    assertNotNull("sixteen lines", StepUpConfirm.lines(many.toString().replaceFirst(",\\{\"label\":\"l\",\"text\":\"t\"\\}$", "") + "]"));
    // The largest block and picture a message may hold.
    assertNotNull(StepUpConfirm.lines("[{\"label\":\"M\",\"block\":\"" + "x".repeat(64 << 10) + "\"}]"));
    assertNotNull(StepUpConfirm.lines("[{\"label\":\"P\",\"image\":\"" + java.util.Base64.getEncoder().encodeToString(new byte[256 << 10]) + "\"}]"));
    assertEquals("a96d 5a07 c8", StepUpConfirm.groups("a96d5a07c8"));
  }

  /**
   * The characters that do not show are the same list here, in the service and in the Signal
   * sender, and so are the words each takes for a message: the sender's own vectors.
   */
  @Test
  public void theCharactersThatDoNotShowAreTheOnesTheServiceRefuses() throws Exception {
    JSONObject v = new JSONObject(new String(Files.readAllBytes(Paths.get("../../internal/service/testdata/outbound-vectors.json")), StandardCharsets.UTF_8));
    JSONArray refused = v.getJSONObject("hidden").getJSONArray("refused"), taken = v.getJSONObject("hidden").getJSONArray("taken");
    assertTrue(refused.length() >= 40 && taken.length() >= 5);
    for (int i = 0; i < refused.length(); i++) {
      int cp = refused.getInt(i);
      assertTrue(String.format("U+%04X", cp), StepUpConfirm.hidden(cp));
      String words = "a" + new String(Character.toChars(cp)) + "b";
      assertFalse(String.format("U+%04X in words", cp), StepUpConfirm.shownWhole(words));
      assertFalse(String.format("U+%04X on a line", cp), StepUp.Challenge.value(words, 64));
    }
    for (int i = 0; i < taken.length(); i++) {
      int cp = taken.getInt(i);
      assertFalse(String.format("U+%04X", cp), StepUpConfirm.hidden(cp));
      assertTrue(String.format("U+%04X in words", cp), StepUpConfirm.shownWhole("a" + new String(Character.toChars(cp)) + "b"));
    }
    assertFalse("a surrogate on its own", StepUpConfirm.shownWhole("a\ud800b"));
    // Every detail the service and the sender compose is one this host draws, to the byte.
    int drawn = 0;
    for (String name : new String[] {"trust", "trust_unlisted", "trust_unnamed", "message", "plain", "pictured", "approvers"}) {
      JSONObject words = v.getJSONObject(name).has("words") ? v.getJSONObject(name).getJSONObject("words") : v.getJSONObject(name);
      JSONArray detail = words.getJSONArray("detail");
      java.util.List<StepUpConfirm.Line> lines = StepUpConfirm.lines(detail.toString());
      assertNotNull(name, lines);
      assertEquals(name, detail.length(), lines.size());
      for (int i = 0; i < lines.size(); i++) {
        JSONObject want = detail.getJSONObject(i);
        assertEquals(name, want.getString("label"), lines.get(i).label);
        assertEquals(name, want.optString("text", null), lines.get(i).text);
        assertEquals(name, want.optString("block", null), lines.get(i).block);
        if (want.has("image"))
          assertArrayEquals(name, java.util.Base64.getDecoder().decode(want.getString("image")), lines.get(i).image);
        drawn++;
      }
    }
    assertTrue(drawn >= 25);
    // So is what is said of a contact: a changed safety number, a name like another's.
    JSONArray who = v.getJSONArray("who");
    assertTrue(who.length() >= 2);
    for (int i = 0; i < who.length(); i++) {
      JSONArray detail = who.getJSONObject(i).getJSONObject("words").getJSONArray("detail");
      assertEquals("who " + i, detail.length(), StepUpConfirm.lines(detail.toString()).size());
    }
    String body = null;
    for (StepUpConfirm.Line line : StepUpConfirm.lines(v.getJSONObject("message").getJSONArray("detail").toString()))
      if (line.label.equals("Message")) body = line.block;
    assertEquals(v.getString("body"), body);
  }

  private static final String LIVES = "../../internal/service/testdata/step-up-lives.json";

  private static StepUp.Challenge challengeFor(String action) {
    String text = "jevons-step-up/1\naction=" + action + "\nsubject=s\nsummary=Words\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=n1\nexpires=1800000600000\n";
    StepUp.Challenge c = StepUp.Challenge.parse(text);
    assertNotNull(action, c);
    return c;
  }

  /**
   * A challenge is drawn and signed only while it lives, and only when it claims no longer a life
   * than its action's: a tap's (150 seconds with the clocks) for the actions a pad makes from a
   * tap, and the service's own longest (fifteen minutes) for the two it makes itself. One that
   * ends further ahead than that was not made as it should have been, and would outlive the
   * screen it was read on.
   */
  @Test
  public void aChallengeThatEndsTooFarAheadIsNeitherDrawnNorSigned() {
    long min = 60_000;
    for (String tap : new String[] {"send-message", "verify-contact", "signal-approvers", "run-on-mac", "dismiss-warning"}) {
      StepUp.Challenge c = challengeFor(tap);
      long expires = c.expires;
      assertTrue(tap + ": ninety seconds ahead, as a pad makes one", c.timely(expires - 90_000));
      assertTrue(tap + ": at the bound", c.timely(expires - 150_000));
      assertFalse(tap + ": past the bound", c.timely(expires - 150_000 - 1));
      assertFalse(tap + ": ten minutes ahead", c.timely(expires - 10 * min));
      assertFalse(tap + ": a day ahead", c.timely(expires - 86_400_000L));
      assertFalse(tap + ": at its end", c.timely(expires));
      assertFalse(tap + ": after its end", c.timely(expires + 1));
    }
    // The service makes publish (up to fifteen minutes, ten by default) and enrol-key (fifteen):
    // each must be taken for its whole life, or the owner cannot approve a publish or a new key.
    StepUp.Challenge publish = challengeFor("publish");
    assertTrue("publish, ten minutes ahead", publish.timely(publish.expires - 10 * min));
    assertTrue("publish, fifteen minutes ahead", publish.timely(publish.expires - 15 * min));
    assertFalse("publish, past fifteen minutes and the clocks", publish.timely(publish.expires - 15 * min - 30_000 - 1));
    assertFalse("publish, a day ahead", publish.timely(publish.expires - 86_400_000L));
    StepUp.Challenge enrol = challengeFor("enrol-key");
    assertTrue("enrol-key, fifteen minutes ahead", enrol.timely(enrol.expires - 15 * min));
    assertFalse("enrol-key, a day ahead", enrol.timely(enrol.expires - 86_400_000L));
    assertFalse("enrol-key at its end", enrol.timely(enrol.expires));
    // A tap's action is not taken for a service-made life.
    StepUp.Challenge send = challengeFor("send-message");
    assertFalse("send-message, ten minutes ahead", send.timely(send.expires - 10 * min));
  }

  /** A clock more than sixty seconds slow makes a tap's own challenge look too far ahead: it is told so. */
  @Test
  public void aSlowClockIsToldApartFromAnInvalidChallenge() {
    StepUp.Challenge c = challengeFor("run-on-mac");
    long slow = 60_000;
    assertFalse("sixty seconds slow, ninety seconds made", c.tooFarAhead(c.expires - 90_000 - slow));
    assertTrue("a minute and a bit slow", c.tooFarAhead(c.expires - 90_000 - slow - 1_000));
    assertTrue("a day ahead", c.tooFarAhead(c.expires - 86_400_000L));
    assertFalse("a living challenge in its time", c.tooFarAhead(c.expires - 30_000));
  }

  /** What each action may end ahead is one table, the service's own file: this host's must be it. */
  @Test
  public void theLivesAreTheTableTheServiceHolds() throws Exception {
    JSONObject table = new JSONObject(new String(Files.readAllBytes(Paths.get(LIVES)), StandardCharsets.UTF_8)).getJSONObject("maxAheadMs");
    assertEquals("an action in the file, each", 9, table.length());
    for (java.util.Iterator<String> keys = table.keys(); keys.hasNext();) {
      String action = keys.next();
      assertNotNull(action + " is an action this host knows", StepUp.heading(action));
      assertEquals(action, table.getLong(action), StepUp.Challenge.maxAheadMs(action));
    }
    assertEquals("an action this host has no life for", 0, StepUp.Challenge.maxAheadMs("deploy"));
  }

  /**
   * Continue is taken only once the owner has scrolled to the end of what is drawn, whenever it
   * is taller than the screen: every block, the command and the Disappears line among it.
   */
  @Test
  public void continueWaitsForTheEndOfWhatIsDrawn() {
    assertTrue("all of it fits", StepUpConfirm.atEnd(0, 800, 600));
    assertTrue("it exactly fits", StepUpConfirm.atEnd(0, 800, 800));
    assertFalse("taller, at the top", StepUpConfirm.atEnd(0, 800, 5000));
    assertFalse("taller, half way", StepUpConfirm.atEnd(2000, 800, 5000));
    assertFalse("taller, two pixels short", StepUpConfirm.atEnd(4198, 800, 5000));
    assertTrue("taller, at the end", StepUpConfirm.atEnd(4200, 800, 5000));
    assertTrue("taller, within a pixel of the end", StepUpConfirm.atEnd(4199, 800, 5000));
    assertFalse("not laid out yet", StepUpConfirm.atEnd(0, 0, 0));
    assertFalse("a viewport and nothing in it", StepUpConfirm.atEnd(0, 800, 0));
  }

  private static final String RUN_ON_MAC = "[{\"label\":\"Command\",\"block\":\"sudo cp -p /etc/sudoers.d/a ~/a.old && spyder doctor --install-sudoers\"}]";

  /** A screen in its window, on the whole display, its words laid out and all of them fitting; not yet in front. */
  private static StepUpConfirm.Gate up() {
    StepUpConfirm.Gate gate = new StepUpConfirm.Gate();
    gate.attach(true);
    gate.placed(StepUpConfirm.CLEAR);
    gate.laid(0, 800, 600);
    return gate;
  }

  /** An approval button's click, and the approval its handler asks for in it. */
  private static long tapped(StepUp.Touches touches, long at) {
    touches.click();
    long began = touches.begin(at);
    touches.clickDone();
    return began;
  }

  /**
   * Run on Mac, the owner's tap and a command that fits: the prompt comes by itself after the
   * pause, with no scroll and no button. The same for every action the service knows: there is
   * no list of actions that wait longer or not at all.
   */
  @Test
  public void aRunOnTheMacThatFitsGoesToTheFingerprintAfterThePause() throws Exception {
    assertNotNull(StepUpConfirm.lines(RUN_ON_MAC));
    assertEquals("begun by the tap: the prompt may come after the pause", 1_000_050, tapped(new StepUp.Touches(), 1_000_050));
    assertEquals("words that fit pause too", StepUpConfirm.SETTLE_MS, StepUpConfirm.settleMs(false, 0));
    assertTrue("long enough to see it and reach Cancel", StepUpConfirm.SETTLE_MS >= 1000);
    StepUpConfirm.Gate gate = up();
    assertTrue("in front, whole and read: the pause is timed", gate.focus(true));
    assertFalse("not in the frame the screen appears", gate.ask());
    gate.settle();
    assertTrue(gate.ask());
    assertFalse("asked once", gate.ask());
  }

  /**
   * The same Run on Mac keeps the fingerprint back when the gate does not allow it: no tap
   * shows nothing at all, and words that do not fit wait for their end, then pause.
   */
  @Test
  public void aRunOnTheMacWaitsWhenTheGateDoesNotAllowIt() {
    assertEquals("no tap: refused, nothing shown", StepUp.Touches.UNTAPPED, new StepUp.Touches().begin(1_000_000));
    StepUpConfirm.Gate gate = up();
    gate.focus(true);
    assertFalse("grown under it: not visible any more", gate.laid(0, 800, 1400));
    gate.settle();
    assertFalse("the end of the command not seen", gate.ask());
    assertFalse(gate.laid(300, 800, 1400));
    assertFalse(gate.ask());
    assertTrue("its end has just come on screen: the pause is timed", gate.laid(600, 800, 1400));
    assertFalse("not at once: the scroll is not an answer", gate.ask());
    gate.settle();
    assertTrue("scrolled to its end: the prompt by itself", gate.ask());
  }

  /**
   * The words have to be in front and unchanged for the whole pause: a layout that changes under
   * them starts it again, and a pause that had run does not carry over.
   */
  @Test
  public void thePauseIsForTheWordsAsTheyAreNow() {
    StepUpConfirm.Gate gate = up();
    gate.focus(true);
    gate.settle();
    assertTrue("a picture drawn, or a bar gone: timed again", gate.laid(0, 700, 600));
    assertFalse("the pause before the change counts for nothing", gate.ask());
    assertFalse("a layout like the last is no change", gate.laid(0, 700, 600));
    gate.settle();
    assertTrue(gate.ask());
    assertFalse("nothing is timed under the prompt", gate.laid(0, 800, 600));
  }

  /**
   * A window that does not take the display's whole height (split screen, a pop-up window) is
   * refused: the system's sheet is placed against the display, and could cover the words. One
   * beside another app, as tall as the display, is not.
   */
  @Test
  public void aWindowThatIsNotTheDisplaysWholeHeightIsRefused() {
    assertTrue("full screen", StepUpConfirm.wholeHeight(0, 2208, 0, 2208));
    assertTrue("side by side: full height, half the width", StepUpConfirm.wholeHeight(0, 2208, 0, 2208));
    assertFalse("the top half of a split screen", StepUpConfirm.wholeHeight(0, 1100, 0, 2208));
    assertFalse("the bottom half", StepUpConfirm.wholeHeight(1108, 2208, 0, 2208));
    assertFalse("a pop-up window", StepUpConfirm.wholeHeight(300, 1800, 0, 2208));

    StepUpConfirm.Gate gate = new StepUpConfirm.Gate();
    gate.attach(true);
    gate.focus(true);
    assertFalse("nothing is timed", gate.placed(StepUpConfirm.UNDER_WINDOW));
    gate.laid(0, 800, 600);
    gate.settle();
    assertFalse(gate.ask());
    assertFalse("a lapse does not rename it", gate.lapse());
    assertEquals(StepUpConfirm.Gate.REFUSED, gate.leave());
    assertEquals(StepUpConfirm.UNDER_WINDOW, gate.where);
    assertEquals("told once", 0, gate.leave());
  }

  /** A display of w by h pixels, and one of its rectangles. */
  private static int[] box(int left, int top, int right, int bottom) {
    return new int[] {left, top, right, bottom};
  }

  /**
   * Where the words are against the system's prompt is decided on rectangles alone: the words'
   * and the prompt's must not meet. The displays are the lab emulator's (a folding Pixel at
   * 390 dpi), and the prompts are the ones measured on it, which the model must contain.
   */
  @Test
  public void theWordsAndTheSystemsPromptDoNotMeet() {
    float density = 390 / 160f;
    // The measured sheets, by display, text size, title lines and description lines: each is
    // inside what the model keeps for it.
    int[][] measured = {
        // w, h, text size x 10, title lines, description lines, the measured sheet's top
        {2076, 2152, 10, 1, 1, 966}, {2152, 2076, 10, 1, 1, 890}, {1080, 2364, 10, 1, 2, 1167},
        {2076, 2152, 10, 1, 3, 917}, {2152, 2076, 10, 1, 3, 841}, {1080, 2364, 10, 1, 4, 1069},
        {2076, 2152, 13, 1, 1, 927}, {2076, 2152, 13, 1, 4, 797}, {2152, 2076, 13, 1, 4, 721}, {1080, 2364, 13, 1, 5, 917},
    };
    for (int[] m : measured) {
      int[] sheet = StepUpConfirm.sheet(m[0], m[1], density, StepUpConfirm.sheetDp(m[2] / 10f, m[3], m[4]), false);
      assertTrue(m[0] + "x" + m[1] + " at " + m[2] + ": the sheet starts at " + m[5] + ", the model keeps from " + sheet[1], sheet[1] <= m[5]);
      assertTrue("and not half the display more", m[5] - sheet[1] < 80 * density);
      assertEquals("across the whole width", 0, sheet[0]);
      assertEquals(m[0], sheet[2]);
    }
    // The cover display on its side: the measured panels were [804,0][2364,1080] one way and
    // [0,0][1560,1080] the other. Either is inside the model's, which is the whole display.
    int[] side = StepUpConfirm.sheet(2364, 1080, density, StepUpConfirm.sheetDp(1, 1, 1), true);
    assertArrayEquals(box(0, 0, 2364, 1080), side);
    // A small display the system counts as turned, though taller than wide.
    assertArrayEquals(box(0, 0, 1080, 2364), StepUpConfirm.sheet(1080, 2364, density, 500, true));
    // Turned as the system counts it: any rotation but none, and one quarter on where the
    // device's default rotation is reversed.
    assertFalse(StepUpConfirm.turned(0, false));
    assertTrue(StepUpConfirm.turned(1, false));
    assertTrue("upside down: the sheet is at the top where the sensor is under the screen", StepUpConfirm.turned(2, false));
    assertTrue(StepUpConfirm.turned(3, false));
    assertTrue(StepUpConfirm.turned(0, true));
    assertFalse(StepUpConfirm.turned(3, true));
    // The inner display is large: a bottom sheet however it is turned.
    assertEquals(2076 - (int) Math.ceil(500 * density), StepUpConfirm.sheet(2152, 2076, density, 500, true)[1]);
    // Just over the system's line for large is not relied on.
    assertArrayEquals(box(0, 0, 2000, 1470), StepUpConfirm.sheet(2000, 1470, density, 500, true));
    assertEquals(0, StepUpConfirm.sheet(2000, 1510, density, 500, true)[0]);
    assertTrue(StepUpConfirm.sheet(2000, 1510, density, 500, true)[1] > 0);

    assertTrue(StepUpConfirm.meet(box(0, 0, 10, 10), box(9, 9, 20, 20)));
    assertFalse("edges that touch share no point", StepUpConfirm.meet(box(0, 0, 10, 10), box(0, 10, 10, 20)));
    assertFalse(StepUpConfirm.meet(box(0, 0, 10, 10), box(10, 0, 20, 10)));
    assertFalse("words not laid out yet are under nothing", StepUpConfirm.meet(box(0, 0, 0, 0), box(0, 0, 20, 20)));

    int min = Math.round(StepUpConfirm.MIN_WORDS_DP * density);
    int[] inner = box(0, 0, 2076, 2152), cover = box(0, 0, 1080, 2364), turned = box(0, 0, 2364, 1080);
    int[] sheet = StepUpConfirm.sheet(2076, 2152, density, StepUpConfirm.sheetDp(1, 1, 1), false);
    assertEquals(StepUpConfirm.CLEAR, StepUpConfirm.place(inner, inner, box(0, 120, 2076, sheet[1]), sheet, min, false));
    assertEquals("one pixel of the words under the sheet", StepUpConfirm.CRAMPED, StepUpConfirm.place(inner, inner, box(0, 120, 2076, sheet[1] + 1), sheet, min, false));
    assertEquals("beside another app, as tall as the display", StepUpConfirm.CLEAR,
        StepUpConfirm.place(box(0, 0, 1030, 2152), inner, box(0, 120, 1030, sheet[1]), sheet, min, false));
    assertEquals("the top half of a split screen", StepUpConfirm.UNDER_WINDOW,
        StepUpConfirm.place(box(0, 0, 2076, 1060), inner, box(0, 120, 2076, 500), sheet, min, false));
    // The cover display on its side, alone and beside another app: the words have no place.
    assertEquals(StepUpConfirm.TURNED, StepUpConfirm.place(turned, turned, box(0, 100, 2364, 100), side, min, false));
    assertEquals(StepUpConfirm.TURNED, StepUpConfirm.place(box(0, 0, 1182, 1080), turned, box(0, 100, 1182, 100), side, min, false));
    assertEquals("the layout as it was, the top 45% of the width's whole", StepUpConfirm.TURNED,
        StepUpConfirm.place(turned, turned, box(0, 100, 2364, 372), box(804, 0, 2364, 1080), min, false));
    // The cover display upside down: taller than wide, and still told to turn.
    int[] over = StepUpConfirm.sheet(1080, 2364, density, StepUpConfirm.sheetDp(1, 1, 1), StepUpConfirm.turned(2, false));
    assertArrayEquals(cover, over);
    assertEquals(StepUpConfirm.TURNED, StepUpConfirm.place(cover, cover, box(0, 120, 1080, 120), over, min, true));
    // Upright, with text so large that the sheet leaves nothing: said as what it is.
    int[] huge = StepUpConfirm.sheet(1080, 2364, density, StepUpConfirm.sheetDp(2, 2, 12), false);
    assertEquals(StepUpConfirm.CRAMPED, StepUpConfirm.place(cover, cover, box(0, 120, 1080, Math.max(120, huge[1])), huge, min, false));
    // The inner display turned, the same: turning it back gives the words more height.
    int[] wide = box(0, 0, 2152, 2076);
    int[] tall = StepUpConfirm.sheet(2152, 2076, density, 820, false);
    assertEquals(StepUpConfirm.TURNED, StepUpConfirm.place(wide, wide, box(0, 60, 2152, tall[1]), tall, min, false));

    StepUpConfirm.Gate gate = new StepUpConfirm.Gate();
    gate.attach(true);
    gate.focus(true);
    gate.placed(StepUpConfirm.TURNED);
    gate.laid(0, 800, 600);
    gate.settle();
    assertFalse("no prompt on a display turned so", gate.ask());
    assertEquals(StepUpConfirm.Gate.REFUSED, gate.leave());
    assertEquals(StepUpConfirm.TURNED, gate.where);
  }

  /**
   * The one gate before any prompt: the screen is in its window, in front, and its end has been
   * seen. A screen that loses the front before the prompt is asked for is over: no prompt rises
   * after whatever came over it, and there is no button to raise one.
   */
  @Test
  public void nothingIsAskedWhileTheScreenIsNotWhatTheOwnerSees() {
    StepUpConfirm.Gate gate = up();
    assertFalse("attached and not yet in front: no wait is timed", gate.focus(false));
    gate.settle();
    assertFalse("a wait with the window never in front counts for nothing", gate.ask());
    assertFalse("never in front yet: nothing was broken", gate.broken);
    assertTrue("in front: timed from now", gate.focus(true));
    assertFalse("in front, the wait not yet run", gate.ready());

    for (boolean settled : new boolean[] {false, true}) {
      gate = up();
      gate.focus(true);
      if (settled)
        gate.settle();
      assertFalse("covered: nothing is timed", gate.focus(false));
      assertTrue("covered: the approval is over", gate.broken);
      gate.settle();
      assertFalse(gate.ask());
      assertFalse("back in front: not timed again", gate.focus(true));
      gate.settle();
      assertFalse("back in front: still over", gate.ask());
    }

    // Out of its window (the activity rebuilt for a rotation or a fold, or ended): nothing is
    // asked, the going is told once, as a cancel, and nothing is asked after it.
    gate = up();
    gate.focus(true);
    gate.settle();
    gate.attach(false);
    assertFalse(gate.ask());
    assertEquals(StepUpConfirm.Gate.GONE, gate.leave());
    assertEquals("told once", 0, gate.leave());
    assertTrue(gate.gone());
    gate.attach(true);
    gate.focus(true);
    gate.settle();
    assertFalse("gone is gone", gate.ask());

    // Never in a window at all.
    gate = new StepUpConfirm.Gate();
    gate.placed(StepUpConfirm.CLEAR);
    gate.laid(0, 800, 600);
    assertFalse(gate.focus(true));
    gate.settle();
    assertFalse(gate.ask());

    // With the prompt up the window loses the focus to it: not broken. It goes while asking: a
    // cancel, once. A lapse is a lapse.
    gate = up();
    gate.focus(true);
    gate.settle();
    assertTrue(gate.ask());
    assertFalse("the prompt took the focus: nothing is timed", gate.focus(false));
    assertFalse("the prompt is not something that came over the screen", gate.broken);
    assertEquals(StepUpConfirm.Gate.GONE, gate.leave());
    assertFalse("nothing lapses after it has gone", gate.lapse());
    gate = up();
    gate.focus(true);
    assertTrue(gate.lapse());
    gate.settle();
    assertFalse("lapsed: not asked", gate.ask());
    assertEquals(StepUpConfirm.Gate.LAPSED, gate.leave());
    assertEquals(0, gate.leave());
  }

  /** A tap counts with another app's window elsewhere on the screen, never with one over it. */
  @Test
  public void aDictationBubbleElsewhereDoesNotMakeTheOwnersTapNobodys() {
    assertTrue(StepUp.ownersTap(0));
    assertTrue("Wispr Flow's overlay on the Fold", StepUp.ownersTap(android.view.MotionEvent.FLAG_WINDOW_IS_PARTIALLY_OBSCURED));
    assertFalse(StepUp.ownersTap(android.view.MotionEvent.FLAG_WINDOW_IS_OBSCURED));
    assertFalse(StepUp.ownersTap(android.view.MotionEvent.FLAG_WINDOW_IS_OBSCURED | android.view.MotionEvent.FLAG_WINDOW_IS_PARTIALLY_OBSCURED));
  }

  /**
   * An approval button's own click is the owner's tap, however it was made: a keyboard's Enter
   * and a screen reader's press click with no touch at all. A click from a touch made through a
   * window covering one of its points is not one, and says so; once that gesture is over, a later
   * click is judged on its own.
   */
  @Test
  public void aClickCountsUnlessItsTouchWasThroughAWindowOverIt() {
    long t = 1_000_000, hidden = StepUp.Touches.WAS_COVERED;
    StepUp.Touches touches = new StepUp.Touches();
    assertEquals("a keyboard or TalkBack click, no touch before it", t, tapped(touches, t));

    touches = new StepUp.Touches();
    touches.down(false);
    touches.lift(false);
    assertEquals("an ordinary tap", t, tapped(touches, t));

    // Covered at the down, at the lift, or both: the click that follows is nobody's, and is told apart.
    for (boolean[] covered : new boolean[][] {{true, true}, {true, false}, {false, true}}) {
      touches = new StepUp.Touches();
      touches.down(covered[0]);
      int done = touches.lift(covered[1]);
      assertEquals("through a covering window", hidden, tapped(touches, t));
      // The gesture's click has run: a keyboard's or a screen reader's next one counts.
      touches.gestureDone(done);
      assertEquals(t + 30, tapped(touches, t + 30));
    }

    // A second finger taps the covered button while the first rests on a clear part of the screen.
    touches = new StepUp.Touches();
    touches.down(false);
    touches.cover(true);
    touches.cover(false);
    assertEquals("the second finger's point counts", hidden, tapped(touches, t));
    touches.lift(false);
    assertEquals("still covered at the first finger's lift", hidden, tapped(touches, t));

    // A long press clicks while the finger is still down: covered from the down.
    touches = new StepUp.Touches();
    touches.down(true);
    assertEquals(hidden, tapped(touches, t));

    // A late end of an earlier gesture does not uncover the one under way.
    touches = new StepUp.Touches();
    touches.down(false);
    int earlier = touches.lift(false);
    touches.down(true);
    touches.lift(true);
    touches.gestureDone(earlier);
    assertEquals(hidden, tapped(touches, t));
  }

  /** The end of what is drawn counts as seen only for the layout it was seen in. */
  @Test
  public void wordsThatGrowBelowTheScreenAreNotApprovedUnseen() {
    StepUpConfirm.Gate gate = up();
    gate.focus(true);
    assertTrue("all of it fits", gate.read);
    // It grows taller than its room before the prompt: not read.
    gate.laid(0, 800, 1400);
    assertFalse(gate.read);
    assertTrue(gate.tall);
    gate.settle();
    assertFalse("its end not seen", gate.ready());
    assertTrue(gate.laid(600, 800, 1400));
    gate.settle();
    assertTrue(gate.ready());
    gate.laid(0, 800, 1400);
    assertTrue("seen stays seen in the same layout", gate.ready());
    // Its room shrinks (a bar, the keyboard): asked again.
    gate.laid(0, 500, 1400);
    assertFalse(gate.ask());
    // Not laid out yet is not read.
    StepUpConfirm.Gate early = new StepUpConfirm.Gate();
    early.attach(true);
    early.laid(0, 0, 0);
    early.focus(true);
    early.settle();
    assertFalse(early.ask());
  }

  /**
   * One tap, one prompt: an approval is shown only when what an approval button's click runs asks
   * for it, and each click begins at most one. A module that asks later (after a sheet, a turn,
   * a signature, or with no tap at all) is refused, and so is one that asks for itself after a
   * tap on any other button, which arms nothing. A tap soon after another approval ended waits
   * out the quiet.
   */
  @Test
  public void onlyTheApprovalButtonsOwnClickBeginsAnApproval() {
    long t = 1_000_000, no = StepUp.Touches.UNTAPPED;
    StepUp.Touches touches = new StepUp.Touches();
    assertEquals("no tap at all, or a tap on some other button", no, touches.begin(t));

    touches.click();
    assertEquals("asked in the click", t + 50, touches.begin(t + 50));
    assertEquals("the same click does not begin a second approval", no, touches.begin(t + 100));
    touches.clickDone();

    // The click is handled and nothing asked: what asks later has none.
    touches.click();
    touches.clickDone();
    assertEquals("asked after the click was handled", no, touches.begin(t));

    // A sheet opened under a raised prompt ends the approval; the module asks again at once.
    touches = new StepUp.Touches();
    tapped(touches, t);
    touches.end(t + 2000);
    assertEquals("re-asked after a sheet ended it under the prompt", no, touches.begin(t + 2010));

    // A tap made just after an approval ended: the screen comes, the prompt after the quiet.
    touches = new StepUp.Touches();
    touches.end(t);
    assertEquals(t + StepUp.QUIET_MS, tapped(touches, t + 600));
    assertEquals("after the quiet: now", t + StepUp.QUIET_MS + 150, tapped(touches, t + StepUp.QUIET_MS + 150));

    // An approval that ends inside a click takes the click with it.
    touches = new StepUp.Touches();
    touches.click();
    touches.end(t);
    assertEquals(no, touches.begin(t + 10));
  }

  /** Nothing alerts over an approval's screen; what was posted then is shown after it. */
  @Test
  public void aNotificationPostedDuringAnApprovalIsHeldUntilItEnds() {
    Notifications.Hold hold = new Notifications.Hold();
    assertFalse("no approval: posted now", hold.hold(false, "a", Values.map("title", "a")));
    assertTrue("an approval up: held, not alerted", hold.hold(true, "a", Values.map("title", "a1")));
    assertTrue(hold.hold(true, "b", Values.map("title", "b")));
    assertTrue("the last of an id is what is held", hold.hold(true, "a", Values.map("title", "a2")));
    hold.hold(true, "c", Values.map("title", "c"));
    hold.cancel("c");
    assertTrue("nothing is released while the approval is up", hold.release(true).isEmpty());
    java.util.List<java.util.Map<String, Object>> out = hold.release(false);
    assertEquals(2, out.size());
    assertEquals("b", out.get(0).get("title"));
    assertEquals("a2", out.get(1).get("title"));
    assertTrue("released once", hold.release(false).isEmpty());

    // A banner that alerted just before the screen came up: the screen waits for it to go.
    assertEquals("no banner", 0, hold.banner(10_000, 6000));
    hold.alerted(10_000);
    assertEquals(6000, hold.banner(10_000, 6000));
    assertEquals(1000, hold.banner(15_000, 6000));
    assertEquals("gone", 0, hold.banner(16_000, 6000));

    // A first post that is silent still peeks on a channel of importance HIGH: noted, re-timing.
    Notifications.Hold fresh = new Notifications.Hold();
    Notifications.noteBanner(fresh, android.app.NotificationManager.IMPORTANCE_DEFAULT, 20_000);
    assertEquals("a channel that does not peek", 0, fresh.banner(20_000, 6000));
    Notifications.noteBanner(fresh, android.app.NotificationManager.IMPORTANCE_HIGH, 20_000);
    assertEquals("a silent post on a peeking channel", 6000, fresh.banner(20_000, 6000));
  }

  /** The lab's knob only in a lab build, never shorter than the pause without it and never past a minute. */
  @Test
  public void theSettleKnobIsTheLabsAloneAndBounded() {
    assertEquals("not a lab build: the knob is not read", StepUpConfirm.SETTLE_MS, StepUpConfirm.settleMs(false, 12_000));
    assertEquals(12_000, StepUpConfirm.settleMs(true, 12_000));
    assertEquals("never shorter", StepUpConfirm.SETTLE_MS, StepUpConfirm.settleMs(true, 1));
    assertEquals("never past the ceiling", StepUpConfirm.MAX_SETTLE_MS, StepUpConfirm.settleMs(true, Long.MAX_VALUE));
    assertTrue(StepUpConfirm.MAX_SETTLE_MS <= 60_000);
  }

  /** A key is kept only while it is the one made for what the service asks now. */
  @Test
  public void aKeyIsKnownByTheChallengeInItsOwnAttestation() {
    String asked = "ASKEDBYTHEMAC0123456789AB";
    java.io.ByteArrayOutputStream der = new java.io.ByteArrayOutputStream();
    der.write(new byte[] {0x30, 0x40, 0x02, 0x02, 0x01, 0x2c, 0x0a, 0x01, 0x01, 0x04, (byte) asked.length()}, 0, 11);
    der.write(asked.getBytes(StandardCharsets.UTF_8), 0, asked.length());
    der.write(new byte[] {0x04, 0x00, 0x30, 0x00}, 0, 4);
    byte[] attestation = der.toByteArray();
    assertTrue(StepUp.holdsChallenge(attestation, asked));
    assertFalse(StepUp.holdsChallenge(attestation, asked.substring(1)));
    assertFalse(StepUp.holdsChallenge(attestation, asked + "C"));
    assertFalse(StepUp.holdsChallenge(attestation, "ANOTHERCHALLENGE012345678"));
    assertFalse(StepUp.holdsChallenge(attestation, ""));
    assertFalse(StepUp.holdsChallenge(new byte[0], asked));
    assertFalse(StepUp.madeFor(null, asked));
  }
}
