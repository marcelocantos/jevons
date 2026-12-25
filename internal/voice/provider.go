// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"context"
	"strings"
	"unicode"
)

// Stream is one open session with a provider. Methods other than Next and
// Close are called from one goroutine; Next from another.
type Stream interface {
	// WriteAudio sends one frame of audio.
	WriteAudio(ctx context.Context, pcm []byte) error
	// Finalize asks for everything heard so far to be made final.
	Finalize(ctx context.Context) error
	// EndAudio says no more audio is coming: the provider then answers
	// what is left and finishes.
	EndAudio(ctx context.Context) error
	// Next waits for the provider's next result. After the provider has
	// finished it returns io.EOF.
	Next(ctx context.Context) (Result, error)
	// Close ends the session at once.
	Close()
}

// Result is what a provider said at one moment.
type Result struct {
	// Final is words newly made final: appended to what was final before.
	Final string
	// Partial is the current provisional tail: it replaces the last one.
	Partial string
	// Changed is whether the result carried any tokens: one that did not
	// is the provider reporting progress, and leaves Partial as it was.
	Changed bool
	// Spoke is whether the result carried any words at all.
	Spoke bool
	// Finalized is set when a finalize the caller asked for is complete.
	Finalized bool
	// Finished is set on the provider's last result.
	Finished bool
	// Heard is how many seconds of the audio the provider has listened to,
	// when it says; 0 when it does not.
	Heard float64
	// FinalHeard is how many seconds of the audio the words made final so
	// far cover, when the provider says; 0 when it does not. A device that
	// loses the link mid-dictation sends a new one the audio after it
	// (MendedLink), and keeps the final words: nothing is said twice or lost.
	FinalHeard float64
	// FinalTokens and PartialTokens are the same words as Final and Partial,
	// in the provider's own pieces, with how sure it was of each. A provider
	// that reports no confidence leaves Known false on its tokens.
	FinalTokens, PartialTokens []Token
}

// Token is one piece of recognised text (a word, or part of one).
type Token struct {
	Text string
	// Confidence is the provider's own, 0 to 1, when Known.
	Confidence float64
	Known      bool
	// From and To are where the piece was said, in milliseconds from the
	// start of the stream's audio, when Timed. Speaker is the provider's
	// label for who said it ("1", "2", ...), when it tells voices apart.
	// The device measures the voice's pitch over the same stretch and the
	// bundle judges from both whether the owner said it (owner.luau).
	From, To float64
	Timed    bool
	Speaker  string
}

// TimedTokens is tokens as a record carries them to the device: text (t),
// from (s) and to (e) in milliseconds, and speaker (k) when known. Nil when
// no token has a time: a provider that gives none says nothing of when.
func TimedTokens(tokens []Token) []map[string]any {
	var out []map[string]any
	timed := false
	for _, t := range tokens {
		m := map[string]any{"t": t.Text}
		if t.Timed {
			timed = true
			m["s"], m["e"] = t.From, t.To
		}
		if t.Speaker != "" {
			m["k"] = t.Speaker
		}
		out = append(out, m)
	}
	if !timed {
		return nil
	}
	return out
}

// DoubtThreshold is the confidence below which a word is shown as one the
// recogniser may have misheard. Soniox's confident words score above 0.9.
const DoubtThreshold = 0.75

// Doubts is the words the provider was unsure of, in the order said, as
// they would be matched in the text: lower case, with the punctuation
// around them removed. A word that starts inside a token (the provider
// splits words into pieces; a piece with no leading space continues the
// word before it) takes the least confidence of its pieces. Tokens with
// no known confidence are never doubted.
func Doubts(tokens []Token) []string {
	var out []string
	var word strings.Builder
	low, known := false, false
	flush := func() {
		if w := NormalWord(word.String()); w != "" && known && low {
			out = append(out, w)
		}
		word.Reset()
		low, known = false, false
	}
	for _, t := range tokens {
		if t.Text == "" {
			continue
		}
		if t.Text[0] == ' ' || t.Text[0] == '\n' {
			flush()
		}
		word.WriteString(t.Text)
		if t.Known {
			known = true
			if t.Confidence < DoubtThreshold {
				low = true
			}
		}
	}
	flush()
	return out
}

// NormalWord is a word as doubts are matched: lower case letters and
// digits, with apostrophes inside it kept and anything else dropped.
func NormalWord(w string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(w) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'':
			b.WriteRune(r)
		case r == '’':
			b.WriteRune('\'')
		}
	}
	return strings.Trim(b.String(), "'")
}

// Brief is what the provider is told to expect, in a shape any provider
// can use: short facts, the selected topic, and terms to spell right.
//
// Only text the system authored, or vetted with Boring, goes in a brief.
// Owner messages are never included. Agent replies contribute single
// corroborated words (ReplyTerms), never their prose.
type Brief struct {
	// Facts are a few short key-value pairs: the domain, the topic.
	Facts []Fact
	// Topic is the topic the owner has selected, as lines of vetted
	// fields.
	Topic string
	// ReplyTerms are single corroborated words from recent agent replies.
	ReplyTerms []string
	// Terms are words and names to be written as listed.
	Terms []string
	// LearnedTerms is the shared, vetted vocabulary from composer corrections.
	LearnedTerms []string
	soniox       *sonioxContext
}

// Fact is one short fact of a Brief.
type Fact struct{ Key, Value string }

const (
	SampleRate = 16000
	// PartChars is the most of a spoken form one provider request carries
	// (Parts).
	PartChars    = 500
	maxClipBytes = 2 << 20
)

type Request struct{ Key, Voice, Text string }
