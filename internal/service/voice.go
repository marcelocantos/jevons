// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"

	"strings"
	"time"
	"unicode"

	"github.com/marcelocantos/jevons/internal/voice"
)

// Soniox asks for near real time with brief jitter (docs.soniox.com/stt/rt/error-handling).
// Use 90 ms per 100 ms of PCM to catch up gradually. Never bank idle time.
const frameBytes = 2 * voice.SampleRate / 10
const replaySeconds = 15

// The relay may recover 15 ms of jitter per ordinary frame (the spacing
// enforced by TestDelayedRelayBatch). A delayed write must not turn the
// following packets into a burst. Only the initial pre-roll goes faster.
const relayPace = 90 * time.Millisecond
const closestPace = 75 * time.Millisecond

// The start of a listen that waited for a voice is already past when it
// arrives: it goes at five times the speed it was spoken, this many frames
// of it, so the first words are not late (a brief burst, which Soniox takes
// and catches up). The devices do the same on the direct link.
const quickFrames = 30
const quickPace = 20 * time.Millisecond

// latePace is how late a frame may go and the next still keep its time: the
// time between frames is counted from when each was due, so a write that is
// slow does not put all the audio after it further behind the voice.
const latePace = 500 * time.Millisecond

// voicePacing uses wall time and timers by default. A test can supply both
// clock operations before starting the writer.
type voicePacing struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

func waitVoiceFrame(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Provider error strings can contain request data. Only emit fixed kinds
// and the numeric refusal code, even for a wrapped provider error.
func recognitionFailure(err error) string {
	var declined *voice.DeclinedError
	var unavailable *voice.UnavailableError
	switch {
	case errors.As(err, &declined):
		return fmt.Sprintf("declined code=%d", declined.Code)
	case errors.As(err, &unavailable):
		return "unavailable"
	case errors.Is(err, io.EOF):
		return "early EOF"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "unknown"
}

type listen struct {
	backend  *Server
	stream   voice.Stream
	cancel   context.CancelFunc
	results  chan voice.Result
	refused  chan *voice.DeclinedError
	stopping bool
	text     string
	tokens   []voice.Token
	// toldTokens is how many of tokens a text record has carried with
	// their times: each record carries only the final ones after these.
	toldTokens  int
	bytes       int
	reserved    int
	id          string
	mic, words  *link
	next, seq   int64
	done, heard bool
	last        time.Time
	expire      *time.Timer
	// session holds the cached dictation brief read when the stream opens.
	session *session
	// The writer belongs to one provider connection. nil marks end of audio.
	audio              chan []byte
	fellBack, replayOK bool
	// waited marks a hands-free listen that opened when a voice began: its
	// first audio is the past, so it goes faster, and until there are words
	// the device is told how much has been heard (heardSeconds), so that it
	// can close again after a noise.
	waited bool
	// Recovering hosts use provider progress, even after the first word, to
	// distinguish caught-up silence from a replay that still owes them speech.
	progress, recover bool
	// carried marks a listen that takes up where the turn's last one
	// stopped: silence in it is the owner having finished, however long.
	carried      bool
	heardSeconds float64
	// spoke is whether the provider heard any words in this listen, and
	// listened is how many seconds of its audio the provider has listened
	// to: a stopped listen with no words in audio the provider heard
	// through was silence, not a failure (silentEnd).
	spoke    bool
	listened float64
	// finalHeard is how many seconds of this listen's audio its final
	// words cover (the provider's own count; 0 when it gives none). Each
	// text record says it (final_ms): a device whose link to this service
	// drops (a restart) sends a new listen only the audio after it.
	finalHeard  float64
	terms       []string
	replay      [][]byte
	replayBytes int
}

func newListen(id string) (*listen, error) {
	m, err := openLink(":memory:", micDDL, false)
	if err != nil {
		return nil, err
	}
	w, err := openLink(":memory:", wordsDDL, true)
	if err != nil {
		m.close()
		return nil, err
	}
	return &listen{id: id, mic: m, words: w, next: 1}, nil
}
func (s *listen) close() {
	if s == nil {
		return
	}
	if s.expire != nil {
		s.expire.Stop()
	}
	s.shutdown()
	s.mic.close()
	s.words.close()
}
func (s *listen) emit(v record) error {
	s.seq++
	return s.words.db.Exec("INSERT INTO words(pk,value) VALUES(?,?)", s.seq, encoded(v))
}
func (s *listen) end(reason, msg string) error {
	return s.endWith(reason, msg, "")
}

func (s *listen) endWith(reason, msg, failure string) error {
	s.shutdown()
	s.done = true
	end := record{"type": "end", "reason": reason, "complete": reason == "stopped", "message": msg}
	if failure != "" {
		end["failure"] = failure
	}
	if doubts := s.doubts(nil); len(doubts) > 0 {
		end["doubts"] = doubts
	}
	return s.emit(end)
}

// doubts is the words heard so far that the provider was unsure of: the
// final ones and, while they are still provisional, the tail's.
func (s *listen) doubts(partial []voice.Token) []string {
	return voice.Doubts(append(append([]voice.Token(nil), s.tokens...), partial...))
}

// wordsRecord is the text record for what was heard so far.
func (s *listen) wordsRecord(partial string, partialTokens []voice.Token) record {
	r := record{"type": "text", "final": s.text, "partial": partial}
	if s.progress {
		r["heard_ms"] = int64(math.Round(s.listened * 1000))
	}
	if s.finalHeard > 0 {
		r["final_ms"] = int64(math.Round(s.finalHeard * 1000))
	}
	if doubts := s.doubts(partialTokens); len(doubts) > 0 {
		r["doubts"] = doubts
	}
	// Where each piece was said and by which voice, for the device's
	// check that the owner said it (owner.luau): the final pieces new since
	// the last record (after tokens_from of them), and the whole
	// provisional tail. A provider that gives no times sends none.
	told := min(s.toldTokens, len(s.tokens))
	final, tail := voice.TimedTokens(s.tokens[told:]), voice.TimedTokens(partialTokens)
	if s.recover {
		// These hosts track the final token cursor even over a batch of
		// untimed pieces. Older hosts may rely on nil for untimed spans.
		if final == nil {
			for _, token := range s.tokens[told:] {
				final = append(final, map[string]any{"t": token.Text})
			}
		}
		if tail == nil {
			for _, token := range partialTokens {
				tail = append(tail, map[string]any{"t": token.Text})
			}
		}
		if end, ok := finalWordEnd(s.tokens); ok {
			r["final_word_end_ms"] = end
		}
	}
	if final != nil || tail != nil {
		r["tokens_from"] = told
		if final != nil {
			r["tokens_final"] = final
		}
		if tail != nil {
			r["tokens_partial"] = tail
		}
	}
	s.toldTokens = len(s.tokens)
	return r
}

// A pause after the final words is a safe place to resume. A trailing
// untimed word makes that boundary unknown, while punctuation has no duration.
func finalWordEnd(tokens []voice.Token) (float64, bool) {
	for i := len(tokens) - 1; i >= 0; i-- {
		token := tokens[i]
		if token.Timed {
			return token.To, true
		}
		if strings.ContainsFunc(token.Text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			break
		}
	}
	return 0, false
}

func (s *listen) advance() error {
	if s.done {
		return nil
	}
	for r := range s.mic.db.Rows("SELECT pk,value FROM mic WHERE pk>=? ORDER BY pk", s.next) {
		if err := r.Err(); err != nil {
			return err
		}
		var x struct {
			Type, Data string
			Retried    bool
			Progress   bool
			Recover    bool
			Waited     bool
			Carried    bool
		}
		if r.Int64(0) != s.next || json.Unmarshal([]byte(r.Text(1)), &x) != nil || (x.Type == "start") != (s.next == 1) {
			return s.end("error", "Dictation interrupted. Try again.")
		}
		s.next++
		switch x.Type {
		case "start":
			s.fellBack, s.waited, s.carried = x.Retried, x.Waited, x.Carried
			s.progress, s.recover = x.Progress, x.Recover
			if s.backend != nil {
				if err := s.begin(); err != nil {
					// Why the service will not take a dictation now, in the
					// words the owner can act on, as a direct grant's refusal
					// gives them; else the provider was unreachable.
					var refused recognitionProblem
					if errors.As(err, &refused) {
						return s.endWith("error", "Dictation is unavailable: "+refused.words+".", refused.failure)
					}
					if voice.Declined(err) && !voice.Transient(err) {
						return s.endWith("error", "Soniox refused the dictation. Check the voice settings.", "unavailable")
					}
					return s.end("error", "Soniox is unavailable. Check the voice settings.")
				}
			}
		case "audio":
			pcm, err := base64.StdEncoding.DecodeString(x.Data)
			if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > 32000 {
				return s.endWith("error", "Invalid audio. Try again.", "invalid_audio")
			}
			s.bytes += len(pcm)
			if s.bytes > 2*voice.SampleRate*maxDictationSeconds || s.stopping {
				return s.endWith("error", "Dictation is too long. Review the draft.", "limit")
			}
			if s.stream != nil {
				if s.bytes > 2*s.reserved {
					if why := s.backend.reserveRecognition(voice.SampleRate); why.words != "" {
						return s.endWith("error", why.words, why.failure)
					}
					s.reserved += voice.SampleRate
				}
				s.keepForReplay(pcm)
				if !s.enqueue(pcm) {
					return s.end("error", "The voice connection fell behind. Please repeat the dictation.")
				}
				continue
			}
			if !s.heard {
				s.heard = true
				if err := s.emit(record{"type": "text", "partial": "Hello", "final": ""}); err != nil {
					return err
				}
			}
		case "stop":
			if s.stream != nil {
				s.stopping = true
				if !s.enqueue(nil) {
					return s.end("error", "The voice connection fell behind. Please repeat the dictation.")
				}
				continue
			}
			if s.heard {
				// The lab's own words, with the provider's doubt about the
				// second one, so a device shows the marking.
				s.text = "Hello Jevons."
				s.tokens = []voice.Token{{Text: "Hello", Confidence: 0.95, Known: true}, {Text: " Jevons.", Confidence: 0.4, Known: true}}
				if err := s.emit(s.wordsRecord("", nil)); err != nil {
					return err
				}
			}
			return s.end("stopped", "")
		case "cancel":
			return s.end("cancelled", "")
		default:
			return s.end("error", "Dictation interrupted. Try again.")
		}
	}
	return nil
}

// lostWords is the owner's words for a recording whose words did not come
// back. "could not be transcribed" is what pads match on (turn.luau).
const lostWords = "What you said last could not be transcribed, so it is not in the draft. Say it again."

// silentRetrySeconds is how long a clip can be and still end as silence when
// the provider answered it twice with no words (the relay's retry, or the
// device's before it: a direct listen with no words is retried through the
// relay). Both clips lost this way on 2026-12-23 were under 3 s (2.6 and
// 1.5), while 11 silent stops the day before ran 0.7 to 121 s without a
// retry. Past 5 s two empty answers could be a real provider fault, which
// stays a failure the owner sees.
const silentRetrySeconds = 5

func (s *listen) audioSeconds() float64 { return float64(s.bytes) / (2 * voice.SampleRate) }

// silentEnd is whether a listen the owner stopped held no speech: the
// provider heard no words in it, and listened to all but the last second of
// its audio. A provider that went away part way is a failure, not silence.
// Once the provider has been asked twice (fellBack), only a short clip is
// taken for silence: a long one answered twice with nothing could be a real
// provider fault, and stays a failure (silentRetrySeconds).
func (s *listen) silentEnd() bool {
	if !(s.stopping && !s.spoke && s.text == "" && s.listened > 0 && s.listened >= s.audioSeconds()-1) {
		return false
	}
	return !s.fellBack || s.carried || s.audioSeconds() < silentRetrySeconds
}

func (s *listen) shutdown() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.stream != nil {
		s.stream.Close()
		s.stream = nil
	}
}

// unavailable is the service's reason for refusing a dictation, in the
// owner's words (recognitionStatus).
type unavailable string

func (u unavailable) Error() string { return string(u) }

type recognitionProblem struct {
	words, failure string
}

func (p recognitionProblem) Error() string { return p.words }

func (s *listen) begin() error {
	if st := s.backend.recognitionStatus(); st["available"] != true {
		reason, _ := st["reason"].(string)
		if reason == "" {
			reason = "recognition is not available"
		}
		failure, _ := st["failure"].(string)
		return recognitionProblem{words: reason, failure: failure}
	}
	brief := s.backend.briefFor(s.session)
	s.terms = brief.Terms
	s.replayOK = !s.fellBack && !s.recover
	return s.open(brief)
}

// open starts a stream with the provider for brief, and a reader on it.
func (s *listen) open(brief voice.Brief) error {
	dial, stop := context.WithTimeout(context.Background(), 4*time.Second)
	defer stop()
	provider := s.backend.recognizer
	if provider == nil {
		provider = voice.Soniox{}
	}
	stream, err := provider.Open(dial, s.backend.config.Soniox, brief)
	s.backend.noteSonioxRefusal(err)
	if err != nil {
		return err
	}
	// What the stream was told costs as Soniox's input text.
	if start, err := voice.SonioxStart(brief); err == nil {
		s.backend.chargeContext(len(start))
	}
	ctx, cancel := context.WithTimeout(context.Background(), (maxDictationSeconds+replaySeconds+30)*time.Second)
	// Bound even pathological tiny frames. A whole ordinary dictation fits,
	// with one extra slot for stop. Never sleep under the replica lock.
	s.audio = make(chan []byte, maxDictationSeconds*10+1)
	go s.backend.voicePace.write(ctx, cancel, stream, s.audio, s.waited)
	s.stream = stream
	s.cancel = cancel
	results := make(chan voice.Result, 32)
	refused := make(chan *voice.DeclinedError, 1)
	s.results, s.refused = results, refused

	go func() {
		defer close(results)
		defer cancel()
		for {
			result, err := stream.Next(ctx)
			if err != nil {
				var denial *voice.DeclinedError
				if errors.As(err, &denial) && (denial.Code == 401 || denial.Code == 402 || denial.Code == 403) {
					s.backend.noteSonioxRefusal(err)
					refused <- denial
				}
				if !errors.Is(err, context.Canceled) {
					log.Printf("voice: provider read: %s", recognitionFailure(err))
				}
				return
			}
			select {
			case results <- result:
			case <-ctx.Done():
				return
			}
			if result.Finished {
				return
			}
		}
	}()
	return nil
}

func (s *listen) enqueue(pcm []byte) bool {
	select {
	case s.audio <- pcm:
		return true
	default:
		return false
	}
}

func writePaced(ctx context.Context, cancel context.CancelFunc, stream voice.Stream, audio <-chan []byte, waited bool) {
	voicePacing{}.write(ctx, cancel, stream, audio, waited)
}

func (p voicePacing) write(ctx context.Context, cancel context.CancelFunc, stream voice.Stream, audio <-chan []byte, waited bool) {
	if p.now == nil {
		p.now = time.Now
	}
	if p.wait == nil {
		p.wait = waitVoiceFrame
	}
	var next, earliest time.Time
	quick := 0
	if waited {
		quick = quickFrames * frameBytes
	}
	for {
		var pcm []byte
		select {
		case <-ctx.Done():
			return
		case pcm = <-audio:
		}
		if next.IsZero() {
			next = p.now()
		}
		if pcm == nil {
			call, stop := context.WithTimeout(ctx, 3*time.Second)
			err := stream.EndAudio(call)
			stop()
			if err != nil {
				log.Printf("voice: provider write: %s", recognitionFailure(err))
				cancel()
			}
			return
		}
		for len(pcm) > 0 {
			due := next
			if earliest.After(due) {
				due = earliest
			}
			if err := p.wait(ctx, due.Sub(p.now())); err != nil {
				return
			}
			if ctx.Err() != nil {
				return
			}
			n := min(len(pcm), frameBytes)
			call, stop := context.WithTimeout(ctx, 3*time.Second)
			err := stream.WriteAudio(call, pcm[:n])
			stop()
			if err != nil {
				log.Printf("voice: provider write: %s", recognitionFailure(err))
				cancel()
				return
			}
			pace := relayPace
			if quick > 0 {
				pace = quickPace
				quick -= n
			}
			now := p.now()
			earliest = now.Add(min(pace, closestPace) * time.Duration(n) / frameBytes)
			if late := now.Add(-latePace); next.Before(late) {
				next = late
			}
			next = next.Add(pace * time.Duration(n) / frameBytes)
			pcm = pcm[n:]
		}
	}
}

// Keep a complete short recording, even after provisional words arrive.
// Never retry a suffix or append a second transcription to the first.
func (s *listen) keepForReplay(pcm []byte) {
	if !s.replayOK {
		return
	}
	s.replayBytes += len(pcm)
	if s.replayBytes > 2*voice.SampleRate*replaySeconds {
		s.replayOK, s.replay = false, nil
		return
	}
	s.replay = append(s.replay, pcm)
}

func (s *listen) fallBack() bool {
	if s.fellBack || !s.replayOK {
		return false
	}
	s.fellBack, s.replayOK = !s.fellBack && !s.recover, false
	s.shutdown()
	if s.open(voice.Brief{Terms: s.terms}) != nil {
		return false
	}
	for _, pcm := range s.replay {
		if !s.enqueue(pcm) {
			return false
		}
	}
	s.text, s.tokens, s.replay, s.finalHeard, s.toldTokens = "", nil, nil, 0, 0
	return !s.stopping || s.enqueue(nil)
}

// The reader goroutine only handles provider IO. Polls apply its events
// while holding the session lock, in order, on the transient database.
func (s *listen) drain() error {
	for !s.done && s.results != nil {
		select {
		case r, ok := <-s.results:
			if !ok {
				select {
				case <-s.refused:
					return s.endWith("error", "Soniox refused the dictation. Check the voice settings.", "unavailable")
				default:
				}
				if s.fallBack() {
					continue
				}
				return s.end("error", lostWords)
			}

			if len(s.text)+len(r.Final)+len(r.Partial) > 64<<10 {
				return s.endWith("error", "Review this draft before continuing.", "limit")
			}
			s.text += r.Final
			s.tokens = append(s.tokens, r.FinalTokens...)
			s.spoke = s.spoke || r.Spoke || r.Final != "" || r.Partial != ""
			s.listened = max(s.listened, r.Heard)
			s.finalHeard = max(s.finalHeard, r.FinalHeard)
			if r.Changed {
				if err := s.emit(s.wordsRecord(r.Partial, r.PartialTokens)); err != nil {
					return err
				}
			}
			// Hands-free needs this only until words. A replay also needs the trailing silence.
			if (s.progress || (s.waited && s.text == "")) && !r.Changed && (r.Heard >= s.heardSeconds+1 || r.Heard < s.heardSeconds) {
				s.heardSeconds = r.Heard
				if err := s.emit(record{"type": "heard", "seconds": r.Heard}); err != nil {
					return err
				}
			}
			if r.Finished {
				if !s.stopping || (s.bytes > 0 && s.text == "") {
					if s.silentEnd() {
						// Nothing was said: the owner stopped, sent the draft
						// or the turn moved on over silence. Not a failure,
						// and nothing for the owner to repeat (2026-12-22:
						// "Some words may be missing" under an empty draft).
						log.Printf("voice: provider heard no words in %.1f s of audio (asked again: %v): a silent listen, stopped", s.audioSeconds(), s.fellBack)
						return s.end("stopped", "")
					}
					if s.stopping {
						log.Printf("voice: provider finished without words (words heard: %v, listened %.1f of %.1f s)", s.spoke, s.listened, s.audioSeconds())
					} else {
						log.Print("voice: provider finished before stop")
					}
					if s.fallBack() {
						continue
					}
					if s.recover && s.stopping {
						return s.endWith("error", lostWords, "unconfirmed")
					}
					return s.end("error", lostWords)
				}
				if err := s.emit(s.wordsRecord("", nil)); err != nil {
					return err
				}
				return s.end("stopped", "")
			}
		default:
			return nil
		}
	}
	return nil
}
