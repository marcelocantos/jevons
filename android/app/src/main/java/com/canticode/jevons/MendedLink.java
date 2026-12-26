// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.function.BiConsumer;
import java.util.function.Consumer;
import java.util.function.LongSupplier;

/**
 * A listen owns its audio across changes of network, provider stream or Mac relay.
 * SonioxStream resumes a socket. When even the stream is gone, this class keeps the
 * settled prefix and starts the new recogniser in the last confirmed pause. A service
 * without audio positions receives all of the previous link's audio.
 *
 * <p>Once we have audio, the retry budget controls the dial rate, never deletion. The
 * microphone seals the segment before the in-memory buffer fills. A long outage remains
 * cancellable, with no partial send. Only the caller may discard a recording.
 */
final class MendedLink implements VoiceLink {
  static final long RETRY_MILLIS = 1000;
  static final long SLOW_AFTER_MILLIS = 20_000;
  static final long SLOW_RETRY_MILLIS = 10_000;
  /**
   * After a stop, how long the listen is kept with the provider hearing nothing more of it. Longer
   * than a socket resume or the stall watch needs (both under 15 s), so a change of network does not
   * spend it, and short enough that a dead recovery is said before the owner has given up. A long
   * replay that is moving is never cut: only silence counts.
   */
  static final long NO_PROGRESS_MILLIS = SLOW_AFTER_MILLIS;
  /** After a stop, how many links that were hearing the recording may drop before it is given up. */
  static final int MAX_DROPS = 3;
  /** Three minutes of unsettled audio in RAM. Reserve room for a stop and its microphone tail. */
  static final int MAX_KEPT_BYTES = 180 * 2 * HostedSpeech.SAMPLE_RATE;
  static final int SEAL_BYTES = MAX_KEPT_BYTES - (int)(HostedSpeech.STOP_TAIL_MAX_MILLIS * 2
      * HostedSpeech.SAMPLE_RATE / 1000) - HostedSpeech.FRAME_BYTES;
  private static final String UNCONFIRMED = "the last words did not arrive";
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
  private long linkBytes, processed, finalBytes = -1;
  /** Bytes of the listen's audio before the current link began (for "heard"). */
  private long before;
  /** The words made final by links before this one, and by this one so far. */
  private String carried = "", linkFinal = "";
  /** When the link was lost, or -1 while it is up. */
  private long lostAt = -1;
  private long answeredAt;
  /** When a provider last heard more of the listen (the bound after a stop); 0 before. */
  private long progressAt;
  /** Whether the current link has heard any of the audio. */
  private boolean linkHeard;
  /** Links that were hearing the recording and dropped after the stop. */
  private int drops;
  /** A key the provider would not take has been answered with a new grant already. */
  private boolean renewed;
  private String replayText, previousText;
  // Two direct-link watchdog periods also cover a relay that keeps answering
  // its polls without any new recognition records.
  static final long SILENT_MILLIS = 2 * DirectRecognition.STALLED_MS;
  private boolean stopped, ended, closed, gaveUp, sealing;
  /** Whether any word was heard in this listen. */
  private boolean spoken;
  /** Written speech not yet accounted for by a confirmed pause or a final. */
  private boolean owesWords, linkSpoke, askedAgain;
  private long stoppedAt;
  private FirstSpeech ears = new FirstSpeech();
  private int quietSeconds;
  private final List<Map<String, Object>> linkTokens = new ArrayList<>(), carriedTokens = new ArrayList<>();
  private int settledPieces;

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
    return !closed && !gaveUp && (lostAt >= 0 || (link != null && link.mending()));
  }

  /**
   * Makes a link and gives it the kept audio (none at the start), then the stop if there was one.
   * Returns the generation of a link that could not take it all (its queue is full), or 0.
   */
  private int dial() {
    int mine = ++generation;
    link = maker.make(text -> heard(mine, text), () -> dropped(mine));
    before += keptFrom;
    keptFrom = 0;
    linkBytes = processed = 0;
    linkHeard = false;
    answeredAt = clock.getAsLong();
    replayText = previousText = null;
    finalBytes = -1;
    linkFinal = "";
    linkSpoke = false;
    settled = "";
    timedPieces = 0;
    timedChars = 0;
    lastEnd = 0;
    settledPieces = 0;
    linkTokens.clear();
    Map<String, Object> fields = new HashMap<>(start);
    fields.put("progress", true);
    fields.put("recover", true);
    if (mine > 1)
      // A new link's first audio is the past: the service may send it faster (as after a wait).
      fields.put(WaitingLink.WAITED, true);
    // The entire utterance may already be final. A replacement can be
    // left with nothing but confirmed silence after the last word.
    if (!carried.isEmpty()) fields.put(HostedSpeech.CARRIED, true);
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
      stopCurrent();
    return 0;
  }

  @Override public void audio(byte[] frame) {
    // A link whose queue is full (one that is hung, connecting to a service still starting)
    // is a lost link: dialled again, its audio kept. Never the end of the listen
    // (2026-12-22 22:38:42 on the Fold: "the voice connection fell behind" three seconds
    // into a mend).
    int full;
    boolean seal;
    int quiet = 0;
    synchronized (this) {
      if (!closed && !stopped && !ended && !gaveUp) {
        ears.take(frame);
        int seconds = (int) ears.quiet();
        if (mending() && seconds > quietSeconds) quiet = seconds;
        quietSeconds = seconds;
      }
      full = take(frame);
      seal = !sealing && keptBytes >= SEAL_BYTES;
      if (seal) sealing = true;
    }
    if (full != 0) lost(full);
    if (seal) receive.accept(json(map("type", "capacity")));
    else if (quiet > 0) receive.accept(json(map("type", "local_quiet", "seconds", quiet)));
  }

  /** Keeps the frame and gives it to the link; returns the link's generation if it was full. */
  private int take(byte[] frame) {
    if (closed || stopped || ended || gaveUp)
      return 0;
    if (keptBytes + frame.length > MAX_KEPT_BYTES)
      throw new IllegalStateException("voice buffer full"); // the stop itself failed to run
    byte[] mine = frame.clone();
    kept.addLast(mine);
    keptBytes += mine.length;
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
    if (clock.getAsLong() - answeredAt >= SILENT_MILLIS && !link.mending())
      return generation;
    return 0;
  }

  /** A record from link mine: its words go out behind the words carried from earlier links. */
  private void heard(int mine, String text) {
    Map<String, Object> record;
    try {
      record = obj(decode(text));
    } catch (Exception unreadable) {
      dropped(mine);
      return;
    }
    String out;
    boolean back = false;
    String caughtUp = null;
    synchronized (this) {
      if (mine != generation || closed || ended) return;
      Verdict verdict = judge(record);
      if (verdict == Verdict.AGAIN) {
        out = null;
      } else {
        long through = processed;
        out = rewritten(record, text);
        boolean changed = "text".equals(s(record, "type")) && !text.equals(previousText);
        if (changed) previousText = text;
        if (processed > through || changed) answeredAt = clock.getAsLong();
        if (processed > through || changed && !HostedSpeech.words(record).isEmpty()) {
          progressAt = clock.getAsLong();
          linkHeard = true;
        }
        // Do not start the pause timer on the first words of a long replay.
        // A previous attempt may already have shown the owner a provisional tail.
        if (lostAt >= 0 && linkBytes - processed <= RATE && (!owesWords || linkSpoke)) {
          lostAt = -1;
          back = true;
          if (!"text".equals(s(record, "type"))) caughtUp = replayText;
          replayText = null;
        } else if (lostAt >= 0) {
          if ("text".equals(s(record, "type"))) {
            if (!HostedSpeech.words(record).isEmpty()) replayText = out;
            return;
          }
          // WaitingLink must not mistake a quiet part of a replay for the
          // end of a noise and close the recording ahead of its speech.
          if ("heard".equals(s(record, "type"))) return;
        }
        if ("end".equals(s(record, "type"))) ended = true;
      }
    }
    if (out == null) {
      lost(mine);
      return;
    }
    if (back) mending.accept(false);
    if (caughtUp != null) receive.accept(caughtUp);
    // Do not erase the provisional draft on the way to an empty or
    // incomplete end. A replacement supplies a whole revision.
    if ("text".equals(s(record, "type")) && HostedSpeech.words(record).isEmpty()) return;
    if (!"heard".equals(s(record, "type")) || yes(start.get(WaitingLink.WAITED))) receive.accept(out);
  }

  /** What a link's record means for the listen: told as it is, or a link to make again. */
  private enum Verdict { TELL, AGAIN }

  /**
   * Only a confirmed stop can release kept speech. A failure before the first partial is as
   * recoverable as one after it, including a relay's empty result. After the stop, a link that
   * came to its end without confirming it (an empty final, a typed unconfirmed one, or any other
   * end after it had heard the audio) is asked once more; the next such end is told as it is,
   * unconfirmed. An end that heard nothing is bounded by progress (NO_PROGRESS_MILLIS). The
   * record may be rewritten here to say how the listen ended.
   */
  private Verdict judge(Map<String, Object> record) {
    if ("text".equals(s(record, "type")) && !HostedSpeech.words(record).isEmpty()) {
      spoken = linkSpoke = owesWords = true;
    }
    if (!"end".equals(s(record, "type"))) return Verdict.TELL;
    String reason = s(record, "reason");
    String failure = s(record, "failure");
    if ("credential".equals(failure)) {
      // A temporary key the provider would not take is a new grant's to fix, once. A revoked
      // key is refused by the Mac when that grant is asked for.
      if (!renewed) {
        renewed = true;
        return Verdict.AGAIN;
      }
      record.put("failure", "unavailable");
      return Verdict.TELL;
    }
    if ("unavailable".equals(failure) || "invalid_audio".equals(failure) || "limit".equals(failure)
        || "cancelled".equals(reason) || "replaced".equals(reason)) return Verdict.TELL;
    boolean complete = "stopped".equals(reason) && yes(record.get("complete"));
    boolean emptyFinal = complete && owesWords && linkFinal.isBlank();
    if (!stopped || (complete && !emptyFinal))
      return stopped ? Verdict.TELL : Verdict.AGAIN;
    if (emptyFinal || "unconfirmed".equals(failure) || linkHeard) {
      if (askedAgain) {
        record.put("reason", "error");
        record.put("complete", false);
        record.put("failure", "unconfirmed");
        record.put("message", UNCONFIRMED);
        return Verdict.TELL;
      }
      askedAgain = true;
      start.put("retried", true);
    }
    return Verdict.AGAIN;
  }

  /** The record as the listen is told it: the carried words in front of the link's own. */
  private String rewritten(Map<String, Object> record, String text) {
    switch (s(record, "type")) {
      case "text":
        linkFinal = s(record, "final");
        double heard = Math.max(num(record.get("heard_ms"), 0), num(record.get("final_ms"), 0));
        processed = Math.max(processed, Math.round(heard * RATE / 1000));
        settle(record);
        if (lostAt >= 0) {
          // The pitch track covers the original capture. Give it original times
          // and the whole token revision when a replay can have hidden deltas.
          List<Map<String, Object>> tokens = new ArrayList<>(carriedTokens);
          String linkWords = joined(carried, linkFinal);
          tokens.addAll(linkTokens);
          String partial = s(record, "partial");
          List<Map<String, Object>> tail = new ArrayList<>();
          for (Object o : list(record.get("tokens_partial")))
            tail.add(absoluteToken(obj(o)));
          if (tail.isEmpty() && !partial.isEmpty()) tail.add(map("t", partial));
          record.put("tokens_from", 0);
          record.put("tokens_final", linkTokens.isEmpty() && linkFinal.isEmpty() ? tokens : spell(tokens, linkWords));
          record.put("tokens_partial", spell(tail, partial));
        }
        else if (record.containsKey("tokens_from")) {
          record.put("tokens_from", num(record.get("tokens_from"), 0) + carriedTokens.size());
          for (String key : List.of("tokens_final", "tokens_partial")) {
            List<Map<String, Object>> tokens = new ArrayList<>();
            for (Object o : list(record.get(key))) tokens.add(absoluteToken(obj(o)));
            record.put(key, tokens);
          }
          if (!carried.isEmpty() && num(record.get("tokens_from"), -1) == carriedTokens.size()
              && !linkTokens.isEmpty()) {
            List<Map<String, Object>> delta = new ArrayList<>();
            for (Object o : list(record.get("tokens_final"))) delta.add(obj(o));
            record.put("tokens_final", spell(delta, joined(carried, linkFinal).substring(carried.length())));
          }
        }
        if (carried.isEmpty())
          return json(record);
        record.put("final", joined(carried, linkFinal));
        if (linkFinal.isEmpty() && !s(record, "partial").isEmpty()) {
          String together = joined(carried, s(record, "partial"));
          String joinedTail = together.substring(carried.length());
          record.put("partial", joinedTail);
          if (record.containsKey("tokens_partial")) {
            List<Map<String, Object>> tail = new ArrayList<>();
            for (Object o : list(record.get("tokens_partial"))) tail.add(obj(o));
            record.put("tokens_partial", spell(tail, joinedTail));
          }
        }
        record.remove("final_ms");
        return json(record);
      case "heard":
        processed = Math.max(processed, Math.round(num(record.get("seconds"), 0) * RATE));
        if (before == 0)
          return text;
        record.put("seconds", num(record.get("seconds"), 0) + before / RATE);
        return json(record);
      case "end":
        processed = linkBytes;
        return json(record);
      default:
        return text;
    }
  }

  private String settled = "";
  private int timedPieces, timedChars;
  private double lastEnd;

  /**
   * A grant is a new recognition context. Cutting at final_audio_proc_ms clipped "the"
   * and restarting just one word earlier turned "bank about" into "bank think about".
   * Retain the whole run of connected speech until the provider confirms a pause. Put
   * the cut in the middle of the pause, keeping room for both consonants. Process each
   * timed token once. Never move a committed cut backwards on a stale token revision.
   */
  private void settle(Map<String, Object> record) {
    double finalMs = num(record.get("final_ms"), 0);
    double cut = 0;
    int chars = 0;
    int pieces = 0;
    if (record.get("tokens_from") instanceof Number from && from.intValue() == timedPieces) {
      for (Object o : list(record.get("tokens_final"))) {
        Map<String, Object> token = obj(o);
        String piece = s(token, "t");
        if (!linkFinal.startsWith(piece, timedChars)) break;
        if (token.get("s") instanceof Number start && token.get("e") instanceof Number end) {
          if (start.doubleValue() - lastEnd >= VoicePitch.PAUSE_MS && start.doubleValue() <= finalMs) {
            cut = (lastEnd + start.doubleValue()) / 2;
            chars = timedChars;
            pieces = timedPieces;
          }
          lastEnd = Double.isNaN(lastEnd) ? end.doubleValue() : Math.max(lastEnd, end.doubleValue());
        } else if (piece.codePoints().anyMatch(Character::isLetterOrDigit)) {
          // Punctuation has no duration. An untimed word could fill the gap,
          // so wait for a subsequent timed word before using another pause.
          lastEnd = Double.NaN;
        }
        linkTokens.add(absoluteToken(token));
        timedChars += piece.length();
        timedPieces++;
      }
      if (timedChars == linkFinal.length() && finalMs - lastEnd >= VoicePitch.PAUSE_MS) {
        cut = (lastEnd + finalMs) / 2;
        chars = timedChars;
        pieces = timedPieces;
      }
    }
    long boundary = Math.min(linkBytes, Math.round(cut * RATE / 1000) & ~1L);
    if (!settled.isBlank() && settled.equals(linkFinal) && s(record, "partial").isBlank()) owesWords = false;
    if (boundary <= keptFrom || chars < settled.length() || !linkFinal.startsWith(settled)) return;
    settled = linkFinal.substring(0, chars);
    settledPieces = pieces;
    if (chars > 0 && chars == linkFinal.length() && s(record, "partial").isBlank()) owesWords = false;
    finalBytes = boundary;
    drop(boundary);
  }

  private Map<String, Object> absoluteToken(Map<String, Object> token) {
    Map<String, Object> out = new HashMap<>(token);
    double offset = before * 1000 / RATE;
    if (token.get("s") instanceof Number start) out.put("s", start.doubleValue() + offset);
    if (token.get("e") instanceof Number end) out.put("e", end.doubleValue() + offset);
    if (!s(token, "k").isEmpty()) out.put("k", generation + ":" + s(token, "k"));
    return out;
  }

  /** Keep spans aligned with the displayed transcript, including spaces inserted at a join. */
  private static List<Map<String, Object>> spell(List<Map<String, Object>> tokens, String text) {
    int at = 0;
    for (int i = 0; i < tokens.size(); i++) {
      Map<String, Object> token = tokens.get(i);
      String piece = s(token, "t");
      if (!text.startsWith(piece, at) && text.startsWith(" " + piece, at)) {
        token = new HashMap<>(token);
        piece = " " + piece;
        token.put("t", piece);
        tokens.set(i, token);
      }
      if (!text.startsWith(piece, at)) return List.of(map("t", text));
      at += piece.length();
    }
    if (at < text.length()) tokens.add(map("t", text.substring(at)));
    return tokens;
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

  /**
   * Link mine went without an end of its own. After a stop, one that had heard the audio counts:
   * a connection that keeps dropping half way through a replay must not keep the listen for ever.
   */
  private void dropped(int mine) {
    boolean give = false;
    synchronized (this) {
      if (mine != generation || closed || ended || gaveUp)
        return;
      if (stopped && linkHeard)
        give = ++drops >= MAX_DROPS;
    }
    if (give) giveUp();
    else lost(mine);
  }

  /** The recording cannot be confirmed: the listen ends, and says so. */
  private void giveUp() {
    boolean wasStopped;
    VoiceLink old;
    synchronized (this) {
      if (closed || ended || gaveUp)
        return;
      gaveUp = true;
      wasStopped = stopped;
      old = link;
      link = null;
      generation++;
    }
    if (old != null)
      old.close();
    HostLog.i("Jevons", "voice: the dictation could not be confirmed: it ends");
    if (wasStopped) receive.accept(json(map("type", "end", "reason", "error",
        "complete", false, "failure", "unconfirmed", "message", UNCONFIRMED)));
    else failed.run();
  }

  /** Link mine went: its final words are carried, and another is dialled. */
  private void lost(int mine) {
    boolean first;
    long delay;
    synchronized (this) {
      if (mine != generation || closed || ended || gaveUp)
        return;
      first = lostAt < 0;
      if (first)
        lostAt = clock.getAsLong();
      delay = first ? 0L : clock.getAsLong() - lostAt >= SLOW_AFTER_MILLIS ? SLOW_RETRY_MILLIS : RETRY_MILLIS;
      // The words made final are carried, and the audio after them is sent again. Without the
      // provider's count, all of this link's audio is sent again while it is all still kept,
      // and nothing is carried: the new link hears it all (as a revision of the same words).
      if (finalBytes >= 0) {
        carried = joined(carried, settled);
        carriedTokens.addAll(linkTokens.subList(0, settledPieces));
        List<Map<String, Object>> aligned = spell(new ArrayList<>(carriedTokens), carried);
        carriedTokens.clear();
        carriedTokens.addAll(aligned);
      }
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
    schedule.accept(this::redial, delay);
  }

  private void redial() {
    boolean give;
    int full = 0;
    synchronized (this) {
      if (closed || ended || gaveUp || lostAt < 0 || link != null)
        return;
      long now = clock.getAsLong();
      // Before the stop, only a listen with nothing to lose is given up. After it, only one the
      // provider has stopped hearing more of: catching up does not start the count again.
      give = (!spoken && kept.isEmpty() && now - lostAt >= SLOW_AFTER_MILLIS)
          || (stopped && now - Math.max(stoppedAt, progressAt) >= NO_PROGRESS_MILLIS);
      if (!give)
        full = dial();
    }
    if (full != 0)
      lost(full);
    if (give)
      giveUp();
  }

  @Override public synchronized void stop() {
    if (stopped)
      return;
    stopped = true;
    stoppedAt = clock.getAsLong();
    if (link != null)
      stopCurrent();
  }

  /** Give a stop its normal grace and an outstanding replay time to
   * progress. Never wait three minutes for the first frame of a dead link. */
  private void stopCurrent() {
    answeredAt = clock.getAsLong();
    int mine = generation;
    link.stop();
    watchStop(mine);
  }

  private void watchStop(int mine) {
    long wait;
    synchronized (this) {
      if (closed || ended || generation != mine) return;
      long pending = (long) Math.ceil(Math.max(0, linkBytes - processed) * 1000 / RATE);
      wait = Math.min(SILENT_MILLIS, HostedSpeech.STOP_GRACE_MILLIS + pending)
          - (clock.getAsLong() - answeredAt);
    }
    if (wait <= 0) silent(mine);
    else schedule.accept(() -> watchStop(mine), wait);
  }

  /** The stopped link said nothing more: an end without a confirmation, asked once more. */
  private void silent(int mine) {
    boolean give = false;
    synchronized (this) {
      if (closed || ended || gaveUp || mine != generation)
        return;
      if (linkHeard) {
        give = askedAgain;
        askedAgain = true;
        start.put("retried", true);
      }
    }
    if (give) giveUp();
    else lost(mine);
  }

  @Override public synchronized void ended() {
    ended = true;
    if (link != null)
      link.ended();
  }

  @Override public synchronized void close() {
    closed = true;
    kept.clear();
    ears = new FirstSpeech();
    keptBytes = 0;
    replayText = previousText = null;
    carried = settled = linkFinal = "";
    carriedTokens.clear();
    linkTokens.clear();
    if (link != null)
      link.close();
    link = null;
  }
}
