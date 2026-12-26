// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"slices"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A provider that hears the audio without finding words in it.
type wordless struct {
	*speechFixture
	now       func() time.Time
	writes    []time.Time
	bytes     int
	finishing chan struct{}
}

func (f *wordless) Open(context.Context, string, voice.Brief) (voice.Stream, error) { return f, nil }
func (f *wordless) WriteAudio(_ context.Context, p []byte) error {
	f.writes = append(f.writes, f.now())
	f.bytes += len(p)
	f.results <- voice.Result{Heard: f.heard()}
	return nil
}
func (f *wordless) heard() float64 {
	return float64(f.bytes) / (2 * voice.SampleRate)
}
func (f *wordless) EndAudio(context.Context) error {
	f.results <- voice.Result{Finished: true, Heard: f.heard()}
	return nil
}
func (f *wordless) Next(ctx context.Context) (voice.Result, error) {
	r, err := f.speechFixture.Next(ctx)
	if r.Finished {
		// The relay has put all preceding results in the listen's queue.
		close(f.finishing)
	}
	return r, err
}

// A hands-free listen that opened on a noise is told how much has been
// heard, so the device can close it and wait again; its first audio, already
// past, is passed on fast. Any other listen is paced and answered as before.
func TestAWaitedListenIsToldWhatWasHeardAndStartsFast(t *testing.T) {
	const frames = 20
	for _, tc := range []struct {
		name, start string
		spacing     time.Duration
		heard       string
	}{
		{"ordinary", `{"type":"start"}`, 90 * time.Millisecond, ""},
		{"waited", `{"type":"start","waited":true}`, 20 * time.Millisecond, "1,2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := recognitionServer(t)
			start := time.Unix(1, 0)
			now := start
			s.voicePace = voicePacing{
				now: func() time.Time { return now },
				wait: func(_ context.Context, delay time.Duration) error {
					now = now.Add(max(0, delay))
					return nil
				},
			}
			provider := &wordless{
				speechFixture: &speechFixture{results: make(chan voice.Result, frames+1)},
				now:           s.voicePace.now, finishing: make(chan struct{}),
			}
			s.recognizer = provider
			c, _, _ := pairedClient(t, s)
			mic, words := clientLink(t, micDDL, true), clientLink(t, wordsDDL, false)
			mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?)", tc.start)
			for i := range frames {
				mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", i+2,
					encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(make([]byte, 3200))}))
			}
			mic.write(t, `INSERT INTO mic(pk,value) VALUES(?, '{"type":"stop"}')`, frames+2)
			c.sync("mic", mic)
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()
			select {
			case <-provider.finishing:
			case <-ctx.Done():
				t.Fatal("the provider did not hear the full listen")
			}
			var want []time.Time
			for i := range frames {
				want = append(want, start.Add(time.Duration(i)*tc.spacing))
			}
			if !slices.Equal(provider.writes, want) {
				t.Errorf("frame times = %v, want %v", provider.writes, want)
			}
			c.sync("words", words)
			if got := words.scalar(t, `SELECT COALESCE(group_concat(seconds),'') FROM (
				SELECT json_extract(value,'$.seconds') AS seconds FROM words
				WHERE json_extract(value,'$.type')='heard' ORDER BY pk)`); got != tc.heard {
				t.Errorf("heard progress = %q, want %q", got, tc.heard)
			}
		})
	}
}

// A replay that began before a network outage can be followed by minutes of
// silence. The pad can resume its pause only once the relay has caught up.
func TestReplayProgressAfterTheFirstWord(t *testing.T) {
	for _, progress := range []bool{false, true} {
		ls, err := newListen("replay")
		if err != nil {
			t.Fatal(err)
		}
		defer ls.close()
		ls.progress, ls.waited = progress, true
		answers := make(chan voice.Result, 2)
		ls.results = answers
		answers <- voice.Result{Changed: true, Final: "Tuesday", Heard: 1}
		answers <- voice.Result{Heard: 32}
		if err := ls.drain(); err != nil {
			t.Fatal(err)
		}
		want := int64(1)
		if progress {
			want++
		}
		if int64(ls.seq) != want || ls.listened != 32 {
			t.Fatalf("progress %t: got %d records up to %.1f s", progress, ls.seq, ls.listened)
		}
		if _, ok := ls.wordsRecord("", nil)["heard_ms"]; ok != progress {
			t.Fatalf("progress %t: text progress present %t", progress, ok)
		}
	}
}
