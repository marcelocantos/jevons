// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Keep one choice per key and scope. A pad projects each later choice,
// including a removal, even if it already has an older value.
type rememberedTable struct {
	key    string // the column a row is known by
	at     string // when the owner chose it
	shared bool   // for every kind of device
	cols   []string
}

var rememberedTables = map[string]rememberedTable{
	expertVoiceSource: {key: "thread_id", at: "at", shared: true, cols: []string{"thread_id", "voice", "at"}},
	"setting":         {key: "name", at: "at", cols: []string{"name", "value", "at"}},
	"ears":            {key: "pk", at: "at", cols: []string{"pk", "listening", "at"}},
	"output_mute":     {key: "pk", at: "at", cols: []string{"pk", "muted", "at"}},
	"voice_check":     {key: "phrase", at: "at", cols: []string{"phrase", "weights", "bias", "threshold", "span", "dim", "fitted_at", "enabled", "tested", "rejected", "rejected_at", "at"}},
	"location_person": {key: "name", at: "at", shared: true, cols: []string{"name", "spoken", "channel", "at"}},
	"inverter_module": {key: "mac", at: "max(sent_at, seen_at)", shared: true, cols: []string{"mac", "name", "home_ssid", "sent_at", "seen_at", "address"}},
	// The owner's voice, learnt on every device (owner.luau): the same on all of them.
	"owner_pitch": {key: "slot", at: "at", shared: true, cols: []string{"slot", "hz", "seconds", "at"}},
}

// voiceSettings is the source of the settings the service holds itself
// (settings.Voice), which reach a pad as voice_settings.
const voiceSettings = "voice_settings"

type rememberedFacts struct {
	mu      *sync.Mutex
	db      *sqlpipe.Database
	version int
	// names follows the rows that say who a nickname means, whoever writes
	// them: named is told of the rows there are and of each change.
	names       *sqlpipe.QueryWatch
	named       func([]record)
	dataVersion int64
}

const nicknameRows = "SELECT key, value, at FROM remembered WHERE device = '' AND source = '" + nicknameSource + "' ORDER BY key"

func (f *rememberedFacts) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.names != nil {
		_ = f.names.Close()
		f.names = nil
	}
}

// followNames has fn told of the nickname rows, now and whenever they change.
func (f *rememberedFacts) followNames(fn func([]record)) error {
	f.mu.Lock()
	watch, err := sqlpipe.NewQueryWatch(f.db)
	if err != nil {
		f.mu.Unlock()
		return err
	}
	first, err := watch.Subscribe(nicknameRows)
	if err != nil {
		_ = watch.Close()
		f.mu.Unlock()
		return err
	}
	f.names, f.named, f.dataVersion = watch, fn, dataVersion(f.db)
	f.mu.Unlock()
	fn(rowsOf(first))
	return nil
}

// dataVersion changes when another connection writes to the database, which a
// QueryWatch does not see.
func dataVersion(db *sqlpipe.Database) int64 {
	for r := range db.Rows("PRAGMA data_version") {
		if r.Err() == nil {
			return r.Int64(0)
		}
	}
	return 0
}

// refresh tells whoever follows the names if they have changed, with no lock
// held.
func (f *rememberedFacts) refresh() {
	f.mu.Lock()
	if f.names == nil {
		f.mu.Unlock()
		return
	}
	results, err := f.names.Notify()
	if v := dataVersion(f.db); v != f.dataVersion {
		f.dataVersion = v
		if len(results) == 0 && err == nil {
			var all sqlpipe.QueryResult
			if all, err = f.db.Query(nicknameRows); err == nil {
				results = append(results, all)
			}
		}
	}
	if err != nil {
		log.Printf("nicknames: %v", err)
	}
	if len(results) > 0 {
		f.version++
	}
	named := f.named
	f.mu.Unlock()
	for _, r := range results {
		named(rowsOf(r))
	}
}

type rememberedRow struct {
	source, key, value string
	at                 int64
	shared             bool
}

// note keeps each row that is later than the one held. It says whether any was.
func (f *rememberedFacts) note(device string, rows []rememberedRow) (bool, error) {
	changed, err := func() (bool, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		changed := false
		for _, row := range rows {
			of := device
			if row.shared {
				of = ""
			}
			later := true
			for r := range f.db.Rows("SELECT at FROM remembered WHERE device = ? AND source = ? AND key = ?", of, row.source, row.key) {
				if err := r.Err(); err != nil {
					return changed, err
				}
				later = row.at > r.Int64(0)
			}
			if !later {
				continue
			}
			if err := f.db.Exec(`INSERT INTO remembered (device, source, key, value, at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(device, source, key) DO UPDATE SET value = excluded.value, at = excluded.at`, of, row.source, row.key, row.value, row.at); err != nil {
				return changed, err
			}
			changed = true
			f.version++
		}
		return changed, nil
	}()
	if changed {
		f.refresh()
	}
	return changed, err
}

// hold holds every remembered time to the clock (heldTime), as the service
// starts: a pad carries these on (it compares its own row with the time in
// the value, and the voice settings' with the row's), and one an earlier
// service took far ahead would stand over every later choice until the clock
// reached it. The time inside a value is held with the row's.
func (f *rememberedFacts) hold(now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	limit, at := now.Add(deviceClockSlack).UnixMilli(), now.UnixMilli()
	for _, column := range []string{"at", "sent_at", "seen_at"} {
		path := "$." + column
		if err := f.db.Exec(`UPDATE remembered SET value = json_set(value, ?, ?)
			WHERE json_valid(value) AND json_type(value) = 'object' AND json_type(value, ?) = 'integer' AND json_extract(value, ?) > ?`,
			path, at, path, path, limit); err != nil {
			return err
		}
	}
	return f.db.Exec("UPDATE remembered SET at = ? WHERE at > ?", at, limit)
}

// takeRemembered reads this pad's choices into the service's own. It says
// whether any was new. The caller holds l.mu.
func (l *session) takeRemembered() (bool, error) {
	if l.user == nil || l.user.service.remembered == nil {
		return false, nil
	}
	var rows []rememberedRow
	readable := 0
	now := time.Now()
	for table, t := range rememberedTables {
		if !l.hasDeviceColumns(table, t.cols...) {
			continue
		}
		readable++
		var object []string
		for _, c := range t.cols {
			object = append(object, "'"+c+"', "+c)
		}
		for r := range l.device.db.Rows("SELECT CAST(" + t.key + " AS TEXT), " + t.at + ", json_object(" + strings.Join(object, ", ") + ") FROM " + table) {
			if err := r.Err(); err != nil {
				return false, err
			}
			// Choices projected from voice_settings have their own clocks on
			// the service. A local, derived preference cannot revise them.
			if table == "setting" && (strings.HasPrefix(r.Text(0), "jevonsVoice") || r.Text(0) == "jevonsHandsFreeQuiet") {
				continue
			}
			if l.aheadOfClock(table, r.Text(0), r.Int64(1), now) {
				continue
			}
			if table == expertVoiceSource {
				var choice struct{ Voice string }
				if !validID(r.Text(0)) || len(r.Text(0)) > 256 || r.Text(0) == l.user.service.config.Thread ||
					json.Unmarshal([]byte(r.Text(2)), &choice) != nil || !(voice.Google{}).VoiceValid(choice.Voice) {
					l.logOnce("bad expert voice", "device %s: ignored an invalid expert voice choice", l.deviceID())
					continue
				}
			}
			rows = append(rows, rememberedRow{source: table, key: r.Text(0), at: r.Int64(1), value: r.Text(2), shared: t.shared})
		}
	}
	if l.hasDeviceColumns("setting_removal", "source", "key", "at") {
		for r := range l.device.db.Rows("SELECT source,key,at FROM setting_removal") {
			if err := r.Err(); err != nil {
				return false, err
			}
			if l.aheadOfClock("setting removal", r.Text(0)+"/"+r.Text(1), r.Int64(2), now) {
				continue
			}
			if spec, ok := rememberedTables[r.Text(0)]; ok && r.Text(0) != expertVoiceSource {
				rows = append(rows, rememberedRow{source: r.Text(0), key: r.Text(1), at: r.Int64(2), shared: spec.shared, value: encoded(record{"removed": true, "at": r.Int64(2)})})
			}
		}
	}
	if !l.reportedSettings || l.settingsTables != readable || l.settingsRows != len(rows) {
		log.Printf("device %s settings: readable=%d/%d rows=%d", l.user.dev.ID, readable, len(rememberedTables), len(rows))
		l.reportedSettings, l.settingsTables, l.settingsRows = true, readable, len(rows)
	}
	return l.user.service.remembered.note(l.user.dev.Name, rows)
}

// writeRemembered writes what is remembered for this kind of device to this
// pad's chat database when it holds an older version. The caller holds l.mu.
func (l *session) writeRemembered() error {
	if l.user == nil || l.user.service.remembered == nil || l.chat == nil {
		return nil
	}
	f := l.user.service.remembered
	f.refresh()
	// The capabilities are made, if no one has yet, before f.mu is taken:
	// making them reads the month's usage under the same lock (f.mu is the
	// words lock), and writeCapability below asks for them.
	l.user.service.currentVoiceCaps()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.version == l.rememberedWritten {
		return nil
	}
	for r := range f.db.Rows("SELECT source, key, value, at FROM remembered WHERE device IN ('', ?) AND source != ?", l.user.dev.Name, voiceSettings) {
		if err := r.Err(); err != nil {
			return err
		}
		value := r.Text(2)
		if r.Text(0) == nicknameSource {
			if value = nicknamePadValue(value); value == "" {
				continue
			}
		}
		if err := l.chat.db.Exec(`INSERT INTO remembered (source, key, value, at) VALUES (?, ?, ?, ?)
			ON CONFLICT(source, key) DO UPDATE SET value = excluded.value, at = excluded.at WHERE excluded.at != remembered.at`,
			r.Text(0), r.Text(1), value, r.Int64(3)); err != nil {
			return err
		}
	}
	v, err := f.voice()
	if err != nil {
		return err
	}
	l.voice = v
	if err := l.writeVoiceSettings(); err != nil {
		return err
	}
	// The hosted voice's name follows the voice chosen.
	if err := l.writeCapability(); err != nil {
		return err
	}
	l.rememberedWritten = f.version
	return nil
}

func (s *Server) shareRemembered() {
	s.keepGlobalSettings(time.Now())
	for l := range s.eachOpenSession() { // l.mu held, session open
		if !l.closed {
			if err := l.writeRemembered(); err != nil {
				s.storageProblem()
			}
		}
	}
}

// Each voice field has its own clock, which voice_settings carries as
// "at" (the time of each choice, by key): a pad takes a value only when it is
// later than its own choice of it (voice.luau). A legacy adoption can fill an
// absent field but never supersede a choice made on the other pad.
func (f *rememberedFacts) voice() (record, error) {
	v := record{}
	at := record{}
	var rev int64
	for r := range f.db.Rows("SELECT key,value,at FROM remembered WHERE device='' AND source=?", voiceSettings) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		var x any
		if err := json.Unmarshal([]byte(r.Text(1)), &x); err != nil {
			return nil, err
		}
		v[r.Text(0)] = x
		at[r.Text(0)] = r.Int64(2)
		// A change to any one field advances the projection, even if another clock is ahead.
		rev += r.Int64(2)
	}
	if rev > 0 {
		v["rev"] = rev
		v["at"] = at
	}
	return v, nil
}

func (f *rememberedFacts) importVoice(voice record, at int64) error {
	var rows []rememberedRow
	for k, v := range voice {
		if k != "rev" && k != "at" {
			rows = append(rows, rememberedRow{source: voiceSettings, key: k, value: encoded(v), at: at, shared: true})
		}
	}
	_, err := f.note("", rows)
	return err
}

func (f *rememberedFacts) splitVoice() error {
	type old struct {
		v  record
		at int64
	}
	var oldRows []old
	for r := range f.db.Rows("SELECT value,at FROM remembered WHERE source=? AND key='1' ORDER BY at", voiceSettings) {
		if err := r.Err(); err != nil {
			return err
		}
		var v record
		if err := json.Unmarshal([]byte(r.Text(0)), &v); err != nil {
			return err
		}
		oldRows = append(oldRows, old{v, r.Int64(1)})
	}
	for _, row := range oldRows {
		if err := f.importVoice(row.v, row.at); err != nil {
			return err
		}
	}
	return nil // the old rows stay, for the previous build
}

func (l *session) changeVoice(key string, value any, adopt bool, at int64) error {
	f := l.user.service.remembered
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.voice()
	if err != nil {
		return err
	}
	if _, exists := v[key]; !exists || !adopt {
		if at == 0 {
			at = time.Now().UnixMilli()
			for r := range f.db.Rows("SELECT at FROM remembered WHERE device='' AND source=? AND key=?", voiceSettings, key) {
				if err := r.Err(); err != nil {
					return err
				}
				at = max(at, r.Int64(0)+1)
			}
		}
		if err := f.db.Exec(`INSERT INTO remembered(device,source,key,value,at) VALUES('',?,?,?,?)
 ON CONFLICT(device,source,key) DO UPDATE SET value=excluded.value,at=excluded.at WHERE excluded.at>remembered.at`, voiceSettings, key, encoded(value), at); err != nil {
			return err
		}
		f.version++
		v, err = f.voice()
		if err != nil {
			return err
		}
		go l.user.service.shareRemembered()
	}
	l.voice = v
	if err := l.writeVoiceSettings(); err != nil {
		return err
	}
	return l.writeCapability()
}
