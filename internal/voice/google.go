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
	"regexp"
	"strconv"
	"strings"
	"time"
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
	// googleMaxResponse bounds the answer read back: audio of at most
	// maxClipBytes, as base64.
	googleMaxResponse = maxClipBytes*4/3 + 1024
	// maxErrorBody is how much of a refusal is read before it is dropped.
	maxErrorBody = 2048
)

func (Google) Name() string         { return "Google" }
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
		body, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
		err := refused("Google", res.StatusCode)
		err.(*DeclinedError).Why, err.(*DeclinedError).RetryAfter = googleLimit(res.Header, body)
		return err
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

// token is what a provider's name for a limit may look like to be kept: a
// short run of the characters such names are made of.
var token = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,80}$`)

// maxRetryAfter bounds how long a provider's own request to wait is taken
// at its word: a hint is never a sentence.
const maxRetryAfter = time.Hour

// googleLimit is which limit a refusal named and how long it asked to be
// left alone, from its headers and its error body (google.rpc.Status:
// error.status, ErrorInfo.reason and metadata quota_limit / quota_metric,
// RetryInfo.retryDelay). Only tokens of the kind quota names are made of
// are kept, so no project, key or sentence of Google's reaches a log.
func googleLimit(h http.Header, body []byte) (string, time.Duration) {
	var out struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				Reason     string            `json:"reason"`
				Metadata   map[string]string `json:"metadata"`
				RetryDelay string            `json:"retryDelay"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	var parts []string
	keep := func(label, v string) {
		if token.MatchString(v) {
			if label != "" {
				v = label + "=" + v
			}
			parts = append(parts, v)
		}
	}
	keep("", out.Error.Status)
	var wait time.Duration
	if secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && secs > 0 {
		wait = time.Duration(secs) * time.Second
	}
	for _, d := range out.Error.Details {
		keep("", d.Reason)
		keep("limit", d.Metadata["quota_limit"])
		keep("metric", d.Metadata["quota_metric"])
		if delay, err := time.ParseDuration(d.RetryDelay); err == nil && delay > wait {
			wait = delay
		}
	}
	return strings.Join(parts, " "), min(wait, maxRetryAfter)
}

func (Google) Voices() []string { return append([]string(nil), googleVoices...) }
