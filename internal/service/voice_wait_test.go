// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A provider that listens and hears no words.
type wordless struct {
	*speechFixture
	bytes int
}

func (f *wordless) Open(context.Context, string, voice.Brief) (voice.Stream, error) { return f, nil }
func (f *wordless) WriteAudio(_ context.Context, p []byte) error {
	f.bytes += len(p)
	f.results <- voice.Result{Heard: float64(f.bytes) / (2 * voice.SampleRate)}
	return nil
}

// A hands-free listen that opened on a noise is told how much has been
// heard, so the device can close it and wait again; its first audio, already
// past, is passed on fast. Any other listen is paced and answered as before.
func TestAWaitedListenIsToldWhatWasHeardAndStartsFast(t *testing.T) {
	const frames = 20
	for start, waited := range map[string]bool{`{"type":"start"}`: false, `{"type":"start","waited":true}`: true} {
		s := recognitionServer(t)
		s.recognizer = &wordless{speechFixture: &speechFixture{results: make(chan voice.Result, 64)}}
		c, _, _ := pairedClient(t, s)
		mic, words := clientLink(t, micDDL, true), clientLink(t, wordsDDL, false)
		mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?)", start)
		for i := range frames {
			mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", i+2,
				encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(make([]byte, 3200))}))
		}
		began := time.Now() // before the audio is sent: nothing is told before it has been heard
		c.sync("mic", mic)
		// 2 s of sound within 1 s, when it is the past; told about once a
		// second. The waited listen is told twice, however long the machine
		// takes to get there, so look until it has been. The paced one is
		// told nothing in its first second and once in its second; what is
		// read is only of that first second if it was read before a second
		// had passed, by the real clock, since the audio went in.
		var told, inFirstSecond string
		want := map[bool]int{false: 0, true: 2}[waited]
		for time.Since(began) < patience {
			c.sync("words", words)
			told = words.scalar(t, "SELECT COALESCE(group_concat(value),'') FROM words")
			if time.Since(began) < time.Second {
				inFirstSecond = told
			}
			if waited && strings.Count(told, `"heard"`) >= want || !waited && time.Since(began) >= time.Second {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		got := told
		if !waited {
			got = inFirstSecond
		}
		if n := strings.Count(got, `"heard"`); n != want {
			t.Errorf("waited %t: told %d times: %s", waited, n, got)
		}
	}
}
