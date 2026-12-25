// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/marcelocantos/jevons/internal/padmod"
	"golang.org/x/text/unicode/norm"
)

// A question is independent of the card's presentation and its neighbours.
// Token is the opaque name carried in the pad's existing ask_hash column.
type questionID struct{ Topic, Child, Hash string }
type topicToken struct{ Topic, Token string }

func (q questionID) token() string {
	if q.Child == "" {
		return q.Hash
	}
	return digest(encoded([]string{q.Child, q.Hash}))
}

func identity(topic string, q record, child bool) questionID {
	id := questionID{Topic: topic, Hash: questionHash(q)}
	if child {
		id.Child, _ = q["id"].(string)
	}
	return id
}

// Keep internal spacing, which can be significant in a literal command
// or a multi-line option. Normalisation never changes what gets sent.
func questionText(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	return norm.NFC.String(strings.ReplaceAll(s, "\r", "\n"))
}

// Order each collection independently. Keep a follow-up attached to the
// option that leads to it, even when two branches use the same words.
func questionHash(q record) string {
	ask, _ := q["ask"].(string)
	var options []string
	for _, o := range askList(q["options"]) {
		// A try card asks the same question with or without the answer
		// every one of them now carries: its name stays what it was, so a
		// card the owner snoozed, dismissed or answered is not brought back.
		if q["purpose"] == "try" && isAssumed(o) {
			continue
		}
		label, _ := o["label"].(string)
		send, _ := o["send"].(string)
		var next []string
		for _, follow := range askList(o["then"]) {
			next = append(next, questionHash(follow))
		}
		slices.Sort(next)
		options = append(options, digest(encoded([]any{questionText(label), questionText(cmp.Or(send, label)), next})))
	}
	slices.Sort(options)
	if key := trialKey(q); key != "" {
		return digest(encoded([]any{key, questionText(ask), options}))
	}
	return digest(encoded([]any{questionText(ask), options}))
}

var cardOptions, childOptions, askDepth = padmod.OptionLimits()

func checkQuestionLimits(card record) error {
	var check func(record, int, string) error
	check = func(q record, depth int, path string) error {
		if depth > askDepth {
			return fmt.Errorf("%s exceeds the pad's limit of %d question levels", path, askDepth)
		}
		maximum := childOptions
		if depth == 0 {
			maximum = cardOptions
		}
		options := askList(q["options"])
		if len(options) > maximum {
			return fmt.Errorf("%s has %d options, the pad shows at most %d", path, len(options), maximum)
		}
		for _, o := range options {
			for _, follow := range askList(o["then"]) {
				if err := check(follow, depth+1, fmt.Sprintf("%s / %v", path, o["label"])); err != nil {
					return err
				}
			}
		}
		return nil
	}
	path := fmt.Sprintf("topic %v", card["id"])
	if err := check(card, 0, path); err != nil {
		return err
	}
	for _, child := range askList(card["asks"]) {
		if err := check(child, 1, fmt.Sprintf("%s / %v", path, child["id"])); err != nil {
			return err
		}
	}
	return nil
}

func wholeCardToken(card record) string {
	old := maps.Clone(card)
	delete(old, "links")
	delete(old, "kind")
	delete(old, "ask_hash")
	return digest(encoded(old))
}

// Index the compatibility token at ingestion. An earlier pad did not
// necessarily send a child id, so a whole-card token alone may be ambiguous.
type questionSet struct {
	whole     string
	questions map[string]questionID
	words     map[questionID]record
}

func identifyQuestions(card record) questionSet {
	id, _ := card["id"].(string)
	set := questionSet{whole: wholeCardToken(card), questions: make(map[string]questionID), words: make(map[questionID]record)}
	delete(card, "answered")
	delete(card, "answered_hash")
	var tokens []string
	own := identity(id, card, false)
	children := askList(card["asks"])
	// On a card with children the top-level ask is their introduction.
	if ask, _ := card["ask"].(string); len(children) == 0 && strings.TrimSpace(ask) != "" {
		set.questions[own.token()] = own
		set.words[own] = card
		tokens = append(tokens, own.token())
	}
	for _, child := range children {
		q := identity(id, child, true)
		delete(child, "answer")
		delete(child, "ask_hash")
		ask, _ := child["ask"].(string)
		if q.Child == "" || strings.TrimSpace(ask) == "" {
			continue
		}
		child["ask_hash"] = q.token()
		set.questions[q.token()] = q
		set.words[q] = child
		tokens = append(tokens, q.token())
	}
	// The pad snoozes a card. A reorder does not change the set it postponed.
	card["ask_hash"] = own.token()
	if len(children) > 0 {
		slices.Sort(tokens)
		card["ask_hash"] = digest(encoded(tokens))
	}
	return set
}

// The old button sent either the option's words, or the child heading
// followed by those words (answer_words in topics.luau). Require the
// complete text. A shared suffix is not proof of which button it was.
func matchesOption(q record, label, text string) bool {
	heading, _ := q["label"].(string)
	if strings.TrimSpace(heading) == "" {
		ask, _ := q["ask"].(string)
		heading, _, _ = strings.Cut(strings.TrimSpace(ask), "\n")
	}
	text = strings.TrimPrefix(text, heading+": ")
	// Follow the old pad's depth-first answer path. Match each step in
	// full and reject ambiguous prefixes instead of trying combinations.
	const separator = " › "
	pending := []record{q}
	for first := true; len(pending) > 0; first = false {
		step := pending[0]
		pending = pending[1:]
		if !first {
			if name, _ := step["label"].(string); name != "" {
				rest, found := strings.CutPrefix(text, name+": ")
				if !found {
					return false
				}
				text = rest
			}
		}
		var match record
		var rest string
		for _, o := range askList(step["options"]) {
			name, _ := o["label"].(string)
			words, _ := o["send"].(string)
			send := cmp.Or(words, name)
			if send == "" {
				continue
			}
			more := len(pending) > 0 || len(askList(o["then"])) > 0
			if more {
				send += separator
			}
			tail, ok := strings.CutPrefix(text, send)
			if !ok || !more && (tail != "" || label != "" && label != name) {
				continue
			}
			if match != nil {
				return false
			}
			match, rest = o, tail
		}
		if match == nil {
			return false
		}
		text = rest
		pending = append(slices.Clone(askList(match["then"])), pending...)
	}
	return text == ""
}

func (set questionSet) resolve(token, child, label, text string) (questionID, bool) {
	if id, ok := set.questions[token]; ok {
		if child != "" && child != id.Child {
			return questionID{}, false
		}
		return id, true
	}
	if token != set.whole && token != "" {
		return questionID{}, false
	}
	// A whole-card name is not itself a question. Older pads sometimes
	// omitted the child id. Only an unambiguous match can supply it.
	var match questionID
	for id, q := range set.words {
		if child != "" && id.Child != child || !matchesOption(q, label, text) {
			continue
		}
		if match.Topic != "" {
			return questionID{}, false
		}
		match = id
	}
	return match, match.Topic != ""
}
