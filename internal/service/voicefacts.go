// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// The voice's control plane as facts (docs/sqlpipe-model.md, "The voice
// boundary"). What the service can do is a capability row it keeps
// current; what the owner chose is a setting row the pad writes, which the
// service takes into voice_settings; the spoken form of a reply is a
// speech_wish the pad writes and a speech_outcome the service writes; and
// the pad's account of its own fetch of a spoken reply is a speech_fetch row
// that settles the grant's charge. None of it is asked for and answered:
// each side writes its own facts and reads the other's. The audio stays on
// its own paths: the direct link to the provider, and the relay request
// (POST /v1/speech, /v1/speech/sample) until sqlpipe carries a clip.

// voiceSettingRows names the pad's setting rows that are the owner's voice
// choices, by the key voice_settings keeps each under. The pad keeps them
// under its old preference names (voice.luau).
var voiceSettingRows = map[string]string{
	"jevonsVoiceRecognition": "recognition",
	"jevonsVoiceFallback":    "fallback",
	"jevonsVoicePause":       "pause",
	"jevonsHandsFreeQuiet":   "quiet_limit",
	"jevonsVoiceCue":         "cue",
	"jevonsVoiceSource":      "source",
	"jevonsVoiceHosted":      "voice",
	// Not a voice setting, but one of the owner's on every device: the chime
	// on getting into the car (carchime.luau).
	"jevonsCarReminder": "car_reminder",
}

// voiceSettingValue is a setting row's value as voice_settings keeps it, or
// false for a value no pad offers (it is left where it was, and logged). The
// cue is a boolean on the pad and "on" or "off" in voice_settings.
func voiceSettingValue(key string, raw any) (any, bool) {
	oneOf := func(options ...string) (any, bool) {
		s, _ := raw.(string)
		for _, o := range options {
			if s == o {
				return s, true
			}
		}
		return nil, false
	}
	number := func(options ...float64) (any, bool) {
		n, ok := raw.(float64)
		if !ok {
			return nil, false
		}
		for _, o := range options {
			if n == o {
				return n, true
			}
		}
		return nil, false
	}
	switch key {
	case "car_reminder":
		// "sentence" joins these when the pads can say one (presence.md).
		return oneOf("off", "chime")
	case "recognition":
		return oneOf("device", "network", "hosted")
	case "fallback":
		return oneOf("off", "device")
	case "source":
		return oneOf("device", "hosted")
	case "pause":
		// voice.luau: PAUSES (turn.luau's AUTO_SEND_QUIET is 3).
		return number(3, 4, 6, 0)
	case "quiet_limit":
		return number(0, 120, 600)
	case "cue":
		switch raw {
		case true:
			return "on", true
		case false:
			return "off", true
		}
		return nil, false
	case "voice":
		s, _ := raw.(string)
		if (voice.Google{}).VoiceValid(s) {
			return s, true
		}
	}
	return nil, false
}

// takeVoiceSettings takes the owner's voice choices made on this pad into
// voice_settings: each setting row later than the choice the service holds
// for it. A row the pad wrote when it took the service's own value carries
// the service's time for it (voice.luau), so it is not later and changes
// nothing. A row dated ahead of the service's clock (aheadOfClock) is not
// taken: it would stand over every choice made on any pad until the clock
// reached it. A value no pad offers, or one that is not a value at all, is
// left where it was and logged once. The caller holds l.mu.
func (l *session) takeVoiceSettings() error {
	if l.device == nil || !l.hasDeviceColumns("setting", "name", "value", "at") {
		return nil
	}
	now := time.Now()
	names := make([]string, 0, len(voiceSettingRows))
	args := make([]any, 0, len(voiceSettingRows))
	for name := range voiceSettingRows {
		names = append(names, "?")
		args = append(args, name)
	}
	type choice struct {
		key   string
		value any
		at    int64
	}
	var chosen []choice
	for r := range l.device.db.Rows("SELECT name, value, at FROM setting WHERE name IN ("+strings.Join(names, ",")+")", args...) {
		if err := r.Err(); err != nil {
			return err
		}
		key := voiceSettingRows[r.Text(0)]
		at := r.Int64(2)
		if l.aheadOfClock("voice setting", key, at, now) {
			continue
		}
		var raw any
		if err := json.Unmarshal([]byte(r.Text(1)), &raw); err != nil {
			l.logOnce("bad setting\x00"+key+"\x00"+strconv.FormatInt(at, 10), "device %s voice setting %s: not a value (%v), not taken", l.deviceID(), key, err)
			continue
		}
		value, ok := voiceSettingValue(key, raw)
		if !ok {
			l.logOnce("bad setting\x00"+key+"\x00"+strconv.FormatInt(at, 10), "device %s voice setting %s: a value no pad offers, not taken", l.deviceID(), key)
			continue
		}
		chosen = append(chosen, choice{key, value, at})
	}
	for _, c := range chosen {
		held, heldAt := l.voice[c.key], voiceSettingAt(l.voice, c.key)
		if c.at <= heldAt || fmt.Sprint(held) == fmt.Sprint(c.value) && heldAt != 0 {
			continue
		}
		if l.user != nil {
			if err := l.changeVoice(c.key, c.value, false, c.at); err != nil {
				return err
			}
			continue
		}
		// The lab keeps its settings in its own session.
		at, _ := l.voice["at"].(record)
		if at == nil {
			at = record{}
		}
		at[c.key] = c.at
		l.voice["at"] = at
		l.voice[c.key] = c.value
		rev, _ := l.voice["rev"].(int)
		l.voice["rev"] = rev + 1
		if err := l.writeVoiceSettings(); err != nil {
			return err
		}
	}
	return nil
}

// voiceSettingAt is the time the choice for key was made, as voice_settings
// says it; 0 for none.
func voiceSettingAt(v record, key string) int64 {
	at, _ := v["at"].(record)
	switch n := at[key].(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

// voiceCaps is what the service can do for voice, as every pad's capability
// rows say it: recognition with its lists, whether hosted speech can be used
// (and why not), and the hosted voices. It is made when the budgets are
// (projectVoiceBudget) and the first time a pad asks for it (currentVoiceCaps);
// it is not made on every pad's sync, because it reads the usage book.
type voiceCaps struct {
	recognition record
	speech      record // available, and reason and back_at when not
	voices      []record
}

// speechKey is the hosted speech key, or "" for none. Every read of it goes
// through here, under s.voice.mu, because the budget projection reads it from
// its own goroutine, a pad's request from another, and the key can change
// after Open (in tests, setSpeechKey): a read of s.config.Speech anywhere
// else is a data race, and the lock that covered one reader of four covered
// nothing.
func (s *Server) speechKey() string {
	s.voice.mu.Lock()
	defer s.voice.mu.Unlock()
	return s.config.Speech
}

// speechConfigured is whether a hosted speech key is configured.
func (s *Server) speechConfigured() bool { return s.speechKey() != "" }

// makeVoiceCaps is the service's capabilities as they stand.
func (s *Server) makeVoiceCaps() voiceCaps {
	google := voice.Google{}
	var voices []record
	for _, v := range google.Voices() {
		voices = append(voices, record{"id": v, "name": google.VoiceLabel(v)})
	}
	speech := record{"available": true}
	switch {
	case !s.speechConfigured():
		speech = record{"available": false, "reason": "Hosted speech is not configured"}
	default:
		if why := s.speechBudgetReason(); why != "" {
			// A stop, with when it ends, as recognition's (the pad shows it).
			speech = record{"available": false, "reason": why, "back_at": nextMonth(time.Now()).Unix()}
		}
	}
	return voiceCaps{recognition: s.withRecognitionLists(s.recognitionStatus()), speech: speech, voices: voices}
}

// noteVoiceCaps keeps the capabilities as they now stand, and says whether
// they changed. They are made and kept together, one at a time (capsMaking): a
// pad's first ask (currentVoiceCaps) and the budget projection's make them
// from their own goroutines, and the one that read the usage book first must
// not keep what it read after the one that read it since. (The projection's
// own lock, s.voice.projecting, cannot be taken here: the first ask is made
// holding a session's lock, which the projection takes under it.)
func (s *Server) noteVoiceCaps() bool {
	s.voice.capsMaking.Lock()
	defer s.voice.capsMaking.Unlock()
	caps := s.makeVoiceCaps()
	shown := encoded([]any{caps.recognition, caps.speech, caps.voices})
	s.voice.mu.Lock()
	defer s.voice.mu.Unlock()
	if shown == s.voice.capsShown {
		return false
	}
	s.voice.caps, s.voice.capsShown = caps, shown
	s.voice.capsVersion++
	return true
}

// currentVoiceCaps is the capabilities last made, made now if none were.
func (s *Server) currentVoiceCaps() voiceCaps {
	s.voice.mu.Lock()
	made := s.voice.capsVersion != 0
	s.voice.mu.Unlock()
	if !made {
		s.noteVoiceCaps()
	}
	s.voice.mu.Lock()
	defer s.voice.mu.Unlock()
	return s.voice.caps
}

// speechIn is the hosted speech capability, in the voice chosen.
func speechIn(base record, chosen string) record {
	out := record{}
	for k, v := range base {
		out[k] = v
	}
	if base["available"] == true {
		google := voice.Google{}
		if chosen == "" {
			chosen = google.DefaultVoice()
		}
		// One choice of voice serves every pad of the owner's (voice_settings).
		out["name"], out["provider"], out["voice"], out["voice_scope"] = google.VoiceLabel(chosen), google.Name(), chosen, "all pads"
	}
	return out
}

// capabilities is this pad's capability rows, by name. The caller holds l.mu.
func (l *session) capabilities() map[string]record {
	chosen, _ := l.voice["voice"].(string)
	if s := l.user; s != nil {
		caps := s.service.currentVoiceCaps()
		return map[string]record{"recognition": caps.recognition, "speech": speechIn(caps.speech, chosen), "voices": {"voices": caps.voices}, "listening": s.service.listeningRecord(), "replies": s.service.repliesRecord(l)}
	}
	// The lab: its live providers when it has them, else its own stand-ins.
	out := map[string]record{
		"recognition": builtinRecognition.withRecognitionLists(record{"available": true, "provider": "soniox", "name": "Soniox", "model": voice.SonioxModel}),
		"speech":      {"available": true, "provider": "Lab", "voice": "silent", "name": "Silent"},
		"voices":      {"voices": []record{{"id": "silent", "name": "Silent"}}},
		"listening":   {"available": true},
		"replies":     {"available": true},
	}
	if l.labDictating {
		out["listening"] = record{"available": false, "reason": macDictationReason}
		out["replies"] = record{"available": false, "reason": repliesReason}
	}
	if l.live != nil {
		caps := l.live.currentVoiceCaps()
		out["recognition"] = caps.recognition
		out["listening"] = l.live.listeningRecord()
		out["replies"] = l.live.repliesRecord(l)
		if l.hearing == nil {
			out["speech"], out["voices"] = speechIn(caps.speech, chosen), record{"voices": caps.voices}
		}
	}
	return out
}

// writeCapability writes this pad's capability rows where they changed. The
// caller holds l.mu.
func (l *session) writeCapability() error {
	if l.chat == nil || l.closed || !l.hasTable(l.chat, "capability") {
		return nil
	}
	caps := l.capabilities()
	for _, name := range []string{"recognition", "speech", "voices", "listening", "replies"} {
		c := caps[name]
		value := encoded(c)
		if l.capsWritten[name] == value {
			continue
		}
		available := 0
		if a, ok := c["available"].(bool); a || !ok && name == "voices" {
			available = 1
		}
		reason, _ := c["reason"].(string)
		var backAt int64
		switch b := c["back_at"].(type) {
		case int64:
			backAt = b
		case int:
			backAt = int64(b)
		}
		if err := l.chat.db.Exec(`INSERT INTO capability (name, available, reason, back_at, value) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET available = excluded.available, reason = excluded.reason, back_at = excluded.back_at, value = excluded.value
			WHERE capability.value != excluded.value`, name, available, reason, backAt, value); err != nil {
			// What the pad holds is no longer known: write each row again.
			l.capsWritten = nil
			return err
		}
		if l.capsWritten == nil {
			l.capsWritten = map[string]string{}
		}
		l.capsWritten[name] = value
	}
	return nil
}

// takeSpeechWishes answers each speech_wish this pad wrote that has no
// answer to its latest asking: the reply's spoken form, or why it is not to
// be read aloud. An answer whose wish is gone goes too. The caller holds
// l.mu.
func (l *session) takeSpeechWishes(now time.Time) error {
	if l.device == nil || l.chat == nil || !l.hasDeviceColumns("speech_wish", "message", "thread_id", "at") || !l.hasTable(l.chat, "speech_outcome") {
		return nil
	}
	type wish struct {
		message, thread string
		at              int64
	}
	var wishes []wish
	wanted := map[string]bool{}
	for r := range l.device.db.Rows("SELECT message, thread_id, at FROM speech_wish") {
		if err := r.Err(); err != nil {
			return err
		}
		wishes = append(wishes, wish{r.Text(0), r.Text(1), r.Int64(2)})
		wanted[r.Text(0)] = true
	}
	answered := map[string]wish{}
	var gone []string
	for r := range l.chat.db.Rows("SELECT message, thread_id, asked_at FROM speech_outcome") {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = wish{r.Text(0), r.Text(1), r.Int64(2)}
		if !wanted[r.Text(0)] {
			gone = append(gone, r.Text(0))
		}
	}
	for _, w := range wishes {
		if prior := answered[w.message]; prior.thread == w.thread && prior.at >= w.at {
			continue
		}
		text, refused := l.wishedWords(w.thread, w.message)
		if err := l.chat.db.Exec(`INSERT INTO speech_outcome (message, thread_id, asked_at, text, refused, at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(message) DO UPDATE SET thread_id = excluded.thread_id, asked_at = excluded.asked_at,
				text = excluded.text, refused = excluded.refused, at = excluded.at`,
			w.message, w.thread, w.at, text, refused, now.UnixMilli()); err != nil {
			return err
		}
	}
	for _, m := range gone {
		if err := l.chat.db.Exec("DELETE FROM speech_outcome WHERE message = ?", m); err != nil {
			return err
		}
	}
	return nil
}

// wishedWords is the spoken form of a reply a pad wished to hear in its own
// voice, or why it is not to be read aloud.
func (l *session) wishedWords(thread, message string) (text, refused string) {
	if l.user == nil {
		// The lab's canned reply.
		return "Both routes finish by the river.", ""
	}
	want := l.user.service.config.Thread
	if words, why := l.spokenWordsWhy(thread, message, want); words != "" {
		return words, ""
	} else if why == "another conversation" {
		return "", "The conversation changed."
	} else if why != "" {
		l.logUnspoken(message, why)
	}
	return "", "No spoken paragraph."
}

// speechFetchKept is how long a pad's account of its own fetch is read: a
// direct speech grant is settled by it within spokenFor, and a report that
// arrives later finds nothing to settle.
const speechFetchKept = 30 * time.Minute

// maxSpeechFetches bounds the accounts a session reads and remembers as
// settled at once. A pad that writes more (it writes one a fetch) has the
// rest read as room is made, and a line says so.
const maxSpeechFetches = 512

// maxFetchIDBytes is the longest id a pad may give its account of a fetch.
const maxFetchIDBytes = 128

// maxNamedFetches bounds the pending grants whose accounts one read looks for
// by name (takeSpeechFetches): a device holds a handful at most, each for
// spokenFor.
const maxNamedFetches = 64

// takeSpeechFetches settles the charge of each direct speech grant this pad
// says it fetched (made or failed), whatever became of the utterance. A row
// is the pad's account of one fetch. It names the grant, and nothing else is
// read: the voice may have changed and the paragraph been edited since.
//
// An account that names its grant is found by that name, and its time is
// never read: the service asks the pad's rows for each grant of this device
// whose charge is still pending (grantBook.pendingNamed, a bounded set), and
// settles the grant by the row that names it. The pad's ids are its own, each
// used once, so a row names one grant and an old row names a grant of an old
// run, which is not pending. A time would only be a second test that a wrong
// clock fails: a pad half an hour slow wrote every account outside the window
// of time that was read, and one ten minutes fast wrote it too far ahead to be
// taken before the charge was kept, and either lost every refund.
//
// A row naming no grant is from a host built before the name, whose grant has
// none either: it settles the device's unnamed grant if the words it says it
// fetched (the sample, or a reply of the thread) are as long as that grant's.
// It has only its time to go by. It is taken once (l.fetchesTaken), which is
// in memory, so after a restart the service reads the unnamed rows of the last
// speechFetchKept again, and such a row settles the unnamed grant only if it
// was written no earlier than the grant (grantBook.reportUnnamed). One dated
// ahead of the service's clock is not taken (aheadOfClock), so a pad cannot
// keep one that stands in the window for ever, and the rows read and
// remembered are bounded (maxSpeechFetches). The caller holds l.mu.
func (l *session) takeSpeechFetches(now time.Time) error {
	if l.device == nil || !l.hasDeviceColumns("speech_fetch", "id", "grant_id", "thread_id", "message", "sample", "voice", "outcome", "code", "at") {
		return nil
	}
	var s *Server
	device := "lab"
	switch {
	case l.user != nil:
		s, device = l.user.service, l.user.dev.ID
	case l.live != nil && l.hearing == nil:
		s = l.live
	default:
		return nil
	}
	// One query for the whole set, not one per grant: the table is a day of
	// this pad's accounts (the pad prunes older ones) with no index on
	// grant_id, so each lookup would read it all again. The first row of a
	// grant, in the order the pad wrote them, is its account.
	if pending := s.grants.pendingNamed(device, maxNamedFetches); len(pending) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(pending)), ",")
		args := make([]any, len(pending))
		for i, grant := range pending {
			args[i] = grant
		}
		settled := make(map[string]bool, len(pending))
		for r := range l.device.db.Rows("SELECT grant_id, outcome, code FROM speech_fetch WHERE grant_id IN ("+marks+") ORDER BY rowid", args...) {
			if err := r.Err(); err != nil {
				return err
			}
			grant := r.Text(0)
			if settled[grant] {
				continue
			}
			settled[grant] = true
			s.grants.reportSpeech(device, grant, r.Text(1) != "failed", int(r.Int64(2)))
		}
	}
	since := now.Add(-speechFetchKept).UnixMilli()
	for id, at := range l.fetchesTaken {
		if at < since {
			delete(l.fetchesTaken, id)
		}
	}
	var fetches []speechFetch
	read := 0
	// The oldest first: a flood of later rows does not push a true one out.
	// An id too long to be one is not read at all, so a flood of them cannot
	// take the room of the rows that are: one query says there are some.
	for r := range l.device.db.Rows("SELECT id FROM speech_fetch WHERE grant_id = '' AND at >= ? AND length(CAST(id AS BLOB)) > ? ORDER BY at LIMIT 1", since, maxFetchIDBytes) {
		if err := r.Err(); err != nil {
			return err
		}
		l.logOnce("speech_fetch\x00long", "device %s: a speech fetch account with an id longer than %d bytes, not taken (%s)", l.deviceID(), maxFetchIDBytes, logText(r.Text(0)))
	}
	for r := range l.device.db.Rows("SELECT id, thread_id, message, sample, voice, outcome, code, at FROM speech_fetch WHERE grant_id = '' AND at >= ? AND length(CAST(id AS BLOB)) <= ? ORDER BY at LIMIT ?", since, maxFetchIDBytes, maxSpeechFetches+1) {
		if err := r.Err(); err != nil {
			return err
		}
		read++
		f := speechFetch{id: r.Text(0), thread: r.Text(1), message: r.Text(2), sample: r.Int64(3) != 0, voice: r.Text(4), made: r.Text(5) != "failed", code: int(r.Int64(6)), at: r.Int64(7)}
		if _, taken := l.fetchesTaken[f.id]; taken || read > maxSpeechFetches {
			continue
		}
		if l.aheadOfClock("speech fetch", f.id, f.at, now) {
			continue
		}
		fetches = append(fetches, f)
	}
	if read > maxSpeechFetches {
		l.logOnce("speech_fetch\x00over", "device %s: more than %d speech fetch accounts that name no grant in %s; the rest are read as these age out", l.deviceID(), maxSpeechFetches, speechFetchKept)
	}
	if l.fetchesTaken == nil {
		l.fetchesTaken = map[string]int64{}
	}
	for _, f := range fetches {
		if len(l.fetchesTaken) >= maxSpeechFetches {
			break
		}
		l.fetchesTaken[f.id] = f.at
		l.settleUnnamedFetch(s, device, f)
	}
	return nil
}

// A speechFetch is one speech_fetch row that names no grant: a pad's account
// of one direct fetch.
type speechFetch struct {
	id, thread, message, voice string
	sample, made               bool
	code                       int
	at                         int64
}

// settleUnnamedFetch settles the grant in the device's unnamed slot by an
// account that names none. One written before that grant (a row from before a
// restart of the service, read again) is logged and left.
func (l *session) settleUnnamedFetch(s *Server, device string, f speechFetch) {
	// A nameless account says which words it fetched, as a request would;
	// it is not a request, so a reply with no spoken form is not logged.
	var words string
	if f.sample {
		words = voice.SampleText
	} else {
		words, _ = l.spokenWordsWhy(f.thread, f.message, s.config.Thread)
	}
	if s.grants.reportUnnamed(device, utf8.RuneCountInString(words), f.made, f.code, f.at) == reportStale {
		l.logOnce("speech_fetch\x00stale\x00"+logText(f.id), "device %s speech fetch %s: written before the grant it would settle, not taken", device, logText(f.id))
	}
}
