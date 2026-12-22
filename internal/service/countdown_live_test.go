// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// Hands-free counts the pause before a turn sends itself with soft ticks that
// sound beside the open microphone (voice.luau, COUNT_HZ). A recogniser that
// wrote a tick down as a word would start the pause again at every tick and
// put the word in the owner's message. This measures that against Soniox
// itself: sentences rendered by macOS `say` into files (never played; no
// microphone), each followed by the pause with the ticks mixed into it as a
// microphone would hear them, from faint to its loudest and ringing on.
//
// For every sentence and loudness the words must be the ones heard with no
// ticks at all, and the text the device is shown must not change once the
// first tick has sounded any more often than it does with no ticks.
//
// Opt in with JEVONS_KEYCHAIN_TESTS=1 make countdown-measure (it uses the
// service's Soniox key). About a minute of real-time recognition.
func TestLiveCountdownTicksAreNotWords(t *testing.T) {
	if os.Getenv("JEVONS_LIVE_COUNTDOWN") != "1" {
		t.Skip("live recognition measurement: set JEVONS_LIVE_COUNTDOWN=1")
	}
	keychainTests(t)
	key, err := loadSecret(sonioxService, sonioxAccount)
	if err != nil {
		t.Fatal(err)
	}
	terms, _ := builtinRecognition.recognition()
	brief := voice.Brief{Terms: terms}
	sentences := []string{
		"Please check the weather in Melbourne tomorrow morning.",
		"Ask the Overseer how the release is going",
		"Yes",
	}
	conditions := []tickMix{
		{name: "no ticks"},
		{name: "faint", level: 0.02},
		{name: "as played", level: countVolume},
		{name: "loudest", level: 1},
		{name: "loudest, ringing", level: 1, ring: true},
		// The owner speaks again after the count, and it is counted again.
		{name: "two counts", level: 1, again: true},
		{name: "two counts, no ticks", again: true},
	}
	dir := t.TempDir()
	type run struct {
		words   string
		after   int
		changes []string
		err     error
	}
	runs := make([][]run, len(sentences))
	var workers sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, sentence := range sentences {
		runs[i] = make([]run, len(conditions))
		said := sayToPCM(t, dir, i, sentence)
		// (sayToPCM leaves two seconds of quiet: the pause is added here.)
		said = said[:len(said)-2*voice.SampleRate]
		for j, mix := range conditions {
			pcm, firstTick := mix.audio(said)
			slots <- struct{}{}
			workers.Go(func() {
				defer func() { <-slots }()
				r := &runs[i][j]
				r.words, r.after, r.changes, r.err = shownDuring(t.Context(), key, brief, pcm, firstTick)
			})
		}
	}
	workers.Wait()
	for i, sentence := range sentences {
		for j, mix := range conditions {
			r := runs[i][j]
			if r.err != nil {
				t.Fatalf("%q, %s: %v", sentence, mix.name, r.err)
			}
			t.Logf("%-22s %-28q heard %q; text changes after the first tick: %d %v", mix.name, sentence, r.words, r.after, r.changes)
		}
		for j, mix := range conditions {
			if mix.level == 0 {
				continue
			}
			quiet := runs[i][0]
			if mix.again {
				quiet = runs[i][len(conditions)-1]
			}
			r := runs[i][j]
			if e, _ := wordErrors(quiet.words, r.words); e != 0 || len(strings.Fields(quiet.words)) != len(strings.Fields(r.words)) {
				t.Errorf("%q with ticks %s: heard %q, and %q without them", sentence, mix.name, r.words, quiet.words)
			}
			if !mix.again && r.after > quiet.after {
				t.Errorf("%q with ticks %s: the text changed %d times after the first tick (%v), %d without ticks", sentence, mix.name, r.after, r.changes, quiet.after)
			}
		}
	}
}

// The tick as voice.luau asks for it and the Android host makes it
// (AudioSession.tone): a sine with a 5 ms fade at each end. Kept in step
// with COUNT_HZ, COUNT_MS and COUNT_VOLUME there, and COUNT_BEATS in
// turn.luau, by TestCountdownTicksMatchTheBundle.
var countHz = []float64{1319, 1480, 1661}

const (
	countMs     = 35
	countVolume = 0.16
	countBeats  = 4
	countPause  = 3.0
	// A room's hiss under everything, as the hands-free journeys use.
	roomHiss = 12
)

type tickMix struct {
	name string
	// level is how loud the microphone hears a tick, 1 being its loudest; 0
	// is no ticks.
	level float64
	// ring: the phone's case and the room ring on after each tick.
	ring bool
	// again: the sentence is said a second time after the first count.
	again bool
}

// audio is said, then the pause with its ticks, then (again) both once more;
// and how far in, in seconds, the first tick begins.
func (m tickMix) audio(said []byte) ([]byte, float64) {
	rate := float64(voice.SampleRate)
	spoken := len(said) / 2
	counted := int((countPause + 1.5) * rate)
	rounds := 1
	if m.again {
		rounds = 2
	}
	out := make([]float64, 0, rounds*(spoken+counted))
	first := 0.0
	for round := range rounds {
		for i := range spoken {
			out = append(out, float64(int16(uint16(said[2*i])|uint16(said[2*i+1])<<8)))
		}
		start := len(out)
		out = append(out, make([]float64, counted)...)
		if m.again && round == 0 {
			// The owner speaks again before the pause runs out: after the
			// last tick, before the stop.
			out = out[:start+int((countPause-0.3)*rate)]
		}
		for beat, hz := range countHz {
			at := start + int(float64(beat+1)*countPause/countBeats*rate)
			if beat == 0 && round == 0 {
				first = float64(at) / rate
			}
			if m.level == 0 || at >= len(out) {
				continue
			}
			n := int(rate * countMs / 1000)
			ramp := min(n/2, int(rate)/200)
			for i := 0; i < n && at+i < len(out); i++ {
				envelope := math.Min(1, float64(min(i, n-1-i))/float64(max(1, ramp)))
				out[at+i] += math.Sin(2*math.Pi*hz*float64(i)/rate) * math.MaxInt16 * m.level * envelope
			}
			if m.ring {
				for i := 0; i < int(0.2*rate) && at+n+i < len(out); i++ {
					out[at+n+i] += math.Sin(2*math.Pi*hz*float64(n+i)/rate) * math.MaxInt16 * m.level * 0.5 * math.Exp(-float64(i)/(0.04*rate))
				}
			}
		}
	}
	noise := rand.New(rand.NewSource(5))
	pcm := make([]byte, 2*len(out))
	for i, x := range out {
		v := int16(math.Max(math.MinInt16, math.Min(math.MaxInt16, math.Round(x+roomHiss*noise.NormFloat64()))))
		pcm[2*i], pcm[2*i+1] = byte(v), byte(uint16(v)>>8)
	}
	return pcm, first
}

// shownDuring streams pcm to Soniox at real time, as the device does, and
// follows the text the device would show (what is final, then the
// provisional tail). It answers the last of it, how many times it changed
// after the moment `from` seconds into the audio had been sent, and those
// changes.
func shownDuring(ctx context.Context, key string, brief voice.Brief, pcm []byte, from float64) (string, int, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	stream, err := voice.Soniox{}.Open(ctx, key, brief)
	if err != nil {
		return "", 0, nil, err
	}
	defer stream.Close()
	const frame = 3200 // 100 ms
	var mu sync.Mutex
	var final, shown string
	var changes []string
	var sent float64
	read := make(chan error, 1)
	go func() {
		for {
			r, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				read <- nil
				return
			}
			if err != nil {
				read <- err
				return
			}
			mu.Lock()
			final += r.Final
			// (The service tells the device the words when a result carried
			// tokens: voice.go.)
			if r.Changed {
				if text := strings.TrimSpace(final + r.Partial); text != shown {
					shown = text
					if sent >= from {
						changes = append(changes, fmt.Sprintf("%.2fs: %q", sent-from, text))
					}
				}
			}
			mu.Unlock()
			if r.Finished {
				read <- nil
				return
			}
		}
	}()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for off := 0; off < len(pcm); off += frame {
		if err := stream.WriteAudio(ctx, pcm[off:min(off+frame, len(pcm))]); err != nil {
			return "", 0, nil, err
		}
		mu.Lock()
		sent = float64(off+frame) / float64(2*voice.SampleRate)
		mu.Unlock()
		<-tick.C
	}
	if err := stream.EndAudio(ctx); err != nil {
		return "", 0, nil, err
	}
	if err := <-read; err != nil {
		return "", 0, nil, err
	}
	return strings.TrimSpace(final), len(changes), changes, nil
}

// The measurement above is of the tick the bundle plays: its numbers are the
// bundle's.
func TestCountdownTicksMatchTheBundle(t *testing.T) {
	read := func(name string) string {
		src, err := os.ReadFile("../padmod/bundle/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	voiceSource, turnSource := read("voice.luau"), read("turn.luau")
	// COUNT_HZ is by beats still to go: the last tick first.
	wanted := []string{
		fmt.Sprintf("local COUNT_HZ = { %.0f, %.0f, %.0f }\n", countHz[2], countHz[1], countHz[0]),
		fmt.Sprintf("local COUNT_MS = %d\n", countMs),
		fmt.Sprintf("local COUNT_VOLUME = %v\n", countVolume),
	}
	for _, line := range wanted {
		if !strings.Contains(voiceSource, line) {
			t.Errorf("voice.luau no longer says %q: measure the new tick (JEVONS_LIVE_COUNTDOWN=1) and bring this test in step", strings.TrimSpace(line))
		}
	}
	for _, line := range []string{fmt.Sprintf("local COUNT_BEATS = %d\n", countBeats), fmt.Sprintf("local AUTO_SEND_QUIET = %.0f\n", countPause)} {
		if !strings.Contains(turnSource, line) {
			t.Errorf("turn.luau no longer says %q: measure the new count (JEVONS_LIVE_COUNTDOWN=1) and bring this test in step", strings.TrimSpace(line))
		}
	}
}
