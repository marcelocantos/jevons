// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A listen the owner stopped over silence ends as a stop, with nothing for
// the owner to repeat. One whose words were heard and then lost, or whose
// provider went away before it had listened to the audio, is a failure in
// the owner's words (2026-12-22: "Some words may be missing" under an
// empty draft, after the owner sent it).
func TestSilentStoppedListenIsNotAFailure(t *testing.T) {
	const seconds = 3
	for _, c := range []struct {
		name string
		// retried: the provider has been asked a second time for this
		// audio (the relay's own retry, or the device's, which says so in
		// its start). seconds is the audio's length, 3 when 0.
		retried bool
		// carried: the listen takes up where the turn's last one stopped.
		carried bool
		seconds float64
		results []voice.Result
		want    string
	}{
		{name: "silence", results: []voice.Result{{Heard: 1.5}, {Heard: seconds, Finished: true}}, want: `"reason":"stopped"`},
		{name: "words lost", results: []voice.Result{{Changed: true, Spoke: true, Partial: "Let's go", Heard: 1.5}, {Heard: seconds, Finished: true}}, want: "could not be transcribed"},
		{name: "provider gone early", results: []voice.Result{{Heard: 0.5, Finished: true}}, want: "could not be transcribed"},
		{name: "provider never said", results: []voice.Result{{Finished: true}}, want: "could not be transcribed"},
		// Soniox answered twice with no words (2026-12-23: 2.6 s and 1.5 s
		// clips were "could not be transcribed ... Say it again", and voice
		// went off). A short clip is silence, as it is without the retry.
		{name: "short clip, answered twice with no words", retried: true, seconds: 2.6, results: []voice.Result{{Heard: 2.6, Finished: true}}, want: `"reason":"stopped"`},
		{name: "clip just under the bound, answered twice", retried: true, seconds: silentRetrySeconds - 0.1, results: []voice.Result{{Heard: silentRetrySeconds - 0.1, Finished: true}}, want: `"reason":"stopped"`},
		// A long clip with no words twice could be a real provider
		// problem: still a failure the owner sees.
		{name: "long clip, answered twice with no words", retried: true, seconds: 8, results: []voice.Result{{Heard: 8, Finished: true}}, want: "could not be transcribed"},
		// The owner had finished as the pause ran out, so the listen opened for
		// the rest of it hears only silence, however long (2026-12-25).
		{name: "taken up over silence", retried: true, carried: true, seconds: 8, results: []voice.Result{{Heard: 8, Finished: true}}, want: `"reason":"stopped"`},
		{name: "taken up, provider gone early", retried: true, carried: true, seconds: 8, results: []voice.Result{{Heard: 3, Finished: true}}, want: "could not be transcribed"},
		{name: "short clip, retried, words lost", retried: true, seconds: 2.6, results: []voice.Result{{Changed: true, Spoke: true, Partial: "Let's", Heard: 1.5}, {Heard: 2.6, Finished: true}}, want: "could not be transcribed"},
		{name: "short clip, retried, provider gone early", retried: true, seconds: 2.6, results: []voice.Result{{Heard: 0.4, Finished: true}}, want: "could not be transcribed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := newListen(c.name)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			audio := c.seconds
			if audio == 0 {
				audio = seconds
			}
			s.stopping, s.fellBack, s.carried, s.bytes = true, c.retried, c.carried, int(2*voice.SampleRate*audio)
			s.results = make(chan voice.Result, len(c.results))
			for _, r := range c.results {
				s.results <- r
			}
			if err := s.drain(); err != nil {
				t.Fatal(err)
			}
			if !s.done {
				t.Fatal("the listen did not end")
			}
			var last string
			for r := range s.words.db.Rows("SELECT value FROM words ORDER BY pk DESC LIMIT 1") {
				if err := r.Err(); err != nil {
					t.Fatal(err)
				}
				last = r.Text(0)
			}
			if !strings.Contains(last, c.want) {
				t.Fatalf("ended with %s, want %s", last, c.want)
			}
		})
	}
}
