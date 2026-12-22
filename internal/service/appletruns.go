// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/marcelocantos/jevons/internal/padmod"
)

// alertSound is a named sound as the bundle's sounds.luau lists it, in the
// order they are given out. Luau defines them; the service only hands out
// and checks the names.
type alertSound struct{ ID, Name string }

var alertSoundLine = regexp.MustCompile(`(?m)^\t\{ id = "([a-z]+)", name = "([^"]+)"`)

var alertSounds = func() []alertSound {
	b, err := padmod.Load()
	if err != nil {
		panic(err)
	}
	var out []alertSound
	for _, m := range alertSoundLine.FindAllStringSubmatch(b.Modules["sounds"], -1) {
		out = append(out, alertSound{m[1], m[2]})
	}
	if len(out) == 0 {
		panic("sounds.luau lists no sounds")
	}
	return out
}()

// soundID is a sound's id from its id or name in any case, or a sound made to
// order as given.
func soundID(raw json.RawMessage) (json.RawMessage, error) {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		for _, s := range alertSounds {
			if strings.EqualFold(name, s.ID) || strings.EqualFold(name, s.Name) {
				return json.RawMessage(`"` + s.ID + `"`), nil
			}
		}
	}
	var made map[string]any
	if json.Unmarshal(raw, &made) == nil && len(made) > 0 {
		return raw, nil
	}
	names := make([]string, len(alertSounds))
	for i, s := range alertSounds {
		names[i] = s.ID
	}
	return nil, fmt.Errorf("no sound %s: use %s, or a JSON object of notes, rhythm, direction, character, pace, pitch and volume", raw, strings.Join(names, ", "))
}

// newRun is NAME/run as it starts: NAME's row with a state of its own, named
// after the run and with a topic, since only that tells several apart.
func (b *appletBook) newRun(of, run string) (*appletRow, error) {
	row, err := b.one(of)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("no applet named %s (jevons applet list)", of)
	}
	runs, err := b.rows("WHERE substr(name, 1, ?) = ?", len(of)+1, of+"/")
	if err != nil {
		return nil, err
	}
	if len(runs) >= maxAppletRuns {
		return nil, fmt.Errorf("%d runs of %s already: stop one first", len(runs), of)
	}
	words := strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(run))
	if words == "" {
		words = run
	}
	label, _ := json.Marshal(strings.ToUpper(words[:1]) + words[1:])
	row.Name = of + "/" + run
	row.State = `{"label":` + string(label) + `,"topic":true}`
	row.Running, row.StateAt, row.ShownAt, row.HiddenAt, row.StartedAt, row.Device = false, 0, 0, 0, 0, ""
	return row, b.db.Exec("INSERT INTO applet (name, title, about, source, hash, updated_at, state) VALUES (?, ?, ?, ?, ?, ?, ?)",
		row.Name, row.Title, row.About, row.Source, row.Hash, row.UpdatedAt, row.State)
}

// soundFor settles which sound a run with a topic has: the one the owner
// just chose, the one asked for, the one it had, or the first that no other
// running one uses. What it had is not kept if another has it by now.
func (b *appletBook) soundFor(c AppletCommand, state string, now int64) (string, error) {
	set := func(id string) (string, error) {
		return mergeState(state, map[string]json.RawMessage{"sound": json.RawMessage(`"` + id + `"`)}, nil, now)
	}
	if c.clock != nil {
		if !slices.ContainsFunc(alertSounds, func(s alertSound) bool { return s.ID == c.clock.Sound }) {
			return state, nil
		}
		return set(c.clock.Sound)
	}
	soundOf := func(name, state string) (topic bool, id string, made bool) {
		var t struct {
			Topic bool
			Sound json.RawMessage
		}
		_ = json.Unmarshal([]byte(state), &t)
		if json.Unmarshal(t.Sound, &id) != nil && len(t.Sound) > 0 {
			return t.Topic, "", true
		}
		if id == "" && strings.HasPrefix(name, "beeper") {
			id = alertSounds[0].ID // one started before sounds had names
		}
		return t.Topic, id, false
	}
	topic, had, made := soundOf("", state)
	if !topic || made || c.State["sound"] != nil {
		return state, nil
	}
	others, err := b.rows("WHERE running = 1 AND name != ?", c.Name)
	if err != nil {
		return "", err
	}
	used := map[string]int{}
	for _, r := range others {
		if _, id, _ := soundOf(r.Name, r.State); id != "" {
			used[id]++
		}
	}
	if had != "" && used[had] == 0 {
		return state, nil
	}
	best := alertSounds[0].ID
	for _, s := range alertSounds {
		if used[s.ID] < used[best] {
			best = s.ID
		}
	}
	return set(best)
}

// knownPad is the full name of the pad that device names: its name or id in
// any case, or a part of one pad's name. The caller holds s.mu.
func (s *Server) knownPad(device string) (string, error) {
	devices, err := s.registry.Devices()
	if err != nil {
		return "", err
	}
	for _, l := range s.sessions {
		if l.user != nil {
			devices = append(devices, l.user.dev)
		}
	}
	var names, like []string
	add := func(list []string, name string) []string {
		if slices.Contains(list, name) {
			return list
		}
		return append(list, name)
	}
	for _, d := range devices {
		if strings.EqualFold(device, d.ID) || strings.EqualFold(device, d.Name) {
			return device, nil
		}
		if d.Name == "" {
			continue
		}
		names = add(names, d.Name)
		if strings.Contains(strings.ToLower(d.Name), strings.ToLower(device)) {
			like = add(like, d.Name)
		}
	}
	if len(like) == 1 {
		return like[0], nil
	}
	slices.Sort(names)
	known := "no pad is paired"
	if len(names) > 0 {
		known = "the pads are " + strings.Join(names, ", ")
	}
	if len(like) > 1 {
		return "", fmt.Errorf("%q fits more than one pad: %s", device, known)
	}
	return "", fmt.Errorf("no pad called %q: %s", device, known)
}
