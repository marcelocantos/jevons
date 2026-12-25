// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A labHearing is the lab's stand-in for the recogniser (lab
// --record-voice): it keeps what each stream was sent, byte for byte and
// with the time it came, so a journey can say what left the device and
// when. No key, no provider and nothing off this Mac. For every stream it
// writes hearing-N.pcm and hearing-N.json (a line for each piece of audio:
// the milliseconds since 1970 and the bytes so far; then "finished", if the
// device ended the stream itself) in its directory.
//
// What it "hears" is a word for each half second louder than the level in
// the file "voice-level" (RMS of 16-bit samples), so that a journey's noise
// can bring no words and its speech some. Like Soniox it answers every
// piece of audio with how much it has listened to, words or not.
type labHearing struct {
	dir   string
	mu    sync.Mutex
	count int
}

type labStream struct {
	pcm, times *os.File
	level      float64
	bytes      int
	loud       int // 20 ms pieces above level so far
	rest       []byte
	words      int
	results    chan voice.Result
	once       sync.Once
	done       chan struct{}
}

const labLoudPerWord = 25

func (h *labHearing) stream(route string) (*labStream, error) {
	h.mu.Lock()
	h.count++
	name := filepath.Join(h.dir, fmt.Sprintf("hearing-%d-%s", h.count, route))
	h.mu.Unlock()
	level := 500.0
	if raw, err := os.ReadFile(filepath.Join(h.dir, "voice-level")); err == nil {
		if level, err = strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err != nil {
			return nil, err
		}
	}
	pcm, err := os.OpenFile(name+".pcm", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	times, err := os.OpenFile(name+".json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		pcm.Close()
		return nil, err
	}
	return &labStream{pcm: pcm, times: times, level: level, results: make(chan voice.Result, 4096), done: make(chan struct{})}, nil
}

// hear takes a piece of audio and answers what is made of it.
func (s *labStream) hear(pcm []byte) (voice.Result, error) {
	s.bytes += len(pcm)
	if _, err := s.pcm.Write(pcm); err != nil {
		return voice.Result{}, err
	}
	if _, err := fmt.Fprintf(s.times, "[%d,%d]\n", time.Now().UnixMilli(), s.bytes); err != nil {
		return voice.Result{}, err
	}
	const unit = voice.SampleRate / 50 * 2
	s.rest = append(s.rest, pcm...)
	for ; len(s.rest) >= unit; s.rest = s.rest[unit:] {
		sum := 0.0
		for i := 0; i < unit; i += 2 {
			x := float64(int16(binary.LittleEndian.Uint16(s.rest[i:])))
			sum += x * x
		}
		if math.Sqrt(sum/(unit/2)) > s.level {
			s.loud++
		}
	}
	r := voice.Result{Heard: float64(s.bytes) / (2 * voice.SampleRate)}
	for s.words < s.loud/labLoudPerWord {
		s.words++
		r.Final += fmt.Sprintf(" word%d", s.words)
		r.Changed, r.Spoke = true, true
	}
	if r.Changed {
		r.FinalTokens = []voice.Token{{Text: r.Final}}
		// Like Soniox, how much of the audio the final words cover: up to here.
		r.FinalHeard = r.Heard
	}
	return r, nil
}

// finish is the device's own end of the stream.
func (s *labStream) finish() voice.Result {
	if _, err := fmt.Fprintln(s.times, `"finished"`); err != nil {
		log.Printf("lab hearing: %v", err)
	}
	return voice.Result{Finished: true, Heard: float64(s.bytes) / (2 * voice.SampleRate)}
}

func (s *labStream) push(r voice.Result) error {
	select {
	case s.results <- r:
		return nil
	case <-s.done:
		return io.ErrClosedPipe
	}
}

// The relayed route: the service itself streams to it (voice.Stream).
func (h *labHearing) Open(context.Context, string, voice.Brief) (voice.Stream, error) {
	return h.stream("relayed")
}
func (s *labStream) WriteAudio(_ context.Context, pcm []byte) error {
	r, err := s.hear(pcm)
	if err != nil {
		return err
	}
	return s.push(r)
}
func (s *labStream) Finalize(context.Context) error { return nil }
func (s *labStream) EndAudio(context.Context) error { return s.push(s.finish()) }
func (s *labStream) Next(ctx context.Context) (voice.Result, error) {
	select {
	case r := <-s.results:
		return r, nil
	case <-s.done:
		return voice.Result{}, io.EOF
	case <-ctx.Done():
		return voice.Result{}, ctx.Err()
	}
}
func (s *labStream) Close() {
	s.once.Do(func() {
		close(s.done)
		s.pcm.Close()
		s.times.Close()
	})
}

// serve is the direct route: a device's own stream, in Soniox's messages.
func (h *labHearing) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := context.WithoutCancel(r.Context())
	if _, _, err := conn.Read(ctx); err != nil { // the start message
		return
	}
	s, err := h.stream("direct")
	if err != nil {
		log.Printf("lab hearing: %v", err)
		return
	}
	defer s.Close()
	say := func(r voice.Result) error {
		tokens := []record{}
		if r.Changed {
			tokens = append(tokens, record{"text": r.Final, "is_final": true, "confidence": 0.95})
		}
		b, err := json.Marshal(record{"tokens": tokens, "total_audio_proc_ms": r.Heard * 1000, "finished": r.Finished})
		if err != nil {
			return err
		}
		return conn.Write(ctx, websocket.MessageText, b)
	}
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var result voice.Result
		if kind == websocket.MessageText {
			if len(data) > 0 {
				continue
			}
			result = s.finish()
		} else if result, err = s.hear(data); err != nil {
			log.Printf("lab hearing: %v", err)
			return
		}
		if say(result) != nil || result.Finished {
			return
		}
	}
}

// RecordVoice makes the lab's recogniser a labHearing keeping its files in
// root, by the direct link and the relay, instead of the live providers.
// origin is the lab's own address as the device reaches it (RefuseVoice).
func (l *session) RecordVoice(root, origin string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := &labHearing{dir: root}
	l.hearing = h
	l.live = &Server{registry: Registry{Root: root}, config: Config{Thread: labThread, Soniox: "lab"},
		recognizer: h, granter: labGranter{url: origin + "/lab/provider/record"}}
	l.storeBrief()
}
