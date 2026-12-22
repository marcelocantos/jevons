// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// The direct voice link (owner, 2026-12-14): a paired device with chat
// streams the owner's voice to the recognition provider, and fetches
// spoken replies from the speech provider, itself. The keys stay in the
// service's keychain. A device's native host asks here, over the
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
//	{"kind":"speech","thread":T,"message":M}      the reply's first paragraph, as a Google request
//	{"kind":"speech","sample":true,"voice":V}     the voice sample, the same way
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
// host (the Overseer, 2026-12-14): a key handed to a device counts against
// it for its whole life, the window to open its stream and the longest
// stream and a margin (keyLife, 335 s), whatever the host reports, and a device holds at
// most maxLiveKeys at a time. Past that it is refused quietly and dictates
// through the relay, which the service meters itself. So a stolen token
// streams at most three uncharged dictations at once; sustained use is
// bounded by those three streams and by Soniox's own spend cap.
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
	"speech":      {burst: 4, every: 2 * time.Second},
	"context":     {burst: 8, every: 5 * time.Second},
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

// maxLiveKeys is the most recognition keys a device may hold within their
// life, whatever its host reports about them.
const maxLiveKeys = 3

// capReason is why a device past maxLiveKeys dictates through the relay:
// logged, and shown to nobody, since it is expected and not a failure.
const capReason = "this device has three direct dictations in the last five and a half minutes"

// wakeSeconds bounds a near-miss's stream: the host sends the three seconds
// it holds at once and gives up after eight.
const wakeSeconds = 10

// wakeKeyLife is keyLife for a near-miss's key.
const wakeKeyLife = voice.GrantOpenWindow + wakeSeconds*time.Second + keyLifeMargin

// maxLiveWakeKeys is maxLiveKeys for near-misses, counted apart from it.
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

// spokenFor is how long a speech grant's characters stand for the same
// words relayed in the same voice: the host falls back at once.
const spokenFor = 2 * time.Minute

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

// grantBook paces credentials and remembers the speech grants whose
// characters were counted. Recognition grants and their holds live in the
// usage file (heldGrant), so a restart keeps them.
type grantBook struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	spoken  map[string]time.Time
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

// spoke records that words were counted for a device's direct speech in
// voice, so the same words relayed straight after, when the direct fetch
// failed, are not counted again.
func (g *grantBook) spoke(device, voiceID, words string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.spoken == nil {
		g.spoken = map[string]time.Time{}
	}
	for k, at := range g.spoken {
		if time.Since(at) > spokenFor {
			delete(g.spoken, k)
		}
	}
	g.spoken[digest(device+"\x00"+voiceID+"\x00"+words)] = time.Now()
}

// counted is whether a relayed request's words were counted by a direct
// grant just made; it answers yes once.
func (g *grantBook) counted(device, voiceID, words string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := digest(device + "\x00" + voiceID + "\x00" + words)
	at, ok := g.spoken[k]
	delete(g.spoken, k)
	return ok && time.Since(at) <= spokenFor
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
// limit allow, charged at once, and answers its id and seconds, or the
// status and words for why not. The checks and the hold are made together,
// so keys asked for at once cannot hold more than the day has, nor more
// than maxLiveKeys live at once. A near-miss (wake) is held the same way,
// for wakeSeconds at most, against its own cap.
func (s *Server) hold(device, session string, wake bool) (id string, seconds, relayFor, status int, problem any) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", 0, 0, 503, "Cannot record the dictation allowance."
	}
	id = hex.EncodeToString(raw[:])
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice credential for device %s not recorded: %v", device, err)
		return "", 0, 0, 503, "Cannot record the dictation allowance."
	}
	live := u.live(device, wake)
	longest := maxDictationSeconds
	if wake {
		longest = wakeSeconds
		if live >= maxLiveWakeKeys {
			return "", 0, 0, 429, quiet(wakeCapReason)
		}
	} else if live >= maxLiveKeys {
		// Refused without a key request, so it costs nothing; logged once
		// per key life, so a loop cannot fill the log.
		if s.told.once("cap "+device, now, keyLife) {
			log.Printf("voice: device %s holds %d live direct keys; it dictates through the relay (%s)", device, live, capReason)
		}
		return "", 0, 0, 429, quiet(capReason)
	}
	seconds = min(longest, s.config.DailySeconds-u.Samples/voice.SampleRate)
	if seconds < 1 {
		return "", 0, 0, 503, "today's dictation allowance is used up"
	}
	u.Grants[id] = &heldGrant{Device: device, Session: session, Seconds: seconds, Minted: now, Held: now, Day: u.Day}
	u.Samples += seconds * voice.SampleRate
	u.Keys[id] = issuedKey{Device: device, At: now, Wake: wake}
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice credential for device %s not recorded: %v", device, err)
		return "", 0, 0, 503, "Cannot record the dictation allowance."
	}
	// Tell the host before its next tap. This is only a routing hint:
	// no device report can prove a single-use stream has closed.
	if !wake && live+1 == maxLiveKeys {
		soonest := now.Add(keyLife)
		for _, k := range u.Keys {
			if k.Device == device && !k.Wake && k.At.Add(k.life()).Before(soonest) {
				soonest = k.At.Add(k.life())
			}
		}
		relayFor = int((soonest.Sub(now) + time.Second - 1) / time.Second)
	}
	return id, seconds, relayFor, 200, ""
}

// An issuedKey is a recognition key handed to a device, counted against it
// for its life whatever its host reports.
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
	if !h.Held.IsZero() && h.Day == u.Day {
		u.Samples = max(0, u.Samples-h.Seconds*voice.SampleRate)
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
		if h.Day == u.Day {
			used := max(0, min(int(math.Ceil(r.Seconds)), h.Seconds))
			u.Samples = max(0, u.Samples-(h.Seconds-used)*voice.SampleRate)
		}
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
// answer with: 401 for no such device, 503 when the registry cannot be read.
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
	return dev, 0
}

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
	var words, chosen string
	s.mu.Lock()
	l := s.sessions[dev.ID]
	s.mu.Unlock()
	if req.Kind == "speech" {
		// A reply is spoken only from the conversation this device has
		// been served, in the voice it chose.
		if l == nil {
			sendProblem(w, 409, "This device has not loaded the conversation yet.")
			return
		}
		l.mu.Lock()
		words, chosen = l.speechRequest(&req, s.config.Thread)
		l.mu.Unlock()
	}
	status, result := s.grant(r.Context(), dev.ID, &req, words, chosen, l)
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
		log.Printf("voice credential for device %s (%q) refused: %d %q", device, kind, status, result)
		if why, ok := result.(quiet); ok {
			// The host relays without a notice; the reason travels as
			// metadata for its log.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(record{"problem": string(why), "quiet": true})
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
	s.mu.Lock()
	l := s.sessions[dev.ID]
	s.mu.Unlock()
	sendStart(w, s.briefFor(l))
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

// speechRequest is the words a speech credential is for and the voice to
// say them in. The caller holds l.mu.
func (l *session) speechRequest(req *credentialRequest, thread string) (words, chosen string) {
	chosen, _ = l.voice["voice"].(string)
	if req.Sample {
		return voice.SampleText, req.Voice
	}
	if chosen == "" {
		chosen = voice.Google{}.DefaultVoice()
	}
	return l.spokenWords(req.Thread, req.Message, thread), chosen
}

// spokenWords is what is said of an agent reply the device has been
// served, finished and whole; empty for anything else. voice.Speech, the
// only net on this path, says only the sentences of its first paragraph
// that are ordinary words through and through, and nothing of a paragraph
// that names a secret, so a private value is never sent to the speech
// provider, nor spoken aloud. Every way a
// reply is spoken takes its words from here: a direct grant, the relay and
// the lab, and the device's own voice, which asks for them by name
// (/v1/speech/words) and says nothing when it cannot have them, never the
// reply's own words (voice.luau, device()).
//
// A reply that voice.Speech refuses is said as voice.OnScreen, a fixed
// sentence, by the same ways and in its turn: whether a reply is owed aloud
// at all is the pad's to decide, and it asks for no other.
func (l *session) spokenWords(thread, message, want string) string {
	words, why := l.spokenWordsWhy(thread, message, want)
	if why != "" && l.user != nil {
		// Why a reply has no spoken form is the service's to say: the
		// pad only sees a 422 (2026-12-18, "its spoken form was not had").
		log.Printf("speech: device %s reply %s has no spoken form: %s", l.user.dev.ID, message, why)
	}
	return words
}

// spokenWordsWhy is spokenWords, and why the reply's own words are not said
// when they are not.
func (l *session) spokenWordsWhy(thread, message, want string) (string, string) {
	if thread != want {
		return "", "another conversation"
	}
	for _, m := range l.messages {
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
		words := voice.Speech(text)
		if words == "" {
			// Once for a reply: an amendment that is refused too is not
			// announced again. The same text may ask again, as it does when
			// the voice failed or the relay stands in.
			if was, told := l.onScreen[message]; told && was != text {
				return "", "amended, and already said to be on the screen"
			}
			if l.onScreen == nil {
				l.onScreen = map[string]string{}
			}
			l.onScreen[message] = text
			return voice.OnScreen, "nothing in its first paragraph may be said"
		}
		// An amended reply is said in its new words, with nothing before
		// them (the owner, 2026-12: no spoken "Amended:"); voice.luau owes
		// it again when the words heard changed.
		return words, ""
	}
	return "", fmt.Sprintf("not among the %d messages served", len(l.messages))
}

// grant is a credential for one session of kind, or why not in words. A
// recognition grant's start message carries what the recogniser is told for
// a dictation from l's device (recognition.go); the caller does not hold l.mu.
func (s *Server) grant(ctx context.Context, device string, req *credentialRequest, words, chosen string, l *session) (int, any) {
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
			return 503, reason
		}
		// No key leaves without its hold on record: the hold comes first,
		// and is given back if the pacing or the provider says no.
		id, seconds, relayFor, status, problem := s.hold(device, req.Session, req.Wake)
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
					g.RelayForSeconds = relayFor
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
			// The provider's errors name it and its status, never a key.
			// Soniox unreachable, rate-limiting or failing on its side is
			// not the owner's to fix: the relay carries the dictation,
			// quietly, and the reason is logged (sendGrant) and kept as
			// the host's metadata. A refusal someone must fix (a revoked
			// or unpaid key) keeps its words.
			if voice.Transient(err) {
				return 502, quiet(err.Error())
			}
			return 502, err.Error()
		}
		g.ID = id
		g.RelayForSeconds = relayFor
		sort := "fresh"
		if req.Wake {
			sort = "for a near-miss"
		}
		log.Printf("voice: key %s handed to device %s (%s, %d s)", id, device, sort, seconds)
		return 200, g
	case "speech":
		google := voice.Google{}
		if s.config.Speech == "" || s.config.MonthlyCharacters <= 0 {
			return 503, "Hosted speech is not configured"
		}
		if !google.VoiceValid(chosen) {
			return 400, "Choose a voice from the list."
		}
		if words == "" {
			return 422, "No spoken paragraph."
		}
		if !s.grants.take(device, "speech") {
			return 429, "That reply was asked for too quickly. Try again."
		}
		g, err := google.Grant(&voice.Request{Key: s.config.Speech, Voice: chosen, Text: words})
		if err != nil {
			log.Printf("speech: device %s direct grant failed: %s", device, voice.ErrorKind(err))
			return 500, "Hosted speech is unavailable."
		}
		if !s.reserve(0, utf8.RuneCountInString(words)) {
			log.Printf("speech: device %s refused: the allowance is used up", device)
			return 503, "The hosted speech allowance is used up."
		}
		s.grants.spoke(device, chosen, words)
		return 200, g
	}
	return 400, "Unknown kind of voice credential."
}

// secondsLeft is what remains of today's dictation allowance, in seconds:
// never below none.
func (s *Server) secondsLeft() int {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return 0
	}
	return max(0, s.config.DailySeconds-u.Samples/voice.SampleRate)
}

// liveKeys is how many dictation keys device holds within their life.
func (s *Server) liveKeys(device string) int {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return maxLiveKeys
	}
	return u.live(device, false)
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
