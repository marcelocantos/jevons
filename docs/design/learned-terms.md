# Learned terms: Jevons learns the words the owner corrects

🎯T1487. Status: built on `jevons/learned-terms`, **not installed on the
owner's devices**. It waits for a security review (see "Threat model").

The owner, on the Fold, 19 December 2026: "When I do corrections, can the
system recognize that the correction was on a snippet of text I spoke and
somehow make it part of a dictionary or autocorrect feature that gets sent
to Soniox? We'd need to be careful not for it to become a wasteland of
random corrections." The example that day: dictated "Solo Mun", edited to
"Solomon".

## What the owner gets

- They dictate, the recogniser mishears a name, they fix it, in the draft
  or after sending. Nothing shows.
- The second time they fix the same word, in another message, Jevons
  starts telling Soniox that word with every dictation, on both devices.
- Settings has a section, "Learned words", listing those words. Each has a
  Remove button. The section is absent while nothing has been learned.
- There is no toast, badge or note anywhere else.

## What was there already, and what it did

A first version went live on 16 December (`recognition_learning.go`). It
learned one word replacing one word, only from a draft corrected before
sending, only when the two words were within a few letters of each other,
and only when the whole of both messages passed `voice.Boring`.

In three days of the owner's use it learned nothing: the live
`recognition.db` holds 0 rows. It could not have learned the owner's
example, for three separate reasons:

1. "Solo Mun" is two words and "Solomon" is one. The rule wanted equal
   word counts.
2. The correction was an edit of a sent message. Only drafts fed it.
3. The message was not marked as dictated. The owner dictated it in four
   turns (service log, 09:44:28 to 09:45:37 on 19 December) and sent it
   once, and it went out as `📐🔇`, not `📐🎙`. The pad remembered only the
   last turn's words, so a message dictated in several turns counted as
   typed. See "Found on the way".

## The design

### 1. Telling a mishearing from a change of mind

**Recommended, and built: sound and shape, not speed.** A change is a
mishearing when all of these hold.

- **It replaces dictated words.** The pad keeps every word dictated into
  the box since it was last empty (`said`, all turns, in memory with the
  draft). The service aligns what was heard with what was sent, word by
  word, and looks only at spans where heard words were replaced. Words the
  owner added are not replacements, so typed text never counts. For an
  edit of a sent message the pad sends the same `said`, and every replaced
  word must be in it.
- **One word stands where one or two stood.** The recogniser writes
  "Solo Mun" for Solomon and "County Code" for Canticode: it splits a name
  it does not know into words it does.
- **The two sound alike, or are nearly the same letters.** The heard words
  are run together and compared with the written word by a rough sound key
  (consonants, with b/p, d/t, g/k, f/v, s/z and m/n folded together, vowels
  dropped) and by letters. "solomun" and "solomon" both key to `SLNN`.
  "that's" and "wifi was" do not match, and neither do "hour" and "two
  hours".
- **Most of the message stands.** At least half of what was heard, and at
  least two words, are unchanged. More than three such changes in one
  message is a rewrite and teaches nothing.

**Speed of the edit is not used.** All eight edits of sent messages in the
history came within 71 seconds of the send, the change of mind ("that's" to
"wifi was") included. Speed does not separate the two cases, and a draft
correction has no clock at all.

**The recogniser's confidence is not used.** The pad has the doubted words
of a dictation, in memory. It would say "this was probably misheard", which
sound and shape already say, and it says nothing about whether the word is
worth learning.

### 2. Keeping out the junk

A mishearing is not yet a term. "taking" for "thinking" is a mishearing,
and teaching Soniox the word "thinking" is useless. Three rules apply.

- **The word is not in a small dictionary.** `common-words.txt` is SCOWL to
  size 35: 40,620 ordinary English words with their inflections. A
  recogniser knows them all. What is left is names, products and jargon:
  Solomon, Canticode, worktree, sqlpipe. This is the rule that stops the
  list filling with "their" and "there": common confusions are the ones
  that recur most, so counting alone would promote exactly the junk.
- **It is a built-in term or looks like a name.** A new name needs
  one initial capital, a mix of vowels and consonants, and a changed
  spelling. If it replaces two words, its sound key must match exactly.
  Only the built-in vocabulary can teach a change of spacing or case alone.
  Armstrong is allowed despite its two vowels in nine letters. It still
  passes every other check.
  Outside the built-in vocabulary, refuse two dictionary words of at
  least four letters each, or one such word beside a number (zero to
  ten or a multiple of ten through ninety). Refuse five letters in
  alphabetic order or along a keyboard row. A word on the first 12,000
  passwords in Dropbox's zxcvbn list (see common-passwords.NOTICE) is not
  refused but needs three messages (see "Astra, 22 December" below).
- **It was corrected in two different messages.** One correction can be a
  typo (the history has one: "SQpipe", once). Two messages, counted once
  each however many devices saw them, is the owner's own "how common is
  this error".

Then the bounds:

- at most 24 learned words at once, the most corrected first, then the
  most recent;
- a correction ages out after 90 days, and a word with it;
- at most 256 corrections kept;
- learned words are single words of 3 to 12 ASCII letters, and go after the
  standing terms, so the 6,000-byte budget cuts them first.

### 3. What goes to Soniox

Nothing new. The learned words join `Brief.LearnedTerms`, which
`sonioxContextOf` already adds to the context's `terms` after checking each
again (unchanged by `MaskSecrets`, a single token). The four ways a
dictation starts all carry them, and
`TestOnlyAuthoredOrBoringTextLeavesForAProvider` reads them off the wire on
each.

### 4. Owner control

`learned.luau` builds the Settings section from the chat replica's
`learned_term` rows. Remove writes one row in the device's own database
naming the replica row by its id and time, never the word. The word leaves
the list at once (the pad hides a row it has a removal for) and the service
then removes it everywhere: its evidence is deleted, and only a SHA-256 of
the word is kept, for 90 days, so the pad's own older rows cannot bring it
back. Correcting the word twice again, after the removal, teaches it again.
If the row cannot be written the word stays on the list and a line says so.

### 5. State

| Where | Table | Writer | Holds |
|---|---|---|---|
| device database | `dictation_correction` (+ `message`, `said`) | pad | What was heard and what was sent, for 72 hours, at most 64 rows. Already there; two columns added. |
| device database | `learned_term_removal` | pad | `pk`, `learned_at` of the row removed, and when. No word. |
| service, `recognition.db` (0600) | `learned_evidence`, `learned_term`, `learned_serial`, `learned_removal` | service | The corrections that passed (span heard, word, message, time), the list, the id counter, the removal digests. |
| every chat database | `learned_term` | service | `pk`, `term`, `uses`, `learned_at`, `last_at`: the list and its counts, the same on the Fold and on Pippa. |

This is the shared-choice pattern of `docs/sqlpipe-model.md`: each device
writes its own fact, the service keeps the result and writes it into every
chat database. A row's `pk` is the service's own id for the word and is
never used twice, so there is no second key to collide and a removal can
never name the wrong word. Nothing is kept on a device outside sqlpipe:
`said` is in memory with the draft, as the doubted words are.

### 6. Layering

Luau decides what is evidence on the pad and draws Settings. The service
(Go) judges the evidence, because the masker and `Boring` live there and
nothing unvetted should be stored. Neither host changed: no new primitive,
no credential in Luau.

## Measured on the owner's history before the stricter spelling filter

These are historical measurements. The current filter still accepts
“Solo Mun” for Solomon and rejects the mixed capitals in “SQpipe”.

Sources: every pad message in the Overseer's T3 thread, 14 to 18 December
UTC (469 dictated, 487 others from the pad, 8 edits of sent messages; no
other thread holds an edit), and the live `recognition.db`.
`TestLearnedTermsOnHistory` reruns it from a JSON file
(`JEVONS_LEARNING_HISTORY`); the history itself is not in the repository.

| Edit of a sent message | First rule | This rule |
|---|---|---|
| `Solo Mun` → `Solomon` | no | **candidate** |
| `SQLite` → `SQpipe` (twice in one message) | no | candidate, once (a typo of the owner's) |
| `taking` → `thinking` | no | no: dictionary word |
| `on it` → `owner` | no | no: dictionary word |
| `metre` → `meter` | no | no: dictionary word |
| `IE` → `A` | no | no: too short |
| `that` → `wifi was` | no | no: unlike, two words |
| `Tailscale?` → `Tailscale.` | no | no: punctuation |

- **Candidates: 2 of 8. Promoted (told to Soniox): 0.** Each was corrected
  in one message. "Solomon" is told after one more correction; "SQpipe"
  ages out.
- **Junk kept out: 5 of 5** real mishearings or changes that are not terms.
- **The first rule: 0 of 8**, and 0 rows in three days live.
- **The hand-kept list** (`recognition-replacements.json`, the mishearings
  recorded by hand before this): every heard form of a single-word entry
  is seen as a mishearing, with one class of exception. "County Code" and
  "Canty Code" (for Canticode) are refused because what was heard
  contains the word "code", which names a secret. That is the vetting
  working as written, and the hand-kept list still covers them.
- **Vetting.** The first rule vetted whole messages and passed 347 of the
  469 dictated ones (74%). This rule vets the eight words either side of a
  correction and passes 12,041 of 13,070 word positions (92%). No dictated
  message holds a run of four digits; 64 (14%) hold a digit, which is why
  one digit no longer refuses a whole message.

Draft corrections (fixed before sending) are the larger source, and they
cannot be measured: the pad keeps them 72 hours and the service kept only
what passed, which was nothing. The numbers above are the edits of sent
messages only.

## Threat model, for the review

Everything sent to a provider is treated as a credential would be. A
learned word is owner text that leaves for Soniox with every dictation, is
stored at rest, and is shown on screen.

**What is new, against the first version already reviewed:**

| Change | Why | What bounds it |
|---|---|---|
| Vetting covers the eight words either side of a correction (in both texts), not the whole message | Whole-message vetting refused a quarter of dictation, and any long message | `boringAround`; a window too long for `Boring` (300 bytes) is refused, never narrowed: a narrower window would miss a secret word at the edge of the full one. `MaskSecrets` still runs over the whole of both texts and any change refuses the message. |
| One digit in a message no longer refuses it | 14% of dictated messages hold one ("T3", "2 hours") | The pad refuses any run of four digits anywhere; `Boring` over the window refuses digit runs, four digits in all, and letter-digit words. |
| Two heard words may map to one word | The owner's case | The heard words must each be letters only; the written side is always exactly one word. A join is vetted as what was said as well as what was written (check 3 below). |
| Edits of sent messages are evidence | The owner's case | Only for a message dictated on that device since the app started, and only replaced words that were dictated. |
| Evidence text may be 4,000 bytes (was 300) | Messages dictated in several turns | It is the owner's own message, already in `owner_message` in the same database. The service keeps only the pair. |
| The list is written to both devices and shown in Settings | Owner control | Only promoted words; no evidence, no heard text. |

**Assets and where a learned word goes:** Soniox (context terms, each
dictation); `recognition.db` on the Mac (0600); each pad's chat replica;
the Settings screen.

**Who can add a word.** Only a paired device, by writing
`dictation_correction` rows in its own database. An agent's reply, a topic
and a T3 message cannot. A compromised paired device could write any rows:
it can teach at most 24 single words of letters, each vetted, and it
already holds the owner's messages.

**The checks a candidate passes, in order:**

1. Pad: no `@`, no backtick, no run of four digits, three words or more,
   at most 4,000 bytes, half of what was heard still standing.
2. Service, whole message: unchanged by `MaskSecrets` (both texts).
3. Service, the change (`pairTeaches`). One or two heard words and one
   written word must use only ASCII letters in their original spelling.
   This excludes mixed scripts, compatibility characters and accented
   names. The written word must have 3 to 12 letters and pass the
   dictionary, hexadecimal and secret-word checks. Both spellings are
   checked for secret words, including near misses and words run together.
   The pad must have recorded the replaced words as dictated.
   - Built-in terms match without regard to case. They must still sound
     or look like what was heard. “work tree” can teach worktree.
   - Any other spelling needs one initial capital followed by lowercase
     letters, with vowels (including y) and consonants each accounting for
     at least a quarter of the letters. The letters must have changed.
     For one heard word the usual sound or spelling comparison applies.
     For two, the sound keys must match exactly. “Solo Mun” and “Solid
     Add” can both teach Solomon. A misspelt word in a passphrase no
     longer grants an exception.
4. Service, around it: `Boring` over eight words either side, in what was
   heard and in what was written. Non-ASCII text in the window is limited
   to punctuation and spaces, so a mixed-script label cannot disguise a
   nearby password. This check also refuses secret-naming words
   (password, code, key, token, PIN, login, card and the rest), digit
   runs, addresses, paths, hosts, commands, six capitals in a row.
5. Stored. Told only after two messages, three for a word on the
   common-passwords list that the built-in vocabulary does not hold.
6. On every read of the list: `pairTeaches` again, with what was heard
   for the word, and `Boring`, so a row written by an older rule (the
   joins above, stored by 1b506b996) or by hand is never told.
7. On the wire: `sonioxContextOf` drops a term `MaskSecrets` would change
   or that is not a single token.

**Residual risk.** Misspellings such as Correcthors and Carrecthorse
evade the exact dictionary split. A secret can itself be a plausible name. If the owner
corrects it in two different messages without a nearby clue to its use,
the filter cannot distinguish it from a genuine name. The spelling then
stays in context until it ages out or the owner removes it in Settings.

**Not covered, by decision:**

- The Settings list is on screen to anyone holding the unlocked device.
- A removed word's digest stays 90 days. It is unsalted: someone with
  `recognition.db` could test a guessed word against it. They would also
  have the rest of that file.

**How to check the outbound boundary.** `TestLearnedSpellingsOnTheWire`
submits each review pair in two messages through a paired replica and
checks the evidence count, learned list and all four Soniox starts. The
provider is on loopback on purpose. This checks what leaves the service
without sending simulated secrets to a live provider. It does not measure
recognition accuracy on a device.

**Where the guards are held.** `TestOnlyGlossaryWordsOrNamesAreLearned`, `TestNothingBesideASecretIsLearned`,
`TestCorrectionWordShape`, `TestAMishearingIsToldFromAChangeOfMind`,
`TestAJoinOfHeardWordsIsVettedAsWhatWasSaid`, `TestABlankSaidTeachesNothing`,
`TestALongWindowIsRefusedNotNarrowed`, `TestALearnedWordIsShorterThanAMaskedRun`,
`TestPoisonedRowsAreRevetted`, `TestARemovedWordStaysOutUntilTaughtAgain`,
`TestLearnedWordsAreTheSameOnBothDevices`,
`TestCorrectionEvidenceAndRepliesRejectSecretShapes`, and
`TestOnlyAuthoredOrBoringTextLeavesForAProvider` in `internal/service`;
`learned_test.mjs`, `jevons_test.mjs` and `voice_test.mjs` on the pad.
`scripts/context_mutations.py` removes each guard in turn and expects a
test to fail.

## Found on the way

- **A message dictated in several turns is sent as typed.** The pad's
  dictated mark (`🎙` to the agent, and the reply read aloud) follows the
  last turn's words only (`voice.luau`, `dictated`). The owner's Solomon
  message is one. This change does not touch that mark: learning uses its
  own record of what was said. The mark needs its own decision.
- **`scripts/context_mutations.py` was stale on `jevons/live`**: seven of
  its mutations named code that had since moved or gone (`store-brief`,
  `lab-selected`, `spoken-unmasked`, `pad-spoken`, `pad-first-send`,
  `pad-prune-open`, `pad-prune-send`), so the script could not pass. They
  point at the code as it is now. It also runs `voice_test.mjs` and
  `learned_test.mjs` for the pad files those hold.
- **A changed UNIQUE constraint stops the service starting.** sqlift
  refuses it as data-dependent. The evidence is in a new table and the old
  one's rows are moved at open (`TestTheFirstRulesDatabaseOpens`).

## Astra, 22 December

The owner dictated "Get Astra 6.3 to have a look at Kite Buggy", Soniox
wrote "Astro", and the owner edited the sent message ("Astro" to "Astra",
message 2016 in the replica). The learner kept nothing, for one reason:
"astra" is on the zxcvbn list the check above refused outright. The edit
reached the service as evidence of the right kind (a dictated word
replaced in a sent message, the rest standing); the pad and the other
checks were not at fault.

The class was larger than Astra. The list is mostly ordinary words and
names: 5,764 of its entries pass every other check and were refused for
that alone (Gemini, Mythos, Galadriel, Achilles, Kenobi, Pikachu). A hit
on a public list is weak evidence that a word is secret, since a public
list protects little, so a hit now asks for one more message instead of
refusing: stored from the first correction, told after three messages, not
two. Passphrases, hexadecimal, secret-naming words and the nearby-secret
vetting are unchanged. `TestAListedWordNeedsThreeMessages` holds the
count; `TestTheOwnersAstroEditIsACandidate` is the owner's own edit.

Two other things were done the same day:

- **Soniox is told the name.** Astra, "GPT-6.3 Astra" and "Codex Astra"
  are in the built-in glossary. Measured against Soniox with `say` clips
  that were never played: without them it wrote "Codex Astor" and "Get
  Astrid"; with them, Astra.
- **A narrow correction on the pad** for audio that really sounds like
  "Astro". The terms are a nudge: "Get Astro 6.3", "Get Astro to
  produce" and the web framework stayed Astro under them, and a model
  name said that way stays wrong. `recognition-replacements.json` can now
  limit a correction to a context (`when`: the word before, the word
  after, or both; "#" is a number, so "#.#" is a version). Astro becomes
  Astra only after GPT, GPT-6.3 or Codex, before a version such as 6.3, or
  between "get", "ask", "tell", "want" or "need" and "to". "Build it with
  Astro", "Astro 5" and a bare "Astro" are left alone.

## Not in this slice

- **Keeping a word while it is used.** A word ages out 90 days after its
  last correction. Once learned it is heard right and never corrected, so
  it leaves and must be taught again. The service sees each dictated
  message as it forwards it and could note that a learned word was said.
- **Learned phrases.** "Wispr Flow" is learned as "Wispr". The wire guard
  refuses a learned term with a space, by an earlier security decision.
- **Draft corrections made between two turns.** If the owner fixes a word
  and then dictates more, the fix is still seen, because `said` keeps what
  was heard. A fix to typed words is not, by design.
- **An undo for Remove.**
- **The device's own recogniser.** It is given the standing terms as
  hints, not the learned ones.
