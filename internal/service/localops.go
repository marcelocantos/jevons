// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// LocalRequest is one request on the notice socket (serveNotice): exactly one
// of its parts is set. Each part is a capability the running service offers
// to processes of the owner's on this Mac.
type LocalRequest struct {
	NoticeChange
	Location   *LocationCommand   `json:",omitempty"`
	Applet     *AppletCommand     `json:",omitempty"`
	Practice   json.RawMessage    `json:",omitempty"`
	Memory     *MemoryCommand     `json:",omitempty"`
	StepUp     *StepUpCommand     `json:",omitempty"`
	OwnerCall  *OwnerCallCommand  `json:",omitempty"`
	Open       *OpenCommand       `json:",omitempty"`
	PadView    *PadViewCommand    `json:",omitempty"`
	CameraLook *CameraLookCommand `json:",omitempty"`
	Outbound   *OutboundCommand   `json:",omitempty"`
	State      *StateCommand      `json:",omitempty"`
	Presence   *PresenceCommand   `json:",omitempty"`
	Why        *WhyCommand        `json:",omitempty"`
	Heard      *HeardCommand      `json:",omitempty"`
}

// LocalOps is every operation the socket accepts: by the part of
// LocalRequest that carries it, the values its Op takes ("" for a part with
// no Op). TestLocalOpsAreWhatTheSocketAccepts holds this to the parts and to
// the handlers' own cases, and the jevons command's tool ratchet holds every
// one of them to an agent tool or a written reason for none.
var LocalOps = map[string][]string{
	"NoticeChange": {"raise", "clear"},
	"Location":     {"share", "status", "stop"},
	"Applet":       {"list", "put", "get", "remove", "start", "stop", "set", "poke", "show", "hide"},
	"Practice":     {""},
	"Memory":       {""},
	"StepUp":       {"request", "status", "redeem", "cancel", "keys", "forget", "pairings", "trust"},
	"OwnerCall":    {"place", "status", "end"},
	"Open":         {"open", "ask", "show", "status"},
	"PadView":      {""},
	"CameraLook":   {""},
	"Outbound":     {"propose", "revise", "withdraw", "status", "list", "approvers", "approvers-signed", "approvers-asked", "nicknames", "nickname", "nickname-remove"},
	"State":        {"messages", "topics", "devices", "bundles"},
	"Presence":     {""},
	"Why":          {""},
	"Heard":        {""},
}

// StateCommand asks what a pad's replica holds, by a named view: messages
// (the conversation, newest last), topics, devices (the pairings the pad is
// told of) or bundles (what the service serves it). Device is a pairing id,
// name or node; "" is the pad used most recently. Limit is how many rows,
// at most stateMaxRows.
type StateCommand struct {
	Op, Device string
	Limit      int `json:",omitempty"`
}

// StateView is a view's answer: its rows, each a column-to-value map of the
// columns the view names and no others.
type StateView struct {
	View     string           `json:"view"`
	DeviceID string           `json:"device_id"`
	Device   string           `json:"device"`
	Rows     []map[string]any `json:"rows"`
	// Cut says there were more rows than the limit, or a text was shortened.
	Cut bool `json:"cut,omitempty"`
}

const (
	stateDefaultRows = 20
	stateMaxRows     = 200
	// The most of one text a row carries.
	stateTextBytes = 4000
)

// stateViews is each view's query. Each names its columns: no view reads a
// table of where anyone is (location_*, near_home_note, practice_fact, car_*),
// and the topic view leaves out the topics about it, a topic's secret, and
// the cards of approvals and messages, whose ids are their requesters'.
var stateViews = map[string]struct {
	query   string
	columns []string
	newest  bool // the query reads newest first; the rows are put back in order
}{
	"messages": {`SELECT position, sender, at, text, edited, item_id FROM message WHERE thread_id = ? ORDER BY position DESC LIMIT ?`,
		[]string{"position", "sender", "at", "text", "edited", "item_id"}, true},
	"topics": {`SELECT id, title, state, badge, summary, ask, detail, repo, kind, severity, notice_kind, revision, snoozed_until, raised_at, specialist_problem,
	 (SELECT coalesce(group_concat(reason, ', and '), '') FROM hold WHERE hold.topic = topic.id AND (hold.until = 0 OR hold.until > unixepoch() * 1000)) FROM topic
	 WHERE id NOT LIKE 'context:location%' AND id NOT LIKE 'context:nearhome%' AND id NOT LIKE 'context:practice%' AND id NOT LIKE 'context:private%'
	 AND id NOT LIKE 'context:stepup/%' AND id NOT LIKE 'context:outbound/%'
	 ORDER BY ord LIMIT ?`,
		[]string{"id", "title", "state", "badge", "summary", "ask", "detail", "repo", "kind", "severity", "notice_kind", "revision", "snoozed_until", "raised_at", "specialist_problem", "held"}, false},
	"devices": {`SELECT id, name, self FROM paired_device ORDER BY id LIMIT ?`, []string{"id", "name", "self"}, false},
	"bundles": {`SELECT 'bundle', hash, at, NULL FROM served_bundle UNION ALL SELECT 'apk', rev, published, version FROM served_apk LIMIT ?`,
		[]string{"kind", "revision", "at", "version"}, false},
}

// stateText is a column's text as a view shows it: redacted (redact.go),
// with no link to this service's own live location host (relay, "" for none
// but the usual one), and cut at stateTextBytes.
func stateText(column, text, relay string) (string, bool) {
	if relay != "" {
		text = redactRelay(relay).apply(text)
	}
	text = redactField(column, text)
	if len(text) <= stateTextBytes {
		return text, false
	}
	cut := stateTextBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…", true
}

func (s *Server) controlState(c StateCommand, now time.Time) (StateView, error) {
	view, ok := stateViews[c.Op]
	if !ok {
		return StateView{}, errors.New("expected a view: messages, topics, devices or bundles")
	}
	limit := c.Limit
	if limit <= 0 {
		limit = stateDefaultRows
	}
	limit = min(limit, stateMaxRows)
	dev, err := s.openDevice(c.Device, now)
	if err != nil {
		return StateView{}, err
	}
	relay := redactHost(s.config.LocationRelay)
	out := StateView{View: c.Op, DeviceID: dev.ID, Device: dev.Name, Rows: []map[string]any{}}
	args := []any{limit + 1}
	if c.Op == "messages" {
		args = []any{s.config.Thread, limit + 1}
	}
	read := func(db linkDB, _ *session) error {
		for r := range db.Rows(view.query, args...) {
			if err := r.Err(); err != nil {
				return err
			}
			if len(out.Rows) == limit {
				out.Cut = true
				break
			}
			row := map[string]any{}
			for i, name := range view.columns {
				switch v := r.Value(i); v := v.(type) {
				case nil:
				case string:
					text, cut := stateText(name, v, relay)
					row[name], out.Cut = text, out.Cut || cut
				case []byte:
					// No view names a blob column; one that is read as one
					// is not shown.
				default:
					row[name] = v
				}
			}
			out.Rows = append(out.Rows, row)
		}
		return nil
	}
	if !s.readDeviceChat(dev, read) {
		return StateView{}, fmt.Errorf("could not read %s's replica: it may not have synced with this service", dev.Name)
	}
	if view.newest {
		for i, j := 0, len(out.Rows)-1; i < j; i, j = i+1, j-1 {
			out.Rows[i], out.Rows[j] = out.Rows[j], out.Rows[i]
		}
	}
	return out, nil
}

// State asks the service running at root for a view of a pad's replica.
func State(root string, c StateCommand) (StateView, error) {
	var raw json.RawMessage
	if err := localRequest(root, LocalRequest{State: &c}, &raw); err != nil {
		return StateView{}, err
	}
	var view StateView
	if json.Unmarshal(raw, &view) == nil && view.View != "" {
		return view, nil
	}
	var problem string
	if json.Unmarshal(raw, &problem) == nil && problem != "" {
		if strings.Contains(problem, "source slug") {
			// A service before state views reads the request as a notice.
			return StateView{}, errors.New("the running Jevons service does not answer state views yet (it predates them)")
		}
		return StateView{}, errors.New(problem)
	}
	return StateView{}, errors.New("the running Jevons service does not answer state views (it predates them)")
}
