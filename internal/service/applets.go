// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Applets (docs/design/applets.md): small Luau programs an agent hands the
// pad, kept by name in the service's library and copied into every chat
// master as `applet` rows. The pad runs one in a sandbox of its own while
// the agent wants it running or its sheet is up, and reports how it stands
// in its own `applet_status` rows. Commands arrive over the local notice
// socket (`jevons applet ...`); the network listener has no route for them.

// AppletCommand is one local tool's change to one applet, or a read.
type tickerClock struct {
	Revision, Origin, Paused int64
	Stop                     bool
	Sound                    string
}

type AppletCommand struct {
	clock  *tickerClock
	Op     string                     `json:"op"`
	Name   string                     `json:"name,omitempty"`
	Title  string                     `json:"title,omitempty"`
	About  string                     `json:"about,omitempty"`
	Source string                     `json:"source,omitempty"`
	State  map[string]json.RawMessage `json:"state,omitempty"`
	Keys   []string                   `json:"keys,omitempty"`
	Device *string                    `json:"device,omitempty"`
	Show   bool                       `json:"show,omitempty"`
}

// AppletInfo is what `jevons applet list` and `get` answer.
type AppletInfo struct {
	Name      string          `json:"name"`
	Title     string          `json:"title"`
	About     string          `json:"about,omitempty"`
	Hash      string          `json:"hash"`
	UpdatedAt int64           `json:"updated_at"`
	Running   bool            `json:"running"`
	State     json.RawMessage `json:"state"`
	StateAt   int64           `json:"state_at"`
	ShownAt   int64           `json:"shown_at,omitempty"`
	HiddenAt  int64           `json:"hidden_at,omitempty"`
	Device    string          `json:"device,omitempty"`
	Source    string          `json:"source,omitempty"`
	Pads      []AppletPad     `json:"pads,omitempty"`
}

// AppletPad is one connected pad's own report of an applet.
type AppletPad struct {
	Device  string          `json:"device"`
	Hash    string          `json:"hash"`
	Running bool            `json:"running"`
	Shown   bool            `json:"shown"`
	Status  json.RawMessage `json:"status,omitempty"`
	Problem string          `json:"problem,omitempty"`
	// The owner stopped it on this pad since the agent last started it.
	Stopped bool `json:"stopped_by_owner,omitempty"`
	stopped int64
	At      int64 `json:"at"`
}

const (
	maxAppletSource = 32 << 10 // fits the socket's request limit after JSON escaping
	maxAppletState  = 4 << 10
	maxAppletAbout  = 1024
	maxAppletTitle  = 80
	maxAppletDevice = 64
	maxAppletLabel  = 40
	maxAppletRuns   = 8 // of one applet at once
	// A pad's problem as `list` shows it; the pad keeps its own to 500 bytes.
	maxAppletProblem = 1024
)

// NAME, or NAME/RUN: one of several runs of NAME at once. A run is a row of
// its own (state, start, topic and pad reports) with NAME's title, about and
// source. Starting it makes the row and stopping it takes the row away.
var appletName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}(/[a-z0-9][a-z0-9_-]{0,47})?$`)
var appletKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,47}$`)

// clipText cuts s to at most n bytes of valid UTF-8.
func clipText(s string, n int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func oneLine(s string, max int) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && len(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (c AppletCommand) validate() error {
	switch c.Op {
	case "list":
		if c.Name != "" {
			return errors.New("list takes no name")
		}
		return nil
	case "put", "get", "remove", "start", "stop", "set", "poke", "show", "hide":
	default:
		return errors.New("expected put, get, list, remove, start, stop, set, poke, show or hide")
	}
	if !appletName.MatchString(c.Name) {
		return errors.New("expected an applet name: a lowercase letter, then up to 47 lowercase letters, digits, - or _ (NAME/RUN for one of several runs)")
	}
	if c.Op == "put" && strings.Contains(c.Name, "/") {
		return errors.New("put takes the applet's own name; its runs share the source")
	}
	if c.Op == "put" {
		if c.Title == "" || !oneLine(c.Title, maxAppletTitle) {
			return fmt.Errorf("expected a one-line title of 1 to %d bytes", maxAppletTitle)
		}
		if !utf8.ValidString(c.About) || len(c.About) > maxAppletAbout || strings.ContainsRune(c.About, 0) {
			return fmt.Errorf("about must fit in %d bytes without NUL", maxAppletAbout)
		}
		if strings.TrimSpace(c.Source) == "" || len(c.Source) > maxAppletSource || !utf8.ValidString(c.Source) || strings.ContainsRune(c.Source, 0) {
			return fmt.Errorf("expected Luau source of 1 to %d bytes", maxAppletSource)
		}
	} else if c.Title != "" || c.About != "" || c.Source != "" {
		return errors.New("only put takes a title, about or source")
	}
	for k, v := range c.State {
		if !appletKey.MatchString(k) || !json.Valid(v) {
			return fmt.Errorf("state key %q needs a name and a JSON value", k)
		}
	}
	if raw := c.State["label"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		var label string
		if json.Unmarshal(raw, &label) != nil || label == "" || !oneLine(label, maxAppletLabel) {
			return fmt.Errorf("label is one line of 1 to %d bytes", maxAppletLabel)
		}
	}
	if raw := c.State["sound"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		id, err := soundID(raw)
		if err != nil {
			return err
		}
		c.State["sound"] = id
	}
	if len(c.State) > 0 && c.Op != "start" && c.Op != "set" && c.Op != "show" {
		return errors.New("only start, set and show take state")
	}
	for _, k := range c.Keys {
		if !appletKey.MatchString(k) {
			return fmt.Errorf("bad state key %q", k)
		}
	}
	if (len(c.Keys) > 0) != (c.Op == "poke") {
		return errors.New("poke takes one or more state keys, and nothing else does")
	}
	if c.Device != nil && (c.Op != "start" && c.Op != "show" || !oneLine(*c.Device, maxAppletDevice)) {
		return fmt.Errorf("only start and show aim at a device, by a one-line name of up to %d bytes", maxAppletDevice)
	}
	if c.Show && c.Op != "start" {
		return errors.New("only start takes --show")
	}
	return nil
}

// appletBook is the library: the service's applets.db, or memory in the lab.
type appletBook struct {
	db *sqlpipe.Database
}

func openAppletBook(root string) (*appletBook, error) {
	path := ":memory:"
	if root != "" {
		path = filepath.Join(root, "applets.db")
	}
	db, err := openServiceDB(path, appletDDL)
	if err != nil {
		return nil, err
	}
	return &appletBook{db: db}, nil
}

func (b *appletBook) close() error { return b.db.Close() }

const appletColumns = "SELECT name, title, about, source, hash, updated_at, running, state, state_at, shown_at, hidden_at, device, started_at FROM applet"

type appletRow struct {
	Name, Title, About, Source, Hash, State, Device  string
	UpdatedAt, StateAt, ShownAt, HiddenAt, StartedAt int64
	Running                                          bool
}

// title is what the owner sees it called: its label, when the agent gave one.
func (r appletRow) title() string {
	var state struct{ Label string }
	if json.Unmarshal([]byte(r.State), &state) == nil && state.Label != "" {
		return state.Label
	}
	return r.Title
}

func (b *appletBook) rows(where string, args ...any) ([]appletRow, error) {
	var out []appletRow
	for r := range b.db.Rows(appletColumns+" "+where+" ORDER BY pk", args...) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		out = append(out, appletRow{
			Name: r.Text(0), Title: r.Text(1), About: r.Text(2), Source: r.Text(3), Hash: r.Text(4),
			UpdatedAt: r.Int64(5), Running: r.Int64(6) != 0, State: r.Text(7), StateAt: r.Int64(8),
			ShownAt: r.Int64(9), HiddenAt: r.Int64(10), Device: r.Text(11), StartedAt: r.Int64(12),
		})
	}
	return out, nil
}

func (b *appletBook) one(name string) (*appletRow, error) {
	rows, err := b.rows("WHERE name = ?", name)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// mergeState applies set (a null removes the key) and pokes (now) to the
// stored object, and answers it in Go's canonical form.
func mergeState(stored string, set map[string]json.RawMessage, pokes []string, now int64) (string, error) {
	state := map[string]json.RawMessage{}
	if stored != "" {
		if err := json.Unmarshal([]byte(stored), &state); err != nil || state == nil {
			state = map[string]json.RawMessage{}
		}
	}
	for k, v := range set {
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			delete(state, k)
		} else {
			state[k] = v
		}
	}
	for _, k := range pokes {
		state[k] = json.RawMessage(fmt.Sprint(now))
	}
	out, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(out) > maxAppletState {
		return "", fmt.Errorf("state would be over %d bytes", maxAppletState)
	}
	return string(out), nil
}

// apply makes one change to the row, and to the runs that share its source.
// It answers the names whose rows are gone.
func (b *appletBook) apply(c AppletCommand, now int64) (gone []string, err error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	of, run, isRun := strings.Cut(c.Name, "/")
	if c.Op == "put" {
		sum := sha256.Sum256([]byte(c.Source))
		hash := hex.EncodeToString(sum[:8])
		if err := b.db.Exec(`UPDATE applet SET about = ?, source = ?, hash = ?, updated_at = ? WHERE substr(name, 1, ?) = ?`,
			c.About, c.Source, hash, now, len(c.Name)+1, c.Name+"/"); err != nil {
			return nil, err
		}
		return nil, b.db.Exec(`INSERT INTO applet (name, title, about, source, hash, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET title = excluded.title, about = excluded.about,
				source = excluded.source, hash = excluded.hash, updated_at = excluded.updated_at
			WHERE (title, about, hash) IS NOT (excluded.title, excluded.about, excluded.hash)`,
			c.Name, c.Title, c.About, c.Source, hash, now)
	}
	row, err := b.one(c.Name)
	if err != nil {
		return nil, err
	}
	if row == nil && isRun && c.Op == "start" {
		if row, err = b.newRun(of, run); err != nil {
			return nil, err
		}
	}
	if row == nil {
		return nil, fmt.Errorf("no applet named %s (jevons applet list)", c.Name)
	}
	// The pad acts on a change when its time is later than the last, so a
	// clock set back never makes a show, a hide or a new state look old.
	if last := max(row.UpdatedAt, row.StateAt, row.ShownAt, row.HiddenAt, row.StartedAt); now <= last {
		now = last + 1
	}
	if c.clock != nil && (!row.Running || c.clock.Revision != row.StateAt) {
		return nil, nil // Another pad or the agent changed this run.
	}
	switch c.Op {
	case "remove":
		rows, err := b.rows("WHERE name = ? OR substr(name, 1, ?) = ?", c.Name, len(c.Name)+1, c.Name+"/")
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			gone = append(gone, r.Name)
		}
		return gone, b.db.Exec("DELETE FROM applet WHERE name = ? OR substr(name, 1, ?) = ?", c.Name, len(c.Name)+1, c.Name+"/")
	case "stop":
		if isRun {
			return []string{c.Name}, b.db.Exec("DELETE FROM applet WHERE name = ?", c.Name)
		}
		return nil, b.db.Exec("UPDATE applet SET running = 0, hidden_at = CASE WHEN shown_at > hidden_at THEN ? ELSE hidden_at END WHERE name = ?", now, c.Name)
	case "hide":
		return nil, b.db.Exec("UPDATE applet SET hidden_at = ? WHERE name = ?", now, c.Name)
	}
	state, stateAt := row.State, row.StateAt
	if len(c.State) > 0 || len(c.Keys) > 0 {
		if state, err = mergeState(row.State, c.State, c.Keys, now); err != nil {
			return nil, err
		}
		if state != row.State {
			stateAt = now
		}
	}
	if c.Op == "start" || (c.clock != nil && c.clock.Sound != "") {
		if state, err = b.soundFor(c, state, now); err != nil {
			return nil, err
		}
		if state != row.State {
			stateAt = now
		}
	}
	if of == "beeper" {
		var t struct {
			Topic          bool
			Origin, Paused int64
			Beeping        *bool
		}
		if json.Unmarshal([]byte(state), &t) == nil && t.Topic && (c.Op == "start" || state != row.State || c.clock != nil) {
			on := t.Beeping == nil || *t.Beeping
			switch {
			case c.clock != nil:
				t.Origin, t.Paused = c.clock.Origin, c.clock.Paused
			case c.Op == "start" || t.Origin == 0 || c.State["interval"] != nil:
				t.Origin, t.Paused = now, 0
				if c.Op == "start" && c.State["beeping"] == nil {
					on = true
				}
				if !on {
					t.Paused = now
				}
			case on && t.Paused != 0:
				t.Origin += now - t.Paused
				t.Paused = 0
			case !on && t.Paused == 0:
				t.Paused = now
			}
			fields := map[string]json.RawMessage{}
			for k, v := range map[string]any{"origin": t.Origin, "paused": t.Paused, "beeping": t.Paused == 0, "revision": now} {
				fields[k] = json.RawMessage(fmt.Sprint(v))
			}
			state, err = mergeState(state, fields, nil, now)
			if err != nil {
				return nil, err
			}
			stateAt = now
		}
	}
	running, startedAt, shownAt, device := row.Running, row.StartedAt, row.ShownAt, row.Device
	switch c.Op {
	case "start":
		// A start says which pads afresh: without --device, every pad.
		device = ""
		running, startedAt = true, now
		if c.Show {
			shownAt = now
		}
	case "show":
		shownAt = now
	}
	if c.Device != nil {
		device = *c.Device
	}
	return nil, b.db.Exec(`UPDATE applet SET running = ?, started_at = ?, state = ?, state_at = ?, shown_at = ?, device = ? WHERE name = ?`,
		running, startedAt, state, stateAt, shownAt, device, c.Name)
}

// aimedAt says whether an applet aimed at device (a name or id, any case;
// empty is every pad) reaches this pad.
func (l *session) aimedAt(device string) bool {
	if device == "" {
		return true
	}
	id, name := l.deviceID(), ""
	if l.user != nil {
		name = l.user.dev.Name
	}
	return strings.EqualFold(device, id) || (name != "" && strings.EqualFold(device, name))
}

// copyApplets writes the library's rows into this pad's chat master. With
// all, a row the library no longer has goes too.
func (l *session) copyApplets(rows []appletRow, removed []string, all bool) error {
	err := l.chat.db.Tx(func(tx *sqlpipe.Tx) error {
		if all {
			keep := make([]any, 0, len(rows))
			marks := make([]string, 0, len(rows))
			for _, r := range rows {
				keep = append(keep, r.Name)
				marks = append(marks, "?")
			}
			q := "DELETE FROM applet"
			if len(keep) > 0 {
				q += " WHERE name NOT IN (" + strings.Join(marks, ",") + ")"
			}
			if err := tx.Exec(q, keep...); err != nil {
				return err
			}
		}
		for _, name := range removed {
			if err := tx.Exec("DELETE FROM applet WHERE name = ?", name); err != nil {
				return err
			}
		}
		for _, r := range rows {
			running, shownAt := r.Running, r.ShownAt
			if !l.aimedAt(r.Device) {
				running, shownAt = false, 0
			}
			if err := tx.Exec(`INSERT INTO applet (name, title, about, source, hash, updated_at, running, state, state_at, shown_at, hidden_at, device, started_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(name) DO UPDATE SET
					(title, about, source, hash, updated_at, running, state, state_at, shown_at, hidden_at, device, started_at) =
					(excluded.title, excluded.about, excluded.source, excluded.hash, excluded.updated_at, excluded.running,
					 excluded.state, excluded.state_at, excluded.shown_at, excluded.hidden_at, excluded.device, excluded.started_at)
				WHERE (hash, title, about, running, state, state_at, shown_at, hidden_at, device, started_at) IS NOT
					(excluded.hash, excluded.title, excluded.about, excluded.running, excluded.state, excluded.state_at,
					 excluded.shown_at, excluded.hidden_at, excluded.device, excluded.started_at)`,
				r.Name, r.title(), r.About, r.Source, r.Hash, r.UpdatedAt, running, r.State, r.StateAt, shownAt, r.HiddenAt, r.Device, r.StartedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || l.feed == nil {
		return err
	}
	if l.user == nil {
		if err = l.feed.appletTopics(rows); err != nil {
			return err
		}
	}
	return l.projectTopics()
}

// The running applet owns its card. Its state opts in once; the view
// and badge callbacks run only on the pad, inside the applet sandbox.
func (f *topicFeed) appletTopics(rows []appletRow) error {
	items := map[string]contextTopic{}
	for _, r := range rows {
		var state struct{ Topic bool }
		if r.Running && json.Unmarshal([]byte(r.State), &state) == nil && state.Topic {
			items["context:applet/"+r.Name] = contextTopic{Title: r.title(), Purpose: "work", Action: "applet:" + r.Name, Raised: r.StartedAt}
		}
	}
	return f.replaceContext("context:applet/", true, items)
}

// padApplets reads this pad's own reports from its device replica. A pad
// whose bundle has no applets has no table, and so no reports.
func (l *session) padApplets() map[string]AppletPad {
	out := map[string]AppletPad{}
	if l.device == nil {
		return out
	}
	if !l.hasTable(l.device, "applet_status") {
		return out // (a pad from before applets)
	}
	device := l.deviceID()
	if l.user != nil && l.user.dev.Name != "" {
		device = l.user.dev.Name
	}
	stopped := "-1"
	if l.hasDeviceColumns("applet_status", "stopped") {
		stopped = "stopped"
	}
	for r := range l.device.db.Rows("SELECT name, hash, running, shown, status, problem, at, " + stopped + " FROM applet_status") {
		if err := r.Err(); err != nil {
			log.Printf("could not read what %s says of its applets: %v", l.deviceID(), err)
			return out
		}
		p := AppletPad{Device: device, Hash: r.Text(1), Running: r.Int64(2) != 0, Shown: r.Int64(3) != 0, Problem: clipText(r.Text(5), maxAppletProblem), At: r.Int64(6), stopped: r.Int64(7)}
		if s := r.Text(4); json.Valid([]byte(s)) && s != "{}" && len(s) <= maxAppletState {
			p.Status = json.RawMessage(s)
		}
		out[r.Text(0)] = p
	}
	return out
}

func appletInfo(r appletRow, source bool) AppletInfo {
	info := AppletInfo{Name: r.Name, Title: r.title(), About: r.About, Hash: r.Hash, UpdatedAt: r.UpdatedAt, Running: r.Running,
		State: json.RawMessage(r.State), StateAt: r.StateAt, ShownAt: r.ShownAt, HiddenAt: r.HiddenAt, Device: r.Device}
	if !json.Valid(info.State) {
		info.State = json.RawMessage("{}")
	}
	if source {
		info.Source = r.Source
	}
	return info
}

// changeApplet applies a command to the library and the pads it reaches,
// and answers what a read asks for.
func (s *Server) publishAppletTopics() error {
	rows, err := s.applets.rows("WHERE running = 1")
	if err != nil {
		return err
	}
	return s.topics.appletTopics(rows)
}

func (s *Server) changeApplet(c AppletCommand) (any, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	book := s.applets
	s.mu.Unlock()
	if book == nil {
		return nil, errors.New("applets are not open")
	}
	if c.Op == "list" || c.Op == "get" {
		return s.readApplets(book, c)
	}
	s.mu.Lock()
	if c.Device != nil && *c.Device != "" {
		name, err := s.knownPad(*c.Device)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		c.Device = &name
	}
	removed, err := book.apply(c, time.Now().UnixMilli())
	var rows []appletRow
	if err == nil {
		err = s.publishAppletTopics()
	}
	if err == nil {
		rows, err = book.rows("WHERE name = ? OR (? AND substr(name, 1, ?) = ?)", c.Name, c.Op == "put", len(c.Name)+1, c.Name+"/")
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	for _, l := range s.openSessions() {
		l.mu.Lock()
		if !l.closed {
			err = errors.Join(err, l.copyApplets(rows, removed, false))
		}
		l.mu.Unlock()
	}
	if err != nil {
		return nil, fmt.Errorf("applet saved but a pad projection failed: %w", err)
	}
	return "ok", nil
}

func (s *Server) readApplets(book *appletBook, c AppletCommand) (any, error) {
	s.mu.Lock()
	var rows []appletRow
	var err error
	if c.Op == "get" {
		rows, err = book.rows("WHERE name = ?", c.Name)
	} else {
		rows, err = book.rows("")
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if c.Op == "get" && len(rows) == 0 {
		return nil, fmt.Errorf("no applet named %s (jevons applet list)", c.Name)
	}
	infos := make([]AppletInfo, len(rows))
	for i, r := range rows {
		infos[i] = appletInfo(r, c.Op == "get")
	}
	sessions := s.openSessions()
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].deviceID() < sessions[j].deviceID() })
	for _, l := range sessions {
		l.deviceMu.Lock()
		l.mu.Lock()
		var pads map[string]AppletPad
		if !l.closed {
			pads = l.padApplets()
		}
		l.mu.Unlock()
		l.deviceMu.Unlock()
		for i := range infos {
			if p, ok := pads[infos[i].Name]; ok {
				p.Stopped = rows[i].Running && p.stopped >= rows[i].StartedAt
				infos[i].Pads = append(infos[i].Pads, p)
			}
		}
	}
	if c.Op == "get" {
		return infos[0], nil
	}
	return infos, nil
}

// Applet sends one command to the running service and answers its reply:
// "ok" for a change, the applets for list, one applet for get.
func Applet(root string, c AppletCommand) (json.RawMessage, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	var reply json.RawMessage
	if err := localRequest(root, struct {
		Applet AppletCommand
	}{c}, &reply); err != nil {
		return nil, err
	}
	var words string
	if json.Unmarshal(reply, &words) == nil {
		if words != "ok" {
			return nil, errors.New(words)
		}
	}
	return reply, nil
}

// labAppletControl is the lab's `applet {json}` control: the same command
// `jevons applet` sends, applied to the lab's own library in memory.
func (l *session) labAppletControl(rest string) error {
	var c AppletCommand
	if err := json.Unmarshal([]byte(rest), &c); err != nil {
		return fmt.Errorf("applet {json}: %w", err)
	}
	if c.Op == "list" || c.Op == "get" {
		return errors.New("read the lab's applets at GET /lab/applets")
	}
	if l.labApplets == nil {
		book, err := openAppletBook("")
		if err != nil {
			return err
		}
		l.labApplets = book
	}
	return l.labTicker(c)
}

func (l *session) labTicker(c AppletCommand) error {
	if l.labApplets == nil {
		return nil
	}
	if _, err := l.labApplets.apply(c, time.Now().UnixMilli()); err != nil {
		return err
	}
	rows, err := l.labApplets.rows("")
	if err != nil {
		return err
	}
	return l.copyApplets(rows, nil, true)
}

// labAppletReport answers the lab's applets and the pad's reports of them,
// as `jevons applet list` does.
func (l *session) labAppletReport(w http.ResponseWriter, _ *http.Request) {
	l.deviceMu.Lock()
	l.mu.Lock()
	var infos []AppletInfo
	if l.labApplets != nil {
		rows, _ := l.labApplets.rows("")
		pads := l.padApplets()
		for _, r := range rows {
			info := appletInfo(r, false)
			if p, ok := pads[r.Name]; ok {
				info.Pads = []AppletPad{p}
			}
			infos = append(infos, info)
		}
	}
	l.mu.Unlock()
	l.deviceMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(infos)
}

// The pad reports each ticker's clock and chosen sound relative to one
// version of the shared run. Accept each once, under the same lock as an
// agent's state change.
func (l *session) tickerFacts() []AppletCommand {
	var out []AppletCommand
	pads := l.padApplets()
	if len(pads) == 0 {
		return nil
	}
	for row := range l.chat.db.Rows("SELECT name, state_at FROM applet WHERE (name='beeper' OR substr(name, 1, 7)='beeper/') AND running=1") {
		if row.Err() != nil {
			return out
		}
		name := row.Text(0)
		var r struct{ Clock *tickerClock }
		if p, ok := pads[name]; !ok || json.Unmarshal(p.Status, &r) != nil || r.Clock == nil {
			continue
		}
		c := r.Clock
		if c.Revision != row.Int64(1) || c.Revision <= 0 || c.Origin <= 0 || c.Paused < 0 || (c.Paused != 0 && c.Paused < c.Origin) {
			continue
		}
		op := "set"
		if c.Stop {
			op = "stop"
		}
		out = append(out, AppletCommand{Name: name, Op: op, clock: c})
	}
	return out
}
