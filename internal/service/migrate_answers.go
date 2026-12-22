// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The converter is the only reader of pre-question choices. The original
// is an immutable archive. No running service reads it or needs git.
type legacyChoice struct {
	Topic, Hash, ID, Body, Option string
	Settled                       bool
	Prior                         record
}

type MigrationResult struct {
	Topic, Hash, Child, Question, Archived string
}

func legacyChoices(source string) ([]legacyChoice, error) {
	raw, err := readPrivateFile(source, 0)
	if err != nil {
		return nil, err
	}
	var choices []legacyChoice
	if strings.HasSuffix(source, ".json") {
		if err := json.Unmarshal(raw, &choices); err != nil {
			return nil, err
		}
	} else {
		lines := json.NewDecoder(bytes.NewReader(raw))
		for {
			var c legacyChoice
			if err := lines.Decode(&c); err == io.EOF {
				break
			} else if err != nil {
				return nil, err
			}
			choices = append(choices, c)
		}
	}
	// Earlier services appended a complete replacement on settlement.
	var out []legacyChoice
	index := map[topicToken]int{}
	for _, c := range choices {
		if c.Topic == "" || c.Hash == "" {
			return nil, errors.New("invalid legacy choice")
		}
		k := topicToken{c.Topic, c.Hash}
		if i, ok := index[k]; ok {
			out[i] = c
		} else {
			index[k] = len(out)
			out = append(out, c)
		}
	}
	return out, nil
}

// MigrateAnswers consumes a stream of historical topic files, not a list
// of guessed answer texts. An exact card proves the only question
// it contains. With siblings, the original message must also identify
// exactly one of their options. Publish the complete book once, with
// no replacement of an existing book, even on concurrent invocations.
func MigrateAnswers(source string, history io.Reader) ([]MigrationResult, error) {
	dir, name := filepath.Dir(source), filepath.Base(source)
	if history == nil {
		return nil, errors.New("missing topic history")
	}
	if err := privateRoot(dir); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(name, "choices-") || !(strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json")) {
		return nil, errors.New("expected choices-<conversation>.jsonl or .json")
	}
	target := filepath.Join(dir, "answers-"+strings.TrimSuffix(strings.TrimPrefix(name, "choices-"), filepath.Ext(name))+".jsonl")
	choices, err := legacyChoices(source)
	if err != nil {
		return nil, err
	}
	wanted := map[topicToken]legacyChoice{}
	for _, c := range choices {
		wanted[topicToken{c.Topic, c.Hash}] = c
	}
	proofs := map[topicToken]questionID{}
	inspect := func(card record) {
		topic, _ := card["id"].(string)
		key := topicToken{topic, wholeCardToken(card)}
		c, found := wanted[key]
		if !found {
			return
		}
		set := identifyQuestions(card)
		if len(set.questions) == 1 {
			for _, q := range set.questions {
				proofs[key] = q
			}
		} else if q, ok := set.resolve(key.Token, "", c.Option, c.Body, false); ok {
			proofs[key] = q
		}
	}
	for _, c := range choices {
		if c.Prior != nil {
			inspect(c.Prior)
		}
	}
	dec := json.NewDecoder(history)
	for {
		var snapshot topicFile
		if err := dec.Decode(&snapshot); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("topic history: %w", err)
		}
		if snapshot.Topics == nil {
			return nil, errors.New("expected a history of topic files")
		}
		for _, card := range snapshot.Topics {
			topic, _ := card["id"].(string)
			if topic != "" {
				inspect(card)
			}
		}
	}
	report := make([]MigrationResult, 0, len(choices))
	book := map[questionID]answer{}
	var order []questionID
	for _, c := range choices {
		r := MigrationResult{Topic: c.Topic, Hash: c.Hash}
		q, ok := proofs[topicToken{c.Topic, c.Hash}]
		switch {
		case !c.Settled && c.ID == "":
			r.Archived = "no confirmed answer"
		case !ok:
			r.Archived = "no unique question on an exact historical card"
		default:
			a, exists := book[q]
			if !exists {
				a = answer{questionID: q, ID: c.ID, Body: c.Body, Option: c.Option, Settled: true}
				order = append(order, q)
			} else if a.ID == "" && c.ID != "" {
				a.ID, a.Body, a.Option = c.ID, c.Body, c.Option
			} else if c.ID != "" && a.ID != c.ID {
				r.Archived = "another message already names this question"
				report = append(report, r)
				continue
			}
			a.Aliases = append(a.Aliases, c.Hash)
			book[q] = a
			r.Child, r.Question = q.Child, q.Hash
		}
		report = append(report, r)
	}
	f, err := os.CreateTemp(dir, ".answers-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if err = f.Close(); err != nil {
		return nil, err
	}
	for _, q := range order {
		if err := (journal{f.Name()}).append(book[q]); err != nil {
			return nil, err
		}
	}
	if err := os.Link(f.Name(), target); err != nil {
		return nil, err
	}
	return report, nil
}
