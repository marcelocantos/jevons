// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// WhyCommand asks why a card is asleep, or is not: `jevons why <topic>`.
// Topic is the card's id, or its badge or title.
type WhyCommand struct {
	Topic string
}

// WhyReport is the answer, from the rows alone: what the card asked for
// (wake_when), what holds it now (hold) and why it came back (hold_lifted),
// and for each kind it asked for the standing question, what the question
// answers for this card as the facts stand, and the facts it reads. Text is
// the same in words, for a person.
type WhyReport struct {
	Topic string `json:"topic"`
	Name  string `json:"name"`
	// Asleep is whether the card is asleep now. Until is the end of a
	// snooze by time (ms), 0 when it has none, and Parked why the service
	// put it away by itself.
	Asleep bool `json:"asleep"`
	// Dismissed is whether the owner put this occurrence away. Kind and
	// Revision say what brings the card back (notices.md).
	Dismissed bool          `json:"dismissed,omitempty"`
	Kind      string        `json:"kind,omitempty"`
	Revision  string        `json:"revision,omitempty"`
	Until     int64         `json:"snoozed_until,omitempty"`
	Parked    string        `json:"parked,omitempty"`
	Problem   string        `json:"problem,omitempty"`
	Requests  []wakeRequest `json:"requests"`
	Holds     []holdRow     `json:"holds"`
	Lifted    []liftedRow   `json:"lifted"`
	Kinds     []WhyKind     `json:"kinds"`
	Withheld  []string      `json:"withheld,omitempty"`
	Text      string        `json:"text"`
}

// WhyKind is one kind of condition the card asked for.
type WhyKind struct {
	Kind     string     `json:"kind"`
	Owner    string     `json:"owner,omitempty"`
	Question string     `json:"question,omitempty"`
	Problem  string     `json:"problem,omitempty"`
	Answer   []record   `json:"answer"`
	Facts    []WhyFacts `json:"facts"`
}

// WhyFacts is one of a kind's fact queries and its rows for a request.
type WhyFacts struct {
	Arg   string   `json:"arg"`
	Query string   `json:"query"`
	Rows  []record `json:"rows"`
}

var errNoSuchCard = errors.New("no card has that id, badge or title")

// why answers `jevons why`: it writes the board to the store first, so the
// rows it reads are those of the topics as they stand.
func (s *Server) why(c WhyCommand) (WhyReport, error) {
	return s.topics.why(c, time.Now())
}

func (f *topicFeed) why(c WhyCommand, now time.Time) (WhyReport, error) {
	want := strings.TrimSpace(c.Topic)
	if want == "" {
		return WhyReport{}, errors.New("usage: jevons why <topic id, badge or title>")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.store == nil {
		return WhyReport{}, errors.New("this service has no store")
	}
	f.publishLogged()
	topics := withContext(f.source.present(f.source.Topics, f.state, now.UnixMilli()), f.state.Context)
	var topic record
	for _, t := range topics {
		if t["id"] == want {
			topic = t
		}
	}
	for _, t := range topics {
		badge, _ := t["badge"].(string)
		title, _ := t["title"].(string)
		if topic == nil && (strings.EqualFold(badge, want) || strings.EqualFold(title, want)) {
			topic = t
		}
	}
	if topic == nil {
		return WhyReport{}, fmt.Errorf("%w: %s", errNoSuchCard, want)
	}
	id, _ := topic["id"].(string)
	hash, _ := topic["ask_hash"].(string)
	out, err := f.store.why(id, now.UnixMilli())
	if err != nil {
		return out, err
	}
	out.Name = topicNameIn(topics, id)
	if w := f.state.Snoozes[id]; w.Dismissed && w.Hash == hash {
		out.Dismissed = true
	}
	out.Kind, out.Revision = f.state.Context[id].Kind, f.state.Context[id].Revision
	out.Until = f.state.Snoozes[id].timedWake(topic, hash, now.UnixMilli())
	if out.Until == 0 && !out.Asleep {
		if until, reason, _ := autoPark(topic, f.state, now.UnixMilli()); until > 0 && id != f.source.Focus {
			out.Until, out.Parked = until, reason
		}
	}
	out.Asleep = out.Asleep || out.Until > 0
	out.Text = out.words(now)
	return out, nil
}

// why is the store's part of the answer: the rows about one card.
func (p *factStore) why(topic string, now int64) (WhyReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := WhyReport{Topic: topic}
	if p.db == nil {
		return out, errStoreClosed
	}
	rows, err := query(p.db, "SELECT topic, kind, arg, asker, until, asked, ended FROM wake_when WHERE topic = ? ORDER BY kind, arg", topic)
	if err != nil {
		return out, err
	}
	out.Requests = requestsOf(rows)
	if rows, err = query(p.db, "SELECT "+holdColumns+" FROM hold WHERE topic = ? ORDER BY kind, arg", topic); err != nil {
		return out, err
	}
	out.Holds = holdsOf(rows)
	if rows, err = query(p.db, "SELECT topic, kind, arg, back, at, asked, kept FROM hold_lifted WHERE topic = ? ORDER BY kind, arg", topic); err != nil {
		return out, err
	}
	out.Lifted = liftedOf(rows)
	// Where the owner is, other than at this Mac, is told to no program: a
	// request about it is shown, and nothing that says whether it holds.
	private := func(kind, arg string) bool {
		for _, k := range p.kinds {
			if k.Name == kind {
				return k.Private != nil && k.Private(arg)
			}
		}
		return false
	}
	for _, r := range out.Requests {
		if private(r.Kind, r.Arg) && !slices.Contains(out.Withheld, r.Kind+" "+r.Arg) {
			out.Withheld = append(out.Withheld, r.Kind+" "+r.Arg)
		}
	}
	out.Holds = slices.DeleteFunc(out.Holds, func(h holdRow) bool { return private(h.Kind, h.Arg) })
	out.Lifted = slices.DeleteFunc(out.Lifted, func(l liftedRow) bool { return private(l.Kind, l.Arg) })
	for _, h := range out.Holds {
		out.Asleep = out.Asleep || h.holds(now)
	}
	var kinds []string
	for _, r := range out.Requests {
		if !slices.Contains(kinds, r.Kind) {
			kinds = append(kinds, r.Kind)
		}
	}
	for _, name := range kinds {
		kind := WhyKind{Kind: name, Problem: "there is no such condition in this build of Jevons"}
		for _, k := range p.kinds {
			if k.Name != name {
				continue
			}
			kind.Owner, kind.Question, kind.Problem = k.Owner, k.standing(), k.problem
			if answer, err := query(p.db, k.standing()); err != nil {
				kind.Problem = cmp.Or(kind.Problem, err.Error())
			} else {
				for _, row := range answer {
					if rowText(row, "topic") == topic && !private(name, rowText(row, "arg")) {
						kind.Answer = append(kind.Answer, row)
					}
				}
			}
			for _, r := range out.Requests {
				if r.Kind != name || private(name, r.Arg) {
					continue
				}
				for _, sql := range k.Facts {
					facts := WhyFacts{Arg: r.Arg, Query: sql}
					args := []any{r.Arg}
					if strings.Contains(sql, "?2") {
						args = append(args, topic)
					}
					if facts.Rows, err = query(p.db, sql, args...); err != nil {
						facts.Rows = []record{{"error": err.Error()}}
					}
					kind.Facts = append(kind.Facts, facts)
				}
			}
		}
		out.Kinds = append(out.Kinds, kind)
	}
	if rows, err = query(p.db, `SELECT w.kind, k.problem, k.kind AS known FROM wake_when w LEFT JOIN wake_kind k ON k.kind = w.kind
 WHERE w.topic = ? AND w.ended = '' AND (k.kind IS NULL OR k.problem <> '')`, topic); err == nil && len(rows) > 0 {
		out.Problem = "a condition it asked for cannot be answered, so it holds nothing and the card stays up"
	}
	return out, nil
}

// words is the report for a person.
func (r WhyReport) words(now time.Time) string {
	var b strings.Builder
	at := func(ms int64) string {
		if ms == 0 {
			return "none"
		}
		return time.UnixMilli(ms).Format("Mon 2 Jan 15:04:05")
	}
	state := "awake"
	if r.Asleep {
		state = "asleep"
	}
	if len(r.Withheld) > 0 {
		state += " as far as may be said (a condition about where the owner is, is not shown)"
	}
	fmt.Fprintf(&b, "%s “%s”: %s\n", r.Topic, r.Name, state)
	if r.Dismissed {
		back := "a new question"
		switch r.Kind {
		case noticeEvent:
			back = "another event: this one is gone for good"
		case noticeState:
			back = "a change of its state"
		default:
			if contextual(r.Topic) {
				back = "another title, or the same card raised after it is cleared"
			}
		}
		fmt.Fprintf(&b, "  dismissed by the owner; what shows it again is %s\n", back)
	}
	if r.Kind != "" {
		fmt.Fprintf(&b, "  %s, revision %q\n", r.Kind, r.Revision)
	}
	if r.Until > 0 {
		how := "snoozed by time"
		if r.Parked != "" {
			how = "put away by the service (" + r.Parked + ")"
		}
		fmt.Fprintf(&b, "  %s until %s\n", how, at(r.Until))
	}
	for _, h := range r.Holds {
		switch {
		case h.holds(now.UnixMilli()) && h.Until > 0:
			fmt.Fprintf(&b, "  held %s, or %s at the latest (since %s)\n", h.Reason, at(h.Until), at(h.Since))
		case h.holds(now.UnixMilli()):
			fmt.Fprintf(&b, "  held %s (since %s)\n", h.Reason, at(h.Since))
		default:
			fmt.Fprintf(&b, "  no longer held %s: its time came at %s\n", h.Reason, at(h.Until))
		}
	}
	for _, l := range r.Lifted {
		fmt.Fprintf(&b, "  back because %s (at %s)\n", l.Back, at(l.At))
	}
	if r.Problem != "" {
		fmt.Fprintf(&b, "  %s\n", r.Problem)
	}
	fmt.Fprintf(&b, "\nRequests (wake_when): what the card asked to wait for\n")
	if len(r.Requests) == 0 {
		b.WriteString("  none: nothing but a time can keep this card asleep\n")
	}
	for _, q := range r.Requests {
		fmt.Fprintf(&b, "  %s %s, asked by the %s", q.Kind, q.Arg, q.Asker)
		if q.Asked > 0 {
			fmt.Fprintf(&b, " at %s", at(q.Asked))
		}
		if q.Until > 0 {
			fmt.Fprintf(&b, ", until %s at the latest", at(q.Until))
		}
		if q.Ended != "" {
			fmt.Fprintf(&b, "; ended: %s", q.Ended)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\nHolds (hold): what keeps it asleep\n")
	if len(r.Holds) == 0 {
		b.WriteString("  none\n")
	}
	for _, h := range r.Holds {
		fmt.Fprintf(&b, "  %s %s: %q, since %s, until %s", h.Kind, h.Arg, h.Reason, at(h.Since), at(h.Until))
		if h.WaitsFor != "" {
			fmt.Fprintf(&b, ", waits for card %s", h.WaitsFor)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\nLifted (hold_lifted): why it came back\n")
	if len(r.Lifted) == 0 {
		b.WriteString("  none\n")
	}
	for _, l := range r.Lifted {
		fmt.Fprintf(&b, "  %s %s: %q at %s\n", l.Kind, l.Arg, l.Back, at(l.At))
	}
	for _, w := range r.Withheld {
		fmt.Fprintf(&b, "\n%s: where the owner is, other than at this Mac, is told to no program. Its holds and facts are not shown.\n", w)
	}
	row := func(rec record, columns []string) string {
		var parts []string
		for _, c := range columns {
			if v, ok := rec[c]; ok {
				parts = append(parts, fmt.Sprintf("%s=%v", c, v))
			}
		}
		keys := make([]string, 0, len(rec))
		for k := range rec {
			if !slices.Contains(columns, k) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, rec[k]))
		}
		return strings.Join(parts, "  ")
	}
	for _, k := range r.Kinds {
		fmt.Fprintf(&b, "\nKind %s", k.Kind)
		if k.Owner != "" {
			fmt.Fprintf(&b, " (its facts are owned by: %s)", k.Owner)
		}
		b.WriteString("\n")
		if k.Problem != "" {
			fmt.Fprintf(&b, "  PROBLEM: %s. It holds nothing; cards that ask for it stay up.\n", k.Problem)
		}
		if k.Question != "" {
			b.WriteString("  question:\n")
			for _, line := range strings.Split(k.Question, "\n") {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
		b.WriteString("  the question's answer for this card, as the facts stand:\n")
		if len(k.Answer) == 0 {
			b.WriteString("    no row: nothing of this kind holds it\n")
		}
		for _, a := range k.Answer {
			fmt.Fprintf(&b, "    %s\n", row(a, []string{"topic", "arg", "reason", "back", "until", "waits_for", "void"}))
		}
		b.WriteString("  the facts it reads:\n")
		for _, facts := range k.Facts {
			fmt.Fprintf(&b, "    %s   [?1 = %s, ?2 = %s]\n", facts.Query, facts.Arg, r.Topic)
			if len(facts.Rows) == 0 {
				b.WriteString("      no row\n")
			}
			for _, rec := range facts.Rows {
				fmt.Fprintf(&b, "      %s\n", row(rec, nil))
			}
		}
	}
	return b.String()
}

// Why asks the service running at root why a card is asleep, or is not.
func Why(root string, c WhyCommand) (WhyReport, error) {
	var reply struct {
		Why   *WhyReport `json:"why"`
		Error string     `json:"error"`
	}
	if err := localRequest(root, struct{ Why WhyCommand }{c}, &reply); err != nil {
		return WhyReport{}, err
	}
	if reply.Why == nil {
		return WhyReport{}, errors.New(reply.Error)
	}
	return *reply.Why, nil
}
