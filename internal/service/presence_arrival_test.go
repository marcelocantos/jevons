// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The rows a pad is given as the owner leaves and comes back, from the
// presence facts themselves. This is the service's half of the chain from a
// fact to the card on a pad: internal/webpad/luau/presence_arrival_test.mjs
// runs the pad's whole bundle over the same file. A change of what the
// service gives a pad fails here, and UPDATE_GOLDEN=1 writes the file again,
// which the pad's test then has to accept.
const arrivalGolden = "testdata/presence-arrival.json"

func TestPresenceArrivalRowsGivenToAPad(t *testing.T) {
	f := newFakeT3(t)
	fold, car := twoPads(t, f)
	writeTopics(t, f.server, []record{
		{"id": "tarnby", "title": "Old branches", "state": "waiting_on_owner", "ask": "Delete them?", "options": []record{{"label": "Delete", "send": "Delete them."}}},
		{"id": "lunch", "title": "Lunch", "state": "in_progress"},
		{"id": "at-mac", "title": "Presence", "state": "in_progress", needsPresence: presenceMac},
		{"id": "mac-notes", "title": "Notes for the desk", "state": "in_progress", needsPresence: presenceMac},
		{"id": "car-screen", "title": "Car screen", "state": "in_progress", needsPresence: presenceCar},
		// No tag: it is for the Mac by the command in it.
		{"id": "try-cmd", "title": "Try it", "state": "in_progress", "detail": "Run this:\n\n```sh run\necho hi\n```"},
	})

	var mu sync.Mutex
	hands := MacActivity{Idle: time.Second}
	set := func(to MacActivity) {
		mu.Lock()
		defer mu.Unlock()
		hands = to
	}
	f.server.presencePoll = 5 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	f.server.UseMacPresence(ctx, func(bool) (MacActivity, error) {
		mu.Lock()
		defer mu.Unlock()
		return hands, nil
	})
	mac := func(state, signal string) {
		t.Helper()
		waitUntil(t, "the Mac is "+state+" ("+signal+")", func() bool {
			rows, err := f.server.store.read()
			if err != nil {
				t.Fatal(err)
			}
			return slices.ContainsFunc(rows.Facts, func(x presenceFact) bool {
				return x.Context == presenceMac && x.State == state && x.Signal == signal
			})
		})
		projectTopics(t, f.server)
	}
	inCar := func(state, signal string) {
		t.Helper()
		now := time.Now()
		car.dev.write(t, `INSERT INTO presence_report (context, source, state, since, confidence, signal, expires) VALUES ('car', 'car_bluetooth', ?, ?, 0.9, ?, ?)
			ON CONFLICT(context, source) DO UPDATE SET state=excluded.state, since=excluded.since, signal=excluded.signal, expires=excluded.expires`,
			state, now.UnixMilli(), signal, now.Add(presenceLease).UnixMilli())
		car.sync("device", car.dev)
		projectTopics(t, f.server)
	}

	golden := &arrivalRows{devices: map[string]string{fold.id: "fold", car.id: "car-phone"}, times: map[string]int{}}
	stage := func(name string) {
		t.Helper()
		fold.sync("chat", fold.chat)
		golden.take(t, name, fold.chat)
	}

	inCar(presenceAway, "disconnected")
	mac(presencePresent, "input")
	// The owner opens the Presence card on the Fold.
	fold.dev.write(t, "INSERT INTO topic_pick VALUES(1,'at-mac',?,'tap')", time.Now().UnixMilli())
	fold.sync("device", fold.dev)
	projectTopics(t, f.server)
	stage("at the desk")

	set(MacActivity{Idle: time.Second, Locked: true})
	mac(presenceAway, "locked")
	stage("locked")

	set(MacActivity{Idle: time.Second})
	mac(presencePresent, "input")
	stage("unlocked")

	inCar(presencePresent, "bluetooth")
	stage("in the car")

	inCar(presenceAway, "disconnected")
	stage("out of the car")

	set(MacActivity{Idle: time.Hour})
	mac(presenceAway, "idle")
	stage("quiet")

	set(MacActivity{Idle: time.Second})
	mac(presencePresent, "input")
	stage("back from quiet")
	// The card they had open stayed through the quiet, so it has not come
	// back from anywhere.
	fold.check("SELECT CAST(count(*) AS TEXT) FROM hold_lifted WHERE topic='at-mac'", "0")

	// Quiet, and only then locked: a departure after all.
	set(MacActivity{Idle: time.Hour})
	mac(presenceAway, "idle")
	stage("quiet again")
	set(MacActivity{Idle: time.Hour, Locked: true})
	mac(presenceAway, "locked")
	stage("quiet, then locked")
	set(MacActivity{Idle: time.Second})
	mac(presencePresent, "input")
	stage("back after the lock")
	stop()

	got, err := json.MarshalIndent(golden.stages, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(arrivalGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(arrivalGolden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the rows a pad is given differ from %s (UPDATE_GOLDEN=1 writes them again; then run presence_arrival_test.mjs):\n%s", arrivalGolden, got)
	}
}

type arrivalStage struct {
	Name   string              `json:"name"`
	Tables map[string][]record `json:"tables"`
}

// arrivalRows is the pad's topic tables at each stage, with what differs from
// run to run made stable: a time is the number of the stage that first had
// it in that column of that row, and a device's id its name. (By its value
// alone, "a second ago" at one stage could be the very millisecond of another
// time at an earlier one.)
type arrivalRows struct {
	stages  []arrivalStage
	devices map[string]string
	times   map[string]int
}

func (a *arrivalRows) take(t *testing.T, name string, chat *link) {
	t.Helper()
	s := arrivalStage{Name: name, Tables: map[string][]record{}}
	n := len(a.stages) + 1
	for table, order := range map[string]string{
		"topic": "ord", "topic_source": "pk", "topic_selected": "pk", "topic_choice": "topic_id",
		"hold": "topic, kind", "hold_lifted": "topic, kind", "presence": "context", "presence_fact": "context, source",
	} {
		result, err := chat.db.Query("SELECT * FROM " + table + " ORDER BY " + order)
		if err != nil {
			t.Fatal(err)
		}
		rows := rowsOf(result)
		for _, row := range rows {
			delete(row, "pk")
			// Lease renewal has its own clock test. These stages hold the
			// order of arrivals independently of heartbeat scheduling.
			delete(row, "expires")
			of := fmt.Sprint(table, row["id"], row["topic"], row["topic_id"], row["context"], row["source"])
			if table == "topic_source" || table == "topic_selected" {
				row["pk"] = 1
			}
			for column, value := range row {
				switch v := value.(type) {
				case int64:
					// A time in milliseconds.
					if v > 1_000_000_000_000 {
						key := fmt.Sprint(of, column, v)
						if a.times[key] == 0 {
							a.times[key] = n
						}
						row[column] = fmt.Sprintf("time:%d", a.times[key])
					}
				case string:
					for id, device := range a.devices {
						v = strings.ReplaceAll(v, id, device)
					}
					row[column] = v
				}
			}
			if table == "topic_source" {
				row["version"], row["links"], row["icons"] = fmt.Sprintf("stage-%d", n), "{}", "{}"
			}
		}
		s.Tables[table] = rows
	}
	a.stages = append(a.stages, s)
}
