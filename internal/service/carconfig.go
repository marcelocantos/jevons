// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A car can be left on an old telemetry config: Tesla holds the new one and
// the car has not taken it (2026-12-26, one of two cars sent 16 fields
// against the other's 234 until the config was sent again). Nothing on the
// car says so, so while a car is connected this Mac asks Tesla now and then,
// through tesla-auth -reconcile, which sends the config again to a car that
// lacks it. A car still lacking it after being driven is the owner's to hear
// about (🎯T1492).

const (
	// How often Tesla is asked: seldom while every car has the config, and
	// no more than hourly while one does not (each ask can send it again).
	carConfigEvery = 6 * time.Hour
	carConfigRetry = time.Hour
	// carConfigDeadAfter is how long the check may keep failing before the
	// owner is told.
	carConfigDeadAfter = 24 * time.Hour
	carConfigTimeout   = 3 * time.Minute

	settingCarConfig = "car_config"
)

// carConfigReport is tesla-auth -reconcile's account of one car.
type carConfigReport struct {
	Car     string `json:"car"` // the VIN's SHA-256
	Current bool   `json:"current"`
	Paired  bool   `json:"paired"`
	Sent    bool   `json:"sent"`
	Why     string `json:"why"`
}

// carConfigState is what is remembered between checks, and restarts.
type carConfigState struct {
	At int64 `json:"at"` // the last check, unix ms
	// Short is, for each car without the config, when that was first seen.
	Short map[string]int64 `json:"short,omitempty"`
	// FailingSince is when the check started to fail, 0 while it works.
	FailingSince int64 `json:"failing_since,omitempty"`
}

// teslaReconciler runs the installed tesla-auth, or is nil where this Mac
// has none set up.
func teslaReconciler() func(context.Context) ([]carConfigReport, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	bin, dir := filepath.Join(home, ".local/bin/tesla-auth"), filepath.Join(home, ".local/share/tesla-auth")
	for _, p := range []string{bin, filepath.Join(dir, "deploy/fleet-telemetry-config.json")} {
		if _, err := os.Stat(p); err != nil {
			log.Printf("car config: not checked: %v", err)
			return nil
		}
	}
	return func(ctx context.Context) ([]carConfigReport, error) {
		ctx, cancel := context.WithTimeout(ctx, carConfigTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-reconcile", "-issuepipe", dir)
		var said strings.Builder
		cmd.Stderr = &said
		out, err := cmd.Output()
		if err != nil {
			// tesla-auth scrubs what it writes of secrets and VINs.
			lines := strings.Split(strings.TrimSpace(said.String()), "\n")
			return nil, fmt.Errorf("tesla-auth -reconcile: %v: %s", err, lines[len(lines)-1])
		}
		var reports []carConfigReport
		if err := json.Unmarshal(out, &reports); err != nil {
			return nil, fmt.Errorf("tesla-auth -reconcile: %v", err)
		}
		if len(reports) == 0 {
			return nil, errors.New("tesla-auth -reconcile named no car")
		}
		return reports, nil
	}
}

// keepCarConfig checks, when a check is due and a car is connected, that the
// cars have the telemetry config, and keeps the car cards that say one does
// not. A car is only there to be told while it is connected, so with every
// car asleep nothing is asked.
func (s *Server) keepCarConfig(ctx context.Context, h *carHistory, now time.Time, reconcile func(context.Context) ([]carConfigReport, error)) {
	if reconcile == nil || s.store == nil {
		return
	}
	s.mu.Lock()
	vehicles := s.car.Vehicles
	s.mu.Unlock()
	connected := false
	for _, v := range vehicles {
		connected = connected || v.Streaming
	}
	if !connected {
		return
	}
	var st carConfigState
	raw, err := s.store.setting(settingCarConfig)
	if err != nil {
		log.Printf("car config: %v", err)
		return
	}
	_ = json.Unmarshal([]byte(raw), &st) // none yet: everything is due
	wait := carConfigEvery
	if len(st.Short) > 0 || st.FailingSince != 0 {
		wait = carConfigRetry
	}
	if now.Sub(time.UnixMilli(st.At)) < wait {
		return
	}
	st.At = now.UnixMilli()
	save := func() {
		b, _ := json.Marshal(st)
		if err := s.store.setSetting(settingCarConfig, string(b)); err != nil {
			log.Printf("car config: %v", err)
		}
	}
	save() // a crash in the check does not make it run every minute
	reports, err := reconcile(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("car config: %v", err)
		if st.FailingSince == 0 {
			st.FailingSince = now.UnixMilli()
		}
		if now.Sub(time.UnixMilli(st.FailingSince)) >= carConfigDeadAfter {
			s.carConfigCard("config-check", "The cars' telemetry setup cannot be checked",
				"For a day Jevons could not ask Tesla whether each car has it. The service's log says why.", "unchecked")
		}
		save()
		return
	}
	st.FailingSince = 0
	s.carConfigCard("config-check", "", "", "")
	short := map[string]int64{}
	for _, r := range reports {
		var car carVehicle
		for _, v := range vehicles {
			if v.vinDigest == r.Car {
				car = v
			}
		}
		if car.ID == "" {
			continue // the feed holds nothing of this car yet
		}
		if r.Current {
			s.carConfigCard(car.ID+"/config", "", "", "")
			continue
		}
		since := st.Short[car.ID]
		if since == 0 {
			since = now.UnixMilli()
		}
		short[car.ID] = since
		log.Printf("car config: a car lacks the config (sent again: %t): %s", r.Sent, r.Why)
		driven, err := h.drivenSince(car.ID, since)
		if err != nil {
			log.Printf("car config: %v", err)
		}
		// Only the owner can pair a key, so that is said at once; the rest
		// is given a drive to sort itself out.
		if driven || !r.Paired {
			name := car.Name
			if name == "" || len(name) > 100 {
				name = "A car"
			}
			why := r.Why
			if why != "" {
				why = strings.ToUpper(why[:1]) + why[1:] + "."
			}
			// The reasons that pass by themselves are one state. A key the owner
			// must pair is another: put away as the first, the card says so.
			state := "waiting"
			if !r.Paired {
				state = "unpaired"
			}
			s.carConfigCard(car.ID+"/config", name+" is not sending all its readings", why, state)
		}
	}
	st.Short = short
	save()
}

// carConfigCard raises the car card under key, or clears it when title is
// "". A card already saying title of the same state (a notice's revision) is
// left as it is.
func (s *Server) carConfigCard(key, title, body, state string) {
	s.topics.mu.Lock()
	was, up := s.topics.state.Context["notice:car/"+key]
	s.topics.mu.Unlock()
	n := NoticeChange{Op: "clear", Source: "car", Key: key}
	if title != "" {
		n = NoticeChange{Op: "raise", Source: "car", Key: key, Title: title, Body: body, Severity: "warning", Kind: noticeState, Revision: state}
	}
	if (title == "" && !up) || (title != "" && up && was.Badge == title && was.Revision == state) {
		return
	}
	if err := s.changeNotice(n); err != nil {
		log.Printf("car notice: %v", err)
	}
}

// drivenSince says whether the car has been in a driving gear after since.
func (h *carHistory) drivenSince(car string, since int64) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, err := h.db.Query(`SELECT 1 FROM car_reading WHERE car = ? AND field = 'Gear'
		AND value IN ('ShiftStateD', 'ShiftStateR', 'ShiftStateN') AND at > ? LIMIT 1`, car, since)
	if err != nil {
		return false, err
	}
	return len(r.Rows) > 0, nil
}
