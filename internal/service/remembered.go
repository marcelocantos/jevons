// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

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
	"setting":         {key: "name", at: "at", cols: []string{"name", "value", "at"}},
	"ears":            {key: "pk", at: "at", cols: []string{"pk", "listening", "at"}},
	"output_mute":     {key: "pk", at: "at", cols: []string{"pk", "muted", "at"}},
	"voice_check":     {key: "phrase", at: "at", cols: []string{"phrase", "weights", "bias", "threshold", "span", "dim", "fitted_at", "enabled", "tested", "rejected", "rejected_at", "at"}},
	"location_person": {key: "name", at: "at", shared: true, cols: []string{"name", "spoken", "channel", "at"}},
	"inverter_module": {key: "mac", at: "max(sent_at, seen_at)", shared: true, cols: []string{"mac", "name", "home_ssid", "sent_at", "seen_at", "address"}},
}

// voiceSettings is the source of the settings the service holds itself
// (settings.Voice), which reach a pad as voice_settings.
const voiceSettings = "voice_settings"

type rememberedFacts struct {
	mu      *sync.Mutex
	db      *sqlpipe.Database
	version int
}

type rememberedRow struct {
	source, key, value string
	at                 int64
	shared             bool
}

// note keeps each row that is later than the one held. It says whether any was.
func (f *rememberedFacts) note(device string, rows []rememberedRow) (bool, error) {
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
}

// takeRemembered reads this pad's choices into the service's own. It says
// whether any was new. The caller holds l.mu.
func (l *session) takeRemembered() (bool, error) {
	if l.user == nil || l.user.service.remembered == nil {
		return false, nil
	}
	var rows []rememberedRow
	readable := 0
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
			rows = append(rows, rememberedRow{source: table, key: r.Text(0), at: r.Int64(1), value: r.Text(2), shared: t.shared})
		}
	}
	if l.hasDeviceColumns("setting_removal", "source", "key", "at") {
		for r := range l.device.db.Rows("SELECT source,key,at FROM setting_removal") {
			if err := r.Err(); err != nil {
				return false, err
			}
			if spec, ok := rememberedTables[r.Text(0)]; ok {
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
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.version == l.rememberedWritten {
		return nil
	}
	for r := range f.db.Rows("SELECT source, key, value, at FROM remembered WHERE device IN ('', ?) AND source != ?", l.user.dev.Name, voiceSettings) {
		if err := r.Err(); err != nil {
			return err
		}
		if err := l.chat.db.Exec(`INSERT INTO remembered (source, key, value, at) VALUES (?, ?, ?, ?)
			ON CONFLICT(source, key) DO UPDATE SET value = excluded.value, at = excluded.at WHERE excluded.at != remembered.at`,
			r.Text(0), r.Text(1), r.Text(2), r.Int64(3)); err != nil {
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
	l.rememberedWritten = f.version
	return nil
}

func (s *Server) shareRemembered() {
	for _, l := range s.openSessions() {
		l.mu.Lock()
		if !l.closed {
			if err := l.writeRemembered(); err != nil {
				s.storageProblem()
			}
		}
		l.mu.Unlock()
	}
}

// Each voice field has its own clock. A legacy adoption can fill an
// absent field but never supersede a choice made on the other pad.
func (f *rememberedFacts) voice() (record, error) {
	v := record{}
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
		// A change to any one field advances the projection, even if another clock is ahead.
		rev += r.Int64(2)
	}
	if rev > 0 {
		v["rev"] = rev
	}
	return v, nil
}

func (f *rememberedFacts) importVoice(voice record, at int64) error {
	var rows []rememberedRow
	for k, v := range voice {
		if k != "rev" {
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
	return l.writeVoiceSettings()
}
