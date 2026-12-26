// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	overseerCaller = "ae7f984f-5934-42f4-9c19-a6f615130c6a"
	callGap        = 5 * time.Minute
	callDay        = 24 * time.Hour
	callHorizon    = 7 * callDay
	callsPerDay    = 5
	// Time for the Fold to sync and start the 30-second ring.
	callWindow     = time.Minute
	callMaxSession = 30 * time.Minute
)

func CanCallOwner(thread string) bool {
	return strings.TrimPrefix(thread, "mcp:") == overseerCaller
}

// The three kinds of call. An ask's question is its reason.
const (
	CallAlert = "alert"
	CallAsk   = "ask"
	CallTalk  = "talk"

	callNormal   = "normal"
	callCritical = "critical"

	callAnswerRunes = 40
	// A longer confirmed hearing is a room talking, not an answer (the pad's
	// HEARD_MAX, owner_call.luau).
	callHeardRunes = 200
	// What every ask's result says of itself.
	CallAdvisory = "Advisory only. A voice or card answer approves nothing: pushes, releases, spending, credentials, deletions and messages to people still need the fingerprint approval card."
)

type OwnerCallCommand struct {
	Op, Thread, ID, Reason, Topic string
	Mode, Urgency                 string   `json:",omitempty"`
	Answers                       []string `json:",omitempty"`
	At                            time.Time
}

type OwnerCall struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	At      int64  `json:"scheduled_at_ms"`
	Expires int64  `json:"expires_at_ms"`
	Mode    string `json:"mode,omitempty"`
	// Outcome is acknowledged, missed or declined for an alert, and
	// confirmed, unclear, dnd, missed, declined or dismissed (its card was
	// put away) for an ask. Either is cancelled when the Overseer ended it
	// before the owner did anything with it.
	Outcome string `json:"outcome,omitempty"`
	Answer  string `json:"answer,omitempty"`
	// Reason is what the call was about (an ask's question), so that an
	// answer arriving days later can be matched to it.
	Reason string `json:"reason,omitempty"`
	// Card is the topic that now asks a missed or unclear question.
	Card string `json:"card,omitempty"`
	Note string `json:"note,omitempty"`
}

// reservedAsk matches a question, or an answer to it, about something a voice
// may not approve. It is a first line only, and it errs toward refusing: the
// rule itself is that no call answer reaches any approval
// (TestNoApprovalReadsACall).
var reservedAsk = regexp.MustCompile(`(?i)\b(approv\w*|authori[sz]\w*|push\w*|releas\w*|publish\w*|deploy\w*|ship (it|this|the)|spend\w*|buy\w*|purchas\w*|pay|pays|paying|payment\w*|subscri\w*|credential\w*|password\w*|passcode|secret\w*|api key\w*|token\w*|delet\w*|remov\w*|eras\w*|wip(e|es|ed|ing)|destroy\w*|drop|send\w*|sent|messag\w*|e-?mail\w*|repl(y|ies) to|post (it|this|the))\b`)

// askAnswers cleans an ask's expected answers.
func askAnswers(question string, answers []string) ([]string, error) {
	out := []string{}
	for _, a := range answers {
		a = strings.Join(strings.Fields(a), " ")
		if a == "" || utf8.RuneCountInString(a) > callAnswerRunes || strings.ContainsFunc(a, unicode.IsControl) {
			return nil, errors.New("give each expected answer 1 to 40 characters")
		}
		if slices.ContainsFunc(out, func(b string) bool { return strings.EqualFold(a, b) }) {
			return nil, errors.New("give each expected answer once")
		}
		out = append(out, a)
	}
	if len(out) < 2 || len(out) > min(cardOptions, 5) {
		return nil, errors.New("give 2 to 5 expected answers")
	}
	for _, words := range append([]string{question}, out...) {
		if m := reservedAsk.FindString(words); m != "" {
			return nil, errors.New("a call cannot ask about " + strings.ToLower(m) + ": voice approves no push, release, spending, credential, deletion or message. Use the fingerprint approval card (the approval tool)")
		}
	}
	return out, nil
}

func ControlOwnerCall(root string, cmd OwnerCallCommand) (OwnerCall, error) {
	var raw json.RawMessage
	var result OwnerCall
	if err := localRequest(root, LocalRequest{OwnerCall: &cmd}, &raw); err != nil {
		return result, err
	}
	if json.Unmarshal(raw, &result) == nil && result.ID != "" {
		return result, nil
	}
	var problem string
	if json.Unmarshal(raw, &problem) == nil && problem != "" {
		return result, errors.New(problem)
	}
	return result, errors.New("the running Jevons service does not support calls")
}

func (s *Server) controlOwnerCall(c OwnerCallCommand, now time.Time) (result OwnerCall, err error) {
	if !CanCallOwner(c.Thread) {
		return result, errors.New("only the Jevons Overseer can call the owner")
	}
	switch c.Op {
	case "place", "status", "end":
	default:
		return result, errors.New("unknown owner call operation")
	}
	fold, err := s.callDevice()
	if err != nil {
		return result, err
	}
	err = s.padMaster(fold, func(l *session) error {
		if err := l.settleOwnerCalls(now); err != nil {
			return err
		}
		if c.Op == "end" {
			if strings.HasPrefix(c.ID, "test:") && l.device != nil && l.hasDeviceColumns("owner_call_state", "call_id", "state") {
				for row := range l.device.db.Rows(`SELECT call_id FROM owner_call_state
					WHERE call_id = ? AND state IN ('ringing', 'answered', 'in_call')`, c.ID) {
					if err := row.Err(); err != nil {
						return err
					}
					at := now.UnixMilli()
					if err := l.chat.db.Exec(`INSERT OR IGNORE INTO owner_call
						(call_id, reason, address, scheduled_at, expires_at, state)
						VALUES (?, '', '', ?, ?, 'ended')`, c.ID, at, at); err != nil {
						return err
					}
					break
				}
			}
			// What the Overseer ends is not the owner's act: an alert nobody
			// answered was not acknowledged, and an ask cut short is owed no
			// card saying it got no clear answer.
			// An ask that has come to nothing is withdrawn, card and all
			// (carded 2: its card is already answered, put away or aged out).
			if err := l.chat.db.Exec(`UPDATE owner_call SET outcome = 'cancelled'
				WHERE call_id = ? AND (mode = 'ask' AND outcome IN ('', 'unclear', 'dnd') AND carded < 2
					OR mode <> 'ask' AND outcome = '' AND state IN ('scheduled', 'ringing'))`, c.ID); err != nil {
				return err
			}
			if err := l.chat.db.Exec(`UPDATE owner_call SET state = 'ended'
				WHERE call_id = ? AND state IN ('scheduled', 'ringing', 'answered', 'in_call')`, c.ID); err != nil {
				return err
			}
		}
		if c.Op != "place" {
			for row := range l.chat.db.Rows(`SELECT call_id, state, scheduled_at, expires_at,
				mode, outcome, answer, carded, reason FROM owner_call WHERE call_id = ?`, c.ID) {
				if err := row.Err(); err != nil {
					return err
				}
				result = OwnerCall{ID: row.Text(0), State: row.Text(1), At: row.Int64(2), Expires: row.Int64(3),
					Mode: row.Text(4), Outcome: row.Text(5), Answer: row.Text(6), Reason: row.Text(8)}
				result.Outcome = callOutcome(result.Mode, result.State, result.Outcome)
				if row.Int64(7) == 1 {
					result.Card = callTopicPrefix + result.ID
				}
				if result.Mode == CallAsk {
					result.Note = CallAdvisory
				}
				return nil
			}
			return errors.New("no call with that id")
		}
		return l.placeOwnerCall(c, now, &result)
	})
	// An ended ask's card goes at once, and the result says where that left it
	// (a tap the sweep had not yet taken still counts).
	if err == nil && c.Op == "end" && result.Mode == CallAsk {
		if err := s.sweepCalls(now); err != nil {
			return result, err
		}
		c.Op = "status"
		return s.controlOwnerCall(c, now)
	}
	// An ask that has come to nothing names its card at once, not at the
	// next sweep.
	if err == nil && c.Op == "status" && result.Mode == CallAsk && result.Card == "" &&
		slices.Contains([]string{"missed", "unclear", "dnd", "declined"}, result.Outcome) {
		if err := s.sweepCalls(now); err != nil {
			return result, err
		}
		s.topics.mu.Lock()
		if _, up := s.topics.state.Context[callTopicPrefix+result.ID]; up {
			result.Card = callTopicPrefix + result.ID
		}
		s.topics.mu.Unlock()
	}
	if err == nil && c.Op == "place" && result.Mode == CallAsk {
		// A call that is never synced still becomes its card (sweepCalls).
		s.callsPending.Store(true)
	}
	return result, err
}

// callDevice is the one paired Fold, which is what a call rings.
func (s *Server) callDevice() (string, error) {
	devices, err := s.registry.Devices()
	if err != nil {
		return "", err
	}
	id := ""
	for _, candidate := range devices {
		name := strings.ToLower(candidate.Name)
		if candidate.Chat && (name == "fold" || strings.HasSuffix(name, " fold")) {
			if id != "" {
				return "", errors.New("more than one Fold is paired with chat")
			}
			id = candidate.ID
		}
	}
	if id == "" {
		return "", errors.New("no Fold is paired with chat")
	}
	return id, nil
}

// callOutcome is what a call came to, or "" while it has not.
func callOutcome(mode, state, outcome string) string {
	if outcome != "" {
		return outcome
	}
	switch {
	case state == "missed" || state == "declined":
		return state
	case mode == CallAlert && (state == "answered" || state == "in_call" || state == "ended"):
		return "acknowledged"
	case mode == CallAsk && state == "ended":
		return "unclear"
	}
	return ""
}

// The session/master lock serializes the cap check and insert on the Fold.
func (l *session) placeOwnerCall(c OwnerCallCommand, now time.Time, result *OwnerCall) error {
	reason := strings.Join(strings.Fields(c.Reason), " ")
	if reason == "" || utf8.RuneCountInString(reason) > 220 || strings.ContainsFunc(reason, unicode.IsControl) {
		return errors.New("give a call reason of 1 to 220 characters")
	}
	mode, urgency, expected := cmp.Or(c.Mode, CallTalk), cmp.Or(c.Urgency, callNormal), ""
	if urgency != callNormal && urgency != callCritical {
		return errors.New("urgency is normal or critical")
	}
	switch mode {
	case CallAlert, CallTalk:
		if len(c.Answers) > 0 {
			return errors.New("only an ask has expected answers")
		}
	case CallAsk:
		answers, err := askAnswers(reason, c.Answers)
		if err != nil {
			return err
		}
		expected = encoded(answers)
	default:
		return errors.New("mode is alert, ask or talk")
	}
	address := ""
	if c.Topic != "" {
		topic := strings.TrimPrefix(c.Topic, "topic/")
		if topic == "" || strings.ContainsAny(topic, "?#") {
			return errors.New("give a topic id")
		}
		var problem string
		address, problem = padAddress("topic/" + topic)
		if problem != "" {
			return errors.New(problem)
		}
	}
	at := c.At
	if at.IsZero() {
		at = now
	} else if mode == CallAsk {
		// Nothing wakes the caller later to read the answer.
		return errors.New("an ask cannot be scheduled: place it when the answer is wanted, or schedule an alert")
	} else if at.Before(now) || at.After(now.Add(callHorizon)) {
		return errors.New("schedule a call within the next seven days")
	}
	ms, gap, day := at.UnixMilli(), callGap.Milliseconds(), callDay.Milliseconds()
	if err := l.chat.db.Exec("DELETE FROM owner_call WHERE expires_at < ?", now.Add(-callHorizon).UnixMilli()); err != nil {
		return err
	}
	for row := range l.chat.db.Rows(`SELECT
		coalesce(sum(CASE WHEN abs(scheduled_at - ?1) < ?2 THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN abs(scheduled_at - ?1) < ?3 THEN 1 ELSE 0 END), 0),
		coalesce(sum(CASE WHEN state IN ('ringing', 'answered', 'in_call')
			AND scheduled_at <= ?4 AND expires_at + ?5 > ?1 THEN 1 ELSE 0 END), 0)
		FROM owner_call
		WHERE call_id NOT LIKE 'test:%'`, ms, gap, day, now.UnixMilli(), callMaxSession.Milliseconds()) {
		if err := row.Err(); err != nil {
			return err
		}
		switch {
		case row.Int64(2) > 0:
			return errors.New("a call is already in progress")
		case row.Int64(0) > 0:
			return errors.New("calls must be at least five minutes apart")
		case row.Int64(1) >= callsPerDay:
			return errors.New("the daily call limit is five")
		}
	}
	state := "scheduled"
	if !at.After(now) {
		state = "ringing"
	}
	*result = OwnerCall{ID: rand.Text(), State: state, At: ms, Expires: at.Add(callWindow).UnixMilli(), Mode: mode}
	if mode == CallAsk {
		result.Note = CallAdvisory
	}
	return l.chat.db.Exec(`INSERT INTO owner_call
		(call_id, reason, address, scheduled_at, expires_at, state, mode, urgency, expected)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, result.ID, reason, address, ms, result.Expires, state, mode, urgency, expected)
}

// Pad and service each own their facts. The service retains the pad's last
// state even after that device's replica is replaced.
func (l *session) settleOwnerCalls(now time.Time) error {
	if l.device != nil && l.hasDeviceColumns("owner_call_state", "call_id", "state") {
		type outcome struct{ id, state string }
		var got []outcome
		for row := range l.device.db.Rows("SELECT call_id, state FROM owner_call_state WHERE call_id NOT LIKE 'test:%'") {
			if err := row.Err(); err != nil {
				return err
			}
			got = append(got, outcome{row.Text(0), row.Text(1)})
		}
		for _, call := range got {
			switch call.state {
			case "ringing", "answered", "in_call", "ended", "declined", "missed":
			default:
				continue
			}
			if err := l.chat.db.Exec(`UPDATE owner_call SET state = ?
				WHERE call_id = ? AND state <> ?
				AND (state IN ('scheduled', 'ringing')
					OR state = 'answered' AND ? IN ('in_call', 'ended')
					OR state = 'in_call' AND ? = 'ended'
					OR state = 'missed' AND ? IN ('declined', 'answered', 'in_call', 'ended'))`,
				call.state, call.id, call.state, call.state, call.state, call.state); err != nil {
				return err
			}
		}
	}
	if l.device != nil && l.hasDeviceColumns("owner_call_state", "call_id", "missed_shown") {
		for row := range l.device.db.Rows("SELECT call_id FROM owner_call_state WHERE missed_shown = 1") {
			if err := row.Err(); err != nil {
				return err
			}
			if err := l.chat.db.Exec("UPDATE owner_call SET missed_shown = 1 WHERE call_id = ? AND missed_shown = 0", row.Text(0)); err != nil {
				return err
			}
		}
	}
	if err := l.settleCallAnswers(now); err != nil {
		return err
	}
	return l.chat.db.Exec(`UPDATE owner_call SET state = 'missed'
		WHERE state IN ('scheduled', 'ringing') AND expires_at <= ?`, now.UnixMilli())
}

// settleCallAnswers takes what the pad says an ask came to. A test ask is
// placed on the pad alone: its row is made here so that a missed or unclear
// one becomes a card as a real one does.
func (l *session) settleCallAnswers(now time.Time) error {
	if l.device == nil || !l.hasDeviceColumns("owner_call_state", "call_id", "outcome", "answer", "mode", "reason", "expected") {
		return nil
	}
	type said struct{ id, state, outcome, answer, reason, expected string }
	var got []said
	for row := range l.device.db.Rows(`SELECT call_id, state, outcome, answer, reason, expected
		FROM owner_call_state WHERE mode = 'ask'`) {
		if err := row.Err(); err != nil {
			return err
		}
		got = append(got, said{row.Text(0), row.Text(1), row.Text(2), row.Text(3), row.Text(4), row.Text(5)})
	}
	at := now.UnixMilli()
	for _, call := range got {
		if strings.HasPrefix(call.id, "test:") {
			switch call.state {
			case "ended", "declined", "missed":
			default:
				continue
			}
			if err := l.chat.db.Exec(`INSERT OR IGNORE INTO owner_call
				(call_id, reason, address, scheduled_at, expires_at, state, missed_shown, mode, expected)
				VALUES (?, ?, '', ?, ?, ?, 1, 'ask', ?)`, call.id, call.reason, at, at, call.state, call.expected); err != nil {
				return err
			}
		}
		switch call.outcome {
		case "confirmed", "unclear", "dnd":
		default:
			continue
		}
		answer := ""
		if call.outcome == "confirmed" {
			answer = call.answer
			if utf8.RuneCountInString(answer) > callHeardRunes {
				call.outcome, answer = "unclear", ""
			}
		}
		// (An answer confirmed as the Overseer ended the call still counts.)
		if err := l.chat.db.Exec(`UPDATE owner_call SET outcome = ?, answer = ?
			WHERE call_id = ? AND mode = 'ask' AND outcome <> ?
			AND (outcome IN ('', 'unclear', 'dnd') OR outcome = 'cancelled' AND ? = 'confirmed')`,
			call.outcome, answer, call.id, call.outcome, call.outcome); err != nil {
			return err
		}
		if l.callsChanged != nil {
			l.callsChanged()
		}
	}
	return nil
}
