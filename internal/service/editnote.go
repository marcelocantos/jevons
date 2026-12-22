// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"strings"
)

const (
	// editMarker opens every edit note. The agent recognises it, and the
	// short word-diff that follows, from its brief.
	editMarker = "📐✏️ "
	// editQuoteWords is how many opening words of the earlier message name
	// it, and editContextWords how many unchanged words surround a change.
	editQuoteWords   = 6
	editContextWords = 3
	// editRecentMessages is how many of the owner's latest messages a quote
	// must tell the edited one apart from.
	editRecentMessages = 50
	// editDiffCells bounds the diff table. A message long enough to pass it
	// is sent whole.
	editDiffCells = 4_000_000
)

// editNote is the text sent to the agent when the owner edits a message:
// `📐✏️ <device>: «<opening words>…» <hunks>`. The quoted opening words are
// the only reference to the earlier message, so they are lengthened until no
// other recent message of the owner's opens with them; when none can tell
// them apart (identical messages), ` (#<position>)` follows the quote. Each
// hunk is a word-level diff with up to three unchanged words of context
// either side, `…` where text is left out, and changes written `[old→new]`,
// `[old→]` or `[→new]`. When most words changed, or the diff is no shorter
// than the new text, it sends `«<opening words>…» → <full new text>`.
//
// others holds the words of the owner's other recent messages.
func editNote(device, was, text, position string, others [][]string) string {
	oldWords, newWords := strings.Fields(was), strings.Fields(text)
	head := editMarker + device + ": «" + quote(oldWords, position, others) + " "
	if diff, ok := wordDiff(oldWords, newWords); ok && len(diff) < len(text) {
		return head + diff
	}
	return head + "→ " + text
}

// quote returns `<opening words>…»` for an earlier message, with a position
// marker when no number of opening words is unique.
func quote(words []string, position string, others [][]string) string {
	for n := min(editQuoteWords, len(words)); ; n++ {
		n = min(n, len(words))
		if !opensWith(others, words[:n]) {
			return strings.Join(words[:n], " ") + "…»"
		}
		if n == len(words) {
			break
		}
	}
	return strings.Join(words, " ") + "…» (#" + position + ")"
}

// opensWith reports whether any of the messages begins with prefix.
func opensWith(messages [][]string, prefix []string) bool {
	for _, m := range messages {
		if len(m) >= len(prefix) && strings.Join(m[:len(prefix)], "\x00") == strings.Join(prefix, "\x00") {
			return true
		}
	}
	return false
}

// editSpan is a run of words that are equal in both texts, or a change that
// replaces old words with new ones (either may be empty).
type editSpan struct {
	equal    []string
	old, new []string
}

// wordDiff renders the difference between two word lists. It reports false
// when there is nothing to show (the words are the same) or when a diff
// would not help: more than half the words changed, or the texts are too
// large to compare.
func wordDiff(a, b []string) (string, bool) {
	spans, ok := diffSpans(a, b)
	if !ok {
		return "", false
	}
	changedOld, changedNew := 0, 0
	for _, s := range spans {
		changedOld += len(s.old)
		changedNew += len(s.new)
	}
	if changedOld+changedNew == 0 || max(changedOld, changedNew)*2 > max(len(a), len(b)) {
		return "", false
	}

	var out []string
	for i, s := range spans {
		switch {
		case s.equal == nil:
			out = append(out, "["+strings.Join(s.old, " ")+"→"+strings.Join(s.new, " ")+"]")
		case i == 0:
			if len(s.equal) > editContextWords {
				out = append(out, "…")
				s.equal = s.equal[len(s.equal)-editContextWords:]
			}
			out = append(out, s.equal...)
		case i == len(spans)-1:
			out = append(out, s.equal[:min(len(s.equal), editContextWords)]...)
			if len(s.equal) > editContextWords {
				out = append(out, "…")
			}
		case len(s.equal) <= 2*editContextWords:
			out = append(out, s.equal...)
		default:
			out = append(out, s.equal[:editContextWords]...)
			out = append(out, "…")
			out = append(out, s.equal[len(s.equal)-editContextWords:]...)
		}
	}
	return strings.Join(out, " "), true
}

// diffSpans aligns the two word lists by their longest common subsequence
// and returns alternating equal runs and changes. Adjacent changed words
// (deleted and inserted alike) merge into one change.
func diffSpans(a, b []string) ([]editSpan, bool) {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	midA, midB := a[prefix:len(a)-suffix], b[prefix:len(b)-suffix]
	if (len(midA)+1)*(len(midB)+1) > editDiffCells {
		return nil, false
	}

	// lcs[i][j] is the length of the common subsequence of midA[i:] and midB[j:].
	lcs := make([][]int32, len(midA)+1)
	for i := range lcs {
		lcs[i] = make([]int32, len(midB)+1)
	}
	for i := len(midA) - 1; i >= 0; i-- {
		for j := len(midB) - 1; j >= 0; j-- {
			if midA[i] == midB[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}

	var spans []editSpan
	if prefix > 0 {
		spans = append(spans, editSpan{equal: a[:prefix]})
	}
	var change *editSpan
	flush := func() {
		if change != nil {
			spans = append(spans, *change)
			change = nil
		}
	}
	extend := func() *editSpan {
		if change == nil {
			change = &editSpan{old: []string{}, new: []string{}}
		}
		return change
	}
	i, j := 0, 0
	for i < len(midA) || j < len(midB) {
		switch {
		case i < len(midA) && j < len(midB) && midA[i] == midB[j]:
			flush()
			start := i
			for i < len(midA) && j < len(midB) && midA[i] == midB[j] {
				i++
				j++
			}
			spans = append(spans, editSpan{equal: midA[start:i]})
		case i < len(midA) && (j == len(midB) || lcs[i+1][j] >= lcs[i][j+1]):
			c := extend()
			c.old = append(c.old, midA[i])
			i++
		default:
			c := extend()
			c.new = append(c.new, midB[j])
			j++
		}
	}
	flush()
	if suffix > 0 {
		spans = append(spans, editSpan{equal: a[len(a)-suffix:]})
	}
	return spans, true
}

// recentOwnerWords returns the words of the owner's latest messages other
// than the one being edited, including what edits replaced and what they
// replaced it with: the agent has seen all of them. The edited message is
// returned too, with its position.
func recentOwnerWords(messages []record, edited string) (others [][]string, position string) {
	var owner []record
	for _, m := range messages {
		if edited != "" && (m["id"] == edited || m["message_id"] == edited) {
			position = fmt.Sprint(m["position"])
		}
		if m["from"] == "owner" || m["from"] == "edit" {
			owner = append(owner, m)
		}
	}
	if len(owner) > editRecentMessages {
		owner = owner[len(owner)-editRecentMessages:]
	}
	for _, m := range owner {
		if edited != "" && (m["id"] == edited || m["message_id"] == edited) {
			continue
		}
		for _, field := range []string{"text", "original"} {
			if t, ok := m[field].(string); ok {
				if w := strings.Fields(t); len(w) > 0 {
					others = append(others, w)
				}
			}
		}
	}
	return others, position
}
