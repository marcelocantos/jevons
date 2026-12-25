// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.function.BiConsumer;
import java.util.function.Consumer;
import java.util.function.LongSupplier;

/**
 * A listen that outlives its links: to the recogniser, or through the Mac to it. A phone changes
 * networks and drives through places with none, and the service restarts whenever a new build
 * is installed, which is any time. None of that may cost the owner a word or show (the owner,
 * 2026-12-25: a dictation completes late, never incomplete, with no warning). When a link goes,
 * the microphone stays open here and its audio is kept;
 * a new link is dialled every second (a direct one with a key of its own), and when one answers
 * it is sent the audio the words do not yet cover. The words already made final are carried in front of the new link's words, so
 * the listen's words only ever grow, as if nothing had happened.
 *
 * <p>What the old link made final, and how much audio that covered (final_ms, the provider's
 * own count), say where the new link starts: nothing is said twice and nothing is lost. A
 * service that gives no count (one built before final_ms) has all of the link's audio heard
 * again, and no words carried.
 *
 * <p>An outage longer than {@link #GIVE_UP_MILLIS} is a real one, and the listen fails. Before
 * any word was heard it fails sooner ({@link #UNHEARD_MILLIS}): another recogniser may do. While it mends, {@code mending} is told (the
 * module holds the turn's pause: the owner's silence is not measured by words that cannot
 * come back yet).
 */
final class MendedLink implements VoiceLink {
  /** How often a lost relay is dialled again. */
  static final long RETRY_MILLIS = 1000;
  /** The longest a lost link is waited for before the listen fails as an outage. */
  static final long GIVE_UP_MILLIS = 120_000;
  /** The same for a listen in which no word has been heard. */
  static final long UNHEARD_MILLIS = 20_000;
  /** Audio kept for a new link: more than an outage may last and the words still unsettled at its start. */
  static final int MAX_KEPT_BYTES = 180 * 2 * HostedSpeech.SAMPLE_RATE;
  /** Bytes per second of the audio. */
  private static final double RATE = 2.0 * HostedSpeech.SAMPLE_RATE;

  /** Makes one relay: its records go to receive, and failed runs once if it goes. */
  interface Maker {
    VoiceLink make(Consumer<String> receive, Runnable failed);
  }

  private final Maker maker;
  private final Consumer<String> receive;
  private final Runnable failed;
  private final Consumer<Boolean> mending;
  private final BiConsumer<Runnable, Long> schedule;
  private final LongSupplier clock;

  private Map<String, Object> start = map();
  private VoiceLink link;
  /** Counts links, so the records and failure of a dropped one do nothing. */
  private int generation;
  /** The audio the current link has had that its final words do not yet cover, in order. */
  private final ArrayDeque<byte[]> kept = new ArrayDeque<>();
  private long keptBytes;
  /** Where kept begins, in bytes of the current link's audio. */
  private long keptFrom;
  /** Bytes given to the current link; where its last final words end, or -1 if never said. */
  private long linkBytes, finalBytes = -1;
  /** Bytes of the listen's audio before the current link began (for "heard"). */
  private long before;
  /** The words made final by links before this one, and by this one so far. */
  private String carried = "", linkFinal = "";
  /** When the link was lost, or -1 while it is up. */
  private long lostAt = -1;
  private boolean stopped, ended, closed, gaveUp;
  /** Whether any word was heard in this listen, and by the link in use. */
  private boolean spoken, linkSpoke;
  /** A link heard words and then ended without them: it is asked again once. */
  private boolean askedAgain;

  MendedLink(Maker maker, Consumer<String> receive, Runnable failed, Consumer<Boolean> mending,
      BiConsumer<Runnable, Long> schedule, LongSupplier clock) {
    this.maker = maker;
    this.receive = receive;
    this.failed = failed;
    this.mending = mending;
    this.schedule = schedule;
    this.clock = clock;
  }

  @Override public synchronized void start(Map<String, Object> fields) {
    start = new HashMap<>(fields);
    dial();
  }

  /** Whether the link is down and being dialled again. */
  @Override public synchronized boolean mending() {
    return lostAt >= 0 && !closed && !gaveUp;
  }

  /**
   * Makes a link and gives it the kept audio (none at the start), then the stop if there was one.
   * Returns the generation of a link that could not take it all (its queue is full), or 0.
   */
  private int dial() {
    int mine = ++generation;
    link = maker.make(text -> heard(mine, text), () -> lost(mine));
    before += keptFrom;
    keptFrom = 0;
    linkBytes = 0;
    finalBytes = -1;
    linkFinal = "";
    linkSpoke = false;
    settled = "";
    pieces.clear();
    Map<String, Object> fields = new HashMap<>(start);
    if (mine > 1)
      // A new link's first audio is the past: the service may send it faster (as after a wait).
      fields.put(WaitingLink.WAITED, true);
    VoiceLink made = link;
    made.start(fields);
    for (byte[] frame : kept) {
      if (mine != generation)
        return 0; // it failed as it started: lost has dialled again
      try {
        made.audio(frame);
      } catch (IllegalStateException full) {
        return mine;
      }
      linkBytes += frame.length;
    }
    if (stopped && mine == generation)
      made.stop();
    return 0;
  }

  @Override public void audio(byte[] frame) {
    // A link whose queue is full (one that is hung, connecting to a service still starting)
    // is a lost link: dialled again, its audio kept. Never the end of the listen
    // (2026-12-22 22:38:42 on the Fold: "the voice connection fell behind" three seconds
    // into a mend).
    int full = take(frame);
    if (full != 0)
      lost(full);
  }

  /** Keeps the frame and gives it to the link; returns the link's generation if it was full. */
  private synchronized int take(byte[] frame) {
    if (closed || stopped || gaveUp)
      return 0;
    byte[] mine = frame.clone();
    kept.addLast(mine);
    keptBytes += mine.length;
    while (keptBytes > MAX_KEPT_BYTES) {
      // Longer than any link could take back at once: the oldest is let go (a mend after this
      // starts later than the final words, so a little may be missing; said in the log).
      byte[] old = kept.removeFirst();
      keptBytes -= old.length;
      keptFrom += old.length;
    }
    // A redialled link takes the microphone at once, before it has said anything (mending
    // ends only with its first words): what comes meanwhile is the next of its audio.
    if (link == null)
      return 0;
    try {
      link.audio(mine);
    } catch (IllegalStateException full) {
      return generation;
    }
    linkBytes += mine.length;
    return 0;
  }

  /** A record from link mine: its words go out behind the words carried from earlier links. */
  private void heard(int mine, String text) {
    String out;
    boolean back = false;
    boolean over;
    synchronized (this) {
      if (mine != generation || closed)
        return;
      over = cutShort(text);
    }
    if (over) {
      lost(mine);
      return;
    }
    synchronized (this) {
      if (mine != generation || closed)
        return;
      if (lostAt >= 0) {
        lostAt = -1;
        back = true;
      }
      out = rewritten(text);
    }
    if (back)
      mending.accept(false);
    receive.accept(out);
  }

  /**
   * Whether a record is a link's end that is not the listen's: words were heard, and it failed,
   * reached its limit, or finished without them. Another link hears the rest. (Before any word,
   * a refusal is the listen's own: the day's allowance, no key.)
   */
  private boolean cutShort(String text) {
    Map<String, Object> record;
    try {
      record = obj(decode(text));
    } catch (Exception unreadable) {
      return false;
    }
    if ("text".equals(s(record, "type")) && !HostedSpeech.words(record).isEmpty()) {
      spoken = true;
      linkSpoke = true;
    }
    if (!"end".equals(s(record, "type")) || !spoken)
      return false;
    if (!"stopped".equals(s(record, "reason")) || !yes(record.get("complete")))
      return !"cancelled".equals(s(record, "reason")) && !"replaced".equals(s(record, "reason"));
    if (linkSpoke && linkFinal.isBlank() && !askedAgain) {
      askedAgain = true;
      return true;
    }
    return false;
  }

  /** The record as the listen is told it: the carried words in front of the link's own. */
  private String rewritten(String text) {
    Map<String, Object> record;
    try {
      record = obj(decode(text));
    } catch (Exception unreadable) {
      return text; // the listen itself says what is wrong with it
    }
    switch (s(record, "type")) {
      case "text":
        linkFinal = s(record, "final");
        if (record.get("final_ms") instanceof Number ms) {
          finalBytes = Math.min(linkBytes, Math.round(seam(record, ms.doubleValue()) / 1000 * RATE) & ~1L);
          drop(finalBytes);
        }
        if (carried.isEmpty())
          return text;
        // (Its partial words begin at the seam while it has made none final.)
        if (linkFinal.isBlank())
          record.put("partial", unechoed(s(record, "partial")));
        record.put("final", joined(carried, unechoed(linkFinal)));
        record.remove("final_ms");
        return json(record);
      case "heard":
        if (before == 0)
          return text;
        record.put("seconds", num(record.get("seconds"), 0) + before / RATE);
        return json(record);
      default:
        return text;
    }
  }

  /** The final words' pieces, {text, start, end}, when the link times them. */
  private final List<Object[]> pieces = new ArrayList<>();
  /** The final words that need not be heard again: what a next link's words go behind. */
  private String settled = "";
  /** The word the link in use was to hear again, first of all; empty when there is none. */
  private String again = "";

  private static String plain(String word) {
    return word.toLowerCase(Locale.ROOT).replaceAll("[^\\p{L}\\p{N}]", "");
  }

  /**
   * A new link's words without the echo of the word before the seam. The words' times are near,
   * not exact, so the audio it begins with may hold the end of that word, and it writes it once
   * more ("but But not before"). It is an echo when the word that was to be heard again follows it.
   */
  private String unechoed(String text) {
    String said = text.stripLeading();
    String[] first = said.split("\\s+", 3);
    if (again.isEmpty() || first.length < 2 || !plain(first[1]).equals(again))
      return text;
    String before = carried.stripTrailing();
    if (!plain(before.substring(before.lastIndexOf(' ') + 1)).equals(plain(first[0])))
      return text;
    return said.substring(first[0].length());
  }

  /** Silence after the last final word by which the word is certainly whole. */
  private static final double WHOLE_MILLIS = 1500;

  /**
   * Where a link after this one takes up, in milliseconds of this one's audio; settled is the
   * words before it. The provider's count of what is final may end inside the next word, or its
   * last piece be half a word, and a recogniser that begins there hears another word ("80 cm
   * deep" came back as "80 cm Babe", 2026-12-25). So the last word is heard again, whole, from
   * the gap before it, and only the words before that stand. Without the words' times it is
   * the provider's count, and all its final words.
   */
  private double seam(Map<String, Object> record, double finalMs) {
    settled = linkFinal;
    if (!(record.get("tokens_from") instanceof Number from)) {
      pieces.clear();
      return finalMs;
    }
    while (pieces.size() > from.intValue())
      pieces.remove(pieces.size() - 1);
    for (Object o : list(record.get("tokens_final"))) {
      Map<String, Object> t = obj(o);
      if (!(t.get("s") instanceof Number start) || !(t.get("e") instanceof Number end))
        return finalMs;
      pieces.add(new Object[] {s(t, "t"), start.doubleValue(), end.doubleValue()});
    }
    StringBuilder all = new StringBuilder();
    int word = 0, at = 0;
    for (int i = 0; i < pieces.size(); i++) {
      String piece = (String) pieces.get(i)[0];
      if (i > 0 && !piece.isEmpty() && Character.isWhitespace(piece.charAt(0))) {
        word = i;
        at = all.length();
      }
      all.append(piece);
    }
    if (pieces.isEmpty() || !all.toString().equals(linkFinal))
      return finalMs;
    if (finalMs - (double) pieces.get(pieces.size() - 1)[2] >= WHOLE_MILLIS)
      return finalMs - WHOLE_MILLIS / 2;
    settled = all.substring(0, at);
    if (word == 0)
      return 0;
    return ((double) pieces.get(word - 1)[2] + (double) pieces.get(word)[1]) / 2;
  }

  /** Lets go of kept audio up to upTo (bytes of the current link): its words are final. */
  private void drop(long upTo) {
    while (!kept.isEmpty() && keptFrom < upTo) {
      byte[] first = kept.peekFirst();
      long end = keptFrom + first.length;
      if (end <= upTo) {
        kept.removeFirst();
        keptBytes -= first.length;
        keptFrom = end;
      } else {
        // The final words end inside this frame: only what follows them is kept.
        int cut = (int) (upTo - keptFrom);
        kept.removeFirst();
        kept.addFirst(Arrays.copyOfRange(first, cut, first.length));
        keptBytes -= cut;
        keptFrom = upTo;
      }
    }
  }

  /** The earlier words and the new ones, with one space between when neither has it. */
  static String joined(String earlier, String later) {
    if (earlier.isEmpty())
      return later;
    if (later.isEmpty())
      return earlier;
    boolean spaced = Character.isWhitespace(earlier.charAt(earlier.length() - 1))
        || Character.isWhitespace(later.charAt(0));
    return spaced ? earlier + later : earlier + " " + later;
  }

  /** Link mine went: its final words are carried, and another is dialled. */
  private void lost(int mine) {
    boolean first;
    synchronized (this) {
      if (mine != generation || closed || ended || gaveUp)
        return;
      first = lostAt < 0;
      if (first)
        lostAt = clock.getAsLong();
      // The words made final are carried, and the audio after them is sent again. Without the
      // provider's count, all of this link's audio is sent again while it is all still kept,
      // and nothing is carried: the new link hears it all (as a revision of the same words).
      // Only past what is kept are the words carried with all that is kept (a word may come
      // twice; none is lost).
      if (finalBytes >= 0 || keptFrom > 0)
        carried = joined(carried, unechoed(finalBytes >= 0 ? settled : linkFinal));
      // (A link that gave no final words leaves the seam where it was.)
      if (finalBytes >= 0)
        again = plain(linkFinal.substring(Math.min(linkFinal.length(), settled.length())));
      if (finalBytes >= 0)
        drop(finalBytes);
      linkFinal = "";
      VoiceLink old = link;
      link = null;
      generation++;
      if (old != null)
        old.close();
      HostLog.i("Jevons", "voice: the link went mid-dictation; audio is kept ("
          + String.format(Locale.ROOT, "%.1f", keptBytes / RATE) + " s) and another dialled");
    }
    if (first)
      mending.accept(true);
    schedule.accept(this::redial, first ? 0L : RETRY_MILLIS);
  }

  private void redial() {
    boolean give;
    int full = 0;
    synchronized (this) {
      if (closed || gaveUp || lostAt < 0 || link != null)
        return;
      give = clock.getAsLong() - lostAt >= (spoken ? GIVE_UP_MILLIS : UNHEARD_MILLIS);
      if (give) {
        gaveUp = true;
        kept.clear();
        keptBytes = 0;
      } else {
        full = dial();
      }
    }
    if (full != 0)
      lost(full);
    if (give) {
      HostLog.i("Jevons", "voice: no link could be made: the dictation ends");
      failed.run();
    }
  }

  @Override public synchronized void stop() {
    if (stopped)
      return;
    stopped = true;
    if (link != null)
      link.stop();
  }

  @Override public synchronized void ended() {
    ended = true;
    if (link != null)
      link.ended();
  }

  @Override public synchronized void close() {
    closed = true;
    kept.clear();
    keptBytes = 0;
    if (link != null)
      link.close();
    link = null;
  }
}
