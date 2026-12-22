// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// What a service log line may say of text the service did not write.
//
// The log is read by agents, pasted into reports and kept for weeks. The
// owner's words and anything that opens something (a URL with its
// credentials, a token) must not be in it. The rule is a class, not a list
// of cases: a log line says ids, counts, states, indices and the service's
// own fixed words. Text that came from outside (a topic file's link, a
// pad's summary) reaches a line only through these functions, and a field
// the log does not know to be safe is named and left out, never shown.
//
// Two layers hold it. The emitter says only safe things (topiclinks.go
// names why a link is refused, never the link; the pad's modules log ids and
// counts). The relay then keeps a pad's line to a closed set of detail keys
// (padSafeKeys) and takes links out of every string it does let through, so a
// module that forgets the rule is caught here, not by a reviewer later.

// withheld stands in for a value the log does not carry.
const withheld = "(withheld)"

// withheldLink stands in for a URL, or anything shaped like credentials in
// front of a host, inside a string the log does carry.
const withheldLink = "(link)"

// maxDetailString bounds one string in a relayed detail.
const maxDetailString = 120

// maxDetailItems bounds one list in a relayed detail.
const maxDetailItems = 16

// linkInText finds a URL with a scheme, and user:secret@host with none.
var linkInText = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*://\S*|[^\s:/@]+:[^\s@]*@\S+`)

// withholdLinks takes every URL and credential-shaped run out of text.
func withholdLinks(text string) string {
	return linkInText.ReplaceAllString(text, withheldLink)
}

// padSafeSummary is a pad's summary as the log carries it: links gone, on
// one line.
func padSafeSummary(summary string) string {
	return strings.Join(strings.Fields(withholdLinks(summary)), " ")
}

// padSafeKeys are the detail keys whose text a pad's line may carry: each is
// an id, a state, a class or a reason the pad's code wrote itself. Every
// other key's text is withheld (its numbers and booleans pass), so a new
// key shows in the log as withheld until someone decides it is safe.
// Deliberately absent: label, text, words, heard, title, name, summary, url.
var padSafeKeys = map[string]bool{
	"key": true, "topic": true, "ask": true, "device": true, "thread": true, "message": true,
	"status": true, "state": true, "why": true, "reason": true, "outcome": true, "channel": true,
	"how": true, "error": true, "fell_because": true,
	"voice": true, "voices": true, "language": true, "quality": true, "engine": true,
	"asked": true, "installed": true, "pending": true, "supported": true, "online": true,
	"emoji": true, "gesture": true, "rev": true,
}

// padSafeDetail is a pad's detail object as the log carries it, in the
// order the pad wrote it. Anything that is not an object, or is empty,
// says nothing.
func padSafeDetail(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return ""
	}
	var out bytes.Buffer
	for dec.More() {
		name, err := dec.Token()
		key, isKey := name.(string)
		if err != nil || !isKey {
			break
		}
		var value any
		if dec.Decode(&value) != nil {
			break
		}
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.Write(jsonText(key))
		out.WriteByte(':')
		out.Write(jsonText(padSafeValue(key, value)))
	}
	if out.Len() == 0 {
		return ""
	}
	return "{" + out.String() + "}"
}

// padSafeValue is one detail value: numbers, booleans and null as they are,
// text only under a safe key, a list item by item, an object not at all.
func padSafeValue(key string, value any) any {
	switch v := value.(type) {
	case nil, bool, json.Number:
		return v
	case string:
		if !padSafeKeys[key] {
			return withheld
		}
		text := padSafeSummary(v)
		if len(text) > maxDetailString {
			text = text[:maxDetailString] + "…"
		}
		return text
	case []any:
		items := make([]any, 0, min(len(v), maxDetailItems))
		for _, item := range v[:min(len(v), maxDetailItems)] {
			if _, isList := item.([]any); isList {
				items = append(items, withheld)
				continue
			}
			items = append(items, padSafeValue(key, item))
		}
		return items
	default:
		return withheld
	}
}

// jsonText is one JSON value, with < > & as they are.
func jsonText(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}
