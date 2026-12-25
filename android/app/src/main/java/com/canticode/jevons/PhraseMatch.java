// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
package com.canticode.jevons;

import static com.canticode.jevons.Values.*;

import java.util.*;
import java.util.regex.Pattern;

/**
 * The phrases a module registered (host.phrases) against what the recogniser heard. The host
 * holds no phrase of its own and gives none a meaning: it says which registered phrase an
 * utterance carries, and what was said after it.
 *
 * <p>A phrase is {id, say = {forms}, like?, confirm?, near?, more?, within?, anywhere?}. Its forms are
 * compared word by word, case and punctuation aside. like: one pattern (a regular expression) a
 * word, each matching a whole word of its own, for a phrase no recogniser spells one way; the
 * module says exactly which spellings it takes. confirm: a spelling the recogniser often writes
 * first for this phrase, which wakes only when another reading of the same stretch matches the
 * phrase itself. near: a spelling close enough that the module may ask to hear the stretch again;
 * it is not itself a wake, and counts only near the start of what was said. more: words may follow the phrase (they come back as rest).
 * within: other words may come before it. anywhere: it is heard while the app is not in front;
 * every other phrase is heard only while it is. busy: it is heard while the app's own listen or
 * voice has the microphone too (every other phrase is not), and as soon as the recogniser's
 * partial words carry it, not only at the end of the stretch. stay: it reaches the module where
 * the app is, and never brings the app to the front. sound: the host's sound model for it
 * ({@link PhraseEar}), which spares the recogniser while nothing else can be heard.
 */
final class PhraseMatch {
  static final class Phrase {
    final String id;
    final List<String[]> forms = new ArrayList<>();
    final boolean more, within, anywhere;
    boolean busy, stay;
    /** The sound model that can tell when it may have been said, or "". */
    String sound = "";
    /** A pattern for each word, or none. */
    final List<Pattern> like = new ArrayList<>();
    /** A first-reading spelling that another reading must confirm, or none. */
    final List<Pattern> confirm = new ArrayList<>();
    /** A near-miss spelling: not a wake, close enough to hear the stretch again. */
    final List<Pattern> near = new ArrayList<>();
    Phrase(String id, boolean more, boolean within, boolean anywhere) {
      this.id = id;
      this.more = more;
      this.within = within;
      this.anywhere = anywhere;
    }
    /** This phrase as its confirm spelling: how the recogniser often writes it first. */
    Phrase firstSpelling() {
      Phrase p = new Phrase(id, more, within, anywhere);
      p.busy = busy;
      p.stay = stay;
      p.like.addAll(confirm);
      return p;
    }
  }
  static final class Hit {
    final String id, said, rest;
    Hit(String id, String said, String rest) {
      this.id = id;
      this.said = said;
      this.rest = rest;
    }
  }
  /** The most phrases and forms a module may register, so a list cannot grow without bound. */
  static final int MAX_PHRASES = 200, MAX_FORMS = 24;
  /** The longest pattern a module may register, and the longest word one is tried against. */
  static final int MAX_PATTERN = 500, MAX_WORD = 40;

  /**
   * The module's list as phrases; entries without an id, or with neither a form nor a pattern,
   * are left out. Throws IllegalArgumentException for a pattern that is not one.
   */
  static List<Phrase> parse(Object raw) {
    List<Phrase> out = new ArrayList<>();
    for (Object item : list(raw)) {
      Map<String, Object> spec = obj(item);
      String id = str(spec.get("id")).trim();
      if (id.isEmpty() || out.size() >= MAX_PHRASES)
        continue;
      Phrase p = new Phrase(id, yes(spec.get("more")), yes(spec.get("within")), yes(spec.get("anywhere")));
      p.busy = yes(spec.get("busy"));
      p.stay = yes(spec.get("stay"));
      p.sound = str(spec.get("sound"));
      for (Object form : list(spec.get("say"))) {
        String[] w = words(str(form));
        if (w.length > 0 && p.forms.size() < MAX_FORMS)
          p.forms.add(w);
      }
      patterns(p.like, spec.get("like"), id);
      patterns(p.confirm, spec.get("confirm"), id);
      patterns(p.near, spec.get("near"), id);
      if (!p.forms.isEmpty() || !p.like.isEmpty())
        out.add(p);
    }
    return out;
  }

  /** Compiles one pattern a word into `into`. Throws when a pattern is empty, too long, or not one. */
  private static void patterns(List<Pattern> into, Object raw, String id) {
    for (Object word : list(raw)) {
      String pattern = str(word);
      if (pattern.isEmpty() || pattern.length() > MAX_PATTERN)
        throw new IllegalArgumentException("phrase " + id + ": a word's pattern is empty or too long");
      into.add(Pattern.compile(pattern));
    }
  }

  /** Lower-case words: letters and digits only, an apostrophe dropped ("Jevon's" is "jevons"). */
  static String[] words(String text) {
    StringBuilder b = new StringBuilder();
    for (int i = 0; i < text.length();) {
      int c = text.codePointAt(i);
      i += Character.charCount(c);
      if (Character.isLetterOrDigit(c))
        b.appendCodePoint(Character.toLowerCase(c));
      else if (c != '\'' && c != '\u2019')
        b.append(' ');
    }
    String flat = b.toString().trim();
    return flat.isEmpty() ? new String[0] : flat.split("\\s+");
  }

  /**
   * Whether every phrase heard behind the app has a sound model that this host knows. A busy
   * phrase does not count: it is for while the app listens or speaks, when no ear stands in the way.
   */
  static boolean sounded(List<Phrase> phrases) {
    boolean any = false;
    for (Phrase p : phrases)
      if (p.anywhere && !p.busy) {
        if (!PhraseEar.knows(p.sound))
          return false;
        any = true;
      }
    return any;
  }

  /** The phrases heard while the app's own listen or voice has the microphone. */
  static List<Phrase> busy(List<Phrase> phrases) {
    List<Phrase> out = new ArrayList<>();
    for (Phrase p : phrases)
      if (p.busy)
        out.add(p);
    return out;
  }

  /** The phrase named id, or null. */
  static Phrase named(List<Phrase> phrases, String id) {
    for (Phrase p : phrases)
      if (p.id.equals(id))
        return p;
    return null;
  }

  /** Every form of the phrases heard now, for the recogniser's biasing. */
  static ArrayList<String> forms(List<Phrase> phrases, boolean inFront, int most) {
    ArrayList<String> out = new ArrayList<>();
    for (Phrase p : phrases) {
      if (!inFront && !p.anywhere)
        continue;
      for (String[] form : p.forms) {
        String joined = String.join(" ", form);
        if (out.size() < most && !out.contains(joined))
          out.add(joined);
      }
    }
    return out;
  }

  /**
   * The phrase the readings carry, or null. The first reading is matched as heard. A recogniser
   * told to lean towards the phrases offers them as its other guesses at speech that was not
   * them, so a later reading is not heard on its own. When the first reading is a confirm
   * spelling of a phrase (the recogniser's own first guess at that phrase), another reading
   * that matches the phrase itself wakes it. A later reading only says which phrase it was:
   * what was said, and after it, comes from the first, the recogniser's best.
   */
  static Hit first(List<Phrase> phrases, String readings, boolean inFront) {
    int end = readings.indexOf('\n');
    String top = end < 0 ? readings : readings.substring(0, end);
    Hit hit = match(phrases, top, inFront);
    if (hit != null || end < 0)
      return hit;
    String[] others = readings.substring(end + 1).split("\n");
    for (Phrase p : phrases) {
      Hit asHeard = p.confirm.isEmpty() ? null : match(List.of(p.firstSpelling()), top, inFront);
      if (asHeard == null)
        continue;
      for (String other : others)
        if (match(List.of(p), other, inFront) != null)
          return asHeard;
    }
    return null;
  }

  /**
   * How many words may come before a near-miss. Only the start of a stretch is held to be heard
   * again: words said later may not be in it, and what would be sent is other talk.
   */
  static final int NEAR_LEAD = 2;

  /**
   * A near-miss of a registered phrase, or null. The first reading matches that phrase's near
   * spelling within its first words, and no reading is the phrase itself: a wake is not also a
   * near-miss. Only the first reading is tried. The module decides what a near-miss is; this only
   * finds it.
   */
  static Hit near(List<Phrase> phrases, String readings, boolean inFront) {
    if (first(phrases, readings, inFront) != null)
      return null;
    int end = readings.indexOf('\n');
    String top = end < 0 ? readings : readings.substring(0, end);
    String[] said = words(top);
    for (Phrase p : phrases) {
      if (p.near.isEmpty() || (!inFront && !p.anywhere))
        continue;
      for (int at = 0; at <= (p.within ? NEAR_LEAD : 0) && at < said.length; at++) {
        int after = at + p.near.size();
        if (alike(said, at, p.near) && (p.more || after == said.length))
          return new Hit(p.id, String.join(" ", Arrays.copyOfRange(said, at, after)), after(top, after));
      }
    }
    return null;
  }

  /** Whether heard, taken as one reading, carries the phrase named id. */
  static boolean says(List<Phrase> phrases, String id, String heard, boolean inFront) {
    for (Phrase p : phrases)
      if (p.id.equals(id))
        return match(List.of(p), heard.replace('\n', ' '), inFront) != null;
    return false;
  }

  /**
   * The phrase this utterance carries, or null. The earliest in the utterance wins, then the
   * longest. rest keeps the owner's words as heard (their case and punctuation), from the word
   * after the phrase.
   */
  static Hit match(List<Phrase> phrases, String heard, boolean inFront) {
    String[] said = words(heard);
    if (said.length == 0)
      return null;
    Phrase best = null;
    int bestAt = Integer.MAX_VALUE, bestLength = 0;
    for (Phrase p : phrases) {
      if (!inFront && !p.anywhere)
        continue;
      int last = p.within ? said.length - 1 : 0;
      for (int at = 0; at <= last; at++) {
        int length = span(said, at, p);
        if (length < 0)
          continue;
        if (at < bestAt || (at == bestAt && length > bestLength)) {
          best = p;
          bestAt = at;
          bestLength = length;
        }
        break;
      }
    }
    if (best == null)
      return null;
    return new Hit(best.id, String.join(" ", Arrays.copyOfRange(said, bestAt, bestAt + bestLength)),
        after(heard, bestAt + bestLength));
  }

  /**
   * How many of the words from `at` are this phrase (its longest form or its pattern), or -1
   * when they are not it. A phrase without more must take every word to the end.
   */
  private static int span(String[] said, int at, Phrase p) {
    int best = -1;
    for (String[] form : p.forms)
      if (form.length > best && startsWith(said, at, form) && (p.more || at + form.length == said.length))
        best = form.length;
    int length = p.like.size();
    if (length > best && alike(said, at, p.like) && (p.more || at + length == said.length))
      best = length;
    return best;
  }

  private static boolean alike(String[] said, int at, List<Pattern> like) {
    if (like.isEmpty() || at + like.size() > said.length)
      return false;
    for (int i = 0; i < like.size(); i++) {
      String word = said[at + i];
      if (word.length() > MAX_WORD || !like.get(i).matcher(word).matches())
        return false;
    }
    return true;
  }

  private static boolean startsWith(String[] said, int at, String[] form) {
    if (at < 0 || at + form.length > said.length)
      return false;
    for (int i = 0; i < form.length; i++)
      if (!said[at + i].equals(form[i]))
        return false;
    return true;
  }

  /** The text from its count-th word on, as it was heard, without the punctuation that led it. */
  static String after(String heard, int count) {
    int seen = 0, i = 0;
    boolean inWord = false;
    for (; i < heard.length() && seen < count;) {
      int c = heard.codePointAt(i);
      boolean part = Character.isLetterOrDigit(c) || c == '\'' || c == '\u2019';
      if (part)
        inWord = true;
      else if (inWord) {
        inWord = false;
        seen++;
        if (seen == count)
          break;
      }
      i += Character.charCount(c);
    }
    String rest = i >= heard.length() ? "" : heard.substring(i);
    int start = 0;
    while (start < rest.length() && !Character.isLetterOrDigit(rest.codePointAt(start)))
      start += Character.charCount(rest.codePointAt(start));
    return rest.substring(start).trim();
  }
}
