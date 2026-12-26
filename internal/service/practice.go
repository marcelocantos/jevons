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
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const practiceLife = 7 * 24 * time.Hour

var geoID = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,39}$")
var badPractice = errors.New("invalid practice definition")

type practiceBook struct {
	mu sync.Mutex
	db *sqlpipe.Database
}
type practiceRow struct {
	kind, name, value string
	epoch, at         int64
}
type practiceCommand struct {
	Op     string
	Device string
	Name   string
	Place  *practicePlace
	Rule   *practiceRule
}

// Centres are integer thousandths of a degree. Routes are metre offsets
// from that grid point, never an observed track.
//
// A removed place keeps its name and nothing else: Gone, with no position.
// The row replaces the place under the same name, so no copy of the position
// survives and an older copy cannot bring the place back.
type practicePlace struct {
	North  *int    `json:"north,omitempty"`
	East   *int    `json:"east,omitempty"`
	Radius int     `json:"radius,omitempty"`
	Route  [][]int `json:"route,omitempty"`
	Width  int     `json:"width,omitempty"`
	Gone   bool    `json:"gone,omitempty"`
}
type practiceRule struct {
	When   []any  `json:"when"`
	Action string `json:"action"`
}

func strictPractice(data []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (p practicePlace) removed() bool {
	return p.Gone && p.North == nil && p.East == nil && p.Radius == 0 && len(p.Route) == 0 && p.Width == 0
}

func (p practicePlace) valid() bool {
	if p.Gone || p.North == nil || p.East == nil || *p.North < -85000 || *p.North > 85000 || *p.East < -180000 || *p.East > 180000 || p.Radius < 100 || p.Radius > 50000 {
		return false
	}
	if len(p.Route) == 0 {
		return p.Width == 0
	}
	if len(p.Route) < 2 || len(p.Route) > 128 || p.Width < 1 || p.Width > 2000 {
		return false
	}
	for i, q := range p.Route {
		if len(q) != 2 || math.Hypot(float64(q[0]), float64(q[1])) > 100000 || i > 0 && q[0] == p.Route[i-1][0] && q[1] == p.Route[i-1][1] {
			return false
		}
	}
	end := p.Route[len(p.Route)-1]
	return math.Hypot(float64(end[0]), float64(end[1])) <= float64(p.Radius)
}

// Validate the wire vocabulary before publishing. Only the phone evaluates
// truth. There is deliberately no recipient, effect body or live mode.
func (r practiceRule) words(places map[string]practicePlace) (string, error) {
	action := map[string]string{"signal": "message", "check": "check the booking"}[r.Action]
	if action == "" {
		return "", badPractice
	}
	nodes := 0
	usesPlace := false
	var parse func([]any, int) string
	parse = func(a []any, depth int) string {
		nodes++
		if nodes > 64 || depth > 12 || len(a) < 2 || len(a) > 64 {
			return ""
		}
		op, _ := a[0].(string)
		name, _ := a[1].(string)
		if op == "all" || op == "any" || op == "not" && len(a) == 2 {
			var words []string
			for _, v := range a[1:] {
				sub, _ := v.([]any)
				w := parse(sub, depth+1)
				if w == "" {
					return ""
				}
				words = append(words, w)
			}
			if op == "not" {
				return "not " + words[0]
			}
			return "(" + strings.Join(words, map[string]string{"all": " and ", "any": " or "}[op]) + ")"
		}
		if op == "motion" && len(a) == 2 {
			return map[string]string{"car": "in a car", "foot": "on foot", "still": "stationary", "bike": "on a bike"}[name]
		}
		number := func(i int) int {
			if i >= len(a) {
				return -1
			}
			n, ok := a[i].(float64)
			if !ok || n < 0 || n > 86400 || n != math.Trunc(n) {
				return -1
			}
			return int(n)
		}
		lo, hi := number(2), number(3)
		if op == "time" && len(a) == 4 && name != "" && strings.Trim(name, "1234567") == "" && lo >= 0 && lo < hi && hi <= 1440 {
			var days []string
			for i, day := range []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} {
				if strings.ContainsRune(name, rune('1'+i)) {
					days = append(days, day)
				}
			}
			return fmt.Sprintf("%s %02d:%02d–%02d:%02d", strings.Join(days, "/"), lo/60, lo%60, hi/60, hi%60)
		}
		p, ok := places[name]
		usesPlace = true
		if !ok {
			return ""
		}
		if len(a) == 2 {
			if op == "likely" && len(p.Route) > 0 {
				return "heading for " + name
			}
			if w := map[string]string{"enter": "entering ", "exit": "leaving ", "inside": "inside ", "from": "coming from ", "destination": "you chose this destination: "}[op]; w != "" {
				return w + name
			}
		}
		if op == "eta" && len(p.Route) > 0 && len(a) == 4 && lo >= 0 && hi > lo {
			return fmt.Sprintf("%d–%d seconds from %s", lo, hi, name)
		}
		if op == "dwell" && len(a) == 3 && lo > 0 && lo < 600 {
			return fmt.Sprintf("at %s for at least %d seconds", name, lo)
		}
		return ""
	}
	w := parse(r.When, 1)
	if !usesPlace || w == "" {
		return "", errors.New("check condition, known places and required approach routes")
	}
	return "Would " + action + " once per trip when " + w + ". Practice only.", nil
}

const savePractice = `INSERT INTO practice_fact(device,kind,name,epoch,at,value)
 VALUES(?,?,?,?,?,?)
 ON CONFLICT(device,kind,name) DO UPDATE SET epoch=excluded.epoch, at=excluded.at, value=excluded.value
 WHERE excluded.at > practice_fact.at`
const readPractice = "SELECT kind,name,epoch,at,value FROM practice_fact WHERE device=?"

func (b *practiceBook) rows(device string) ([]practiceRow, error) {
	var rows []practiceRow
	for r := range b.db.Rows(readPractice, device) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		rows = append(rows, practiceRow{r.Text(0), r.Text(1), r.Text(4), r.Int64(2), r.Int64(3)})
	}
	return rows, nil
}

func (b *practiceBook) apply(c practiceCommand, now int64) (string, error) {
	if c.Device == "" || !oneLine(c.Device, 64) {
		return "", badPractice
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	rows, err := b.rows(c.Device)
	if err != nil {
		return "", err
	}
	places := map[string]practicePlace{}
	var epoch int64
	for _, r := range rows {
		if r.kind == "place" {
			var p practicePlace
			if !strictPractice([]byte(r.value), &p) {
				return "", badPractice
			}
			if !p.removed() {
				places[r.name] = p
			}
		}
		if r.kind == "erase" {
			epoch = r.at
		}
		if r.at >= now {
			now = r.at + 1
		}
	}
	if c.Op == "forget" && c.Name == "" && c.Place == nil && c.Rule == nil {
		return "History cleared. Practice paused.", inTx(b.db, func(tx *sqlpipe.Tx) error { return erasePractice(tx, c.Device, now) })
	}
	if !geoID.MatchString(c.Name) {
		return "", badPractice
	}
	var value, words string
	switch {
	case c.Op == "place" && c.Place != nil && c.Rule == nil && c.Place.valid():
		value, words = encoded(c.Place), "Saved a private place."
	case c.Op == "rule" && c.Rule != nil && c.Place == nil && len(places) > 0:
		words, err = c.Rule.words(places)
		if err != nil {
			return "", err
		}
		value = encoded(c.Rule)
	default:
		return "", badPractice
	}
	return words, b.db.Exec(savePractice, c.Device, c.Op, c.Name, epoch, now, value)
}

func erasePractice(tx *sqlpipe.Tx, device string, now int64) error {
	if err := tx.Exec("DELETE FROM practice_fact WHERE device=? AND kind NOT IN ('place','rule','erase')", device); err != nil {
		return err
	}
	return tx.Exec(savePractice, device, "erase", "history", now, now, "{}")
}

// Replace only missing or changed rows, preserving row identity on replay.
func (b *practiceBook) project(l *session, device string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows, err := b.rows(device)
	if err != nil {
		return err
	}
	return inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		keep := map[[2]string]bool{}
		for _, r := range rows {
			keep[[2]string{r.kind, r.name}] = true
			if err := tx.Exec(savePractice, device, r.kind, r.name, r.epoch, r.at, r.value); err != nil {
				return err
			}
		}
		var stale []int64
		for r := range tx.Rows("SELECT pk,kind,name,device FROM practice_fact") {
			if err := r.Err(); err != nil {
				return err
			}
			if r.Text(3) != device || !keep[[2]string{r.Text(1), r.Text(2)}] {
				stale = append(stale, r.Int64(0))
			}
		}
		for _, id := range stale {
			if err := tx.Exec("DELETE FROM practice_fact WHERE pk=?", id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) sharePractice() error {
	var err error
	for l := range s.eachOpenSession() { // l.mu held, session open
		if !l.closed {
			err = errors.Join(err, s.practice.project(l, l.user.dev.Name))
		}
	}
	return err
}

func (s *Server) changePractice(raw []byte) (string, error) {
	var c practiceCommand
	if !strictPractice(raw, &c) || s.practice.db == nil {
		return "", badPractice
	}
	msg, err := s.practice.apply(c, time.Now().UnixMilli())
	if err == nil {
		err = s.sharePractice()
	}
	if err != nil && !errors.Is(err, badPractice) && msg != "" {
		return "", errors.New("could not save or project practice")
	}
	return msg, err
}

func Practice(root string, in io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(in, maxNoticeBytes+1))
	if err != nil || len(data) > maxNoticeBytes || !json.Valid(data) {
		return "", badPractice
	}
	var reply json.RawMessage
	if err = localRequest(root, struct{ Practice json.RawMessage }{data}, &reply); err != nil {
		return "", err
	}
	var result map[string]string
	if json.Unmarshal(reply, &result) != nil || result["practice"] == "" {
		var why string
		if json.Unmarshal(reply, &why) == nil {
			return "", errors.New(why)
		}
		return "", badPractice
	}
	return result["practice"], nil
}

func (l *session) labPracticeCommand(raw string) error {
	var c practiceCommand
	if !strictPractice([]byte(raw), &c) {
		return badPractice
	}
	c.Device = "lab"
	b := &l.labPractice
	if b.db == nil {
		db, err := sqlpipe.OpenDatabase(":memory:", geoDDL)
		if err != nil {
			return err
		}
		b.db = db
	}
	if _, err := b.apply(c, time.Now().UnixMilli()); err != nil {
		return err
	}
	return b.project(l, c.Device)
}

// Only categorical observations and timestamps cross this boundary.
// Do not forward an opaque device payload into durable history.
type practiceResult struct {
	Rule        string          `json:"rule,omitempty"`
	Revision    int64           `json:"revision,omitempty"`
	Trip        int64           `json:"trip,omitempty"`
	Truth       string          `json:"truth,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Fired       int64           `json:"fired,omitempty"`
	Arrival     int64           `json:"arrival,omitempty"`
	Fixes       int             `json:"fixes,omitempty"`
	Wakes       int             `json:"wakes,omitempty"`
	Edges       int             `json:"edges,omitempty"`
	Transitions int             `json:"transitions,omitempty"`
	Rest        int64           `json:"rest,omitempty"`
	Inside      map[string]bool `json:"inside,omitempty"`
	Origin      map[string]bool `json:"origin,omitempty"`
	From        map[string]bool `json:"from,omitempty"`
}

func (r practiceRow) clean() (string, bool) {
	if len(r.name) > 128 || len(r.value) > 8192 || r.name == "" {
		return "", false
	}
	switch r.kind {
	case "place":
		var p practicePlace
		if !geoID.MatchString(r.name) || !strictPractice([]byte(r.value), &p) || !(p.removed() || p.valid() && len(p.Route) == 0) {
			return "", false
		}
		return encoded(p), true
	case "erase":
		return "{}", r.name == "history"
	case "boundary", "trip", "decision", "outcome", "coverage", "pause", "day", "gap":
		var v practiceResult
		if !strictPractice([]byte(r.value), &v) || len(v.Truth) > 64 || strings.Trim(v.Truth, "TF?") != "" || v.Rule != "" && !geoID.MatchString(v.Rule) {
			return "", false
		}
		for _, m := range []map[string]bool{v.Origin, v.From, v.Inside} {
			for name := range m {
				if !geoID.MatchString(name) {
					return "", false
				}
			}
		}
		switch v.Reason {
		case "", "right", "wrong", "miss reported", "missed", "paused", "resumed", "matched", "no match", "uncertain", "jump", "stale or inaccurate", "out of order", "cooldown", "interrupted", "no fixes", "ended", "watching", "blocked", "budget", "wake", "sampling", "arrived without a match":
			return encoded(v), true
		}
	}
	return "", false
}

func (l *session) takePractice() error {
	b, device := &l.labPractice, "lab"
	if l.user != nil {
		b, device = &l.user.service.practice, l.user.dev.Name
	}
	if b.db == nil || !l.hasDeviceColumns("practice_observation", "kind", "name", "epoch", "at", "value") {
		return nil
	}
	now := time.Now()
	var incoming []practiceRow
	for r := range l.device.db.Rows("SELECT kind,name,epoch,at,value FROM practice_observation ORDER BY kind='erase' DESC,at") {
		if err := r.Err(); err != nil {
			return err
		}
		row := practiceRow{r.Text(0), r.Text(1), r.Text(4), r.Int64(2), r.Int64(3)}
		if row.at <= 0 || row.at > now.Add(deviceClockSlack).UnixMilli() || row.kind != "erase" && row.kind != "place" && row.kind != "pause" && row.at <= now.Add(-practiceLife).UnixMilli() {
			continue
		}
		incoming = append(incoming, row)
	}
	if len(incoming) == 0 {
		return nil
	}
	changed, err := b.take(device, incoming)
	if err != nil || !changed {
		return err
	}
	if l.user != nil {
		go func(s *Server) {
			if s.sharePractice() != nil {
				log.Print("Unable to refresh practice")
			}
		}(l.user.service)
	}
	return b.project(l, device)
}

func (b *practiceBook) take(device string, incoming []practiceRow) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var epoch int64
	latest := map[[2]string]int64{}
	rows, err := b.rows(device)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.kind == "erase" {
			epoch = r.at
		}
		latest[[2]string{r.kind, r.name}] = r.at
	}
	var changes []practiceRow
	for _, r := range incoming {
		if latest[[2]string{r.kind, r.name}] >= r.at || r.epoch != epoch && r.kind != "place" {
			continue
		}
		value, ok := r.clean()
		if !ok {
			continue
		}
		r.value = value
		if r.kind == "erase" {
			epoch = r.at
		}
		changes = append(changes, r)
	}
	if len(changes) == 0 {
		return false, nil
	}
	return true, inTx(b.db, func(tx *sqlpipe.Tx) error {
		for _, r := range changes {
			if r.kind == "erase" {
				if err := erasePractice(tx, device, r.at); err != nil {
					return err
				}
				continue
			}
			if err := tx.Exec(savePractice, device, r.kind, r.name, r.epoch, r.at, r.value); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *practiceBook) prune(now time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const expired = " FROM practice_fact WHERE kind NOT IN ('place','rule','erase','pause') AND at<=?"
	cutoff := now.Add(-practiceLife).UnixMilli()
	found := false
	for r := range b.db.Rows("SELECT pk"+expired+" LIMIT 1", cutoff) {
		if err := r.Err(); err != nil {
			return false, err
		}
		found = true
	}
	if !found {
		return false, nil
	}
	return true, b.db.Exec("DELETE"+expired, cutoff)
}

func (s *Server) prunePractice(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		changed, err := s.practice.prune(time.Now())
		if err != nil || changed && s.sharePractice() != nil {
			log.Print("Unable to expire practice history")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
