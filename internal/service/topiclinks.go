// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
)

// A topic's links, as the clerk writes them on the topic object:
//
//	"links": [{"label": "Read the review", "url": "https://example.com/review"}]
//
// label is a non-empty string. url is an absolute http or https URL with a
// host. Order is kept: the first surviving entry is the result button, and
// the rest are listed under it. A topic whose state is result_ready or done
// has at least one. Anything else is dropped and logged, and is not stored.
//
// The clerk's live topic validation runs CheckTopicFile on the topics file.

func prepareTopicLinks(topic record) []string {
	id, _ := topic["id"].(string)
	if id == "" {
		id = "?"
	}
	raw, present := topic["links"]
	if !present || raw == nil {
		delete(topic, "links")
		return nil
	}
	items, problem := linkItems(raw)
	if problem != "" {
		delete(topic, "links")
		return []string{id + ": links " + problem}
	}
	var kept []record
	var problems []string
	for i, item := range items {
		link, why := oneTopicLink(item)
		if why != "" {
			problems = append(problems, fmt.Sprintf("%s: links[%d] %s", id, i, why))
			continue
		}
		kept = append(kept, link)
	}
	if len(kept) == 0 {
		delete(topic, "links")
	} else {
		topic["links"] = kept
	}
	return problems
}

func linkItems(raw any) ([]any, string) {
	switch v := raw.(type) {
	case []any:
		return v, ""
	case []record:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = item
		}
		return items, ""
	default:
		return nil, "is not a list"
	}
}

func oneTopicLink(item any) (record, string) {
	m, ok := item.(map[string]any)
	if !ok {
		return nil, "is not an object"
	}
	label, _ := m["label"].(string)
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, "has no label"
	}
	raw, _ := m["url"].(string)
	raw = strings.TrimSpace(raw)
	if why := webLinkProblem(raw); why != "" {
		// Says why, never what: a refused link can carry credentials
		// (ftp://user:secret@host) and this line reaches the service log
		// (logsafe.go).
		return nil, "is not an http(s) url (" + why + ")"
	}
	return record{"label": label, "url": raw}, ""
}

// webLinkProblem is why raw is not a link a pad may open, in the service's
// own words, or "" when it is one. It never repeats any of raw.
func webLinkProblem(raw string) string {
	if raw == "" {
		return "none given"
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "it has a space in it"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "it does not parse"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "its scheme is not http or https"
	}
	host := u.Hostname()
	if host == "" {
		return "it has no host"
	}
	for _, r := range host {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return ""
		}
	}
	return "its host has no letters or digits"
}

func topicReady(topic record) bool {
	state, _ := topic["state"].(string)
	return state == "result_ready" || state == "done"
}

func topicHasLink(topic record) bool {
	links, _ := topic["links"].([]record)
	return len(links) > 0
}

// CheckTopics fails when a result_ready or done topic has no link left
// after prepareTopicLinks. Other states may omit links.
func CheckTopics(topics []record) error {
	var missing []string
	for _, topic := range topics {
		if topicReady(topic) && !topicHasLink(topic) {
			id, _ := topic["id"].(string)
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("result_ready topic has no link: %s", strings.Join(missing, ", "))
}

// CheckTopicFile is the topics check the clerk runs. Dropped entries are
// written to stderr. A result_ready or done topic with no remaining link
// is an error.
func CheckTopicFile(path string) error {
	var file struct {
		Topics []record
	}
	if err := readShared(path, &file); err != nil {
		return err
	}
	for _, topic := range file.Topics {
		if err := checkQuestionLimits(topic); err != nil {
			return err
		}
		for _, problem := range prepareTopicLinks(topic) {
			fmt.Fprintf(os.Stderr, "topics: %s\n", problem)
		}
	}
	return CheckTopics(file.Topics)
}

func logTopicProblems(topic record) {
	for _, problem := range prepareTopicLinks(topic) {
		log.Printf("topics: %s", withholdLinks(problem))
	}
}

// problemLog logs a standing problem when it appears and when it clears,
// not each time it is seen again (notes/log-gaps-2026-12-18.md item 13: one
// topic link problem was logged 41 times as the file was re-read).
type problemLog struct {
	mu    sync.Mutex
	since map[string]time.Time
	round map[string]bool
}

// begin starts a round, forgetting what an unfinished one saw.
func (p *problemLog) begin() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.round = nil
}

// seen notes a problem in the current round.
func (p *problemLog) seen(problem string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.round == nil {
		p.round = map[string]bool{}
	}
	p.round[withholdLinks(problem)] = true
}

// settle ends a round: a problem not seen before is logged, one no longer
// seen is logged as cleared.
func (p *problemLog) settle(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.since == nil {
		p.since = map[string]time.Time{}
	}
	for problem := range p.round {
		if _, ok := p.since[problem]; !ok {
			p.since[problem] = now
			log.Printf("topics: problem: %s", problem)
		}
	}
	for problem, at := range p.since {
		if !p.round[problem] {
			delete(p.since, problem)
			log.Printf("topics: cleared after %s: %s", now.Sub(at).Round(time.Second), problem)
		}
	}
	p.round = nil
}

// linksColumn is the links column of a topic row: a JSON list, "[]" when
// the topic has none.
func linksColumn(topic record) string {
	if links, ok := topic["links"].([]record); ok && len(links) > 0 {
		return encoded(links)
	}
	return "[]"
}
