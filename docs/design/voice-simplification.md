# Voice: what it is now, and the smallest model that does what the owner wants

Written 2026-12-22 against `jevons/live` at `4f47ada50`. All `file:line`
references are at that commit. This is a design note: it changes no code.

The owner: "I feel like with all of the tweaking and iterating, we might have
gotten into a much more complicated state than we really need to be in at the
codebase level." The code supports that. Most of the complexity comes from one
early decision: **the microphone and Jevons's voice never overlap**
(`soundturn.luau:9`, `voice.luau:1287`). Hands-free therefore shuts the
microphone for every reply, alert and tick, and then has to decide when to open
it again. Every behaviour the owner asked for this week was added on top of that
half-duplex design:

- barge-in needed a second microphone, with a handover between the two;
- "the owner's speech comes first" needed a level detector to stop a reply from
  closing the microphone;
- the Bluetooth lead-in was needed because the microphone closes just before
  each reply.

Take that one rule away and most of the rest goes with it.

## Headline numbers

| | Now | Proposed |
|---|---:|---:|
| Ways the Android app opens the microphone | 5 (4 `AudioRecord` owners plus the platform recogniser) | 1 echo-cancelled stream, with several consumers |
| Of those, echo-cancelled | 1 (only the barge-in watch) | 1 (all of it) |
| Voice-activity detectors | 5 (2 in the host, 3 in Luau) | 1 (in the host; Luau holds the policy) |
| Text checks for "that was Jevons, not the owner" | 2 (`echo`, `barge_words`) | 1 |
| Distinct hands-free pause reasons | 16 strings from 3 functions, plus the `voice_off()` texts | 1 stored (the owner's draft), plus 3 derived "cannot record" conditions |
| Places that decide or show whether the mic is on | 25 (17 decide in Luau, 3 show it, 5 in the Android host) | 1 function, `mic_wanted()`, read by every view |
| Pieces of state behind "which reply is spoken" | about 30 (see §1.5) | 1 rule over the replica, plus `reply_voice` with 2 end states |
| Scheduled timers on the voice path (`host.after`, `clock.due`, turn timers) | 14 sites | 4 (tick, the auto-send quiet, the speak limit, the screen hangover) |
| Tuning constants on the voice path (seconds, levels, counts) | 53 in Luau, 10 or more in the Android host | about 12 |
| Options to `host.listen` | 15 | 7 |
| Command tables | 3 (`voicecmd` `TEMPLATES`, `ears` `COMMANDS`, `ears` `DICTATION`) | 1 |
| Luau lines on the voice path (`voice`, `turn`, `ears`, `voicecmd`, `soundturn`) | 9,538 | about 7,200 (estimate) |
| Android voice host lines (24 files) | 8,305 | about 7,300 (estimate) |

The line estimates come from what each step deletes (§3). They are not
measured: each step reports its own real figure.

---

## 1. The current model, as it is

### 1.1 Where it lives, and how big it is

| Layer | File | Lines | What it holds |
|---|---|---:|---|
| Luau | `internal/padmod/bundle/voice.luau` | 4,151 | microphone effects, speaking, reply obligations, barge-in, level detection, settings, status line, buttons, the lock-screen notice, routes (device, hosted-direct, hosted-relay) |
| Luau | `internal/padmod/bundle/turn.luau` | 3,591 | the compose/send machine (about 2,000 lines are sends, edits and the outbox, not voice) plus the dictation turn and hands-free (pause, open, suspend, take over) |
| Luau | `internal/padmod/bundle/voicecmd.luau` | 849 | the voice-command template table |
| Luau | `internal/padmod/bundle/ears.luau` | 601 | "Hey Jevons", two more command tables, end-of-dictation commands |
| Luau | `internal/padmod/bundle/soundturn.luau` | 346 | whose turn it is to make a sound; rule 1: "while the microphone records, nothing sounds" |
| Android | 24 files (`HostedSpeech`, `DirectVoice`, `DirectRecognition`, `WakeEars`, `WakeService`, `Takes`, `Speech`, `AudioSession`, `Speaker`, `MendedLink`, `WaitingLink`, `FirstSpeech`, `ConversationService`, `BargeWatch`, `VoiceCheck`, `PhraseMatch`, `ClipHear`, `AudioHost`, `LeadIn`, `VoicePipes`, `GuardedRecognition`, `VoiceModel`, `VoiceLink`, `Words`) | 8,305 | five microphone paths, two link policies, a wake engine, playback with lead-in, the foreground service |
| iOS | `DirectVoice`, `HostedRecognition`, `Audio`, `FirstSpeech`, `WaitingStream` | 2,115 | switches between the `.record` and `.playback` categories (`Audio.swift:192`, `:405`; `HostedRecognition.swift:441`), so it is half-duplex at the OS level too |
| Service | `internal/service/{credential,voice,padvoice,labhearing,recognition,recognition_learning,dictationtime}.go`, `internal/voice/*.go` (not tests) | 4,845 | grants, pacing, the relay, the spoken form and masking, the brief, learned words |
| Tests | `internal/webpad/luau/voice_test.mjs` | 6,165 | one scripted harness for all of the above |

`git log --since=2026-12-18` on these paths gives **188 commits in five days**.

### 1.2 The microphone paths (Android)

| # | Path | Source | Echo-cancelled | Opened by |
|---|---|---|---|---|
| 1 | Hosted or direct dictation (`HostedSpeech.java:296`) | `VOICE_RECOGNITION` | no | `host.listen{hosted}` |
| 2 | The device's own recogniser (`Speech.java:302`) | the platform's | no | `host.listen{on_device}` |
| 3 | Barge-in watch (`BargeWatch.java:77`) | `VOICE_COMMUNICATION` + AEC + NS | **yes** | `host.barge_watch(true)` while a reply is said |
| 4 | Wake ears (`WakeEars.java:458`) | `VOICE_RECOGNITION` | no | `host.phrases` |
| 5 | Voice check and takes (`Takes.java:671`) | `VOICE_RECOGNITION` | no | the voice check |

Each one has to know the others exist:

- `WakeEars.hold()` (`:211`) gives the microphone up while the app listens or
  speaks.
- `WakeEars.otherRecorder()` (`:226`) needs a list of the app's own sessions.
  It missed the barge-in watch, and that cut a reply a second in (`a06ec5e50`).
- The watch hands its ring buffer to path 1 (`BargeWatch.takePreRoll`, `:176`)
  through `V.keep_watch` and `BARGE_HANDOVER` (`voice.luau:2183`).

### 1.3 The voice-activity detectors

| # | Where | What it decides |
|---|---|---|
| 1 | `FirstSpeech.java` (131 lines) and `WaitingLink.java` (207 lines, with `Room`'s noisy-room rule); iOS `FirstSpeech.swift` and `WaitingStream.swift` | whether a hands-free listen opens a recogniser connection yet (`host.listen{wait}`) |
| 2 | `Takes.Room` (`Takes.java:94`), used by `WakeEars` | whether a stretch goes to the wake recogniser |
| 3 | `V.ear` in `voice.luau:1789` (`VOICE_OVER`, `VOICE_FRAMES`, `LEVEL_FLOOR`, `NOISE_AFTER`) | whether a reply may close an open microphone; whether the screen stays awake |
| 4 | `t.floor`/`t.loud` in the same `on_level` (`voice.luau:1811`, hard-coded 2 and 2) | whether the auto-send pause gets one extension |
| 5 | `M.on_barge` (`voice.luau:2230`; `BARGE_SETTLE`, `BARGE_OVER`, `BARGE_MIN`, `BARGE_FRAMES`, `BARGE_DECAY`) | whether the owner broke in over a reply |

Five floors, five thresholds and five ideas of what a voice is, each tuned on its
own evening.

### 1.4 State, by owner

**The dictation turn**, `c.turn` (`turn.luau:895`): phases `listening`,
`stopping` and `suspended`, or no turn. It has **41 fields**, among them
`left`, `waited`, `silent`, `paused`, `extended`, `floor`, `loud`, `mending`,
`resuming`, `continuation`, `recovered`, `retries`, `redials`, `hears`,
`started`, `first`, `uncertain`, `interrupted`, `link_lost` and `cancel`.

**Hands-free**, `S.chat.voice`: `sticky`, `paused` (a reason string), `ended`,
`adopt`, `draft_focused`, `keyboard_at`, `retry_at`, `failures`, `note`,
`fallback`, `handed`, `queued`, `silent_run`, `silent_until_idle`. `Z` adds
`hands_free`, `updating`, `epoch`, `front`, `visible`, `ready`.

**The voice module's own**, `V` (`voice.luau:205`): **42 fields**. On the mic
and speech path: `phase` (`idle`, `listening` or `speaking`), `said`, `trying`,
`current`, `clip`, `ear`, `speech_at`, `quiet_at`, `barge`, `barged`,
`keep_watch`, `watch_n`, `hold_until`, `backoff`, `free_at`, `rec_down`,
`warned`, `shown_live`, `talk_pending`, `prepared`.

These three overlap. "Is it listening" is `V.phase == "listening"`, `c.turn ~= nil`,
`c.turn.phase`, `c.turn.started` and `st.sticky and not st.paused`, and each view
combines them its own way.

### 1.5 Which reply is spoken: about 30 pieces of state

Facts (sqlite on the device):

- `reply_voice` (`state` ∈ `due|spoken|skipped|silent`, `why`, `due_at`,
  `waited_ms`, `position`, `said`);
- `owner_message` (`speaker`, `spoken`, `voice_run`, `voice_position`,
  `voice_reply`, `voice_cancelled`);
- `voice_thread` (`speaker`, `await_after`, `await_cancelled`,
  `hands_free_after`).

In memory: `memo(c)` (`voiced`, `waited`, `tries`, `waiting`, `release`, `attn`,
`speaker_muted`, `last_voice`, `typed`, `pruned_below`), `V.current`,
`V.hold_until`, `V.backoff`, `V.free_at`, `st.queued`, `st.silent_run` and
`st.silent_until_idle`.

The rules over them:

- `consider()` (`voice.luau:2430`, 300 lines);
- `dictated_turns()` (`:2358`, including recovery of a previous bundle's
  records);
- `release()`, `ended_reply()`, `owe_missed()`, `set_latch()`, `save_turns()`,
  `speaker_state()` and `conversation()` (`VOICE_WINDOW`, `TYPING_STREAK`);
- the backlog modes `recent` and `all` (`STALE_AFTER`) and its cap;
- `TRIES`, `HOLD_FIRST`, `HOLD_MOST`, `FREE_STEP`;
- the "overtaken" rule added today (`0b8bcdcec`), which sits on top of all of it.

### 1.6 Pause reasons: 16

From `pause()` (`turn.luau:769`):

- the Mac is unreachable
- another app is using the microphone
- the app is updating
- the app is in the background
- waiting for recognition
- waiting for the microphone (`failed()`, with exponential backoff, `:795`)
- editing the draft

From `take_over()` (`turn.luau:1019`), which pauses with its reason unless the
owner is editing:

- the chat is not in front
- the owner typed in the draft
- the owner is editing the draft
- the owner changed what is attached
- the owner closed the edit
- the owner is editing an earlier message
- the owner sent the draft
- the owner tapped the draft (manual turns only)

From `wait_for_owner()` (`:787`):

- words are waiting in the draft

Three of these (`OWNER_DRAFT`, `:763`) are folded into one so they stop
alternating once a second. The status line puts any `voice_off()` text in place
of the reason (`voice.luau:3521`).

Hands-free also turns itself off in four places: the quiet limit (`:2327`,
`:2330`), a draft waiting behind the lock (`:789`), `end_session` (`:3178`) and
the toggle. A pause is set by edges (events) in some places and by levels (each
beat's `open` check, `turn.luau:3251`) in others. That mix is where this week's
flapping came from.

### 1.7 Where "is the microphone on" is decided: 25 places

Decide (Luau):

1. `turn.luau:3251`: the `open`/`interrupt` chain, seven branches.
2. `:712` `may_dictate`.
3. `:861` `listen_now`: recogniser unknown, `device_ok`.
4. `:1019` `take_over`, with its eight callers.
5. `:2288` `on_tick`: the quiet limit, editing.
6. `:2949` `present`.
7. `:3317` `lifecycle`.
8. `:3195`/`:3211`/`:3219` `unreachable`, `mic_elsewhere`, `resume_turn`.
9. `voice.luau:1287` `say()` closes it for every reply.
10. `:2676` `consider()` decides whether a reply may close it (silence, `voice_heard`).
11. `:1099` `reopen()`: `AFTER_SPEECH`, then waits on `soundturn`.
12. `:2929` `after_read` reopens on each beat.
13. `:1592` `hear()` refuses the device recogniser.
14. `:4040` the `soundturn.recorder` hook: an alert closes it.
15. `:2230` `on_barge` opens a turn over a reply.
16. `:1535` `source_changed`.
17. `:4014` `env.can_listen` / `voice_off`.

Show (Luau; each derives it again):

18. `voice.luau:2984` the button's ring.
19. `:3933` `show_live`, the lock-screen notice.
20. `:3484` `M.status`.

Android host:

21. `WaitingLink` decides whether audio leaves the device.
22. `WakeEars.hold`/`otherRecorder`.
23. `ConversationService` treats a lost audio focus as "interrupted" (`:231`).
24. `BargeWatch.start` checks `audioAllowed`.
25. `ears.luau` `chosen_on`/`spec` turn wake listening on and off.

### 1.8 Timers and tuning

Turn timers: `tick`, `hear`, `hold`, `paused` (`PAUSE_NOTICE`) and
`note_patience`.

Voice timers: the screen-hold end (`:796`), `reopen` (twice: `AFTER_SPEECH`, and
a 0.3 s poll on `soundturn`), `SPEAK_LIMIT` (`:1331`), `voice.hold` (`:2134`),
`BARGE_HANDOVER` (`:2183`) and `BARGE_CONFIRM` (`:2275`). Two more are in
`soundturn`.

Constants on the voice path: 32 in `voice.luau`, 15 in `turn.luau`, 5 in
`soundturn.luau`, 1 in `ears.luau`. On Android: `FirstSpeech` (7),
`WaitingLink` (`OVER`, `PAST`, `Room.NOISES`, `Room.QUIET`), `BargeWatch`
(`PRE_ROLL_FRAMES`), `LeadIn` and the `HostedSpeech` stop graces.

### 1.9 Host primitives the voice path uses

Calls (21): `listen`, `stop_listening`, `prepare_listen`, `speak`,
`stop_speaking`, `play_audio`, `stop_audio`, `tone`, `barge_watch`, `phrases`,
`rehear`, `confirm_phrase`, `background_audio`, `media_session`, `voices`,
`screen`, `capture_keys`, `adjust_volume`, `haptic`, `watch`, `request_id`, plus
`system.keep_awake`.

Callbacks (8): `on_speech`, `on_level`, `on_barge`, `on_phrase`,
`on_audio_session`, `on_lifecycle`, `on_system`, `on_hardware_key`.

Capability flags (15): `speech`, `speech_hosted`, `speech_direct`,
`speech_network`, `speech_on_device`, `speech_started`, `speech_continuous`,
`speech_confirmed`, `barge_in_v2`, `background_audio`, `audio_play`, `speak`,
`voices`, `haptics`, `hardware_keys`.

`host.listen` takes 15 options (`hosted`, `direct`, `session`, `preroll`,
`wait`, `mend`, `topic`, `thread`, `on_device`, `require_on_device`, `network`,
`locale`, `continuous`, `mute_media`, `hints`). Two of them, `wait` and
`preroll`, are **policy in the host**: whether to connect yet, and the barge
handover. Principle 9 says the host should give primitives only.

### 1.10 Other duplication found on the way

- Two copies of the route ladder for hosted speech (direct, then relay, then
  device): the reply path (`voice.luau:1462`) and the voice sample
  (`sample_hosted`, `:3098`).
- `turn.luau` handles `lifecycle` in two separate chains (`:2962` and `:3317`).
- `turn.luau:46` says the rules are checked by
  `internal/webpad/luau/turn_property_test.mjs`. **That file does not exist**
  (`git grep turn_property` finds only the comment). The property oracle the
  design relies on is missing.
- Commands live in three tables: `voicecmd.luau` `TEMPLATES` (`:580`),
  `ears.luau` `COMMANDS` (`:160`: "open Otherapp") and `ears.luau`
  `DICTATION` (`:172`: send, cancel, scratch that, said at the end of a
  dictation with their own `COMMAND_GAP`).

---

## 2. The smallest model that gives the owner's behaviour

### 2.1 The parts

**The host gives primitives:**

- **`mic`: one capture stream**, echo-cancelled and noise-suppressed:
  - Android: `VOICE_COMMUNICATION` with `AcousticEchoCanceler` and
    `NoiseSuppressor`;
  - iOS: `.playAndRecord` with the `.voiceChat` mode.

  The stream runs whenever Luau says `mic(true)`. It keeps a ring of the last
  1.5 s, reports a level and a `voice` edge (one VAD) ten times a second, and
  fans out to any consumer Luau names:
  - a recogniser link (hosted or direct; `MendedLink` keeps it whole across a
    service restart: that is transport, so it stays in the host);
  - the device recogniser (`EXTRA_AUDIO_SOURCE`, as `Takes` already does;
    `minSdk` is 33);
  - the wake recogniser.

  `stream_start{route, preroll_ms}` and `stream_stop{now?}` attach and detach a
  consumer. They never open or close the microphone.
- **`speak` / `play_audio` / `stop`**, unchanged, playing over the open
  microphone.

**Luau holds the behaviour:**

```
hands_free   : device fact, on or off                          (sqlpipe; survives restarts)
held         : nil | "draft"                                   (the one stored pause; an edge)
can_record() : audio is ours  and  a recogniser is usable  and (visible or background grant)
mic_wanted() : (hands_free and held == nil and can_record())  or  manual turn open
               or  (wake on and can_record())
owner_voice  : the host's VAD edge, or words arriving
speaking     : nil | reply id
```

### 2.2 The rules

1. **The microphone.** Each beat runs `host.mic(mic_wanted())`. That is the
   only place the microphone is turned on or off, and the button, the status
   line and the lock-screen notice all read `mic_wanted()`. Nothing Jevons plays
   closes it.
2. **The owner's speech wins.** When `owner_voice` rises while `speaking`, stop
   the speech at once and attach a recogniser with `preroll_ms`, so the first
   words are kept. One echo guard follows: if the first words are mostly the
   reply's own (today's `echo` and `barge_words`, merged into one), drop them
   and say the reply again. Speech never starts while `owner_voice` is up.
3. **The newest message wins.** The replies owed aloud are the finished agent
   replies positioned **after the owner's latest message** (from any pad, read
   from the replica), when that message asked for voice (`owner_message.speaker`,
   as now) or the speaker is on. They are said oldest first, up to the existing
   cap. A new owner message makes every earlier reply not owed, so speech that
   was going stops because it is no longer owed, **except a reply that finished
   after the owner began composing that message** (they were mid-sentence,
   dictating or typing, and could not have heard it): that reply is still owed,
   and is said after the send, in order, before any reply to the new message
   (the owner, 2026-12-17: queue replies up rather than drop them; refined
   2026-12-23, after step 1 had dropped them). Where composing began is
   positional, kept with the draft (`thread_draft.began_over`, `began_run`: the
   highest position on the page when the box went from empty to words, and the
   run going then) and copied onto the message it becomes
   (`owner_message.began_over`, `began_run`). A reply before an owner message is
   overtaken by it unless it sits above `began_over` or is from `began_run`; a
   message with no such place (another pad's, a tapped answer) overtakes every
   reply before it. The ask a carried reply answers is that of the owner message
   it came after. No queue and no obligations ledger: `reply_voice` keeps only
   `spoken` or `skipped(why)`, per reply id, so a restart does not say a reply
   twice.
4. **One pause.** An edit of the draft (typing, attachments, the field focused
   with the keyboard up, an earlier message opened) sets `held = "draft"` once,
   as an edge. Only the owner clears it: the toggle, a tap on the microphone, a
   send, or an empty draft. Words a turn could not confirm also set it, because
   only the owner can send them. Behind the lock that ends hands-free audibly, as
   `wait_for_owner` does now.
5. **No other pauses.** Another app or a call holding the audio, no recogniser
   to use, or no window and no background grant: these are `can_record()`
   failing. They are worked out each beat and never stored. The ring shows "not
   listening" while they hold, and the status line names one only when the owner
   can act on it (microphone permission off). A service restart is a transport
   event (`MendedLink`), not a pause. An app update is a restart (rule 6).
6. **Restarts.** `hands_free` and `held` are device facts. A hot swap re-reads
   them and re-attaches to the host's stream, which a hot swap never touches.
   An app restart or an update starts the stream again from the facts. The
   draft is already kept by `compose` rows.
7. **Hey Jevons.** While hands-free is off, the wake recogniser consumes the
   stream. The phrase turns hands-free on and starts a turn with the words
   said in the same breath. While hands-free is on, everything is dictation and
   commands go through rule 8.
8. **Commands.** Every finished utterance is matched against the one template
   table before it is sent. `ears` `COMMANDS` and `DICTATION` become rows of
   `voicecmd` `TEMPLATES`.
9. **Screen awake.** The screen stays awake while `owner_voice` is up in the
   foreground, plus `AWAKE_HANGOVER`. It uses the same VAD.

### 2.3 What each existing piece becomes

| Piece | Becomes |
|---|---|
| `soundturn` rule 1 ("while the microphone records, nothing sounds"), `soundturn.recorder` hook | **deleted**. Sounds play over the open microphone. Rules 2 to 5 (one sound at a time, alerts take turns) are kept. |
| `say()`'s `close_mic` (`voice.luau:1287`), `reopen()`, `AFTER_SPEECH`, `QUIET_BEFORE_SPEECH`, the `after_read` reopen, the `consider()` "may a reply close the mic" branch | **deleted** |
| `BargeWatch.java`, `host.barge_watch`, `on_barge`, `barge_arm`/`disarm`, `V.barge`/`barged`/`keep_watch`/`watch_n`, `BARGE_*` (8 constants), `barge_in_v2` | **deleted**. Rule 2 on the one stream. |
| `echo()` and `barge_words()` | **merged** into one echo guard |
| VADs 1 to 5 (§1.3) | **merged** into one host VAD (`FirstSpeech`'s, since it is the one already tested on both platforms). `WaitingLink.Room`'s noisy-room rule moves to Luau as policy. |
| `host.listen{wait}`, `WaitingLink`, iOS `WaitingStream` | **deleted** as host policy. Luau attaches the recogniser on the VAD edge, with preroll. |
| `host.listen{preroll}` and `takePreRoll` | **generalised**: `preroll_ms` from the stream's ring, on every attach |
| `WakeEars`'s own recorder, `hold()`, the `otherRecorder` own-session list; `Takes`' recorder for the wake path | **deleted**. They become consumers of the stream (`Takes` keeps its recorder for the voice check, which runs alone). |
| The 16 pause reasons, `PAUSE_NOTICE`, `failed()` backoff, `Z.updating`, `update_imminent` and `updated` handling, `unreachable` | **one** edge (`held`) plus `can_record()` |
| `OWNER_DRAFT`, `editing_draft`, `FOCUS_CLAIM`, `draft_tap`/`focus`/`blur` | **kept**, as the inputs to the one edge |
| `suspend`/`resume_turn` (a call mid-sentence) | **kept**: a turn with words survives the audio going away. That is turn state, not a pause. |
| Reply obligations (§1.5) | **replaced** by rule 3. Kept: `reply_voice` (2 end states), the cap, `again` ("repeat"), `stop`, mute, and the amended-reply re-say. Deleted: `await_*`, `hands_free_after`, `voice_reply`/`voice_run`/`voice_position` linking, legacy recovery, `STALE_AFTER`, backlog `all`, `TRIES`/`HOLD_*`/`backoff`, `free_at`/`waited`, `owe_missed`, `silent_run`/`silent_until_idle`, `conversation()`. |
| Speaker latch (off, lit for one reply, on) and the mute hold | **kept**. It feeds `owner_message.speaker`, which rule 3 reads. |
| The `turn.luau` send machine (outbox, names, edits, journal, the confirmed-final rules, `uncertain`/`link_lost`) | **kept as it is**. It is correctness, not voice tuning. |
| `MendedLink`, the direct/relay/device routes, the spoken form and masking, hosted voice versus device voice | **kept**. The two route ladders **merge** into one function. |
| `LeadIn` (Bluetooth) | **kept until measured**. With the microphone open throughout, the Bluetooth link no longer switches profile at each reply, so the fade it covers may go. Remove it only on device evidence. |
| `t.floor`/`t.loud` pause extension | **removed** (2026-12-23, the owner: a cough restarted the auto-send countdown). The auto-send quiet restarts only on new recognised words (`turn.luau` compares `phrase.counted`); sound, including a VAD's `owner_voice`, never restarts it. If the owner speaks again as it runs out, the stop's final brings the words and the turn goes on. Barge-in and the screen hold still read sound. |
| The `voicecmd` template table | **kept**. `ears`' two tables join it. |
| Screen-awake (`sync_awake`, `heard_speaking`) | **kept**, reading the one VAD |
| The status line's "Starting…" (`speech_started`) | **kept**: it is the moment the microphone is truly open |

### 2.4 Two costs the owner should know about

1. **Bluetooth audio quality.** An echo-cancelled stream that stays open puts
   Bluetooth earbuds in their call profile (HFP or LE voice) the whole time
   hands-free is on, so replies play narrowband. The alternative keeps the
   phone's own microphone with earbud playback, which some devices refuse or
   route oddly. This needs a device check and the owner's choice (step 3).
2. **Recognition accuracy.** `VOICE_COMMUNICATION` applies call-grade noise
   suppression and automatic gain, which may change Soniox's accuracy. Measure
   it before switching, using the lab's `--record-voice` recogniser and the
   owner's own clips (step 3).

On a device without a working echo canceller, rule 2 falls back to the text
guard alone: the level edge is ignored while speaking, and only words that are
not the reply's own stop it. That costs about a second of latency. It is one
condition, not a second architecture.

---

## 3. Migration: steps that each ship on their own

Every step leaves `voice_test.mjs`, `speech_status_test.mjs`,
`wake_words_test.mjs` and `edit_presentation_test.mjs` green, plus the Android
unit tests (`HostedSpeechTest`, `MendedLinkTest`, `FirstSpeechTest`,
`LeadInTest`) and the lab journeys named in each step. A test whose subject is
deleted goes with it in the same commit, and the commit names it.

### Step 0: the oracle first (S, about 0.5 to 1 day)

Write `internal/webpad/luau/voice_rules_test.mjs`: the owner's nine behaviours
as properties checked after every event of long random event runs, on the
current code.

- In hands-free, with `can_record()` true and `held` nil, the microphone is open.
- Owner voice while speaking stops the speech within one report.
- A send makes every earlier reply not owed.
- An edit pauses exactly once.
- A restart or hot swap keeps `hands_free` and the turn.
- The wake phrase turns hands-free on.
- Commands come only from the table.
- The screen is held while voice is up.
- No status text appears without a cause the owner can act on.

Restore the missing `turn_property_test.mjs`, or remove the claim from
`turn.luau:46`. Wire both into `make luau-web-test`.

Some properties will fail on today's code (rules 1 and 2 do). Mark those as
expected failures. Each later step turns one to green, and that is how the step
is accepted.

### Step 1: the newest message wins (M, 1 to 1.5 days, about -450 Luau lines)

Replace `consider()`'s obligations ledger with rule 3. Keep `reply_voice`,
writing only `spoken` or `skipped`, so a restart never says a reply twice.

- **Must not lose:** a reply to a dictated turn is said even when the agent
  takes minutes; several replies after one message are all said, in order (the
  2026-12-17 complaint); the speaker tap and the mute hold; "repeat"; an amended
  reply is said again; a reply is never said twice after a restart or a hot
  swap.
- **Makes impossible:** an old reply read after the owner has spoken again
  (`0b8bcdcec` was a patch over this); a reply skipped for good because a
  ledger write failed; `owe_missed` and backlog bugs.
- Independent of the microphone. It can run in parallel with step 2. Both touch
  `voice.luau`, but in different regions.

### Step 2: one pause (M, about 1 day, about -250 Luau lines)

Replace `st.paused` and its 16 callers with `held = "draft"` (the edge) plus
`can_record()` (derived). The ring, the status line and `show_live` read one
function. Delete `PAUSE_NOTICE`'s repeat, `failed()`'s pause (its backoff stays
as a retry time inside `can_record`), `Z.updating`, the `update_imminent` pause,
and `unreachable` as a pause.

- **Must not lose:**
  - the lock screen never says "live" while nothing listens (🎯T1522);
  - a draft waiting behind the lock ends hands-free with the failure tone;
  - a suspended turn with words resumes and sends;
  - hands-free turned on over an edited draft adopts it (`8de72dc17`);
  - a service restart pauses nothing (`ca241e101`);
  - a module waiting for the Mac's recogniser answer does not spin (`e9e284e37`).
- **Makes impossible:**
  - pause reasons flapping between each other (21:13 and 21:49, and 22:24:10 to
    22:24:14 on the Fold, 2026-12-22);
  - "editing the draft" left set by a tap for 12 minutes (`ff7e60159`);
  - four microphone taps each ended as "editing" (21:44:55);
  - the paused ring showing the busy dots forever (`c40360d93`).

### Step 3: one echo-cancelled stream on Android, full duplex (L, 3 to 4 days)

**Landed 2026-12-23.** What it is, where it differs from the text below:

- Host: `Mic.java` owns the one `AudioRecord` (`VOICE_COMMUNICATION`, echo
  canceller, noise suppressor), a 1.5 s ring and the level reports
  (`on_mic`). `host.mic(on, {raw?})` holds it open; `host.listen{preroll_ms}`
  reads it from that far back. `HostedSpeech` reads it and no longer has a
  recorder. `BargeWatch`, `host.barge_watch`, `on_barge`, `takePreRoll` and
  the handover (`V.keep_watch`, `V.watch_n`, `BARGE_HANDOVER`) are deleted.
  The host closes a microphone the module has stopped asking for (5 s).
- Luau: `mic_wanted()` is the one place the host's microphone is turned on
  or off, told every beat. It stays open through replies, alerts and tones.
  **A listen is still ended when a reply begins** (no recogniser is sent the
  device's own voice) and begun again the moment it ends, with no
  `AFTER_SPEECH` wait: what the plan calls "attach on the VAD edge" during a
  reply is the barge-in detector on the open microphone's levels, and the
  listen it opens begins 1.5 s back. So `say()`'s `close_mic` and `reopen()`
  remain, as the end and start of a *listen*; they no longer close or open
  the microphone on this host.
- After a turn is *sent* the next listen waits as on any host (the sent
  tone, then `AFTER_SPEECH`): an answer that is ready at once is said first.
  Opening it in that instant held a quick reply back for two seconds and, in
  a noisy room, made a connection only to close it for the reply
  (`handsfree_quiet_journey.py` caught both, cv 8401 against the baseline
  cv 8430).
- `soundturn` rule 1 holds only while the owner dictates: hands-free that
  has heard nothing holds no sound back.
- `echo` and the barge-in's word check share one test (`share_of`).
- A host without `mic_stream` (iOS until step 7, the web) keeps one side at a
  time, so the half-duplex path is still in the Luau, behind `duplex()`.
- Two device settings, no UI: `jevonsVoiceMicOverBluetooth` (default on: the
  microphone stays open through replies on earbuds too, the owner's choice of
  2026-12-23) and `jevonsVoiceMicRaw` (default off: on, every listen uses the
  plain recognition source and the microphone closes for replies; the way
  back if call-grade processing costs recognition accuracy).
- The detector's thresholds (`BARGE_*`) are unchanged: step 4 merges them.
- The device recogniser (not hosted) records in another process: with it the
  host microphone is open only while a reply is said.
- Not measured, because lab devices may make no sound: recognition accuracy
  on `VOICE_COMMUNICATION` against `VOICE_RECOGNITION` in a room, and an
  interrupt in a real room. They are the owner's first hands-free session.

Host: a `Mic` class owns the one `AudioRecord`, with its ring, level and
fan-out. `HostedSpeech` and `DirectRecognition` become consumers through
`MendedLink` and `VoicePipes`, as today. Delete `BargeWatch`.

Luau: delete `soundturn` rule 1 and its hook, `close_mic` in `say()`,
`reopen()`/`AFTER_SPEECH`/`QUIET_BEFORE_SPEECH`, and the barge machinery.
Rule 2 runs on the stream's level edge. Merge the two echo guards.

Device proof first, before the old path is deleted:

- the AEC is present and on, on the Fold and the Pixel Tablet;
- Soniox accuracy on `VOICE_COMMUNICATION` against `VOICE_RECOGNITION`, on
  recorded clips;
- the Bluetooth route and playback quality;
- an owner interrupt on the device, with the first words kept.

Lab: `handsfree_quiet_journey.py`, `handsfree_restart_journey.py`, and a new
`barge_journey` in which the lab plays a reply and an interrupting voice.

- **Must not lose:** first words after an interrupt; no sound sent until
  someone speaks (🎯T1519); the restart-survival journey; the lock-screen
  session (🎯T1522); a call suspends the turn.
- **Makes impossible:**
  - a reply cutting the owner off mid-sentence (`c40360d93`);
  - the microphone shut while the agent works or a reply is due (`e764c4ab6`,
    `b147e8412`);
  - the barge watch taken for another app (`a06ec5e50`);
  - barge-in's lost first words and handover race (today's topic, "talk-over-fix");
  - a barge-in that never triggers on the Fold (`c8635b85c`), since there is
    one detector to tune;
  - a tick or a tone heard as a voice (`c40360d93`);
  - a close and reopen at every reply, which caused the Bluetooth fade
    (`3127e372d`; `LeadIn` stays until measured).

### Step 4: one VAD, stream policy in Luau (M, 1.5 to 2 days, about -500 lines across host and Luau)

Merge `FirstSpeech`, `Takes.Room`, `V.ear`, `t.loud` and the barge levels into
the host's one VAD, which reports edges and levels. Luau decides when to attach
a recogniser, with `preroll_ms`, and holds the noisy-room rule. Delete
`host.listen{wait}`, `WaitingLink`, `voice_heard` and the `t.loud` extension.

- **Must not lose:** 🎯T1519's saving in a quiet room; the noisy-room behaviour
  (one connection per listen, as `f455de898` measured: 2 connections in 3
  minutes of rumble, not 30); the auto-send quiet not cutting a slow speaker.
- **Makes impossible:** two detectors disagreeing about the same sound (the
  screen kept awake by one while a reply waits on another).

### Step 5: wake and commands on the stream (M, about 2 days, about -300 lines)

`WakeEars` consumes the stream instead of owning a recorder. Delete `hold()` and
the own-session exceptions. While hands-free is on, wake matching is off. Move
`ears` `COMMANDS` and `DICTATION` into `voicecmd` `TEMPLATES`, and keep "send
it", "cancel" and "scratch that" as templates matched at the end of an utterance.

- **Must not lose:** wake with the app behind or the screen off; the near-miss
  re-hear (once, with its own grant); "Hey Jevons" turning hands-free on
  (`7a2b3c8d8`); the words said in the same breath; the `wake_words_test.mjs`
  forms.
- **Makes impossible:** the wake microphone and dictation fighting over the
  recorder; another app's recording mistaken for ours, or ours for another's.

### Step 6: restarts are state (S, about 1 day, about -100 lines)

Make `hands_free` and `held` device facts. The hot swap and app start
re-attach. Delete the `updated` event's special case, and with step 2's removal
of the `update_imminent` pause, nothing pauses for an update.

- **Must not lose:** an update never installs over a listen with words (the
  installer's existing busy check); `handsfree_restart_journey.py`.
- **Makes impossible:** a hot swap or update that leaves hands-free off or
  paused.

### Step 7: iOS full duplex (M to L, 2 to 3 days)

Move to `.playAndRecord` with `.voiceChat`, using the same primitives. Delete
`WaitingStream` and the per-phase category switching.

- **Must not lose:** Pippa's dictation and spoken replies.
- **Gives:** barge-in on the iPad, for free.

### Step 8: after the voice budget merges (S, 0.5 to 1 day)

Merge the two hosted-speech route ladders (`voice.luau:1462`, `:3098`) into
one. When the service stops returning `relayFor`, delete the pad's
relay-window branch. The `direct:` to relay fallback for a network failure
stays.

### Order and size

Steps 0 → (1 ∥ 2) → 3 → 4 → 5, with 6 any time after 2, 7 after 4, and 8 after
the voice budget merges.

That is about 13 to 16 worker-days. The net change is an estimated -2,000 to
-2,800 lines, about two thirds in Luau. Each step is one commit series on one
branch, accepted when its step-0 property turns green and its journeys pass on
the lab devices.

Device residue no test can decide, to check by hand on the Fold:

- an interrupt in a real room;
- replies through the earbuds;
- the screen held while speaking;
- a service restart mid-sentence.

---

## 4. How this fits the workers in the area now

| Worker | State at 22:35 | What to do |
|---|---|---|
| **Barge-in first words** (`worker/barge-stream`, Opus, started 22:35; no commits yet) | its brief says it "may stream through replies" | **Give it step 3 instead of a patch.** Streaming the dictation through replies on an echo-cancelled recorder *is* step 3's Android half. If a fix must ship tonight, keep it to two things: the microphone shown as on during a reply, and the preroll reaching the listen. No new thresholds and no handover machinery, because step 3 deletes `BargeWatch`. |
| **Restart survival** (`jevons/handsfree-restart`; `ca241e101`, `de188660d` and `e9e284e37` landed) | at live; the pause-trigger sweep was in its brief | **Give it step 2, then step 6.** It knows the pause triggers best. Ask it to stop adding pause reasons. `e9e284e37`'s "waiting for recognition" becomes part of `can_record()`. |
| **Voice budget** (`worker/voice-budget`, `23b2261fb` and `f5f4e0b2e`, awaiting Grok review) | service only, plus a new `voicebudget.luau` | **No overlap.** Let it merge. Step 8 follows it. |
| **Voice-command templates** (merged: `c22013af3`, `fb96375f3`, `a54b2061c`) | done; behaviour 6 is met for `voicecmd` | **Step 5 finishes it** by moving `ears`' two tables in. Nothing to redo. |

Nothing in steps 0 to 2 touches the Android host, so they can start while the
barge-in worker is on step 3.
