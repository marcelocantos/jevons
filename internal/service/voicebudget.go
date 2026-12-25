// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// Voice budgets (the owner, 2026-12-22). Voice is the owner's main way of
// talking to Jevons, so in normal use it is not limited; what is bounded is
// a month's spend with each provider, so that a runaway (something
// listening or talking around the clock) costs at most that. Each provider
// has its own monthly limit, enforced here apart from the other:
//
//   - Soniox recognition, US$30. Soniox also stops at its own US$30 spend
//     limit; a refusal from it is said as such (noteSonioxRefusal).
//   - Google text-to-speech, US$10. Google has no spend cap of its own, so
//     this is the only hard stop.
//
// At 50% and 80% of a limit a notice says what the month has cost. At 100%
// only that provider stops (no new recognition keys, relayed audio or
// hosted speech), with a critical notice that says so and a one-tap raise
// that doubles that provider's limit for the month (voicebudget.luau,
// voice_budget_raise; taken by takeVoiceBudget). Typing always works.
//
// What is counted is what the service hands out or relays: a recognition
// key's whole stream is charged when it is issued and given back to what
// its host reports it used (credential.go, hold), relayed audio as it is
// streamed (voice.go), the start message a stream is told as Soniox input
// text, and every character Google is asked to speak (reserve). The
// month's counts live in the voice usage file with the day's, and are
// mirrored in owner.db (voice_month), so a lost file does not reset them.
//
// The US$10 Google stop binds only speech the Mac asks for or grants: a
// direct speech grant hands the pad the service's Google API key, which
// does not expire (voice/grant.go, Google.Grant). A pad, or a stolen pad
// token, that has had one grant can ask Google for speech itself, past
// this budget and uncounted, until the owner rotates the key; only Google's
// own quotas bound it. Short-lived credentials would need a service account
// the owner creates (the review, 2026-12-22).
//
// There are no daily caps (the owner, 2026-12-22): the month's budgets
// replaced jevons.json's daily_seconds, monthly_characters and
// daily_characters, which are now ignored.
//
// The runaway signs, each a notice for the rest of the day that names what
// was seen: a day's recognition audio past three hours; a device whose
// dictations streamed ten minutes with no words recognised; Jevons
// speaking reply after reply with no turn of the owner's in between (the
// owner, 2026-12-22: the screen being off is not a runaway).

// The providers' published prices, as read on pricesRead.
const (
	pricesRead = "2026-12-22"

	// sonioxPricing is Soniox's price list. stt-rt-v6, real-time
	// (streaming), is priced by token: input audio US$2.00 per million
	// tokens, about 30,000 tokens an hour of audio; output text US$4.00 per
	// million, about 15,000 tokens an hour of speech; input text (the
	// stream's start message) US$4.00 per million, about 0.3 tokens a
	// character. Soniox's own summary is about US$0.12 an hour.
	sonioxPricing = "https://soniox.com/pricing"
	// sonioxPerSecond is a second of audio streamed, its output counted as
	// if every second were speech: US$0.12 an hour.
	sonioxPerSecond = (30000*2.00 + 15000*4.00) / 1e6 / 3600
	// sonioxPerContextChar is a character of a stream's start message.
	sonioxPerContextChar = 0.3 * 4.00 / 1e6

	// googlePricing is Google Cloud Text-to-Speech's price list. Every voice
	// Jevons offers is a Chirp 3: HD voice (voice/google.go): the first
	// million characters each month are free, then US$30 per million
	// characters (US$0.00003 a character).
	googlePricing   = "https://cloud.google.com/text-to-speech/pricing"
	googlePerChar   = 30.0 / 1e6
	googleFreeChars = 1_000_000
)

// A budgeted voice provider.
type budgeted struct {
	key, name string
	// does is what stops when its month's limit is reached, as the owner
	// would say it, and have its verb; still is what goes on without it.
	does, have, still string
	// limit is the month's limit the owner set, in US dollars.
	limit float64
}

var (
	sonioxBudget = budgeted{key: "soniox", name: "Soniox", does: "dictation", have: "has", limit: 30,
		still: "Typing still works."}
	googleBudget = budgeted{key: "google", name: "Google speech", does: "spoken replies", have: "have", limit: 10,
		still: "Replies still appear in the chat, and dictation and typing still work."}
	voiceBudget = []budgeted{sonioxBudget, googleBudget}
)

func budgetFor(key string) (budgeted, bool) {
	for _, b := range voiceBudget {
		if b.key == key {
			return b, true
		}
	}
	return budgeted{}, false
}

// The runaway signs' thresholds.
const (
	runawayAudio    = 3 * time.Hour
	runawaySilence  = 10 * time.Minute
	silenceLookBack = 30 * time.Minute
	// runawayUnanswered is the most replies spoken with no turn of the
	// owner's in between; the next one is a sign. One spoken reply a turn
	// is ordinary use; a few more come from turns the owner did not start
	// (a worker reporting back).
	runawayUnanswered = 5
	budgetRecheck     = 5 * time.Minute
	budgetLevelsShown = 50
)

// A runawaySign is something seen today that a runaway would do.
type runawaySign struct {
	At   time.Time
	Said string
	// Latest is when the sign last said something new (addSign); the
	// unanswered-replies sign keeps instead when its latest reply was spoken,
	// with Count, how many replies it counts.
	Count  int       `json:",omitempty"`
	Latest time.Time `json:",omitzero"`
}

// voiceBudgets is the budgets' state held in memory: derived, or about
// devices and providers, never a count.
type voiceBudgets struct {
	mu sync.Mutex
	// projecting is held for the whole of a projection (projectVoiceBudget):
	// one that read the book before a change must not put up its notices
	// after one that read it since (an owner's message withdrew the
	// unanswered sign, and a projection begun before it put the sign back).
	projecting sync.Mutex
	// refused is Soniox's last refusal of a key or a stream, nil once it
	// accepts again.
	refused *voice.DeclinedError
	// rows are the budgets as pads show them, at version.
	rows    []budgetRow
	version int
	// shown is the notices last put up, so an unchanged set is not shared.
	shown   string
	pending atomic.Bool
	// cappedUntil is when Google's quota, which turned speech away with a
	// 429, lets speech be asked for again. capStreak is how many 429s ran
	// in a row (a clip made clears it, as does a quiet quarter hour), so
	// that a limit that outlasts a minute is waited out longer each time
	// and not asked again into the same refusal; capAt is the last of them.
	cappedUntil time.Time
	capStreak   int
	capAt       time.Time
	// ownerTurn is when the owner last sent a message (milliseconds), set
	// on the send path without touching the usage book; noteSpoken reads it.
	ownerTurn atomic.Int64
	// closed stops projections once the service closes; running is the
	// ones under way, which Close waits for.
	closed  bool
	running sync.WaitGroup
	// caps is what the service can do for voice, as every pad's capability
	// rows say it (voicefacts.go), capsShown its encoding and capsVersion
	// how often it changed (0: not made yet).
	caps        voiceCaps
	capsShown   string
	capsVersion int
	// capsMaking is held while the capabilities are made and kept
	// (noteVoiceCaps), apart from mu, which makeVoiceCaps itself takes.
	capsMaking sync.Mutex
}

// A budgetRow is one provider's month, as voice_budget holds it.
type budgetRow struct {
	Key, Name, Does, Month string
	Spent, Limit, Base     int64 // US cents
	Raised, Stopped        bool
	spentExact, limitExact float64
	crossed                int
	raisedAt               int64
}

// charge adds samples of recognition audio held or heard on day to the
// day's and the month's counts; a negative charge gives them back.
func (u *usage) charge(samples int, day string) {
	if day == u.Day {
		u.Samples = max(0, u.Samples+samples)
	}
	if strings.HasPrefix(day, u.Month) {
		u.MonthSamples = max(0, u.MonthSamples+samples)
	}
}

// spent is what the month has cost with provider key, in US dollars.
func (u *usage) spent(key string) float64 {
	switch key {
	case sonioxBudget.key:
		return float64(u.MonthSamples)/voice.SampleRate*sonioxPerSecond + float64(u.MonthContext)*sonioxPerContextChar
	case googleBudget.key:
		return float64(max(0, u.Characters-googleFreeChars)) * googlePerChar
	}
	return 0
}

// limit is the month's limit in force for b: doubled when the owner raised it.
func (u *usage) limit(b budgeted) float64 {
	if u.Raised[b.key] != 0 {
		return 2 * b.limit
	}
	return b.limit
}

// budgetSecondsExact is how many seconds of audio the month's Soniox
// budget has left.
func (s *Server) budgetSecondsExact(u *usage) float64 {
	return max(0, (u.limit(sonioxBudget)-u.spent(sonioxBudget.key))/sonioxPerSecond)
}

// budgetSeconds is budgetSecondsExact in whole seconds, as a key is held.
func (s *Server) budgetSeconds(u *usage) int {
	return int(math.Min(math.Floor(s.budgetSecondsExact(u)), math.MaxInt32))
}

// speechAffordable is whether Google speaking characters more stays within
// the month's limit.
func (s *Server) speechAffordable(u *usage, characters int) bool {
	after := *u
	after.Characters += characters
	return after.spent(googleBudget.key) <= u.limit(googleBudget)
}

// budgetReason is why provider key is not used this month: a phrase, as
// every unavailability reason is (the pad puts it after "Voice off: ").
func (s *Server) budgetReason(key string, u *usage) string {
	b, _ := budgetFor(key)
	return fmt.Sprintf("this month's %s %s budget is spent", dollars(u.limit(b)), b.name)
}

// speechBudgetReason is why hosted speech is off this month, or "".
func (s *Server) speechBudgetReason() string {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return "Cannot check the speech budget"
	}
	if u.spent(googleBudget.key) >= u.limit(googleBudget) {
		return sentence(s.budgetReason(googleBudget.key, &u))
	}
	return ""
}

// chargeContext counts characters of a start message sent to Soniox. It
// is charged after the fact and never refused: the message has gone with
// a key whose seconds were held within the budget (hold), and a start
// message is a few hundred characters, a fraction of a cent.
func (s *Server) chargeContext(characters int) {
	if characters <= 0 {
		return
	}
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice budget: a start message's %d characters not counted: %v", characters, err)
		return
	}
	u.MonthContext += characters
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice budget: a start message's %d characters not counted: %v", characters, err)
	}
}

// noteSpoken counts a reply Google is about to speak towards the runaway
// sign of replies spoken with no turn of the owner's in between. The
// caller holds meter and saves u. The sign follows the count, up and down:
// a refund of the reply that crossed the threshold takes it back (unreserve).
func (s *Server) noteSpoken(u *usage, now time.Time) {
	answerSpoken(u, s.voice.ownerTurn.Load())
	u.Unanswered++
	u.SpokeAt = append(u.SpokeAt, now.UnixMilli())
	if len(u.SpokeAt) > spokeKept {
		u.SpokeAt = u.SpokeAt[len(u.SpokeAt)-spokeKept:]
	}
	if u.Unanswered > runawayUnanswered {
		addSign(u, "unanswered", now, unansweredSaid(u.Unanswered, now))
		sign := u.Signs["unanswered"]
		sign.Count, sign.Latest = u.Unanswered, now
		u.Signs["unanswered"] = sign
	}
}

func unansweredSaid(n int, latest time.Time) string {
	return fmt.Sprintf("Jevons has spoken %d replies with no message from you in between, the latest at %s.", n, latest.Format("15:04"))
}

// spokeKept is how many of the latest replies' times usage.SpokeAt keeps:
// the sign only ever says the latest, so a refund of the latest finds the
// one before it.
const spokeKept = 16

// unnoteSpoken takes back the reply noteSpoken counted at at (milliseconds;
// zero when not known: the latest), whose speech was not made, and the sign
// it raised: the sign is a fact about the replies spoken, so what the
// refund un-speaks it un-says, and the sign's latest is the latest reply
// that stands. A reply counted at a time that is not kept is never taken for
// the latest: one counted before the owner's last turn is no longer in the
// count at all, and one older than the kept times is in the count but is not
// the latest, so neither moves the sign's latest. The caller holds meter
// and saves u.
func unnoteSpoken(u *usage, at int64) {
	gone := -1
	if at == 0 {
		gone = len(u.SpokeAt) - 1
	}
	for i, t := range u.SpokeAt {
		if at != 0 && t == at {
			gone = i
		}
	}
	if gone < 0 && at != 0 && at < u.AnsweredAt {
		// Counted before the owner's turn that began the count now standing:
		// not in it, so there is nothing of it to take back.
		return
	}
	was := u.Unanswered
	u.Unanswered = max(0, was-1)
	if gone >= 0 {
		u.SpokeAt = append(u.SpokeAt[:gone:gone], u.SpokeAt[gone+1:]...)
	}
	sign, ok := u.Signs["unanswered"]
	if !ok || sign.Count != was || was <= runawayUnanswered {
		return
	}
	switch {
	case was == runawayUnanswered+1:
		// The reply that crossed the threshold: the sign goes.
		delete(u.Signs, "unanswered")
	default:
		sign.Count = was - 1
		if n := len(u.SpokeAt); n > 0 {
			sign.Latest = time.UnixMilli(u.SpokeAt[n-1])
		}
		sign.Said = unansweredSaid(sign.Count, sign.Latest)
		u.Signs["unanswered"] = sign
	}
}

// ownerTurn is the owner sending a message: replies spoken after it are
// answers again (noteSpoken). It only notes the time: a send never waits
// on the usage book.
func (s *Server) ownerTurn() {
	s.voice.ownerTurn.Store(time.Now().UnixMilli())
	// The turn withdraws a standing unanswered-replies sign, which the next
	// projection does (reconcileSigns).
	s.budgetChanged()
}

// answerSpoken is the owner's message at turn (milliseconds) answering the
// replies spoken before it: the count starts again, and the sign that said
// they went unanswered is withdrawn, since it no longer holds. It answers
// whether anything changed. The caller holds meter and saves u.
func answerSpoken(u *usage, turn int64) bool {
	if turn <= u.AnsweredAt {
		return false
	}
	u.AnsweredAt, u.Unanswered, u.SpokeAt = turn, 0, nil
	delete(u.Signs, "unanswered")
	return true
}

// silentSignPrefix starts the kind of a device's silent-dictation sign.
const silentSignPrefix = "silent:"

// reconcileSigns withdraws the runaway signs whose condition no longer
// holds and answers what to log. A sign is a fact kept for the rest of the
// day, but only while what it says is still true (the owner, 2026-12-23: a
// "may be running away" warning from a false alarm at 07:38 was still up
// at 10:00):
//
//   - the unanswered-replies sign goes when the owner has sent a message
//     since the count it was raised on, or when the stored count is no
//     longer past the threshold (a sign kept from before a restart that the
//     owner's message answered);
//   - a device's silent-dictation sign is withdrawn by the pad's own
//     dictations (takeSilence) when its session is open; a sign for a
//     device with no open session that can be read is withdrawn once its
//     evidence is older than the look-back, since nothing it counted can
//     still be within it. readable is those devices.
//
// The audio sign follows the day's count (markBudget). The caller holds
// meter and saves u when it answers anything.
func reconcileSigns(u *usage, ownerTurn int64, readable map[string]bool, now time.Time) []string {
	var notes []string
	if _, ok := u.Signs["unanswered"]; ok {
		// The count the sign was raised on is gone once the owner has sent a
		// message (this process's, or one counted before a restart).
		answerSpoken(u, ownerTurn)
		if _, ok := u.Signs["unanswered"]; !ok || u.Unanswered <= runawayUnanswered {
			delete(u.Signs, "unanswered")
			notes = append(notes, "voice budget: the runaway sign of unanswered replies is withdrawn: the owner has sent a message since")
		}
	}
	for kind, sign := range u.Signs {
		device, ok := strings.CutPrefix(kind, silentSignPrefix)
		if !ok || readable[device] {
			continue
		}
		seen := sign.Latest
		if seen.IsZero() {
			seen = sign.At
		}
		if now.Sub(seen) > silenceLookBack {
			delete(u.Signs, kind)
			notes = append(notes, "voice budget: the runaway sign of silent dictations on device "+device+" is withdrawn: nothing since "+seen.Format("15:04"))
		}
	}
	return notes
}

// addSign records a runaway sign of kind, or updates what it says; it
// stays for the rest of the day.
func addSign(u *usage, kind string, now time.Time, said string) {
	if u.Signs == nil {
		u.Signs = map[string]runawaySign{}
	}
	if have, ok := u.Signs[kind]; ok {
		if have.Said != said {
			have.Said, have.Latest = said, now
		}
		u.Signs[kind] = have
		return
	}
	u.Signs[kind] = runawaySign{At: now, Said: said, Latest: now}
}

// markBudget brings, in u, the share of each limit the month has reached
// and the day's audio sign into line with what is spent now, up or down,
// and answers what to log. Both are derived from the settled count, never
// latched: a charge given back (a key's unused seconds, speech Google did
// not make) takes back the level it crossed and the notice that went with
// it, and a limit reached again later is reached again. The caller saves u.
func (s *Server) markBudget(u *usage, now time.Time) []string {
	var notes []string
	for _, b := range voiceBudget {
		level := budgetLevel(u.spent(b.key), u.limit(b))
		was := u.Crossed[b.key]
		if level > 0 && level != was {
			if u.Crossed == nil {
				u.Crossed = map[string]int{}
			}
			u.Crossed[b.key] = level
		} else if level == 0 {
			delete(u.Crossed, b.key)
		}
		if level >= 100 {
			if u.Reached[b.key] == 0 {
				if u.Reached == nil {
					u.Reached = map[string]int64{}
				}
				u.Reached[b.key] = now.UnixMilli()
			}
		} else {
			delete(u.Reached, b.key)
		}
		if level > was {
			notes = append(notes, fmt.Sprintf("voice budget: %s has cost %s this month, %d%% of its %s limit",
				b.name, dollars(u.spent(b.key)), level, dollars(u.limit(b))))
		} else if level < was {
			notes = append(notes, fmt.Sprintf("voice budget: %s is back to %s this month, under %d%% of its %s limit",
				b.name, dollars(u.spent(b.key)), was, dollars(u.limit(b))))
		}
	}
	heard := time.Duration(u.Samples/voice.SampleRate) * time.Second
	switch {
	case heard > runawayAudio && u.Signs["audio"].Said == "":
		addSign(u, "audio", now, fmt.Sprintf("Recognition has streamed %s of audio today, more than three hours. That counts every key handed out at its full length until its device reports what it used.",
			span(heard)))
		notes = append(notes, "voice budget: runaway sign: "+u.Signs["audio"].Said)
	case heard <= runawayAudio && u.Signs["audio"].Said != "":
		// The keys' unused seconds were given back: it is not three hours.
		delete(u.Signs, "audio")
		notes = append(notes, "voice budget: the runaway sign of three hours of audio is withdrawn: the day's audio is "+span(heard))
	}
	return notes
}

// budgetLevel is the notice level spent reaches of limit: 0, 50, 80 or 100.
func budgetLevel(spent, limit float64) int {
	switch {
	case limit <= 0 || spent >= limit:
		return 100
	case spent >= 0.8*limit:
		return 80
	case spent >= 0.5*limit:
		return 50
	}
	return 0
}

// recallMonth raises u's month counts to what owner.db last recorded of
// the month, so that a lost or reset usage file does not forget what was
// spent. The caller holds meter.
func (s *Server) recallMonth(u *usage) error {
	if s.ownerDB == nil || s.words == nil {
		return nil
	}
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	for r := range s.ownerDB.Rows("SELECT provider, units, context, raised_at FROM voice_month WHERE month = ?", u.Month) {
		if err := r.Err(); err != nil {
			return fmt.Errorf("voice budget: read the month from owner.db: %w", err)
		}
		units, ctx, raised := int(r.Int64(1)), int(r.Int64(2)), r.Int64(3)
		switch r.Text(0) {
		case sonioxBudget.key:
			u.MonthSamples, u.MonthContext = max(u.MonthSamples, units), max(u.MonthContext, ctx)
		case googleBudget.key:
			u.Characters = max(u.Characters, units)
		default:
			continue
		}
		if raised != 0 && u.Raised[r.Text(0)] == 0 {
			if u.Raised == nil {
				u.Raised = map[string]int64{}
			}
			u.Raised[r.Text(0)] = raised
		}
	}
	return nil
}

// recordMonth mirrors u's month counts in owner.db.
func (s *Server) recordMonth(u *usage, now time.Time) error {
	if s.ownerDB == nil || s.words == nil {
		return nil
	}
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	for _, b := range voiceBudget {
		units, ctx := u.Characters, 0
		if b.key == sonioxBudget.key {
			units, ctx = u.MonthSamples, u.MonthContext
		}
		if err := s.ownerDB.Exec(`INSERT INTO voice_month (month, provider, units, context, raised_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(month, provider) DO UPDATE SET units = excluded.units, context = excluded.context, raised_at = excluded.raised_at, updated_at = excluded.updated_at
			WHERE excluded.units != voice_month.units OR excluded.context != voice_month.context OR excluded.raised_at != voice_month.raised_at`,
			u.Month, b.key, units, ctx, u.Raised[b.key], now.UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

// raiseBudget doubles provider key's limit for month, the owner's one tap
// on a pad (device), once. A raise row counts only for the month it names,
// and only if the Mac first saw it after that month's limit was reached
// (by the Mac's clock, not the pad's): a row written before then never
// raises a limit by itself later. So every row is noted when first seen,
// whatever month it names, and the note outlives the month's end: a row for
// a month to come is a sighting in this one, not a fresh one when that
// month begins.
func (s *Server) raiseBudget(key, month, device string) error {
	return s.raiseBudgetAt(key, month, device, time.Now())
}

func (s *Server) raiseBudgetAt(key, month, device string, now time.Time) error {
	b, ok := budgetFor(key)
	if !ok {
		return nil
	}
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(now)
	if err != nil {
		return err
	}
	if !raiseMonthNoted(month, now) {
		return nil
	}
	seenKey := month + " " + key + " " + device
	seen := u.RaiseSeen[seenKey]
	if seen == 0 {
		seen = now.UnixMilli()
		if u.RaiseSeen == nil {
			u.RaiseSeen = map[string]int64{}
		}
		u.RaiseSeen[seenKey] = seen
		if err := s.saveUsage(u, now); err != nil {
			return err
		}
	}
	if month != u.Month || u.Raised[key] != 0 {
		return nil
	}
	if reached := u.Reached[key]; u.spent(key) < u.limit(b) || reached == 0 || seen < reached {
		if s.told.once("raise "+seenKey, now, time.Hour) {
			log.Printf("voice budget: device %s's raise of %s's limit not taken: %s was not at its limit when the raise was first seen (%s)",
				device, b.name, b.name, time.UnixMilli(seen).Format(time.DateTime))
		}
		return nil
	}
	if u.Raised == nil {
		u.Raised = map[string]int64{}
	}
	u.Raised[key] = now.UnixMilli()
	// The notices start again from the new limit.
	delete(u.Crossed, key)
	delete(u.Reached, key)
	log.Printf("voice budget: device %s raised %s's limit for %s to %s", device, b.name, month, dollars(u.limit(b)))
	return s.saveUsage(u, now)
}

// raiseMonthsAhead is how far ahead a raise row's month is noted: a row
// for a month further off is not one a pad writes.
const raiseMonthsAhead = 12

// raiseMonthNoted is whether a raise row naming month is one to note at
// now: this month or one up to raiseMonthsAhead to come.
func raiseMonthNoted(month string, now time.Time) bool {
	at, err := time.ParseInLocation("2006-01", month, now.Location())
	if err != nil {
		return false
	}
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	return !at.Before(first) && !at.After(first.AddDate(0, raiseMonthsAhead, 0))
}

// noteSonioxRefusal records whether Soniox refused a key or a stream on
// its side (a 4xx: its spend limit, an exhausted balance, a revoked key),
// or accepted one (err nil). A transient failure changes nothing. It never
// waits on the usage book: callers may hold other locks.
func (s *Server) noteSonioxRefusal(err error) {
	var declined *voice.DeclinedError
	refused := err != nil && errors.As(err, &declined) && voice.Declined(err) && !voice.Transient(err)
	if err != nil && !refused {
		return
	}
	s.voice.mu.Lock()
	changed := (s.voice.refused == nil) == refused || refused && s.voice.refused.Code != declined.Code
	if refused {
		s.voice.refused = declined
	} else {
		s.voice.refused = nil
	}
	s.voice.mu.Unlock()
	if changed {
		if refused {
			log.Printf("voice budget: Soniox refused dictation (%d)", declined.Code)
		} else {
			log.Print("voice budget: Soniox accepts dictation again")
		}
		s.budgetChanged()
	}
}

// budgetChanged has the budgets' notices and rows brought up to date soon,
// once however often it is called meanwhile.
func (s *Server) budgetChanged() {
	if !s.voice.pending.CompareAndSwap(false, true) {
		return
	}
	s.voice.mu.Lock()
	defer s.voice.mu.Unlock()
	if s.voice.closed {
		return
	}
	s.voice.running.Go(func() {
		s.voice.pending.Store(false)
		s.projectVoiceBudget()
	})
}

// closeVoiceBudget waits for projections under way and starts no more.
func (s *Server) closeVoiceBudget() {
	s.voice.mu.Lock()
	s.voice.closed = true
	s.voice.mu.Unlock()
	s.voice.running.Wait()
}

// watchVoiceBudget brings the budgets up to date at start and every few
// minutes, so a new day or month clears what was said of the last one.
func (s *Server) watchVoiceBudget(ctx context.Context) {
	tick := time.NewTicker(budgetRecheck)
	defer tick.Stop()
	for {
		s.projectVoiceBudget()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// projectVoiceBudget puts up the budgets' notices and writes their rows
// to every pad.
func (s *Server) projectVoiceBudget() {
	s.voice.projecting.Lock()
	defer s.voice.projecting.Unlock()
	now := time.Now()
	// Each pad's dictations first, so a silent-dictation sign that no longer
	// holds is gone before the notices are made, at start and every few
	// minutes as well as when a pad writes.
	readable := map[string]bool{}
	for l := range s.eachOpenSession() { // l.mu held, session open
		ok, err := l.takeSilence(now)
		device, _ := l.deviceName()
		if err != nil {
			log.Printf("voice budget: %v", err)
		} else if ok {
			readable[device] = true
		}
	}
	s.meter.Lock()
	u, err := s.usageAt(now)
	if err == nil {
		if notes := reconcileSigns(&u, s.voice.ownerTurn.Load(), readable, now); len(notes) > 0 {
			if err = s.saveUsage(u, now); err == nil {
				for _, n := range notes {
					log.Print(n)
				}
			}
		}
	}
	s.meter.Unlock()
	if err != nil {
		log.Printf("voice budget: %v", err)
		return
	}
	// What recognition and speech can do follows the same book.
	s.noteVoiceCaps()
	s.voice.mu.Lock()
	refused := s.voice.refused
	s.voice.mu.Unlock()
	rows := budgetRows(&u)
	items := budgetNotices(&u, rows, refused, now)
	s.voice.mu.Lock()
	if !equalRows(rows, s.voice.rows) {
		s.voice.rows = rows
		s.voice.version++
	}
	shown := encoded(items)
	changedNotices := shown != s.voice.shown
	s.voice.shown = shown
	s.voice.mu.Unlock()
	if s.topics != nil && changedNotices && (len(items) > 0 || s.hasVoiceNotices()) {
		if err := s.topics.replaceContext("notice:voice/", true, items); err != nil {
			log.Printf("voice budget notices: %v", err)
		} else {
			s.shareTopics()
		}
	}
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeVoiceBudget()
		if err == nil {
			err = l.writeCapability()
		}
		if err != nil {
			log.Printf("voice budget: %v", err)
		}
	}
}

// hasVoiceNotices is whether any voice notice is up, so that a service with
// none to put up or take down shares nothing.
func (s *Server) hasVoiceNotices() bool {
	s.topics.mu.Lock()
	defer s.topics.mu.Unlock()
	for id := range s.topics.state.Context {
		if strings.HasPrefix(id, "notice:voice/") {
			return true
		}
	}
	return false
}

func budgetRows(u *usage) []budgetRow {
	rows := make([]budgetRow, 0, len(voiceBudget))
	for _, b := range voiceBudget {
		spent, limit := u.spent(b.key), u.limit(b)
		rows = append(rows, budgetRow{Key: b.key, Name: b.name, Does: b.does, Month: u.Month,
			Spent: cents(spent), Limit: cents(limit), Base: cents(b.limit),
			Raised: u.Raised[b.key] != 0, Stopped: spent >= limit,
			spentExact: spent, limitExact: limit, crossed: budgetLevel(spent, limit), raisedAt: u.Raised[b.key]})
	}
	return rows
}

func equalRows(a, b []budgetRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Key != y.Key || x.Month != y.Month || x.Spent != y.Spent || x.Limit != y.Limit || x.Raised != y.Raised || x.Stopped != y.Stopped {
			return false
		}
	}
	return true
}

// budgetNotices are the notices the month's budgets, Soniox's refusal and
// today's runaway signs call for, by topic id.
func budgetNotices(u *usage, rows []budgetRow, refused *voice.DeclinedError, now time.Time) map[string]contextTopic {
	items := map[string]contextTopic{}
	at := now.UnixMilli()
	next := nextMonth(now).Format("2 January")
	for _, r := range rows {
		level := r.crossed
		if level < budgetLevelsShown {
			continue
		}
		key := r.Key + "-budget"
		b, _ := budgetFor(r.Key)
		cost := fmt.Sprintf("%s %s cost %s of this month's %s limit", capital(r.Does), b.have, dollars(r.spentExact), dollars(r.limitExact))
		if r.Key == googleBudget.key {
			cost += " (the first million characters each month are free)"
		}
		n := NoticeChange{Source: "voice", Key: key, Action: "voicebudget:" + r.Key}
		switch {
		case level >= 100 && r.Raised:
			n.Title = fmt.Sprintf("%s off: the raised limit is spent", r.Name)
			n.Body = fmt.Sprintf("%s. Jevons has stopped using %s until %s. %s", cost, r.Name, next, b.still)
			n.Severity = "critical"
		case level >= 100:
			n.Title = fmt.Sprintf("%s off: this month's limit is spent", r.Name)
			n.Body = fmt.Sprintf("%s, so Jevons has stopped using %s until %s. %s Raise this month's limit to %s to turn %s back on.",
				cost, r.Name, next, b.still, dollars(2*r.limitExact), r.Does)
			n.Severity = "critical"
		case level >= 80:
			n.Title = fmt.Sprintf("%s: 80%% of this month's limit used", r.Name)
			n.Body = fmt.Sprintf("%s. At %s, %s stops until %s unless you raise the limit.", cost, dollars(r.limitExact), r.Does, next)
			n.Severity = "warning"
		default:
			n.Title = fmt.Sprintf("%s: half this month's limit used", r.Name)
			n.Body = fmt.Sprintf("%s.", cost)
			n.Severity = "info"
		}
		items["notice:voice/"+key] = toolTopic(n, at)
	}
	if refused != nil {
		n := NoticeChange{Source: "voice", Key: "soniox-refused", Severity: "critical"}
		if refused.Code == 402 || refused.Code == 403 {
			n.Title = "Soniox monthly limit reached"
			n.Body = fmt.Sprintf("Soniox refused to start dictation (status %d), as it does once its own monthly spend limit or the prepaid balance is reached. Dictation is off until Soniox accepts again; typing still works. Check the Soniox console.", refused.Code)
		} else {
			n.Title = "Soniox refused dictation"
			n.Body = fmt.Sprintf("Soniox refused to start dictation (status %d). Dictation is off until Soniox accepts again; typing still works. Check the Soniox key and account.", refused.Code)
		}
		items["notice:voice/soniox-refused"] = toolTopic(n, at)
	}
	for _, kind := range []string{"audio", "unanswered"} {
		if sign, ok := u.Signs[kind]; ok {
			items["notice:voice/runaway-"+kind] = toolTopic(NoticeChange{Source: "voice", Key: "runaway-" + kind, Severity: "warning",
				Title: "Voice may be running away", Body: sign.Said}, sign.At.UnixMilli())
		}
	}
	for kind, sign := range u.Signs {
		if strings.HasPrefix(kind, "silent:") {
			items["notice:voice/runaway-"+kind] = toolTopic(NoticeChange{Source: "voice", Key: "runaway-" + kind, Severity: "warning",
				Title: "Voice may be running away", Body: sign.Said}, sign.At.UnixMilli())
		}
	}
	return items
}

// writeVoiceBudget writes the budgets to this pad's chat database when it
// holds an older version. The caller holds l.mu.
func (l *session) writeVoiceBudget() error {
	s := l.server()
	if s == nil || l.chat == nil || l.closed {
		return nil
	}
	s.voice.mu.Lock()
	rows, version := s.voice.rows, s.voice.version
	s.voice.mu.Unlock()
	if version == l.voiceBudgetWritten || !l.hasTable(l.chat, "voice_budget") {
		return nil
	}
	for _, r := range rows {
		if err := l.chat.db.Exec(`INSERT INTO voice_budget (provider, name, does, month, spent_cents, limit_cents, base_cents, raised, stopped) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(provider) DO UPDATE SET name = excluded.name, does = excluded.does, month = excluded.month, spent_cents = excluded.spent_cents,
				limit_cents = excluded.limit_cents, base_cents = excluded.base_cents, raised = excluded.raised, stopped = excluded.stopped
			WHERE excluded.month != voice_budget.month OR excluded.spent_cents != voice_budget.spent_cents OR excluded.limit_cents != voice_budget.limit_cents
				OR excluded.raised != voice_budget.raised OR excluded.stopped != voice_budget.stopped OR excluded.name != voice_budget.name OR excluded.does != voice_budget.does`,
			r.Key, r.Name, r.Does, r.Month, r.Spent, r.Limit, r.Base, r.Raised, r.Stopped); err != nil {
			return err
		}
	}
	l.voiceBudgetWritten = version
	return nil
}

// server is the service a session belongs to: its own, or the lab's.
func (l *session) server() *Server {
	if l.user != nil {
		return l.user.service
	}
	return l.live
}

// takeVoiceBudget reads what this pad says that bears on the voice
// budgets: the owner's raises, and its dictations, for a stretch with no
// words; and writes the budgets to it. The caller holds l.mu.
func (l *session) takeVoiceBudget(now time.Time) error {
	s := l.server()
	if s == nil || l.device == nil {
		return nil
	}
	device, _ := l.deviceName()
	if l.hasDeviceColumns("voice_budget_raise", "provider", "month", "at") {
		type raise struct{ key, month string }
		var raises []raise
		for r := range l.device.db.Rows("SELECT provider, month FROM voice_budget_raise WHERE month >= ?", now.Format("2006-01")) {
			if err := r.Err(); err != nil {
				return err
			}
			raises = append(raises, raise{r.Text(0), r.Text(1)})
		}
		for _, r := range raises {
			if err := s.raiseBudget(r.key, r.month, device); err != nil {
				return err
			}
		}
	}
	if _, err := l.takeSilence(now); err != nil {
		return err
	}
	if err := l.writeVoiceBudget(); err != nil {
		return err
	}
	return l.writeCapability()
}

// deviceName is this pad's id and the name its signs call it by.
func (l *session) deviceName() (device, name string) {
	device, name = "lab", "the lab"
	if l.user != nil {
		device, name = l.user.dev.ID, l.user.dev.Name
		if name == "" {
			name = "device " + device
		}
	}
	return device, name
}

// takeSilence brings this pad's silent-dictation sign into line with its
// dictations now: put up while the latest of them streamed ten minutes with
// no words, withdrawn as soon as they did not (the sign is a fact about the
// stretch, not a latch). It answers whether the pad's dictations could be
// read. The caller holds l.mu.
func (l *session) takeSilence(now time.Time) (bool, error) {
	s := l.server()
	if s == nil || l.device == nil || !l.hasDeviceColumns("dictation", "started_at", "ended_at", "first_words_ms") {
		return false, nil
	}
	device, name := l.deviceName()
	silent, first, count, err := l.silentStretch(now)
	if err != nil {
		return false, err
	}
	kind := silentSignPrefix + device
	if silent >= runawaySilence {
		said := fmt.Sprintf("Dictation on %s streamed %s with no words recognised: %d dictations since %s.",
			name, span(silent), count, first.Format("15:04"))
		s.noteSign(kind, now, said)
	} else {
		s.clearSign(kind, now)
	}
	return true, nil
}

// silentStretch is how long this pad's latest dictations streamed with no
// words recognised, back to the last one with words or silenceLookBack,
// with when the first of them started and how many there were.
func (l *session) silentStretch(now time.Time) (time.Duration, time.Time, int, error) {
	var total time.Duration
	var first time.Time
	count := 0
	newerStart := now.UnixMilli()
	since := now.Add(-silenceLookBack).UnixMilli()
	for r := range l.device.db.Rows("SELECT started_at, ended_at, first_words_ms FROM dictation ORDER BY pk DESC LIMIT 200") {
		if err := r.Err(); err != nil {
			return 0, first, 0, err
		}
		started := r.Int64(0)
		if !r.IsNull(2) || started < since {
			break
		}
		// A dictation with no end streamed only until the next one began (one
		// listen at a time; the pad closes the open one then), or until now
		// if it is the latest.
		ended := newerStart
		if !r.IsNull(1) {
			ended = min(r.Int64(1), newerStart)
		}
		newerStart = started
		total += time.Duration(max(0, ended-started)) * time.Millisecond
		first = time.UnixMilli(started)
		count++
	}
	return total, first, count, nil
}

// noteSign records a runaway sign seen by a pad.
func (s *Server) noteSign(kind string, now time.Time, said string) {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice budget: runaway sign not recorded: %v", err)
		return
	}
	if have, ok := u.Signs[kind]; ok && have.Said == said {
		return
	}
	if _, ok := u.Signs[kind]; !ok {
		log.Printf("voice budget: runaway sign: %s", said)
	}
	addSign(&u, kind, now, said)
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice budget: runaway sign not recorded: %v", err)
	}
}

// clearSign withdraws a runaway sign whose condition no longer holds.
func (s *Server) clearSign(kind string, now time.Time) {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice budget: runaway sign not withdrawn: %v", err)
		return
	}
	sign, ok := u.Signs[kind]
	if !ok {
		return
	}
	delete(u.Signs, kind)
	log.Printf("voice budget: runaway sign withdrawn, it no longer holds: %s", sign.Said)
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice budget: runaway sign not withdrawn: %v", err)
	}
}

// speechCappedWords is what a request for Google speech is told while
// Google's quota has turned it away, or "". It is the owner's sentence for
// the state, carried unchanged to the pad (voice.luau shows it, on every
// tap that is turned away), so it says what stops, when speech is asked
// for again by itself, and what still works.
func (s *Server) speechCappedWords(now time.Time) string {
	s.voice.mu.Lock()
	defer s.voice.mu.Unlock()
	if now.Before(s.voice.cappedUntil) {
		return "Google speech is paused: Google is limiting how often it is asked. It tries again by itself at " +
			s.voice.cappedUntil.Add(-time.Second).Round(time.Minute).Format("15:04") + ". Typing still works."
	}
	return ""
}

// capStreakReset is how long without a 429 forgets the ones before it.
const capStreakReset = 15 * time.Minute

// capBackoffMax is the longest a run of 429s holds speech closed.
const capBackoffMax = 10 * time.Minute

// noteSpeechFailure takes a Google synthesis that failed. A 429 (Google's
// quota, RESOURCE_EXHAUSTED) closes speech to Google, so nothing asks again
// before then: what is asked meanwhile is turned away with speechCappedWords,
// and the first request after is the one retry. The first closes it to the
// minute's end, as a per-minute quota rolls over; a 429 that comes again
// after that (the owner, 2026-12-23: voices tried in Settings "work for a
// bit, then they just stop playing at all", Google still refusing a minute
// and a half on) doubles the wait, to ten minutes, and Google's own request
// to wait (Retry-After, its retry hint) lengthens it. A clip made clears it
// (noteSpeechMade).
func (s *Server) noteSpeechFailure(err error, now time.Time) {
	var declined *voice.DeclinedError
	if !errors.As(err, &declined) || declined.Code != 429 {
		return
	}
	s.voice.mu.Lock()
	if now.Sub(s.voice.capAt) > capStreakReset {
		s.voice.capStreak = 0
	}
	s.voice.capStreak++
	s.voice.capAt = now
	until := now.Truncate(time.Minute).Add(time.Minute + time.Second)
	if n := s.voice.capStreak; n > 1 {
		until = now.Add(min(time.Duration(1)<<min(n-1, 6)*time.Minute, capBackoffMax)).Truncate(time.Minute).Add(time.Second)
	}
	if declined.RetryAfter > 0 {
		until = later(until, now.Add(declined.RetryAfter).Add(time.Second))
	}
	s.voice.cappedUntil = until
	streak := s.voice.capStreak
	s.voice.mu.Unlock()
	why := ""
	if declined.Why != "" {
		why = ": " + declined.Why
	}
	log.Printf("speech: Google's quota turned speech away (429%s, %d in a row); asked again after %s", why, streak, until.Format("15:04:05"))
}

// noteSpeechMade takes a Google synthesis that made a clip: the quota is
// open, and a run of 429s is over.
func (s *Server) noteSpeechMade() {
	s.voice.mu.Lock()
	s.voice.capStreak = 0
	s.voice.mu.Unlock()
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Speech charges. Every character Google is asked to speak is charged to
// the month before it is asked (chargeSpeech), so that requests made at
// once cannot together pass the limit; and every charge ends in settle,
// the one place a charge is kept or given back: kept when Google made the
// speech, given back when it did not, whatever the path. A direct grant's
// charge stays pending in the grant book (grantBook.pend) while the pad
// asks Google itself, and ends in what the pad says of its fetch
// (grantBook.reportSpeech: made, or failed with Google's status) whether or
// not the utterance went on to be heard; the pad falls back to the relay
// only when the fetch fails, so the relayed retry of that grant, if it
// comes first, takes the pending charge over (grantBook.claim) and settles
// it by its own outcome. A grant is named by the id the pad gave its fetch
// and both the report and the relay name it, never the voice and words:
// grants of the same words are separate charges, and a voice change or an
// edited paragraph loses none. A charge nobody settles within spokenFor is
// kept.
type speechCharge struct {
	s          *Server
	characters int
	reply      bool
	// at is when the reply was counted (milliseconds), for a refund to take
	// that reply back and not another.
	at      int64
	settled atomic.Bool
}

// errDirectFailed settles a charge whose pad fetch failed with no status.
var errDirectFailed = errors.New("speech: the pad's own fetch failed")

// errNotAsked settles a charge whose speech Google was never asked for.
var errNotAsked = errors.New("speech: Google was not asked")

// settle ends the charge: kept when err is nil, given back otherwise, and
// a Google failure noted (noteSpeechFailure). A second settle does nothing.
func (c *speechCharge) settle(err error) {
	if c == nil || !c.settled.CompareAndSwap(false, true) {
		return
	}
	if err == nil {
		c.s.noteSpeechMade()
		return
	}
	c.s.unreserveAt(c.characters, c.reply, c.at)
	c.s.noteSpeechFailure(err, time.Now())
}

// A speechAsk is a request for Google speech, as chargeSpeech takes it.
type speechAsk struct {
	Device, Voice, Words string
	// Reply is whether the words are a reply (not a voice's sample): what
	// the runaway sign of unanswered replies counts.
	Reply bool
	// Pace has the device's speech pace asked, once the budget allows the
	// request (a direct grant; the relay is the pad's fallback from one).
	Pace bool
	// Relay marks a relayed request, the pad's fallback from a direct grant,
	// which may take over the charge a grant left pending. A grant never
	// does.
	Relay bool
	// Claim is the id of the direct grant the relay retries: it takes over
	// the charge that grant left pending, by that id and not by the voice
	// and words, which may have changed since. Empty, the relay names no
	// grant (a host built before the name, or no direct try at all) and may
	// take over only the device's unnamed grant (grantBook.claimUnnamed). A
	// relay naming a grant never takes over the unnamed one.
	Claim string
}

// chargeSpeech charges a request for Google speech, or answers the status
// and the owner's sentence for why not. The caller asks Google and then
// settles the charge with the outcome.
func (s *Server) chargeSpeech(a *speechAsk) (*speechCharge, int, string) {
	// n is the characters (runes, not words) Google bills for.
	n := utf8.RuneCountInString(a.Words)
	var c *speechCharge
	switch {
	case !a.Relay:
	case a.Claim != "":
		c = s.grants.claim(a.Device, a.Claim)
		if c != nil && c.characters != n {
			// The words are not those the grant was charged for (the
			// paragraph was edited): the grant's charge is given back, the
			// speech charged as asked.
			c.settle(errNotAsked)
			c = nil
		}
	default:
		c = s.grants.claimUnnamed(a.Device, n)
	}
	if why := s.speechCappedWords(time.Now()); why != "" {
		c.settle(errNotAsked)
		return nil, 503, why
	}
	if c != nil {
		return c, 200, ""
	}
	at, why := s.reserveSpeechAt(n, a.Reply)
	if why != "" {
		return nil, 503, why
	}
	c = &speechCharge{s: s, characters: n, reply: a.Reply, at: at}
	if a.Pace && !s.grants.take(a.Device, "speech") {
		c.settle(errNotAsked)
		return nil, 429, "That reply was asked for too quickly. Try again."
	}
	return c, 200, ""
}

// reserveSpeech charges characters of Google speech to the month, or
// answers, in a sentence for the owner, why not.
func (s *Server) reserveSpeech(characters int, reply bool) string {
	_, why := s.reserveSpeechAt(characters, reply)
	return why
}

// reserveSpeechAt is reserveSpeech, answering also when the reply was
// counted (milliseconds) for a refund to find it.
func (s *Server) reserveSpeechAt(characters int, reply bool) (int64, string) {
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice usage cannot be read: %v", err)
		return 0, "Jevons cannot read its voice usage record."
	}
	if !s.speechAffordable(&u, characters) {
		return 0, sentence(s.budgetReason(googleBudget.key, &u)) + " Replies still appear in the chat."
	}
	u.Characters += characters
	if reply {
		s.noteSpoken(&u, now)
	}
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice usage not recorded: %v", err)
		return 0, "Jevons cannot record its voice usage."
	}
	return now.UnixMilli(), ""
}

// unreserve gives back characters charged for speech Google did not
// produce: a failed request is not billed. Only settle calls it.
func (s *Server) unreserve(characters int, reply bool) {
	s.unreserveAt(characters, reply, 0)
}

// unreserveAt is unreserve for a reply counted at at (milliseconds; zero
// when not known), so that the reply taken back is that one.
func (s *Server) unreserveAt(characters int, reply bool, at int64) {
	if characters <= 0 {
		return
	}
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice usage: %d characters not given back: %v", characters, err)
		return
	}
	u.Characters = max(0, u.Characters-characters)
	if reply {
		unnoteSpoken(&u, at)
	}
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice usage: %d characters not given back: %v", characters, err)
	}
}

// relaySpeech is Google speech the Mac asks for itself (a pad's relay, or
// the lab's): charged, asked for, and settled by what Google answered. grant
// is the direct grant it retries, if it names one, whose pending charge it
// takes over. A state the owner needs is answered as {reason}
// (speechReason); any other failure with one sentence, its cause logged.
func (s *Server) relaySpeech(ctx context.Context, device, voiceID, words, grant string, reply bool) (int, any, error) {
	// A voice's sample is always the same words in the same voice: kept
	// once made, it is played again without Google, so a voice the owner
	// has heard keeps sounding while Google's quota is spent, and trying
	// voices back and forth asks Google once for each.
	cache := ""
	if !reply && words == voice.SampleText {
		cache = s.sampleCache(voiceID, words)
		if clip, err := os.ReadFile(cache); err == nil && len(clip) > 0 {
			if grant != "" {
				// A pad built before samples came by the relay asked for a
				// grant first: Google is not asked after all, so what was
				// charged for it is given back.
				s.grants.claim(device, grant).settle(errNotAsked)
			}
			return 200, record{"data": base64.StdEncoding.EncodeToString(clip), "mime": voice.Google{}.Mime()}, nil
		}
	}
	charge, status, why := s.chargeSpeech(&speechAsk{Device: device, Voice: voiceID, Words: words, Reply: reply, Relay: true, Claim: grant})
	if charge == nil {
		log.Printf("speech: device %s refused: %s", device, why)
		return status, speechReason(status, why), nil
	}
	speaker := s.speaker
	if speaker == nil {
		speaker = voice.Google{}
	}
	var clip bytes.Buffer
	err := speaker.Synthesize(ctx, &voice.Request{Key: s.speechKey(), Voice: voiceID, Text: words}, &clip)
	charge.settle(err)
	if err != nil {
		log.Printf("speech: device %s relayed clip failed: %s", device, voice.ErrorKind(err))
		if why := s.speechCappedWords(time.Now()); why != "" {
			return 503, record{"reason": why}, nil
		}
		return 503, "Hosted speech is unavailable.", nil
	}
	if cache != "" {
		s.keepSample(cache, clip.Bytes())
	}
	return 200, record{"data": base64.StdEncoding.EncodeToString(clip.Bytes()), "mime": voice.Google{}.Mime()}, nil
}

// sampleCache is where the sample of voiceID speaking words is kept: a file
// named by what it holds, in a folder of the service's own.
func (s *Server) sampleCache(voiceID, words string) string {
	sum := sha256.Sum256([]byte(voiceID + "\x00" + words))
	return filepath.Join(s.registry.Root, "speech-samples", hex.EncodeToString(sum[:12])+".mp3")
}

// keepSample keeps a made sample, whole or not at all. A sample that cannot
// be kept is made again next time: logged, never the owner's concern.
func (s *Server) keepSample(path string, clip []byte) {
	if len(clip) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Printf("speech: sample not kept: %v", err)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sample-*")
	if err != nil {
		log.Printf("speech: sample not kept: %v", err)
		return
	}
	_, err = tmp.Write(clip)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		log.Printf("speech: sample not kept: %v", err)
	}
}

// speechReason is a refusal as the pad is answered: a 5xx with the owner's
// sentence for a state of the budget or of Google's quota is {reason},
// which the pad shows; a 4xx stays the plain words, which it does not.
func speechReason(status int, why string) any {
	if status >= 500 {
		return record{"reason": why}
	}
	return why
}

// monthReport is the month so far, for the log and the lab.
func (s *Server) monthReport() string {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return err.Error()
	}
	var parts []string
	for _, b := range voiceBudget {
		parts = append(parts, fmt.Sprintf("%s %s of %s", b.name, dollars(u.spent(b.key)), dollars(u.limit(b))))
	}
	return u.Month + ": " + strings.Join(parts, ", ")
}

func nextMonth(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, now.Location())
}

func cents(d float64) int64 { return int64(math.Round(d * 100)) }

// dollars is an amount as the owner reads it: US$30, US$12.34.
func dollars(d float64) string {
	if d == math.Trunc(d) {
		return fmt.Sprintf("US$%.0f", d)
	}
	return fmt.Sprintf("US$%.2f", d)
}

// span is a duration in hours and minutes: 3 h 05 min, 12 min.
func span(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// sentence is a phrase as a sentence of its own.
func sentence(phrase string) string { return capital(phrase) + "." }

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
