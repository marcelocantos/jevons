// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Google is Google Cloud Text-to-Speech with its Chirp 3 HD voices, over
// the synchronous REST method text:synthesize. Chirp 3 HD also has a
// streaming method, but it is gRPC only (no REST endpoint is
// documented), so a clip arrives whole: the first paragraph of a reply
// is at most 500 characters.
type Google struct {
	// baseURL replaces the service's address in tests. Nothing the
	// daemon reads can set it: the address of a service that is sent
	// the key is fixed here.
	baseURL string
}

const (
	googleURL = "https://texttospeech.googleapis.com"
	// googleDefaultVoice is an Australian male Chirp 3 HD voice; the
	// full lists of en-AU and en-GB voices are googleVoices.
	googleDefaultVoice = "en-AU-Chirp3-HD-Charon"
	// googleMonthlyChars keeps a month under Chirp 3 HD's free million
	// characters, with a margin for the daemon's count differing from
	// Google's.
	googleMonthlyChars = 900000
	// googleMaxResponse bounds the answer read back: audio of at most
	// maxClipBytes, as base64.
	googleMaxResponse = maxClipBytes*4/3 + 1024
	// maxErrorBody is how much of a refusal is read before it is dropped.
	maxErrorBody = 2048
)

func (Google) ID() string           { return "google" }
func (Google) Name() string         { return "Google" }
func (Google) KeyURL() string       { return "https://console.cloud.google.com/apis/credentials" }
func (Google) Mime() string         { return "audio/mpeg" }
func (Google) DefaultVoice() string { return googleDefaultVoice }

func (Google) VoiceValid(voice string) bool {
	for _, v := range googleVoices {
		if v == voice {
			return true
		}
	}
	return false
}

// GoogleVoiceNames are the style names offered, the same in en-AU and en-GB.
func GoogleVoiceNames() []string {
	names := make([]string, len(googleChirpVoices))
	for i, v := range googleChirpVoices {
		names[i] = v.Name
	}
	return names
}

// VoiceLabel is the style's name: "Charon" for en-AU-Chirp3-HD-Charon.
func (Google) VoiceLabel(voice string) string {
	_, name, _ := strings.Cut(voice, "-Chirp3-HD-")
	if name == "" {
		return voice
	}
	return name
}

// googleChirpVoices are the Chirp 3 HD voices, with the gender the
// voice list gives each. The same thirty are offered in every locale;
// the list for en-AU and en-GB was read from
// https://docs.cloud.google.com/text-to-speech/docs/list-voices-and-types
// on 2026-12-12.
var googleChirpVoices = []struct {
	Name   string
	Gender string
}{
	{"Achernar", "female"}, {"Achird", "male"}, {"Algenib", "male"}, {"Algieba", "male"},
	{"Alnilam", "male"}, {"Aoede", "female"}, {"Autonoe", "female"}, {"Callirrhoe", "female"},
	{"Charon", "male"}, {"Despina", "female"}, {"Enceladus", "male"}, {"Erinome", "female"},
	{"Fenrir", "male"}, {"Gacrux", "female"}, {"Iapetus", "male"}, {"Kore", "female"},
	{"Laomedeia", "female"}, {"Leda", "female"}, {"Orus", "male"}, {"Puck", "male"},
	{"Pulcherrima", "female"}, {"Rasalgethi", "male"}, {"Sadachbia", "male"}, {"Sadaltager", "male"},
	{"Schedar", "male"}, {"Sulafat", "female"}, {"Umbriel", "male"}, {"Vindemiatrix", "female"},
	{"Zephyr", "female"}, {"Zubenelgenubi", "male"},
}

// googleVoices is every en-AU voice, then every en-GB one.
var googleVoices = func() []string {
	var vs []string
	for _, loc := range []string{"en-AU", "en-GB"} {
		for _, v := range googleChirpVoices {
			vs = append(vs, loc+"-Chirp3-HD-"+v.Name)
		}
	}
	return vs
}()

// body is the text:synthesize request for req, whoever sends it.
func (g Google) body(req *Request) ([]byte, error) {
	voice := req.Voice
	if voice == "" {
		voice = googleDefaultVoice
	}
	// A voice name is <language>-<region>-<model>-<voice>; the request
	// wants the first two parts as the language code too.
	if !g.VoiceValid(voice) {
		return nil, unusable("Google")
	}
	parts := strings.SplitN(voice, "-", 3)
	return json.Marshal(map[string]any{
		"input":       map[string]string{"text": req.Text},
		"voice":       map[string]string{"languageCode": parts[0] + "-" + parts[1], "name": voice},
		"audioConfig": map[string]string{"audioEncoding": "MP3"},
	})
}

func (g Google) Synthesize(ctx context.Context, req *Request, w io.Writer) error {
	base := g.baseURL
	if base == "" {
		base = googleURL
	}
	body, err := g.body(req)
	if err != nil {
		return err
	}
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/text:synthesize", bytes.NewReader(body))
	if err != nil {
		return err
	}
	// The key goes in a header, not the URL, which logs and proxies keep.
	call.Header.Set("X-Goog-Api-Key", req.Key)
	call.Header.Set("Content-Type", "application/json")
	res, err := noRedirects.Do(call)
	if err != nil {
		return unreachable("Google")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxErrorBody))
		return refused("Google", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, googleMaxResponse))
	if err != nil {
		return unreachable("Google")
	}
	var out struct {
		AudioContent string `json:"audioContent"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return unusable("Google")
	}
	audio, err := base64.StdEncoding.DecodeString(out.AudioContent)
	if err != nil || len(audio) == 0 || len(audio) > maxClipBytes {
		return unusable("Google")
	}
	_, err = w.Write(audio)
	return err
}

func (Google) Voices() []string { return append([]string(nil), googleVoices...) }
