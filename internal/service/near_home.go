// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"time"
)

// "Tell my wife when I'm 5 minutes from home" (docs/design/near-home.md).
//
// The owner says it at the phone. The phone writes that it is watching
// (near_home_watch) and, once, how the watch ended (near_home_end): near
// home, cancelled, arrived, and so on. It judges the distance itself, and
// no position leaves it. This service reacts to those two facts:
//
//   - it keeps each watch and its outcome in a file of its own, and shows
//     them to every device (near_home_note in each chat database), with
//     the exact words she will get;
//   - when the phone says the owner is near home, it has the Signal sender
//     send her the one compiled note, once, and records what became of it.
//
// Nothing else makes a note go. There is no command for one on this Mac
// and no row an agent or another pad can write to start one: a watch
// counts only from the configured phone (Config.LocationDevice), which
// writes it only on the owner's words there (nearhome.luau).
// nearHomeWordsFor is what she is sent, naming the owner as
// Config.NearHomeName gives them. With no name it is in the owner's own
// voice, as the note comes from their own account. The Signal sender
// holds the same words, compiled in, and sends its own: this copy is what
// the owner is shown, and its hash goes with each request so the sender
// refuses if they differ.
func nearHomeWordsFor(name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return "I am about 5 minutes from home."
	}
	return name + " is about 5 minutes from home."
}

const (
	// A watch ends by itself after this long. Words said in the car are
	// about this drive, and must not send a note on some later one.
	nearHomeLongest = 4 * time.Hour
	// The phone said "near home" this long ago at most, by its clock and
	// this Mac's. A phone that was out of reach does not send late.
	nearHomeFresh = 2 * time.Minute
	// A phone's clock may run this far ahead of the Mac's.
	nearHomeSkew = time.Minute
	// Notes sent in any 24 hours. The Signal sender counts too, on its own.
	nearHomeLimit = 3
	// An ended watch stays listed this long.
	nearHomeKept = time.Hour

	nearHomeNear      = "near"
	nearHomeCancelled = "cancelled"
	nearHomeExpired   = "expired"
	nearHomeRefused   = "refused"

	nearHomeNotHers    = "Choose your wife at the Mac first. It is a one-time step."
	nearHomeNotShown   = "Choose your wife at the Mac again. She was chosen before this note existed."
	nearHomeWording    = "The Mac's Signal sender has different words for this note. Update it."
	nearHomeUnsure     = "The note may not have reached her. Check your chat with her."
	nearHomeLate       = "Your phone could not reach the Mac in time, so she was not told."
	nearHomeTooMany    = "You have had her told three times in 24 hours, the most allowed."
	nearHomeNoSender   = "Signal sender unavailable on the Mac."
	nearHomeUnsaved    = "The Mac could not save the request, so she was not told."
	nearHomeNotPhone   = "Only your words at your phone can have her told."
	nearHomeKeyChanged = "Her Signal safety number changed. Check it with her, then choose her again at the Mac."
)

// How the watching phone may say a watch ended, besides near home. Any
// device may cancel one.
var nearHomeEnds = map[string]bool{
	nearHomeNear: true, nearHomeCancelled: true, "arrived": true, nearHomeExpired: true,
	"home": true, "interrupted": true, "blocked": true,
}

type nearHomeNote struct {
	Device  string `json:"device"`
	ArmedAt int64  `json:"armed_at"`
	Expires int64  `json:"expires"`
	EndedAt int64  `json:"ended_at,omitempty"`
	Reason  string `json:"reason,omitempty"`
	EndedBy string `json:"ended_by,omitempty"`
	// What the Signal sender said when asked, at arming, whether it would send:
	// words for the owner, or nothing when it would or has not answered.
	Warning string `json:"warning,omitempty"`
	// The one send, present from the moment it is decided.
	Send *signalDelivery `json:"send,omitempty"`
}

type nearHome struct {
	path string // "" keeps it in memory
	// words is the note (nearHomeWordsFor), fixed when the service starts.
	words string
	// By the id the phone gave the watch.
	Notes map[string]nearHomeNote `json:"notes"`
	// When each note of the last 24 hours was handed to the sender. Kept
	// apart from Notes, which forget a watch an hour after it ends.
	Sent []int64 `json:"sent,omitempty"`
}

type nearHomeRow struct {
	ID       string
	At, Ends int64
	Reason   string
}

func nearHomeHash(words string) string {
	sum := sha256.Sum256([]byte(words))
	return hex.EncodeToString(sum[:])
}

func (n *nearHome) open(path string, now time.Time) error {
	n.path, n.Notes = path, map[string]nearHomeNote{}
	if n.words == "" {
		n.words = nearHomeWordsFor("")
	}
	if path == "" {
		return nil
	}
	if err := readPrivate(path, n); err != nil && !os.IsNotExist(err) {
		return err
	}
	if n.Notes == nil {
		n.Notes = map[string]nearHomeNote{}
	}
	// A send this service did not see finish may or may not have gone.
	// It is never tried again.
	unsure := false
	for id, note := range n.Notes {
		if d := note.Send; d != nil && d.FinishedAt == 0 {
			d.Problem, d.FinishedAt = nearHomeUnsure, now.UnixMilli()
			n.Notes[id] = note
			unsure = true
		}
	}
	if unsure {
		return n.save()
	}
	return nil
}

func (n *nearHome) save() error {
	if n.path == "" {
		return nil
	}
	return save(n.path, n)
}

// noteNearHome takes one device's rows: its watches and the ends it wrote.
// It says whether what the devices are shown changed. changed is called
// when the sender has answered. The first statement of a watch and the
// first end of it stand; no later row changes either.
func (s *sharedLocation) noteNearHome(device string, watches, ends []nearHomeRow, now time.Time, changed func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := &s.near
	nowMs := now.UnixMilli()
	shown := false
	for _, w := range watches {
		if _, known := n.Notes[w.ID]; known {
			continue
		}
		if !locationID.MatchString(w.ID) || w.Ends <= w.At || w.Ends-w.At > nearHomeLongest.Milliseconds() ||
			w.At > nowMs+nearHomeSkew.Milliseconds() || w.Ends+nearHomeKept.Milliseconds() <= nowMs {
			continue
		}
		note := nearHomeNote{Device: device, ArmedAt: w.At, Expires: w.Ends}
		if s.authorize == nil || s.authorize(device, locationCreate{}, false) != nil {
			// Shown as refused so the pad that wrote it can say why. It can
			// never send: only an unended watch does.
			note.EndedAt, note.Reason, note.EndedBy = nowMs, nearHomeRefused, "service"
		} else if s.sendSignal != nil && s.near.path != "" {
			go s.checkNearHome(w.ID, changed)
		}
		n.Notes[w.ID] = note
		shown = true
	}
	for _, e := range ends {
		note, known := n.Notes[e.ID]
		if !known || note.EndedAt != 0 || e.At <= 0 || !nearHomeEnds[e.Reason] {
			continue
		}
		if e.Reason != nearHomeCancelled && device != note.Device {
			continue // only the watching phone knows where it is
		}
		note.EndedAt, note.Reason, note.EndedBy = e.At, e.Reason, device
		if e.Reason == nearHomeNear {
			note.Send = s.decideNearHome(e.ID, note, nowMs)
		}
		n.Notes[e.ID] = note
		shown = true
		if d := note.Send; d != nil && d.FinishedAt == 0 {
			go s.sendNearHome(e.ID, changed)
		}
	}
	for id, note := range n.Notes {
		switch {
		case note.EndedAt == 0 && note.Expires <= nowMs:
			note.EndedAt, note.Reason, note.EndedBy = note.Expires, nearHomeExpired, "service"
			n.Notes[id] = note
			shown = true
		case note.Expires+nearHomeKept.Milliseconds() <= nowMs && (note.Send == nil || note.Send.FinishedAt != 0):
			delete(n.Notes, id)
			shown = true
		}
	}
	if shown {
		s.version++
		s.notify()
		if err := n.save(); err != nil {
			log.Printf("near home: %v", err)
		}
	}
	return shown
}

// decideNearHome says what becomes of the one send for a watch the phone
// has just ended as near home: an attempt still to make (no problem, not
// finished), or why there is none. The attempt is on disk before this
// returns it, so a crash after Signal has the note cannot cause a second.
// The caller holds s.mu and has not yet stored the note.
func (s *sharedLocation) decideNearHome(id string, note nearHomeNote, nowMs int64) *signalDelivery {
	n := &s.near
	d := &signalDelivery{AttemptedAt: nowMs}
	n.Sent = slices.DeleteFunc(n.Sent, func(at int64) bool { return nowMs-at >= (24 * time.Hour).Milliseconds() })
	switch {
	case note.EndedAt < note.ArmedAt || note.EndedAt > note.Expires ||
		note.EndedAt > nowMs+nearHomeSkew.Milliseconds() || nowMs-note.EndedAt > nearHomeFresh.Milliseconds():
		d.Problem = nearHomeLate
	case s.sendSignal == nil || n.path == "":
		d.Problem = nearHomeNoSender
	case s.authorize == nil || s.authorize(note.Device, locationCreate{}, false) != nil:
		d.Problem = nearHomeNotPhone // unpaired or replaced since it was armed
	case len(n.Sent) >= nearHomeLimit:
		d.Problem = nearHomeTooMany
	}
	if d.Problem == "" {
		n.Sent = append(n.Sent, nowMs)
		note.Send = d
		n.Notes[id] = note
		if err := n.save(); err != nil {
			log.Printf("near home: cannot record the attempt: %v", err)
			n.Sent = n.Sent[:len(n.Sent)-1]
			d.Problem = nearHomeUnsaved
		}
	}
	if d.Problem != "" {
		d.FinishedAt = nowMs
	}
	return d
}

func nearHomeRequest(id, words string, check bool) []byte {
	request := record{"template": "near_home", "recipient": signalWife, "id": id, "words_sha256": nearHomeHash(words)}
	if check {
		request["check"] = true
	}
	body, _ := json.Marshal(request)
	return body
}

// No lock is held over the sender's network calls.
func (s *sharedLocation) sendNearHome(id string, changed func()) {
	// The sender bounds prepare and submit at 30s each. Allow another
	// phase for opening, closing and auditing the store.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	out, err := s.sendSignal(ctx, nearHomeRequest(id, s.near.words, false))
	cancel()
	problem := nearHomeProblem(out, err, nearHomeUnsure)
	s.mu.Lock()
	if note, ok := s.near.Notes[id]; ok && note.Send != nil {
		note.Send.Problem, note.Send.FinishedAt = problem, time.Now().UnixMilli()
		s.version++
		if err := s.near.save(); err != nil {
			log.Printf("near home: cannot record the result: %v", err)
		}
	}
	s.mu.Unlock()
	s.notify()
	if changed != nil {
		changed()
	}
}

// Asked once, when the watch is armed: would the note be sent now? It
// sends nothing. An answer that says she is not chosen is shown at once,
// not at the moment she should have been told.
func (s *sharedLocation) checkNearHome(id string, changed func()) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	out, err := s.sendSignal(ctx, nearHomeRequest(id, s.near.words, true))
	cancel()
	// No answer is not a warning: the send itself will say.
	warning := nearHomeProblem(out, err, "")
	if string(bytes.TrimSpace(out)) == `"ready"` {
		warning = ""
	}
	s.mu.Lock()
	note, ok := s.near.Notes[id]
	if ok = ok && note.EndedAt == 0 && note.Warning != warning; ok {
		note.Warning = warning
		s.near.Notes[id] = note
		s.version++
		if err := s.near.save(); err != nil {
			log.Printf("near home: %v", err)
		}
	}
	s.mu.Unlock()
	if ok {
		s.notify()
		if changed != nil {
			changed()
		}
	}
}

// nearHomeProblem says what became of a request to the sender, in words
// for the owner. The sender's output and errors are never passed on.
func nearHomeProblem(out []byte, err error, unsure string) string {
	if err == nil && string(bytes.TrimSpace(out)) == `"sent"` {
		return ""
	}
	if os.IsNotExist(err) || os.IsPermission(err) {
		return nearHomeNoSender
	}
	var response struct {
		Refused string `json:"refused"`
	}
	if json.Unmarshal(out, &response) != nil {
		return unsure
	}
	switch response.Refused {
	case "limit":
		return nearHomeTooMany
	// A sender from before the note existed calls the request malformed.
	case "no_policy", "untrusted_policy", "invalid_policy", "recipient", "malformed":
		return nearHomeNotHers
	case "not_approved":
		return nearHomeNotShown
	case "wording":
		return nearHomeWording
	case "identity_changed":
		return nearHomeKeyChanged
	case "unavailable":
		return "The Mac could not reach Signal."
	case "duplicate", "":
		return unsure
	default:
		return "Signal refused this note."
	}
}

// takeNearHome reads this pad's watch and end rows into the shared facts.
// The caller holds l.mu.
func (l *session) takeNearHome(now time.Time) (bool, error) {
	if l.user != nil && !l.user.dev.Chat {
		return false, nil
	}
	read := func(table, sql string) ([]nearHomeRow, error) {
		var rows []nearHomeRow
		if !l.hasTable(l.device, table) {
			return nil, nil
		}
		for row := range l.device.db.Rows(sql) {
			if err := row.Err(); err != nil {
				return nil, err
			}
			rows = append(rows, nearHomeRow{ID: row.Text(0), At: row.Int64(1), Ends: row.Int64(2), Reason: row.Text(3)})
		}
		return rows, nil
	}
	watches, err := read("near_home_watch", "SELECT arm_id, armed_at, expires_at, '' FROM near_home_watch")
	if err != nil {
		return false, err
	}
	ends, err := read("near_home_end", "SELECT arm_id, at, 0, reason FROM near_home_end")
	if err != nil {
		return false, err
	}
	return l.location.noteNearHome(l.deviceID(), watches, ends, now, l.locationChanged), nil
}

// nearHomeWords is the note, fixed when the service starts, so it is read
// without the lock.
func (s *sharedLocation) nearHomeWords() string { return s.near.words }

func (s *sharedLocation) nearHomeSnapshot() map[string]nearHomeNote {
	s.mu.Lock()
	defer s.mu.Unlock()
	notes := make(map[string]nearHomeNote, len(s.near.Notes))
	for id, note := range s.near.Notes {
		if note.Send != nil {
			d := *note.Send
			note.Send = &d
		}
		notes[id] = note
	}
	return notes
}

// writeNearHome writes every watch to this pad's chat database, each by
// its id, and removes the forgotten ones. The caller holds l.mu.
func (l *session) writeNearHome() error {
	if !l.hasTable(l.chat, "near_home_note") {
		return nil
	}
	notes := l.location.nearHomeSnapshot()
	var forgotten []string
	for row := range l.chat.db.Rows("SELECT arm_id FROM near_home_note") {
		if err := row.Err(); err != nil {
			return err
		}
		if _, ok := notes[row.Text(0)]; !ok {
			forgotten = append(forgotten, row.Text(0))
		}
	}
	for _, id := range forgotten {
		if err := l.chat.db.Exec("DELETE FROM near_home_note WHERE arm_id = ?", id); err != nil {
			return err
		}
	}
	for id, note := range notes {
		var attempted, finished int64
		problem := ""
		if d := note.Send; d != nil {
			attempted, finished, problem = d.AttemptedAt, d.FinishedAt, d.Problem
		}
		if err := l.chat.db.Exec(`INSERT INTO near_home_note (arm_id, device_id, words, armed_at, expires_at, ended_at, reason, warning, attempted_at, finished_at, problem)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(arm_id) DO UPDATE SET ended_at = excluded.ended_at, reason = excluded.reason, warning = excluded.warning,
				attempted_at = excluded.attempted_at, finished_at = excluded.finished_at, problem = excluded.problem
			WHERE excluded.ended_at != near_home_note.ended_at OR excluded.reason != near_home_note.reason OR excluded.warning != near_home_note.warning
				OR excluded.attempted_at != near_home_note.attempted_at OR excluded.finished_at != near_home_note.finished_at OR excluded.problem != near_home_note.problem`,
			id, note.Device, l.location.nearHomeWords(), note.ArmedAt, note.Expires, note.EndedAt, note.Reason, note.Warning, attempted, finished, problem); err != nil {
			return err
		}
	}
	return nil
}

// A watch and its outcome are a topic on every device: what she will be
// told while it waits, and afterwards whether she was.
func (s *sharedLocation) projectNearHome(feed *topicFeed) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := map[string]contextTopic{}
	for id, note := range s.near.Notes {
		c := contextTopic{Title: "Note to your wife", Badge: "Nearly home", Purpose: "work", Action: "nearhome:" + id, Raised: note.ArmedAt, Kind: noticeState, Revision: cmp.Or(note.Warning, "waiting"),
			Summary: "She will be told when you are about 5 minutes from home: “" + s.near.words + "”"}
		if note.Warning != "" {
			c.Summary = "As things stand she will not be told. " + note.Warning
		}
		name := "context:nearhome/" + id
		if note.EndedAt != 0 {
			// The owner cancelling their own watch needs no attention.
			if note.Reason == nearHomeCancelled && note.Send == nil {
				continue
			}
			name += "/ended"
			c.Purpose, c.Raised = "result", note.EndedAt
			c.Title, c.Badge, c.Summary = nearHomeOutcome(note, s.near.words)
			c.Kind, c.Revision = noticeEvent, c.Badge
		}
		items[name] = c
	}
	return feed.replaceContext("context:nearhome/", true, items)
}

// nearHomeOutcome is an ended watch in the owner's words: title, badge and
// what happened.
func nearHomeOutcome(note nearHomeNote, words string) (title, badge, summary string) {
	if d := note.Send; d != nil {
		switch {
		case d.FinishedAt == 0:
			return "Telling your wife", "Sending", "Sending: “" + words + "”"
		case d.Problem == "":
			return "Your wife was told", "Sent", "Sent: “" + words + "”"
		default:
			return "Your wife was not told", "Not sent", d.Problem
		}
	}
	title, badge = "Note to your wife is off", "Off"
	switch note.Reason {
	case nearHomeCancelled:
		summary = "You cancelled it. She was not told."
	case "arrived":
		summary = "You were home before it could go. She was not told."
	case "home":
		summary = "You were already home. She was not told."
	case nearHomeExpired:
		summary = "You were not near home within four hours. She was not told."
	case "interrupted":
		summary = "Your phone stopped watching. She was not told."
	case "blocked":
		summary = "Your phone could not use its location. She was not told."
	case nearHomeRefused:
		summary = nearHomeNotPhone
	default:
		summary = "She was not told."
	}
	return title, badge, summary
}

// The next time a watch ends by itself or is forgotten, for the service's
// alarm, or at when that is sooner.
func (s *sharedLocation) nextNearHome(at int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, note := range s.near.Notes {
		next := note.Expires
		if note.EndedAt != 0 {
			next += nearHomeKept.Milliseconds()
		}
		if at == 0 || next < at {
			at = next
		}
	}
	return at
}
