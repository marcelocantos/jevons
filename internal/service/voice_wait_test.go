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
		c.sync("mic", mic)
		began, got := time.Now(), ""
		for time.Since(began) < time.Second {
			c.sync("words", words)
			got = words.scalar(t, "SELECT COALESCE(group_concat(value),'') FROM words")
			time.Sleep(20 * time.Millisecond)
		}
		// 2 s of sound within 1 s, when it is the past; told about once a second.
		if told := strings.Count(got, `"heard"`); told != map[bool]int{false: 0, true: 2}[waited] {
			t.Errorf("waited %t: told %d times: %s", waited, told, got)
		}
	}
}
