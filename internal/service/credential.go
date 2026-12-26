// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// The direct voice link (owner, 2026-12-14): a paired device with chat
// streams the owner's voice to the recognition provider itself. The
// service's keys stay in its keychain, and what a device is lent expires
// (voice.Grant.Lends). Spoken replies have no such link: Google offers no
// short-lived credential for the key the service holds, so the Mac asks
// Google itself (relaySpeech). A device's native host asks here, over the
// authenticated HTTPS channel and never through sqlpipe, for a credential
// for one session, holds it in memory only and asks again for the next.
// The pad's Luau never sees it. Dictation's state, its words and its
// outcome stay on sqlpipe; only the audio and the credential travel here.
//
// POST /v1/voice/credential, with the pad token:
//
//	{"kind":"recognition","session":ID}           a temporary Soniox key for one stream
//	{"kind":"recognition"}                        dictation is likely: the service keeps a key
//	                                              ready on the Mac for this device's next tap
//	                                              (warm.go) and answers 204; no key leaves
//	{"kind":"speech",...}                         404: no such credential is lent. A pad still
//	                                              running a bundle that asks for one is told
//	                                              "not offered" and relays (POST /v1/speech)
//
// The answer is a voice.Grant. A refusal is {"problem": words the owner can act on}.
// A recognition grant's body is the stream's start message, telling the
// recogniser the glossary and the selected topic (recognition.go).
//
// POST /v1/voice/context, with the pad token, is that start message made
// now, {"start": message}, for hosts that held a key made ahead of the tap
// before keys were kept warm on the Mac. It carries no credential, is
// served without waiting on a conversation read, and is paced.
//
// POST /v1/voice/dictation, with the pad token, is the host's account of a
// recognition grant it used: {"grant":ID,"session":S,"seconds":N,"ended":true}
// when its stream ends, for any reason, the app leaving the foreground
// included.
//
// Pacing is keyed by what the service authenticated (the device) and what
// it chose (the kind), never by a value in the request.
//
// A near-miss of the wake word is heard again with a grant of its own kind
// ("wake": true): a key for one stream of a few seconds (wakeSeconds), in a
// pool and at a pace of its own, so that talk in a room cannot use up the
// keys or the pacing a dictation needs. What it charges to the day's
// allowance is the seconds sent.
//
// What a stolen pad token can take does not rest on any report from its
// host (the Overseer, 2026-12-14): a key is single-use, can open its stream
// only within its open window, and that stream ends at the seconds it was
// granted (at most maxDictationSeconds; keyLife, 335 s, in all). Every key
// is paced per device (paces) and charged in full to the day's allowance
// and the month's Soniox budget the moment it is issued (hold), whatever
// its host later reports. There is no cap on how many keys a device holds
// at once (the owner, 2026-12-22: hands-free always takes the direct
// route; an earlier cap of three sent the fourth dictation in five and a
// half minutes through the relay). So what a stolen token can spend is
// bounded by the pace, the day's allowance and the month's budget
// (voicebudget.go), and beyond them by Soniox's own spend limit.
//
// The day's allowance is a hold the service makes itself, and a host's
// report can only give part of it back: a grant holds the most its key
// allows from the moment it is issued. So that a charge settles correctly
// whatever single message is lost, a host's report is idempotent, names the
// grant only by the id the service issued (nothing else in it can make it
// be ignored), is sent on every way a grant's use ends, the relay standing
// in included, and is retried until the service answers. A report that
// never arrives leaves the hold charged until its grant expires; while such
// a hold is all that stands between the owner and a dictation, the refusal
// says so. A dishonest report can make the allowance read low; it cannot
// open more streams.

// maxDictationSeconds is the longest one dictation may last, relayed or direct.
const maxDictationSeconds = 300

// A pace is how many credentials of one kind a device may have at once and
// how quickly it earns another: a dictation or a reply needs one, a loop
// asking for more is a fault.
type pace struct {
	burst float64
	every time.Duration
}

var paces = map[string]pace{
	"recognition": {burst: 6, every: 20 * time.Second},
	// speech is a reply the Mac has Google speak (relaySpeech).
	"speech":  {burst: 4, every: 2 * time.Second},
	"context": {burst: 8, every: 5 * time.Second},
	// likely is the note that dictation is likely: about one every 20 s.
	"likely": {burst: 4, every: 10 * time.Second},
	// wake is a near-miss sent to be heard again: a few tries in a row,
	// then thirty an hour, however much the room sounds like the name.
	"wake": {burst: 5, every: 2 * time.Minute},
}

// keyLife is how long a recognition key handed to a device can stream: the
// window to open its stream, then the longest stream, and a margin for a
// stream that ends a little late (the network, Soniox's own clock).
const keyLife = voice.GrantOpenWindow + maxDictationSeconds*time.Second + keyLifeMargin

const keyLifeMargin = 5 * time.Second

// wakeSeconds bounds a near-miss's stream: the host sends the three seconds
// it holds at once and gives up after eight.
const wakeSeconds = 10

// wakeKeyLife is keyLife for a near-miss's key.
const wakeKeyLife = voice.GrantOpenWindow + wakeSeconds*time.Second + keyLifeMargin

// maxLiveWakeKeys is the most near-miss keys a device may hold within their
// life. It bounds what talk in a room can open, and turns nothing away from
// the direct route: a near-miss past it is not heard again, and the wake
// word heard outright still starts a dictation with a key of its own.
const maxLiveWakeKeys = 3

// wakeCapReason is why a near-miss past maxLiveWakeKeys is not heard again.
const wakeCapReason = "this device has three near-misses being heard again"

// legacyReportGrace is how long past its open window a grant made ahead
// of a tap by an earlier service waits for its first report before it is
// waived (settle); the hosts retry reports at 15 s and 60 s.
const legacyReportGrace = 90 * time.Second

// reportGrace is how long after its key's longest stream a grant's ending
// report may still give back its unused seconds; past it the hold stands.
// A grant made ahead and never opened is forgotten after its open window
// and the same grace: its key can no longer be used.
const reportGrace = 10 * time.Minute

// A dictation session id is the pad's own name for the dictation, which its
// sqlpipe row will carry: short, printable, no spaces.
var sessionID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

type credentialRequest struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Thread  string `json:"thread"`
	Message string `json:"message"`
	Sample  bool   `json:"sample"`
	Voice   string `json:"voice"`
	// Wake asks for a few seconds of a near-miss to be heard again. The
	// start message then names nothing. A term for the wake word makes
	// Soniox write a near name as that word, and the host would take the
	// rewritten text as a wake. The owner's topic does not go with a
	// snippet of the room, and a key kept warm for a dictation is left
	// for the dictation.
	Wake bool `json:"wake,omitempty"`
}

// grantBook paces what a device asks the voice providers for. Recognition
// grants and their holds live in the usage file (heldGrant), so a restart
// keeps them.
type grantBook struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	// clock is the pacing clock; nil is time.Now. A test moves it by hand: a pacing window of a
	// few hundred milliseconds is shorter than a stall on a busy machine, and the gate got a grant
	// where it wanted a refusal (cv 7728, load 80).
	clock func() time.Time
}

type bucket struct {
	pace
	tokens float64
	at     time.Time
}

// full is the bucket's tokens at now, at most its burst.
func (b *bucket) full(now time.Time) float64 {
	return min(b.burst, b.tokens+float64(now.Sub(b.at))/float64(b.every))
}

// take spends one of the device's credentials of kind, or says it has none.
// kind is one the caller has already checked, so the map holds at most one
// entry a pace a paired device, and a bucket back to full is dropped: it is the
// same as a new one.
func (g *grantBook) take(device, kind string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.buckets == nil {
		g.buckets = map[string]*bucket{}
	}
	now := time.Now()
	if g.clock != nil {
		now = g.clock()
	}
	for k, b := range g.buckets {
		if b.full(now) >= b.burst {
			delete(g.buckets, k)
		}
	}
	k := device + "\x00" + kind
	b := g.buckets[k]
	if b == nil {
		p := paces[kind]
		b = &bucket{pace: p, tokens: p.burst, at: now}
		g.buckets[k] = b
	}
	b.tokens, b.at = b.full(now), now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// A heldGrant is a recognition grant the service issued, kept in the usage
// file until its charge is final.
type heldGrant struct {
	Device string
	// Session is the dictation it serves; empty for one an earlier service
	// made ahead of a tap and that is still unused.
	Session string `json:",omitempty"`
	// Seconds is the longest stream its key allows: the hold.
	Seconds int
	Minted  time.Time
	// Held is when the hold was charged, to Day; zero while made ahead and unused.
	Held time.Time `json:",omitzero"`
	Day  string    `json:",omitempty"`
}

// expired is whether the grant's charge is final: held past its stream and
// the grace for its report, or made ahead and not reported within its open
// window and grace, when it is waived (settle).
func (h *heldGrant) expired(now time.Time) bool {
	if h.Held.IsZero() {
		return now.After(h.Minted.Add(voice.GrantOpenWindow + legacyReportGrace))
	}
	return now.After(h.Held.Add(time.Duration(h.Seconds)*time.Second + reportGrace))
}

// hold records a recognition key the service is about to hand to device
// for a dictation, for the most seconds today's allowance and the dictation
// limit and the month's Soniox budget allow, charged at once, and answers
// its id and seconds, or the status and words for why not. The checks and
// the hold are made together, so keys asked for at once cannot hold more
// than the day or the month has. A near-miss (wake) is held the same way,
// for wakeSeconds at most, against a cap of its own (maxLiveWakeKeys).
func (s *Server) hold(device, session string, wake bool) (id string, seconds, status int, problem any) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", 0, 503, "Cannot record the dictation allowance."
	}
	id = hex.EncodeToString(raw[:])
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice credential for device %s not recorded: %v", device, err)
		return "", 0, 503, "Cannot record the dictation allowance."
	}
	longest := maxDictationSeconds
	if wake {
		longest = wakeSeconds
		if u.live(device, true) >= maxLiveWakeKeys {
			return "", 0, 429, quiet(wakeCapReason)
		}
	}
	seconds = min(longest, s.budgetSeconds(&u))
	if seconds < 1 {
		if s.recognitionBudgetHeld(&u, now) {
			return "", 0, 503, heldReason
		}
		return "", 0, 503, recognitionProblem{words: s.budgetReason(sonioxBudget.key, &u), failure: "unavailable"}
	}
	u.Grants[id] = &heldGrant{Device: device, Session: session, Seconds: seconds, Minted: now, Held: now, Day: u.Day}
	u.charge(seconds*voice.SampleRate, u.Day)
	if wake {
		// Only near-miss keys are counted per device (maxLiveWakeKeys).
		u.Keys[id] = issuedKey{Device: device, At: now, Wake: true}
	}
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice credential for device %s not recorded: %v", device, err)
		return "", 0, 503, "Cannot record the dictation allowance."
	}
	return id, seconds, 200, ""
}

// An issuedKey is a near-miss's recognition key handed to a device, counted
// against it for its life whatever its host reports (maxLiveWakeKeys).
// Earlier services recorded dictation keys here too; they age out.
type issuedKey struct {
	Device string
	At     time.Time
	// Wake marks a near-miss's key: a shorter life and a cap of its own.
	Wake bool `json:",omitempty"`
}

// life is how long the key counts against its device.
func (k issuedKey) life() time.Duration {
	if k.Wake {
		return wakeKeyLife
	}
	return keyLife
}

// live is how many keys of one sort device holds in u, which holds no
// key past its life (usageAt).
func (u *usage) live(device string, wake bool) int {
	n := 0
	for _, k := range u.Keys {
		if k.Device == device && k.Wake == wake {
			n++
		}
	}
	return n
}

// quiet is a refusal the host meets by dictating through the relay without
// telling the owner anything went wrong: the reason is logged, not shown.
type quiet string

// release gives back a grant whose key the provider never issued.
func (s *Server) release(id string) {
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		return
	}
	h := u.Grants[id]
	if h == nil {
		return
	}
	if !h.Held.IsZero() {
		u.charge(-h.Seconds*voice.SampleRate, h.Day)
	}
	delete(u.Grants, id)
	// No key left the Mac.
	delete(u.Keys, id)
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice credential %s not given back: %v", id, err)
	}
}

// dictationReport is a host's account of a recognition grant it used.
type dictationReport struct {
	Grant   string  `json:"grant"`
	Session string  `json:"session"`
	Seconds float64 `json:"seconds"`
	Ended   bool    `json:"ended"`
}

// reportDictation takes a host's report on its grant: the ending report
// gives back the seconds not used, if it comes in time and on the day the
// hold was charged. A report for a grant this device was not given, one
// already ended or final, or one with no hold, changes nothing.
func (s *Server) reportDictation(device string, r *dictationReport) error {
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		return err
	}
	h := u.Grants[r.Grant]
	if h == nil || h.Device != device || h.Held.IsZero() || h.expired(now) {
		// Unknown, another device's, final, or made ahead with no hold
		// by an earlier service (only ever waived, settle): a report
		// changes nothing.
		return nil
	}
	changed := false
	if r.Ended {
		used := max(0, min(int(math.Ceil(r.Seconds)), h.Seconds))
		u.charge(-(h.Seconds-used)*voice.SampleRate, h.Day)
		delete(u.Grants, r.Grant)
		changed = true
	}
	if !changed {
		// A repeated report of a stream already open: nothing to write.
		return nil
	}
	return s.saveUsage(u, now)
}

// granter makes a Soniox grant; tests replace it.
type granter interface {
	Grant(context.Context, string, *voice.GrantArgs) (voice.Grant, error)
}

// paired is the device a request's pad token names, or the status to
// answer with: 401 for no such device, 503 when the registry or the approvals
// cannot be read.
func (s *Server) paired(r *http.Request) (Device, int) {
	token := r.Header.Get(tokenHeader)
	var dev Device
	waiting := false
	if err := s.registry.access(false, func(ds *devices) error {
		dev = ds.Paired[digest(token)]
		for _, w := range ds.Expect {
			waiting = waiting || (dev.ID != "" && w.Device == dev.ID && time.Now().Before(w.Until))
		}
		return nil
	}); err != nil {
		return Device{}, 503
	}
	if dev.ID == "" {
		return Device{}, 401
	}
	if waiting {
		s.registry.closeWindows(dev.ID)
	}
	s.vouched.Store(dev.ID, true)
	if pairedGap != nil {
		pairedGap()
	}
	// Chat is the registry's word and an approval of this pairing
	// (stepup_pairing.go): every route that asks dev.Chat asks both.
	dev, err := s.gateChat(dev, digest(token), true)
	if err != nil {
		// Not that it has no chat: the device tries again.
		return Device{}, 503
	}
	return dev, 0
}

// pairedGap runs once a request is let in as a paired device, before anything
// else of it: a test changes the registry here, as a revoke or a fault would
// while the request is in flight.
var pairedGap func()

func (s *Server) credential(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	var req credentialRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	// A device revoked since the request was let in is lent nothing.
	revoked, err := s.deviceRevoked(dev.ID)
	if err != nil {
		log.Printf("credential request: %v", err)
		sendProblem(w, http.StatusServiceUnavailable, "The Mac could not check this device. Try again.")
		return
	}
	if revoked {
		sendProblem(w, http.StatusGone, "This device has been revoked.")
		return
	}
	status, result := s.grant(r.Context(), dev.ID, &req, s.sessionOf(dev.ID))
	sendGrant(w, dev.ID, req.Kind, status, result)
}

// sendGrant answers a credential request: the grant, 204 for a note that
// dictation is likely, or the refusal, quiet or in the owner's words.
func sendGrant(w http.ResponseWriter, device, kind string, status int, result any) {
	switch {
	case status == 200:
		sendJSON(w, result)
	case status == 204:
		w.WriteHeader(204)
	default:
		log.Printf("voice credential for device %s (%s) refused: %d %q", device, logText(kind), status, result)
		if why, ok := result.(quiet); ok {
			// The host relays without a notice; the reason travels as
			// metadata for its log.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(record{"problem": string(why), "quiet": true})
			return
		}
		if p, ok := result.(recognitionProblem); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(record{"problem": p.words, "failure": p.failure})
			return
		}
		sendProblem(w, status, result.(string))
	}
}

// dictationContext is a fresh start message for a stream the device opens
// with a grant it already holds, so a grant made ahead of the tap still
// tells the recogniser the owner's context as it is when the stream opens:
// {"start": message}. No credential is in it; the grant's key travels in the
// stream's header.
func (s *Server) dictationContext(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	if !s.grants.take(dev.ID, "context") {
		sendProblem(w, 429, "The dictation context was asked for too quickly.")
		return
	}
	sendStart(w, s.briefFor(s.sessionOf(dev.ID)))
}

func sendStart(w http.ResponseWriter, brief voice.Brief) {
	start, err := voice.SonioxStart(brief)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	sendJSON(w, record{"start": start})
}

// dictation takes a host's report on a recognition grant it used.
func (s *Server) dictation(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	var report dictationReport
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&report) != nil || !validReport(&report) {
		w.WriteHeader(400)
		return
	}
	if err := s.reportDictation(dev.ID, &report); err != nil {
		log.Printf("dictation report for device %s not recorded: %v", dev.ID, err)
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}

// validReport is a report that names a grant the way the service issues
// them; its session is not checked, since it decides nothing.
func validReport(r *dictationReport) bool {
	if _, err := hex.DecodeString(r.Grant); err != nil || len(r.Grant) != 32 {
		return false
	}
	return r.Seconds >= 0 && r.Seconds <= 24*60*60
}

func sendProblem(w http.ResponseWriter, status int, problem string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(record{"problem": problem})
}

// A spokenAsk names what a pad wants Google to say: a reply of a
// conversation, or the sample of a voice.
type spokenAsk struct {
	Thread, Message string
	Sample          bool
	Voice           string
}

// speechRequest is the words asked for and the voice to say them in. The
// caller holds l.mu.
func (l *session) speechRequest(req *spokenAsk, thread string) (words, chosen string) {
	if req.Sample {
		return voice.SampleText, req.Voice
	}
	words = l.spokenWords(req.Thread, req.Message, thread)
	if words == "" {
		return "", ""
	}
	return words, l.replyVoice(req.Thread, thread)
}

// spokenWords is what is said of an agent reply the device has been
// served, finished and whole; empty for anything else. It is the whole
// reply as voice.Speech reads it: nothing is held back (the owner,
// 2026-12-22). Every way a reply is spoken takes its words from here: the
// relay, the lab, and the device's own voice, which
// asks for them by name (a speech_wish row, answered in speech_outcome) and
// says nothing when it cannot
// have them (voice.luau, device()).
func (l *session) spokenWords(thread, message, want string) string {
	words, why := l.spokenWordsWhy(thread, message, want)
	if why != "" {
		l.logUnspoken(message, why)
	}
	return words
}

func (l *session) logUnspoken(message, why string) {
	if l.user != nil {
		log.Printf("speech: device %s reply %s has no spoken form: %s", l.user.dev.ID, logText(message), why)
	}
}

// spokenWordsWhy is spokenWords, and why the reply's own words are not said
// when they are not.
func (l *session) spokenWordsWhy(thread, message, want string) (string, string) {
	message, part := voice.SplitPart(message)
	if part < 0 {
		return "", "a malformed part"
	}
	rows := l.messages
	if thread != want {
		rows = nil
		if l.user == nil || l.chat == nil || !l.user.service.specialistThreadActive(thread) {
			return "", "another conversation"
		}
		for r := range l.chat.db.Rows(`SELECT m.item_id, m.live, m.truncated, m.text
			FROM message AS m
			WHERE m.thread_id = ? AND m.sender = 'agent' AND m.item_id = ?`, thread, message) {
			if r.Err() != nil {
				return "", "specialist reply unavailable"
			}
			rows = append(rows, record{"from": "agent", "id": r.Text(0), "live": r.Int64(1) != 0, "truncated": r.Int64(2) != 0, "text": r.Text(3)})
		}
	}
	for _, m := range rows {
		if m["from"] != "agent" || m["id"] != message {
			continue
		}
		switch {
		case m["live"] == true:
			return "", "still being written"
		case m["truncated"] == true:
			return "", "truncated by T3"
		}
		text, _ := m["text"].(string)
		if voice.Unshown(text) {
			// The pad hides it (chat.luau, shown.luau): what is not on
			// the screen is not said.
			return "", "a reply the pad does not show"
		}
		// An amended reply is said in its new words, with nothing before
		// them (the owner, 2026-12: no spoken "Amended:"); voice.luau owes
		// it again when the words heard changed.
		words := voice.Speech(text)
		if part == 0 {
			return words, ""
		}
		parts := voice.Parts(words)
		if part > len(parts) {
			return "", fmt.Sprintf("part %d of %d", part, len(parts))
		}
		return parts[part-1], ""
	}
	return "", fmt.Sprintf("not among the %d messages served", len(rows))
}

// grant is a credential for one session of kind, or why not in words. A
// recognition grant's start message carries what the recogniser is told for
// a dictation from l's device (recognition.go); the caller does not hold l.mu.
func (s *Server) grant(ctx context.Context, device string, req *credentialRequest, l *session) (int, any) {
	switch req.Kind {
	case "recognition":
		if req.Session == "" {
			// Dictation is likely: a key is kept ready on the Mac.
			if !s.grants.take(device, "likely") {
				return 429, "Dictation was said to be likely too often."
			}
			if st := s.recognitionStatus(); st["available"] == true {
				s.warm(ctx, device)
			}
			return 204, nil
		}
		if !sessionID.MatchString(req.Session) {
			return 400, "The dictation has no valid id."
		}
		if st := s.recognitionStatus(); st["available"] != true {
			reason, _ := st["reason"].(string)
			if failure, _ := st["failure"].(string); failure != "" {
				return 503, recognitionProblem{words: reason, failure: failure}
			}
			return 503, reason
		}
		// No key leaves without its hold on record: the hold comes first,
		// and is given back if the pacing or the provider says no.
		id, seconds, status, problem := s.hold(device, req.Session, req.Wake)
		if status != 200 {
			return status, problem
		}
		kind := "recognition"
		if req.Wake {
			kind = "wake"
		}
		if !s.grants.take(device, kind) {
			s.release(id)
			if req.Wake {
				return 429, quiet("near-misses were heard again too often")
			}
			return 429, "Dictation was asked for too quickly. Try again."
		}
		// A near-miss's start message names nothing (credentialRequest.Wake).
		var brief voice.Brief
		if !req.Wake {
			brief = s.briefFor(l)
			if g := s.takeWarm(device, seconds); g != nil {
				start, err := voice.SonioxStart(brief)
				if err == nil {
					// The start message is made now, at the tap.
					g.ID, g.Body, g.Warm = id, start, true
					s.chargeContext(len(start))
					if !s.lends(g) {
						s.release(id)
						return 500, unlendable
					}
					log.Printf("voice: key %s handed to device %s (warm, %d s)", id, device, seconds)
					return 200, *g
				}
			}
		}
		provider := s.granter
		if provider == nil {
			provider = voice.Soniox{}
		}
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		g, err := provider.Grant(ctx, s.config.Soniox, &voice.GrantArgs{MaxSeconds: seconds, Brief: brief})
		if err != nil {
			s.release(id)
			s.noteSonioxRefusal(err)
			// The provider's errors name it and its status, never a key.
			// Soniox unreachable, rate-limiting or failing on its side is
			// not the owner's to fix: the relay carries the dictation,
			// quietly, and the reason is logged (sendGrant) and kept as
			// the host's metadata. A refusal someone must fix (a revoked
			// or unpaid key) keeps its words.
			if voice.Transient(err) {
				return 502, quiet(err.Error())
			}
			// "unavailable" ends the host's dictation: only for what the
			// hosts themselves take as permanent (the key refused, unpaid
			// or forbidden). Anything else they still relay, with words.
			problem := recognitionProblem{words: err.Error()}
			var declined *voice.DeclinedError
			if errors.As(err, &declined) && (declined.Code == http.StatusUnauthorized ||
				declined.Code == http.StatusPaymentRequired || declined.Code == http.StatusForbidden) {
				problem.failure = "unavailable"
			}
			return 502, problem
		}
		g.ID = id
		if !s.lends(&g) {
			s.release(id)
			return 500, unlendable
		}
		s.noteSonioxRefusal(nil)
		s.chargeContext(len(g.Body))
		sort := "fresh"
		if req.Wake {
			sort = "for a near-miss"
		}
		log.Printf("voice: key %s handed to device %s (%s, %d s)", id, device, sort, seconds)
		return 200, g
	case "speech":
		// A bundle from before 2026-12-25 asks for one. The hosts take 404 as
		// "not offered" and the bundle relays the reply.
		return 404, "Spoken replies come through the Mac."
	}
	return 400, "Unknown kind of voice credential."
}

// unlendable is a grant the service made and must not send. The host shows
// it and relays the dictation.
const unlendable = "the Mac made a voice link without an end and kept it"

// lends is whether a grant may leave the Mac (voice.Grant.Lends), said in the
// log when it may not.
func (s *Server) lends(g *voice.Grant) bool {
	if g.Lends(time.Now(), s.config.Soniox, s.speechKey()) {
		return true
	}
	log.Printf("voice: a %s grant with no end, or with a key of the service's own, was not sent", logText(g.Provider))
	return false
}

// secondsLeft is what remains of the month's Soniox budget, in seconds:
// never below none.
func (s *Server) secondsLeft() int {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return 0
	}
	return s.budgetSeconds(&u)
}

// A meterLog is when each event about the usage book was last logged, so
// a line is written once per event, not once per read of the book.
type meterLog map[string]time.Time

// once is whether what, not logged within the last span, is to be logged
// now, and records that it is. Entries a day old are forgotten.
func (t *meterLog) once(what string, now time.Time, span time.Duration) bool {
	if *t == nil {
		*t = meterLog{}
	}
	for k, at := range *t {
		if now.Sub(at) >= 24*time.Hour {
			delete(*t, k)
		}
	}
	if at, ok := (*t)[what]; ok && now.Sub(at) < span {
		return false
	}
	(*t)[what] = now
	return true
}
