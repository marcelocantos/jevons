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

	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// Soniox asks for near real time with brief jitter (docs.soniox.com/stt/rt/error-handling).
// Use 90 ms per 100 ms of PCM to catch up gradually. Never bank idle time.
const frameBytes = 2 * voice.SampleRate / 10
const replaySeconds = 15

// The start of a listen that waited for a voice is already past when it
// arrives: it goes at five times the speed it was spoken, this many frames
// of it, so the first words are not late (a brief burst, which Soniox takes
// and catches up). The devices do the same on the direct link.
const quickFrames = 30
const quickPace = 20 * time.Millisecond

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
	backend     *Server
	stream      voice.Stream
	cancel      context.CancelFunc
	results     chan voice.Result
	stopping    bool
	text        string
	tokens      []voice.Token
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
	waited       bool
	heardSeconds float64
	terms        []string
	replay       [][]byte
	replayBytes  int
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
	s.shutdown()
	s.done = true
	end := record{"type": "end", "reason": reason, "complete": reason == "stopped", "message": msg}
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
	if doubts := s.doubts(partialTokens); len(doubts) > 0 {
		r["doubts"] = doubts
	}
	return r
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
			Waited     bool
		}
		if r.Int64(0) != s.next || json.Unmarshal([]byte(r.Text(1)), &x) != nil || (x.Type == "start") != (s.next == 1) {
			return s.end("error", "Dictation interrupted. Try again.")
		}
		s.next++
		switch x.Type {
		case "start":
			s.fellBack, s.waited = x.Retried, x.Waited
			if s.backend != nil {
				if err := s.begin(); err != nil {
					// Why the service will not take a dictation now, in the
					// words the owner can act on, as a direct grant's refusal
					// gives them; else the provider was unreachable.
					var refused unavailable
					if errors.As(err, &refused) {
						return s.end("error", "Dictation is unavailable: "+string(refused)+".")
					}
					return s.end("error", "Soniox is unavailable. Check the voice settings.")
				}
			}
		case "audio":
			pcm, err := base64.StdEncoding.DecodeString(x.Data)
			if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > 32000 {
				return s.end("error", "Invalid audio. Try again.")
			}
			s.bytes += len(pcm)
			if s.bytes > 2*voice.SampleRate*maxDictationSeconds || s.stopping {
				return s.end("error", "Dictation is too long. Review the draft.")
			}
			if s.stream != nil {
				if s.bytes > 2*s.reserved {
					if !s.backend.reserve(voice.SampleRate, 0) {
						return s.end("error", "The daily dictation limit has been reached.")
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

func (s *listen) begin() error {
	if st := s.backend.recognitionStatus(); st["available"] != true {
		reason, _ := st["reason"].(string)
		if reason == "" {
			reason = "recognition is not available"
		}
		return unavailable(reason)
	}
	brief := s.backend.briefFor(s.session)
	s.terms = brief.Terms
	s.replayOK = !s.fellBack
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
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), (maxDictationSeconds+replaySeconds+30)*time.Second)
	// Bound even pathological tiny frames. A whole ordinary dictation fits,
	// with one extra slot for stop. Never sleep under the replica lock.
	s.audio = make(chan []byte, maxDictationSeconds*10+1)
	go writePaced(ctx, cancel, stream, s.audio, s.waited)
	s.stream = stream
	s.cancel = cancel
	results := make(chan voice.Result, 32)
	s.results = results

	go func() {
		defer close(results)
		defer cancel()
		for {
			result, err := stream.Next(ctx)
			if err != nil {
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
	var next time.Time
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
			if delay := time.Until(next); delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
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
			pace := 90 * time.Millisecond
			if quick > 0 {
				pace = quickPace
				quick -= n
			}
			next = time.Now().Add(pace * time.Duration(n) / frameBytes)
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
	s.fellBack, s.replayOK = !s.fellBack, false
	s.shutdown()
	if s.open(voice.Brief{Terms: s.terms}) != nil {
		return false
	}
	for _, pcm := range s.replay {
		if !s.enqueue(pcm) {
			return false
		}
	}
	s.text, s.tokens, s.replay = "", nil, nil
	return !s.stopping || s.enqueue(nil)
}

// The reader goroutine only handles provider IO. Polls apply its events
// while holding the session lock, in order, on the transient database.
func (s *listen) drain() error {
	for !s.done && s.results != nil {
		select {
		case r, ok := <-s.results:
			if !ok {
				if s.fallBack() {
					continue
				}
				return s.end("error", "The recording could not be transcribed. Check the draft and repeat missing words.")
			}

			if len(s.text)+len(r.Final)+len(r.Partial) > 64<<10 {
				return s.end("error", "Review this draft before continuing.")
			}
			s.text += r.Final
			s.tokens = append(s.tokens, r.FinalTokens...)
			if r.Changed {
				if err := s.emit(s.wordsRecord(r.Partial, r.PartialTokens)); err != nil {
					return err
				}
			}
			// Once a second is enough, and never once there are words.
			if s.waited && !r.Changed && s.text == "" && (r.Heard >= s.heardSeconds+1 || r.Heard < s.heardSeconds) {
				s.heardSeconds = r.Heard
				if err := s.emit(record{"type": "heard", "seconds": r.Heard}); err != nil {
					return err
				}
			}
			if r.Finished {
				if !s.stopping || (s.bytes > 0 && s.text == "") {
					if s.stopping {
						log.Print("voice: provider finished without words")
					} else {
						log.Print("voice: provider finished before stop")
					}
					if s.fallBack() {
						continue
					}
					return s.end("error", "The recording could not be transcribed. Check the draft and repeat missing words.")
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
