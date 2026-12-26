// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// A car left on the old config is asked about while it is connected, again an
// hour later, and the owner hears of it only once it has been driven and
// still lacks the config (🎯T1492).
func TestCarLeftOnTheOldConfig(t *testing.T) {
	s := openServer(t)
	h, err := openCarHistory(filepath.Join(t.TempDir(), "car-history.db"), carKey(bytes.Repeat([]byte{1}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	cars := func(streaming bool) {
		s.shareCar(carFacts{revision: "r", Vehicles: []carVehicle{
			{ID: "bingo", Name: "Bingo", Streaming: streaming, vinDigest: "d1"},
			{ID: "bluey", Name: "Bluey", Streaming: streaming, vinDigest: "d2"},
		}})
	}
	asked, has := 0, false
	var fail error
	reconcile := func(context.Context) ([]carConfigReport, error) {
		asked++
		return []carConfigReport{
			{Car: "d1", Paired: true, Current: has, Sent: !has, Why: "the config was sent; the car has not confirmed it yet"},
			{Car: "d2", Paired: true, Current: true},
		}, fail
	}
	at := time.UnixMilli(1_800_000_000_000)
	keep := func(after time.Duration) { s.keepCarConfig(context.Background(), h, at.Add(after), reconcile) }
	card := func() string { return s.carCards()["bingo/config"] }

	cars(false)
	keep(0)
	if asked != 0 {
		t.Fatal("asked with every car asleep")
	}
	cars(true)
	keep(0)
	keep(59 * time.Minute)
	keep(time.Hour)
	if asked != 2 {
		t.Fatalf("asked %d times in an hour with a car lacking the config, want 2", asked)
	}
	if card() != "" {
		t.Fatalf("a card before any drive: %q", card())
	}
	if err := h.write([]carReading{{"", "Gear", "enum", "ShiftStateD", at.Add(90 * time.Minute).UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	// The row's car is the key's id of the VIN written; rename it to Bingo.
	if err := h.db.Exec("UPDATE car_reading SET car = 'bingo'"); err != nil {
		t.Fatal(err)
	}
	keep(2 * time.Hour)
	if card() != "Bingo is not sending all its readings" {
		t.Fatalf("after a drive, card = %q", card())
	}
	if up := s.carCards()["bluey/config"]; up != "" {
		t.Fatalf("a card for the car that has the config: %q", up)
	}
	has = true
	keep(3 * time.Hour)
	if card() != "" {
		t.Fatalf("the card stayed once the car had the config: %q", card())
	}
	keep(8 * time.Hour)
	if asked != 4 {
		t.Fatalf("asked %d times; with every car current the next is after %s", asked, carConfigEvery)
	}

	// A check that keeps failing is said after a day, and taken back.
	fail = errors.New("keychain locked")
	keep(9 * time.Hour)
	keep(32 * time.Hour)
	if s.carCards()["config-check"] != "" {
		t.Fatal("said before a day of failing")
	}
	keep(33 * time.Hour)
	if s.carCards()["config-check"] == "" {
		t.Fatal("a day of failing was not said")
	}
	fail = nil
	keep(34 * time.Hour)
	if s.carCards()["config-check"] != "" {
		t.Fatal("the card stayed once the check worked")
	}
}

// A car whose key is not paired is the owner's to act on, said at once.
func TestCarWithoutTheKeyIsSaidAtOnce(t *testing.T) {
	s := openServer(t)
	h, err := openCarHistory(filepath.Join(t.TempDir(), "car-history.db"), carKey(bytes.Repeat([]byte{1}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	s.shareCar(carFacts{revision: "r", Vehicles: []carVehicle{{ID: "bingo", Name: "Bingo", Streaming: true, vinDigest: "d1"}}})
	s.keepCarConfig(context.Background(), h, time.Now(), func(context.Context) ([]carConfigReport, error) {
		return []carConfigReport{{Car: "d1", Why: "the app's key is not paired in this car"}}, nil
	})
	if s.carCards()["bingo/config"] == "" {
		t.Fatal("no card for an unpaired car")
	}
}
