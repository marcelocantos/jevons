// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// What a device's Settings holds, as the service last received it
// (docs/design/local-config.md). A pad's settings are rows of its own
// database, which sqlpipe carries here one way: `setting` (a value by name)
// and `setting_known` (every setting its bundle has, whose it is and the
// value that stands while it has no row). The service reads them whenever
// they change and keeps the reading in a file beside the device's other
// state, so `jevons pad settings` answers while the device is away and
// while the service is stopped. Nothing here is a credential: no pad table
// holds one.

// PadSetting is one setting of a device.
type PadSetting struct {
	Name string
	// Scope is "device" (this device's alone) or "global" (the owner's, the
	// same on every device); "" for a row the device's bundle does not list.
	Scope   string `json:",omitempty"`
	Section string `json:",omitempty"`
	Title   string `json:",omitempty"`
	// Value is what the device holds: its row's value, or Default when it
	// has no row (Set false).
	Value   json.RawMessage
	Default json.RawMessage `json:",omitempty"`
	Set     bool
	// At is when the row was written, in milliseconds; 0 with no row.
	At int64 `json:",omitempty"`
}

// PadSettings is everything a device's Settings holds.
type PadSettings struct {
	Device, Name string
	// Received is when the service last took a change to these rows.
	Received time.Time
	// Latest is the newest time on any of the device's setting rows.
	Latest int64
	// Listed says the device's bundle lists its settings (setting_known): a
	// bundle before that has only the rows it has written.
	Listed   bool
	Settings []PadSetting
	// Other is the owner's configuration the device keeps in tables of
	// their own, by table: each row as JSON.
	Other []PadConfigTable `json:",omitempty"`
	// Facts are things true of the device that are not choices: whether a
	// fingerprint key is enrolled (never the key), what it was permitted.
	Facts map[string]json.RawMessage `json:",omitempty"`
}

// PadConfigTable is one of a device's configuration tables.
type PadConfigTable struct {
	Table, Title string
	Rows         []json.RawMessage
}

// The device tables besides `setting` that hold the owner's configuration,
// and the columns read from each. A weight, a recording's numbers and a
// hardware address are not among them.
var padConfigTables = []struct {
	table, title string
	cols         []string
}{
	{"ears", "Always listening for the wake phrase (no row: it listens)", []string{"listening", "at"}},
	{"output_mute", "Reply voice muted on this device (no row: not muted)", []string{"muted", "at"}},
	{"voice_check", "Voice check for the wake phrase", []string{"phrase", "enabled", "fitted_at", "rejected", "at"}},
	{"car_flag", "Bluetooth devices counted as the owner's cars", []string{"name", "counts", "at"}},
	{"car_override", "Car mode entered or left by hand", []string{"choice", "with_car", "set_at", "expires_at"}},
	{"location_person", "People a location can be shared with", []string{"name", "spoken", "channel", "at"}},
	{"inverter_module", "Inverter Wi-Fi modules", []string{"name", "home_ssid", "sent_at", "seen_at"}},
}

func padSettingsPath(root, id string) string {
	return filepath.Join(root, "padsettings-"+digest(id)+".json")
}

const globalSettingsFile = "settings-global.json"

// readPadSettings reads the device's replica. The caller holds l.mu.
func (l *session) readPadSettings() (PadSettings, error) {
	out := PadSettings{Device: l.user.dev.ID, Name: l.user.dev.Name, Settings: []PadSetting{}}
	rows := map[string]*PadSetting{}
	var order []string
	if l.hasDeviceColumns("setting_known", "name", "scope", "section", "title", "fallback") {
		out.Listed = true
		for r := range l.device.db.Rows("SELECT name, scope, section, title, fallback FROM setting_known ORDER BY section = '', section, pk") {
			if err := r.Err(); err != nil {
				return out, err
			}
			fallback := json.RawMessage(r.Text(4))
			if !json.Valid(fallback) {
				fallback = json.RawMessage("null")
			}
			rows[r.Text(0)] = &PadSetting{Name: r.Text(0), Scope: r.Text(1), Section: r.Text(2), Title: r.Text(3), Value: fallback, Default: fallback}
			order = append(order, r.Text(0))
		}
	}
	if l.hasDeviceColumns("setting", "name", "value", "at") {
		for r := range l.device.db.Rows("SELECT name, value, at FROM setting ORDER BY name") {
			if err := r.Err(); err != nil {
				return out, err
			}
			value := json.RawMessage(r.Text(1))
			if !json.Valid(value) {
				value = json.RawMessage(encoded(r.Text(1)))
			}
			s := rows[r.Text(0)]
			if s == nil {
				s = &PadSetting{Name: r.Text(0)}
				rows[s.Name] = s
				order = append(order, s.Name)
			}
			s.Value, s.Set, s.At = value, true, r.Int64(2)
			out.Latest = max(out.Latest, s.At)
		}
	}
	for _, name := range order {
		out.Settings = append(out.Settings, *rows[name])
	}
	for _, t := range padConfigTables {
		if !l.hasDeviceColumns(t.table, t.cols...) {
			continue
		}
		var object []string
		for _, c := range t.cols {
			object = append(object, "'"+c+"', "+c)
		}
		table := PadConfigTable{Table: t.table, Title: t.title, Rows: []json.RawMessage{}}
		for r := range l.device.db.Rows("SELECT json_object(" + strings.Join(object, ", ") + ") FROM " + t.table + " ORDER BY pk") {
			if err := r.Err(); err != nil {
				return out, err
			}
			table.Rows = append(table.Rows, json.RawMessage(r.Text(0)))
		}
		out.Other = append(out.Other, table)
	}
	if l.hasDeviceColumns("pad_state", "pad_id", "key", "value") {
		facts := map[string]json.RawMessage{}
		for r := range l.device.db.Rows("SELECT key, value FROM pad_state WHERE key IN ('permission', 'step_up_key') OR key LIKE 'permission_asked/%'") {
			if err := r.Err(); err != nil {
				return out, err
			}
			switch key := r.Text(0); {
			case key == "step_up_key":
				// That a key is enrolled, never the key.
				facts["fingerprint_key_enrolled"] = json.RawMessage("true")
			case json.Valid([]byte(r.Text(1))):
				facts[key] = json.RawMessage(r.Text(1))
			}
		}
		if len(facts) > 0 {
			out.Facts = facts
		}
	}
	return out, nil
}

// takePadSettings keeps what this device's Settings holds, when it has
// changed since it was last kept, and says so to the device in
// setting_received: one row in its chat database, the newest setting time
// the service has and when it took it. That row is for diagnosis only:
// nothing on the pad waits for it, and a setting is in force the moment its
// own row is written there. The caller holds l.mu.
func (l *session) takePadSettings(now time.Time) error {
	if l.user == nil || l.user.service == nil || l.device == nil {
		return nil
	}
	view, err := l.readPadSettings()
	if err != nil {
		return err
	}
	content := encoded(view)
	path := padSettingsPath(l.user.service.registry.Root, l.user.dev.ID)
	if l.padSettingsKept == "" {
		// A session's first reading: what an earlier session kept is not
		// received again, so Received stays the time of the last change.
		var kept PadSettings
		if readPrivate(path, &kept) == nil {
			kept.Received = time.Time{}
			l.padSettingsKept = encoded(kept)
		}
	}
	if content == l.padSettingsKept {
		return nil
	}
	view.Received = now.UTC().Truncate(time.Millisecond)
	if err := save(path, view); err != nil {
		return err
	}
	l.padSettingsKept = content
	set := 0
	for _, s := range view.Settings {
		if s.Set {
			set++
		}
	}
	if l.chat != nil {
		if err := l.chat.db.Exec(`INSERT INTO setting_received (pk, latest_at, settings, received_at) VALUES (1, ?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET latest_at = excluded.latest_at, settings = excluded.settings, received_at = excluded.received_at
			WHERE setting_received.latest_at <> excluded.latest_at OR setting_received.settings <> excluded.settings`,
			view.Latest, set, now.UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

// GlobalSetting is one of the owner's settings that every device shares, as
// the service holds it.
type GlobalSetting struct {
	// Name is the setting's row name on a pad; Key the service's name for it.
	Name, Key string
	Value     json.RawMessage
	At        int64
}

// GlobalSettings is the owner's shared settings, as the service holds them.
type GlobalSettings struct {
	Written  time.Time
	Settings []GlobalSetting
	// Shared is what else every device shares, by the pad table it is a row
	// of: how many rows the service holds.
	Shared map[string]int `json:",omitempty"`
}

// keepGlobalSettings writes the owner's shared settings to a file for
// `jevons pad settings`, when they have changed since it last did.
func (s *Server) keepGlobalSettings(now time.Time) {
	if s == nil || s.remembered == nil {
		return
	}
	f := s.remembered
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.version == s.globalSettingsKept {
		return
	}
	keys := map[string]string{}
	for name, key := range voiceSettingRows {
		keys[key] = name
	}
	out := GlobalSettings{Written: now.UTC().Truncate(time.Millisecond), Settings: []GlobalSetting{}, Shared: map[string]int{}}
	for r := range f.db.Rows("SELECT source, key, value, at FROM remembered WHERE device = '' ORDER BY source, key") {
		if err := r.Err(); err != nil {
			log.Printf("global settings: %v", err)
			return
		}
		if r.Text(0) != voiceSettings {
			out.Shared[r.Text(0)]++
			continue
		}
		name, ok := keys[r.Text(1)]
		if !ok || !json.Valid([]byte(r.Text(2))) {
			continue
		}
		out.Settings = append(out.Settings, GlobalSetting{Name: name, Key: r.Text(1), Value: json.RawMessage(r.Text(2)), At: r.Int64(3)})
	}
	if err := save(filepath.Join(s.registry.Root, globalSettingsFile), out); err != nil {
		log.Printf("global settings: %v", err)
		return
	}
	s.globalSettingsKept = f.version
}

// PadSettingsOf is what a device's Settings holds, as the service last
// received it: the device by its id or the name it was paired under.
func PadSettingsOf(root, device string) (PadSettings, error) {
	list, err := (Registry{Root: root}).Devices()
	if err != nil {
		return PadSettings{}, err
	}
	var found []string
	for _, d := range list {
		if d.ID == device || strings.EqualFold(d.Name, device) {
			found = append(found, d.ID)
		}
	}
	switch len(found) {
	case 0:
		var names []string
		for _, d := range list {
			names = append(names, fmt.Sprintf("%q (%s)", d.Name, d.ID))
		}
		return PadSettings{}, fmt.Errorf("no paired device is %q; paired: %s", device, strings.Join(names, ", "))
	case 1:
	default:
		return PadSettings{}, fmt.Errorf("%d paired devices are named %q: give the id (%s)", len(found), device, strings.Join(found, ", "))
	}
	var out PadSettings
	if err := readPrivate(padSettingsPath(root, found[0]), &out); err != nil {
		return PadSettings{}, fmt.Errorf("the service has received no settings from %s yet (it reads them when the device next syncs): %w", device, err)
	}
	return out, nil
}

// GlobalSettingsOf is the owner's shared settings, as the service last kept them.
func GlobalSettingsOf(root string) (GlobalSettings, error) {
	var out GlobalSettings
	if err := readPrivate(filepath.Join(root, globalSettingsFile), &out); err != nil {
		return out, fmt.Errorf("the service has kept no shared settings yet (it writes them when a device syncs): %w", err)
	}
	return out, nil
}

func settingTime(ms int64) string {
	// A choice from before choices were dated carries a time that only orders it (0 or 1).
	if ms < 1000 {
		return "before times were kept"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

// Print writes the device's settings as the owner would read them.
func (p PadSettings) Print(w io.Writer) {
	fmt.Fprintf(w, "%s (%s)\n", p.Name, p.Device)
	fmt.Fprintf(w, "received by the service %s; newest setting written %s\n", p.Received.Local().Format("2006-01-02 15:04:05"), settingTime(p.Latest))
	if !p.Listed {
		fmt.Fprintln(w, "This device's app does not list its settings yet: only the ones it has written are shown, with no defaults.")
	}
	section := "\x00"
	for _, s := range p.Settings {
		name := s.Section
		if name == "" {
			name = "Not shown in Settings"
		}
		if s.Scope == "" {
			name = "Rows this app does not list"
		}
		if name != section {
			section = name
			fmt.Fprintf(w, "\n%s\n", section)
		}
		value := string(s.Value)
		how := "default"
		if s.Set {
			how = "set " + settingTime(s.At)
		}
		scope := s.Scope
		if scope == "" {
			scope = "?"
		}
		title := s.Title
		if title == "" {
			title = s.Name
		}
		fmt.Fprintf(w, "  %-7s %-62s %-12s (%s; %s)\n", scope, title, value, how, s.Name)
	}
	for _, t := range p.Other {
		fmt.Fprintf(w, "\n%s [%s]\n", t.Title, t.Table)
		if len(t.Rows) == 0 {
			fmt.Fprintln(w, "  (no row)")
		}
		for _, r := range t.Rows {
			fmt.Fprintf(w, "  %s\n", r)
		}
	}
	if len(p.Facts) > 0 {
		fmt.Fprintln(w, "\nFacts of the device (not choices)")
		keys := make([]string, 0, len(p.Facts))
		for k := range p.Facts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "  %s: %s\n", k, p.Facts[k])
		}
	}
}

// Print writes the owner's shared settings.
func (g GlobalSettings) Print(w io.Writer) {
	fmt.Fprintf(w, "Global settings (the same on every device), as the service holds them; written %s\n", g.Written.Local().Format("2006-01-02 15:04:05"))
	for _, s := range g.Settings {
		fmt.Fprintf(w, "  %-24s %-14s (set %s; service key %s)\n", s.Name, s.Value, settingTime(s.At), s.Key)
	}
	if len(g.Shared) > 0 {
		fmt.Fprintln(w, "Also shared by every device (rows held):")
		keys := make([]string, 0, len(g.Shared))
		for k := range g.Shared {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "  %s: %d\n", k, g.Shared[k])
		}
	}
}
