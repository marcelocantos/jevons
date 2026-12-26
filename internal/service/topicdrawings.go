// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// A topic's drawings (docs/design/topic-drawings.md). The owner, 2026-12-25:
// "Create pages in Otherapp, probably topics are the right thing to
// associate them with ... and then be able to point me across so that I can
// fiddle with the drawings ... and then come back and talk to you about it."
//
// Which Otherapp documents a topic has is a fact of the topic, written by
// the Overseer's record (`drawings` on the topic in the topics file) and
// projected into each pad's replica as `topic_drawing` rows. A pad opens one
// in the Otherapp app on the same device (drawings.luau); the content
// itself never passes through Jevons.
//
// The one thing this service asks Otherapp is whether the owner has drawn
// on a topic's drawing since the Overseer was last told, when the owner sends
// words about that topic. The answer is a tag on the message's machine line,
// `[drawing <doc>@<seq>]`, so the Overseer knows to look.

// topicDrawing is one document of a topic.
type topicDrawing struct {
	Doc   string
	Title string
}

// An Otherapp document id: a ULID today, an opaque name once. Nothing that
// could break out of a link's path or a machine line.
var drawingDoc = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_.-]{0,127}$`)

// Any Otherapp document is also a link of the form every other app's has
// (applinks.go): app:otherapp/doc/<id>, on a card or in a reply. The pad's
// side is at the end of drawings.luau.
func init() {
	appLinkKinds["otherapp"] = map[string]*regexp.Regexp{"doc": drawingDoc}
}

// mostDrawings is how many a topic's card shows.
const mostDrawings = 6

// topicDrawings reads a topic's `drawings` (a list of {doc, title}, or of
// bare ids) and the lone `drawing` (one of either). What is not a drawing is
// left out and named in problems; a document named twice is kept once.
func topicDrawings(topic record) (list []topicDrawing, problems []string) {
	id, _ := topic["id"].(string)
	var items []any
	switch raw := topic["drawings"].(type) {
	case nil:
	case []any:
		items = raw
	default:
		problems = append(problems, id+": drawings is not a list")
	}
	if one := topic["drawing"]; one != nil {
		items = append(items[:len(items):len(items)], one)
	}
	seen := map[string]bool{}
	for i, item := range items {
		var d topicDrawing
		switch v := item.(type) {
		case string:
			d.Doc = v
		case map[string]any:
			d.Doc, _ = v["doc"].(string)
			d.Title, _ = v["title"].(string)
		}
		d.Title = strings.Join(strings.Fields(d.Title), " ")
		switch {
		case !drawingDoc.MatchString(d.Doc):
			problems = append(problems, fmt.Sprintf("%s: drawings[%d] has no document id", id, i))
		case seen[d.Doc]:
		case len(list) == mostDrawings:
			problems = append(problems, fmt.Sprintf("%s: more than %d drawings; the rest are not shown", id, mostDrawings))
		default:
			seen[d.Doc] = true
			list = append(list, d)
		}
	}
	return list, problems
}

// writeTopicDrawings makes this pad's `topic_drawing` rows the drawings its
// topics have, changing only what differs. The caller holds l.mu.
func (l *session) writeTopicDrawings() error {
	if l.chat == nil || !l.hasTable(l.chat, "topic_drawing") {
		return nil
	}
	type key struct{ topic, doc string }
	type row struct {
		pk    int64
		title string
		ord   int64
	}
	want := map[key]row{}
	for _, t := range l.topics {
		id, _ := t["id"].(string)
		if id == "" || contextual(id) {
			continue
		}
		list, problems := topicDrawings(t)
		for _, p := range problems {
			if l.drawingProblems == nil {
				l.drawingProblems = map[string]bool{}
			}
			if !l.drawingProblems[p] {
				l.drawingProblems[p] = true
				log.Printf("topic drawings: %s", p)
			}
		}
		for i, d := range list {
			want[key{id, d.Doc}] = row{title: d.Title, ord: int64(i)}
		}
	}
	have := map[key]row{}
	for r := range l.chat.db.Rows("SELECT pk, topic, doc, title, ord FROM topic_drawing") {
		if err := r.Err(); err != nil {
			return err
		}
		have[key{r.Text(1), r.Text(2)}] = row{pk: r.Int64(0), title: r.Text(3), ord: r.Int64(4)}
	}
	changed := len(want) != len(have)
	for k, w := range want {
		if h, ok := have[k]; !ok || h.title != w.title || h.ord != w.ord {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		for k, h := range have {
			if _, ok := want[k]; !ok {
				if err := tx.Exec("DELETE FROM topic_drawing WHERE pk = ?", h.pk); err != nil {
					return err
				}
			}
		}
		for k, w := range want {
			h, ok := have[k]
			switch {
			case !ok:
				if err := tx.Exec("INSERT INTO topic_drawing (topic, doc, title, ord) VALUES (?, ?, ?, ?)", k.topic, k.doc, w.title, w.ord); err != nil {
					return err
				}
			case h.title != w.title || h.ord != w.ord:
				if err := tx.Exec("UPDATE topic_drawing SET title = ?, ord = ? WHERE pk = ?", w.title, w.ord, h.pk); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// drawings is what the topics file says a topic's drawings are now.
func (f *topicFeed) drawings(id string) []topicDrawing {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.source.Topics {
		if t["id"] == id {
			list, _ := topicDrawings(t)
			return list
		}
	}
	return nil
}

// drawingCheckFor bounds the one question asked of Otherapp while a
// message waits to be sent. The daemon is on this Mac and answers in
// milliseconds; one that does not is not waited for.
const drawingCheckFor = 800 * time.Millisecond

// otherappOrigin is where Otherapp's daemon listens on this Mac: the
// config's `otherapp` ("off" for none), else what the daemon wrote in
// ~/.otherapp/daemon.json. "" when there is none.
func (s *Server) otherappOrigin() string {
	switch v := strings.TrimSpace(s.config.Otherapp); {
	case v == "off":
		return ""
	case v != "":
		return strings.TrimRight(v, "/")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".otherapp", "daemon.json"))
	if err != nil {
		return ""
	}
	var d struct {
		Addr string `json:"addr"`
	}
	if json.Unmarshal(data, &d) != nil || !strings.HasPrefix(d.Addr, "127.0.0.1:") {
		return ""
	}
	return "http://" + d.Addr
}

// ownerDrew asks Otherapp whether a person has edited doc since the event
// numbered since, by the daemon's own rule for what a person's edit is
// (its otherapp_recent tool). latest is the newest event's number, to ask
// from next time.
func ownerDrew(ctx context.Context, origin, doc string, since int64) (drew bool, latest int64, err error) {
	body, _ := json.Marshal(record{"name": "otherapp_recent", "arguments": record{
		"doc_id": doc, "since_seq": since, "include_render": false,
	}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/v1/tools/call", bytes.NewReader(body))
	if err != nil {
		return false, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return false, 0, err
	}
	if res.StatusCode != http.StatusOK {
		return false, 0, fmt.Errorf("status %d", res.StatusCode)
	}
	var out struct {
		OK     bool `json:"ok"`
		Result struct {
			Count  int64  `json:"count"`
			Latest *int64 `json:"latest_seq"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return false, 0, err
	}
	if !out.OK || out.Result.Latest == nil {
		return false, 0, errors.New("no answer in the reply")
	}
	return out.Result.Count > 0, *out.Result.Latest, nil
}

// drawingTags is what the owner's message id, about topic, says of the
// topic's drawings: "<doc>@<seq>" for each the owner has drawn on since the
// Overseer was last told (seq is the event to look from, otherapp_recent's
// since_seq), separated by a space; "" when there is none, the topic has no
// drawing, or Otherapp could not be asked (logged). It is decided once a
// message and kept (owner_word_drawing), so a later try of the message says
// what the first said.
//
// "Last told" is the newest event any earlier message was checked up to,
// counting a message that carried a tag only once it has landed in the
// conversation: a tagged message that is refused or withdrawn tells the
// Overseer nothing, and the next message about the topic carries the tag.
func (s *Server) drawingTags(id, topic string) string {
	if id == "" || topic == "" || s.words == nil || s.ownerDB == nil {
		return ""
	}
	docs := s.topics.drawings(topic)
	if len(docs) == 0 {
		return ""
	}
	kept, found, told, err := s.drawingsKept(id, docs)
	if err != nil {
		log.Printf("drawing tags: %v", err)
		return ""
	}
	if found {
		return kept
	}
	var checks []drawingCheck
	if origin := s.otherappOrigin(); origin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), drawingCheckFor)
		defer cancel()
		for _, d := range docs {
			drew, seq, err := ownerDrew(ctx, origin, d.Doc, told[d.Doc])
			if err != nil {
				// Said once a document: the message goes without a tag, and the
				// next one asks again from the same place.
				if _, said := s.drawingFaults.LoadOrStore(d.Doc, true); !said {
					log.Printf("drawing tags: could not ask Otherapp about %s: %v", d.Doc, err)
				}
				continue
			}
			s.drawingFaults.Delete(d.Doc)
			checks = append(checks, drawingCheck{doc: d.Doc, since: told[d.Doc], upto: seq, drew: drew})
		}
	}
	kept, err = s.keepDrawingChecks(id, checks)
	if err != nil {
		log.Printf("drawing tags: %v", err)
		return ""
	}
	return kept
}

// drawingCheck is one question asked of Otherapp for one message: whether
// the owner drew on doc between the events since and upto.
type drawingCheck struct {
	doc         string
	since, upto int64
	drew        bool
}

func drawingTagsOf(checks []drawingCheck) string {
	var tags []string
	for _, c := range checks {
		if c.drew {
			tags = append(tags, fmt.Sprintf("%s@%d", c.doc, c.since))
		}
	}
	return strings.Join(tags, " ")
}

// drawingsKept reads what message id was decided to say (found), and for
// each document the event the Overseer was last told up to.
func (s *Server) drawingsKept(id string, docs []topicDrawing) (kept string, found bool, told map[string]int64, err error) {
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	var checks []drawingCheck
	for r := range s.ownerDB.Rows("SELECT doc, since, drew FROM owner_word_drawing WHERE id = ? ORDER BY pk", id) {
		if err := r.Err(); err != nil {
			return "", false, nil, err
		}
		found = true
		checks = append(checks, drawingCheck{doc: r.Text(0), since: r.Int64(1), drew: r.Int64(2) != 0})
	}
	if found {
		return drawingTagsOf(checks), true, nil, nil
	}
	told = map[string]int64{}
	for _, d := range docs {
		for r := range s.ownerDB.Rows(`SELECT coalesce(max(d.upto), 0) FROM owner_word_drawing d
			LEFT JOIN owner_words w ON w.id = d.id
			WHERE d.doc = ? AND (d.drew = 0 OR coalesce(w.t3_message_id, '') != '')`, d.Doc) {
			if err := r.Err(); err != nil {
				return "", false, nil, err
			}
			told[d.Doc] = r.Int64(0)
		}
	}
	return "", false, told, nil
}

// keepDrawingChecks records what was asked for message id, with a row for
// no document so that a message with nothing to say is decided too, and
// answers what the message says: the first decision, if another try of the
// message decided meanwhile.
func (s *Server) keepDrawingChecks(id string, checks []drawingCheck) (string, error) {
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	kept := drawingTagsOf(checks)
	err := inTx(s.ownerDB, func(tx *sqlpipe.Tx) error {
		var first []drawingCheck
		decided := false
		for r := range tx.Rows("SELECT doc, since, drew FROM owner_word_drawing WHERE id = ? ORDER BY pk", id) {
			if err := r.Err(); err != nil {
				return err
			}
			decided = true
			first = append(first, drawingCheck{doc: r.Text(0), since: r.Int64(1), drew: r.Int64(2) != 0})
		}
		if decided {
			kept = drawingTagsOf(first)
			return nil
		}
		if err := tx.Exec("INSERT INTO owner_word_drawing (id, doc) VALUES (?, '')", id); err != nil {
			return err
		}
		for _, c := range checks {
			if err := tx.Exec("INSERT INTO owner_word_drawing (id, doc, since, upto, drew) VALUES (?, ?, ?, ?, ?)", id, c.doc, c.since, c.upto, c.drew); err != nil {
				return err
			}
		}
		return nil
	})
	return kept, err
}
