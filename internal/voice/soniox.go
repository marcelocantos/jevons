// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/coder/websocket"
)

// Soniox is Soniox's real-time speech-to-text over its WebSocket API
// (https://docs.soniox.com/stt/rt/real-time-transcription), read on
// 2026-12-12: model stt-rt-v6; the key in the Authorization header of the
// upgrade; one start message of JSON, then binary frames of raw audio, a
// {"type":"finalize"} message for a flush, and an empty text frame to end;
// responses are JSON with tokens, each final or provisional, and a
// "finished" response at the end. Its context object (general facts, a
// block of text, a list of terms) is the brief, at most 8,000 tokens.
type Soniox struct {
	// url replaces the service's address in tests. Nothing the daemon
	// reads can set it: the address of a service that is sent the key is
	// fixed here.
	url string
	// api replaces the address of Soniox's REST API in tests, as url does.
	api string
}

const (
	sonioxURL   = "wss://stt-rt.soniox.com/transcribe-websocket"
	sonioxModel = "stt-rt-v6"
	// SonioxModel is the model every dictation asks for, as a pad writes it
	// on the dictation's row (the recognition capability, "model").
	SonioxModel = sonioxModel
	// sonioxMaxResponse bounds one response read back from the provider.
	sonioxMaxResponse = 256 << 10
	// sonioxLanguage is the one language hinted: English, which the
	// owner speaks and the terms are in.
	sonioxLanguage = "en"
	// Soniox's own markers in a token stream: the end of an utterance
	// (endpoint detection, which is not used) and the end of a finalize.
	sonioxEnd = "<end>"
	sonioxFin = "<fin>"
)

func (Soniox) ID() string   { return "soniox" }
func (Soniox) Name() string { return "Soniox" }

// sonioxNoRedirects is the client the upgrade goes through: a service
// has no reason to redirect it, and a client that followed one would send
// the key to wherever it pointed.
var sonioxNoRedirects = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type sonioxContext struct {
	General []sonioxFact `json:"general,omitempty"`
	Text    string       `json:"text,omitempty"`
	Terms   []string     `json:"terms,omitempty"`
}

type sonioxFact struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// sonioxStart is the start message.
type sonioxStart struct {
	Model         string   `json:"model"`
	AudioFormat   string   `json:"audio_format"`
	SampleRate    int      `json:"sample_rate"`
	NumChannels   int      `json:"num_channels"`
	LanguageHints []string `json:"language_hints"`
	// LanguageHintsStrict holds recognition to the hinted language, which
	// Soniox recommends with one language and says helps strong accents
	// (docs.soniox.com/stt/concepts/language-restrictions, read
	// 2026-12-13). Soniox takes no regional code: "en" is all of English,
	// en-AU included; there is no accent setting.
	LanguageHintsStrict bool `json:"language_hints_strict,omitempty"`
	// EnableSpeakerDiarization labels each token with who said it ("1",
	// "2", ...). Soniox includes it in the real-time rate at no extra cost
	// (soniox.com/speech-to-text/features/diarization, read 2026-12-23).
	// The labels only tell voices apart; the bundle decides which is the
	// owner's from the pitch the device measured (owner.luau).
	EnableSpeakerDiarization bool           `json:"enable_speaker_diarization,omitempty"`
	Context                  *sonioxContext `json:"context,omitempty"`
}

// Outbound. sonioxContextOf is the brief as Soniox's context object. Whatever the
// caller sent, a line of the topic, a fact or a term that MaskSecrets
// would change is left out whole: a net under the caller's vetting
// (Boring), never a reason to send something half masked.
func sonioxContextOf(b Brief) *sonioxContext {
	unchanged := func(s string) bool {
		return MaskSecrets(s) == s // guard:no-net-on-the-way-out
	}
	// A secret can span lines (a key block), so a line is kept only when
	// the topic masked whole leaves it as it was too.
	var lines []string
	original, masked := strings.Split(b.Topic, "\n"), strings.Split(MaskSecrets(b.Topic), "\n")
	for i, line := range original {
		// unchanged(line) repeated masked[i] == line: both are MaskSecrets,
		// and the whole-topic compare is the one that sees a secret split
		// across lines.
		if len(masked) == len(original) && // not-guard: a mask that changes the line count is dropped wholesale below
			masked[i] == line && // guard:topic-line-masked
			line != "" { // not-guard: a blank line is not context
			lines = append(lines, line)
		}
	}
	b.Topic = strings.Join(lines, "\n")
	var facts []Fact
	for _, f := range b.Facts {
		if unchanged(f.Key) && // guard:fact-key-net
			unchanged(f.Value) { // guard:fact-value-net
			facts = append(facts, f)
		}
	}
	b.Facts = facts
	var terms []string
	seen := map[string]bool{}
	for _, t := range b.Terms {
		if unchanged(t) { // guard:glossary-term-net
			terms = append(terms, t)
			seen[strings.ToLower(t)] = true
		}
	}
	// Learned and reply words are single tokens. A phrase is prose, and
	// prose is not a term, even when MaskSecrets would leave it alone.
	addTerm := func(term string) {
		key := strings.ToLower(term)
		if seen[key] || // not-guard: a term already listed is not sent twice
			!unchanged(term) || // guard:term-unchanged
			strings.ContainsAny(term, " \t\n\r") { // guard:term-single-token
			return
		}
		terms = append(terms, term)
		seen[key] = true
	}
	for _, term := range b.LearnedTerms {
		addTerm(term)
	}
	for _, term := range b.ReplyTerms {
		addTerm(term)
	}
	// Fit a copy. The caller's brief keeps ReplyTerms and LearnedTerms so
	// a declined context can still fall back to the terms alone.
	fitted := b
	fitted.Terms = terms
	fitted.LearnedTerms = nil
	fitted.ReplyTerms = nil
	fitted = fitted.Fitted()
	c := &sonioxContext{Text: fitted.Topic, Terms: fitted.Terms}
	for _, f := range fitted.Facts {
		c.General = append(c.General, sonioxFact{Key: f.Key, Value: f.Value})
	}
	if len(c.General) == 0 && c.Text == "" && len(c.Terms) == 0 { // not-guard: an empty context is omitted and sends nothing
		return nil
	}
	return c
}

// sonioxStartFor is the start message for a stream of the pad's audio,
// whether the service relays it or the device sends it itself.
func sonioxStartFor(brief Brief) sonioxStart {
	prepared := brief.soniox
	if prepared == nil {
		prepared = sonioxContextOf(brief)
	}
	return sonioxStart{
		Model: sonioxModel, AudioFormat: "pcm_s16le", SampleRate: SampleRate, NumChannels: 1,
		LanguageHints: []string{sonioxLanguage}, LanguageHintsStrict: true, EnableSpeakerDiarization: true,
		Context: prepared,
	}
}

// PrepareSoniox caches the context of an immutable brief before opening
// a stream. Its fields must be treated as read-only after this call.
func (b Brief) PrepareSoniox() Brief {
	b.soniox = sonioxContextOf(b)
	return b
}

// SonioxStart is the start message for brief, as JSON: what a device sends
// first on a stream it opens itself with a grant (grant.go), made when its
// stream opens so the brief is the owner's context at that moment.
func SonioxStart(brief Brief) (string, error) {
	b, err := json.Marshal(sonioxStartFor(brief))
	return string(b), err
}

// SonioxAt is Soniox at a test's own addresses: stream for the WebSocket,
// api for the REST API. Only tests call it (TestOnlyTestsMoveSoniox); the
// daemon's Soniox is always the zero value, at Soniox's own addresses.
func SonioxAt(stream, api string) Soniox { return Soniox{url: stream, api: api} }

func (s Soniox) Open(ctx context.Context, key string, brief Brief) (Stream, error) {
	url := s.url
	if url == "" {
		url = sonioxURL
	}
	conn, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: sonioxNoRedirects,
		// The key goes in a header, not the URL, which logs and proxies keep.
		HTTPHeader: http.Header{"Authorization": {"Bearer " + key}},
	})
	if err != nil {
		if res != nil {
			return nil, refused("Soniox", res.StatusCode)
		}
		return nil, unreachable("Soniox")
	}
	conn.SetReadLimit(sonioxMaxResponse)
	start, err := json.Marshal(sonioxStartFor(brief))
	if err == nil {
		err = conn.Write(ctx, websocket.MessageText, start)
	}
	if err != nil {
		conn.CloseNow()
		return nil, unreachable("Soniox")
	}
	return &sonioxStream{conn: conn}, nil
}

type sonioxStream struct{ conn *websocket.Conn }

func (s *sonioxStream) WriteAudio(ctx context.Context, pcm []byte) error {
	if err := s.conn.Write(ctx, websocket.MessageBinary, pcm); err != nil {
		return unreachable("Soniox")
	}
	return nil
}

func (s *sonioxStream) Finalize(ctx context.Context) error {
	if err := s.conn.Write(ctx, websocket.MessageText, []byte(`{"type":"finalize"}`)); err != nil {
		return unreachable("Soniox")
	}
	return nil
}

// EndAudio sends the empty text frame that ends the stream. An empty
// binary frame would be an empty chunk of audio.
func (s *sonioxStream) EndAudio(ctx context.Context) error {
	if err := s.conn.Write(ctx, websocket.MessageText, nil); err != nil {
		return unreachable("Soniox")
	}
	return nil
}

func (s *sonioxStream) Close() { s.conn.CloseNow() }

// sonioxResponse is one response, error or not.
type sonioxResponse struct {
	Tokens []struct {
		Text    string `json:"text"`
		IsFinal bool   `json:"is_final"`
		// Confidence is Soniox's own for the token, 0 to 1; absent on
		// markers.
		Confidence *float64 `json:"confidence"`
		// StartMs and EndMs are where the token was said, from the start
		// of the stream's audio; Speaker is its diarization label.
		StartMs *float64 `json:"start_ms"`
		EndMs   *float64 `json:"end_ms"`
		Speaker string   `json:"speaker"`
	} `json:"tokens"`
	Finished bool `json:"finished"`
	// Heard is how much of the audio has been listened to so far.
	Heard float64 `json:"total_audio_proc_ms"`
	// FinalHeard is how much of it the final tokens cover.
	FinalHeard float64 `json:"final_audio_proc_ms"`
	ErrorCode  int     `json:"error_code"`
	ErrorType  string  `json:"error_type"`
}

func (s *sonioxStream) Next(ctx context.Context) (Result, error) {
	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			// A normal close after "finished" is the end; anything else
			// is the provider going away.
			if status := websocket.CloseStatus(err); status == websocket.StatusNormalClosure || errors.Is(err, io.EOF) {
				return Result{}, io.EOF
			}
			return Result{}, unreachable("Soniox")
		}
		if typ != websocket.MessageText {
			continue
		}
		var r sonioxResponse
		if err := json.Unmarshal(data, &r); err != nil {
			return Result{}, unusable("Soniox")
		}
		if r.ErrorCode != 0 {
			// The message and type are the service's words: kept out. The
			// code is its own status.
			return Result{}, refused("Soniox", r.ErrorCode)
		}
		var out Result
		var final, partial strings.Builder
		for _, t := range r.Tokens {
			switch t.Text {
			case sonioxFin:
				out.Finalized = true
				continue
			case sonioxEnd:
				continue
			}
			token := Token{Text: t.Text, Speaker: t.Speaker}
			if t.Confidence != nil {
				token.Confidence, token.Known = *t.Confidence, true
			}
			if t.StartMs != nil && t.EndMs != nil {
				token.From, token.To, token.Timed = *t.StartMs, *t.EndMs, true
			}
			if t.IsFinal {
				final.WriteString(t.Text)
				out.FinalTokens = append(out.FinalTokens, token)
			} else {
				partial.WriteString(t.Text)
				out.PartialTokens = append(out.PartialTokens, token)
			}
		}
		out.Changed = len(r.Tokens) > 0
		out.Final, out.Partial = final.String(), partial.String()
		out.Spoke = strings.TrimSpace(out.Final) != "" || strings.TrimSpace(out.Partial) != ""
		out.Finished = r.Finished
		out.Heard = r.Heard / 1000
		out.FinalHeard = r.FinalHeard / 1000
		return out, nil
	}
}
