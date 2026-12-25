// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestLiveProtocolOnLoopback(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Minute)
	defer stop()
	pcm := make([]byte, 3200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing test identity")
			w.WriteHeader(401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		kind, b, err := c.Read(ctx)
		var start sonioxStart
		if err != nil || kind != websocket.MessageText || json.Unmarshal(b, &start) != nil || start.SampleRate != 16000 || start.NumChannels != 1 || start.AudioFormat != "pcm_s16le" {
			t.Error("wrong audio setup")
			return
		}
		kind, b, err = c.Read(ctx)
		if err != nil || kind != websocket.MessageBinary || !bytes.Equal(b, pcm) {
			t.Error("wrong audio payload")
			return
		}
		if err = c.Write(ctx, websocket.MessageText, []byte(`{"tokens":[{"text":"Hello","is_final":true},{"text":" test","is_final":false}]}`)); err != nil {
			t.Error(err)
			return
		}
		kind, b, err = c.Read(ctx)
		if err != nil || kind != websocket.MessageText || len(b) > 0 {
			t.Error("missing stream end")
			return
		}
		if err = c.Write(ctx, websocket.MessageText, []byte(`{"tokens":[{"text":" world.","is_final":true}],"finished":true}`)); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	stream, err := (Soniox{url: "ws" + strings.TrimPrefix(srv.URL, "http")}).Open(ctx, "synthetic", Brief{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err = stream.WriteAudio(ctx, pcm); err != nil {
		t.Fatal(err)
	}
	first, err := stream.Next(ctx)
	if err != nil || first.Final != "Hello" || first.Partial != " test" || first.Finished {
		t.Fatal("missing partial")
	}
	if err = stream.EndAudio(ctx); err != nil {
		t.Fatal(err)
	}
	final, err := stream.Next(ctx)
	if err != nil || first.Final+final.Final != "Hello world." || !final.Finished {
		t.Fatal("wrong transcript")
	}
}

func TestInlineClipOnLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input struct{ Text string } }
		if r.URL.Path != "/v1/text:synthesize" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Input.Text != "First paragraph." {
			t.Error("unexpected synthesis request")
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"audioContent":"YWJj"}`))
	}))
	defer srv.Close()
	var clip bytes.Buffer
	err := (Google{baseURL: srv.URL}).Synthesize(t.Context(), &Request{Key: "synthetic", Text: Speech("First paragraph.\n\nPrivate details.")}, &clip)
	if err != nil || clip.String() != "abc" {
		t.Fatal("missing clip")
	}
}

func TestDoubtsAreWholeWordsTheProviderWasUnsureOf(t *testing.T) {
	known := func(text string, c float64) Token { return Token{Text: text, Confidence: c, Known: true} }
	tokens := []Token{
		known("Send", 0.99), known(" the", 0.97),
		// One word in two pieces: the less sure piece decides.
		known(" Jev", 0.9), known("ons", 0.4),
		known(" a", 0.99), known("ccount", 0.98),
		// A word the provider gave no confidence for is never doubted.
		{Text: " unscored"},
		known(" it's", 0.5), known(".", 0.99),
	}
	got := Doubts(tokens)
	want := []string{"jevons", "it's"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("doubts = %q, want %q", got, want)
	}
	if Doubts(nil) != nil {
		t.Fatal("no words, no doubts")
	}
}

func TestSonioxReportsTokenConfidence(t *testing.T) {
	var r sonioxResponse
	if err := json.Unmarshal([]byte(`{"tokens":[{"text":"Hi","is_final":true,"confidence":0.31},{"text":"<fin>","is_final":true}]}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Tokens[0].Confidence == nil || *r.Tokens[0].Confidence != 0.31 || r.Tokens[1].Confidence != nil {
		t.Fatal("the confidence was not read")
	}
}

// The audio the final words cover is read from Soniox's own count, so a
// device that loses its link can send a new listen only what came after.
func TestSonioxSaysHowMuchAudioTheFinalWordsCover(t *testing.T) {
	var r sonioxResponse
	if err := json.Unmarshal([]byte(`{"tokens":[{"text":"Hi","is_final":true}],"final_audio_proc_ms":760,"total_audio_proc_ms":880}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.FinalHeard != 760 || r.Heard != 880 {
		t.Fatalf("final %v heard %v, want 760 and 880", r.FinalHeard, r.Heard)
	}
}
