// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

)

// What the relay logged while the Mac was away is written down, not just the
// latest value of each field, and what it appends afterwards is too.
func TestCarHistoryCatchesUpFromTheRelaysLog(t *testing.T) {
	feed := newFakeCarFeed(t, "token")
	web := httptest.NewServer(feed)
	t.Cleanup(web.Close)
	logged := func(value string, at int64) {
		t.Helper()
		feed.set(t, "Soc", "float", value, at)
		if err := feed.db.Exec("INSERT INTO reading (vin, field, kind, value, created_at) VALUES (?, 'Soc', 'float', ?, ?)", testCarVIN, value, at); err != nil {
			t.Fatal(err)
		}
	}
	// Three values before this Mac ever asked: the latest table holds one.
	logged("80", 1000)
	logged("60", 2000)
	logged("70", 3000)

	root := t.TempDir()
	db, err := openServiceDB(filepath.Join(root, "car-replica.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := carKey(bytes.Repeat([]byte{1}, 32))
	h, err := openCarHistory(filepath.Join(root, "car-history.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	wrote := make(chan bool, 16)
	h.wrote = func(caughtUp bool) { wrote <- caughtUp }
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		followCar(ctx, db, key, carPipe{client: web.Client(), url: web.URL, token: "token", history: h}, func(carFacts) {})
	}()
	defer func() { stop(); <-done }()
	heard := func() bool {
		t.Helper()
		var caughtUp bool
		waitUntil(t, "the history to be written", func() bool {
			select {
			case caughtUp = <-wrote:
				return true
			default:
				return false
			}
		})
		return caughtUp
	}
	if !heard() {
		t.Error("the first read did not say it had caught up")
	}
	want := []string{"float 80 1000", "float 60 2000", "float 70 3000"}
	// Sorted by value: the planner orders by the car's time.
	if got := carReadings(t, h, "Soc"); !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("after catching up: %v, want %v", got, want)
	}
	feed.mu.Lock()
	logged2 := "INSERT INTO reading (vin, field, kind, value, created_at) VALUES ('" + testCarVIN + "', 'Soc', 'float', '69', 4000)"
	if err := feed.db.Exec(logged2); err != nil {
		t.Fatal(err)
	}
	feed.mu.Unlock()
	heard()
	if got := carReadings(t, h, "Soc"); len(got) != 4 || got[3] != "float 69 4000" {
		t.Fatalf("after an append: %v", got)
	}
}

// carDiary writes a car's past into the history, by hand, from Monday
// 2 February 2026.
type carDiary struct {
	t     *testing.T
	h     *carHistory
	car   string
	level float64
}

func diaryAt(day, hour, minute int) time.Time {
	return time.Date(2026, 2, 2+day, hour, minute, 0, 0, time.Local)
}

func (d *carDiary) add(t time.Time, state string, home bool) {
	d.t.Helper()
	for _, f := range [][3]string{
		{"Soc", "float", strconv.FormatFloat(d.level, 'f', -1, 64)},
		{"DetailedChargeState", "enum", "DetailedChargeState" + state},
		{"LocatedAtHome", "bool", strconv.FormatBool(home)},
	} {
		if err := d.h.db.Exec(`INSERT INTO car_reading (car, field, kind, value, at, heard) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(car, field, at) DO UPDATE SET value = excluded.value`, d.car, f[0], f[1], f[2], t.UnixMilli(), t.UnixMilli()); err != nil {
			d.t.Fatal(err)
		}
	}
}

// weeks of weekday commutes at work% each and 4% errands at weekends,
// charged to 90 at 21:00.
func (d *carDiary) weeks(n int, work float64) {
	d.level = 90
	d.add(diaryAt(0, 4, 0), "Disconnected", true)
	for day := range n * 7 {
		out, back, cost := 8, 17, work
		if day%7 >= 5 {
			out, back, cost = 10, 11, 4
		}
		d.add(diaryAt(day, out, 0), "Disconnected", true)
		d.add(diaryAt(day, out, 1), "Disconnected", false)
		d.level -= cost / 2
		d.add(diaryAt(day, out, 40), "Disconnected", false)
		d.add(diaryAt(day, back, 0), "Disconnected", false)
		d.level -= cost / 2
		d.add(diaryAt(day, back, 40), "Disconnected", true)
		for m := 0; ; m += 30 {
			state := "Charging"
			if d.level >= 90 {
				d.level, state = 90, "Complete"
			}
			d.add(diaryAt(day, 21, m), state, true)
			if state == "Complete" {
				break
			}
			d.level += 5
		}
	}
}

type planWorld struct {
	t            *testing.T
	s            *Server
	bingo, bluey *carDiary
}

func newPlanWorld(t *testing.T, weeks int) *planWorld {
	t.Helper()
	w := newSecretWorld(t, nil)
	h, err := openCarHistory(filepath.Join(t.TempDir(), "car-history.db"), carKey("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.close)
	p := &planWorld{t: t, s: w.server, bingo: &carDiary{t: t, h: h, car: "bingo"}, bluey: &carDiary{t: t, h: h, car: "bluey"}}
	p.bingo.weeks(weeks, 30)
	p.bluey.weeks(weeks, 8)
	p.s.plan.history = h
	p.s.shareCar(carFacts{revision: "r", Vehicles: []carVehicle{{ID: "bingo", Name: "Bingo"}, {ID: "bluey", Name: "Bluey"}}})
	return p
}

// now records how a car stands and runs the planner then. The low-charge
// card reads the feed's facts, so they are kept in step.
func (p *planWorld) now(at time.Time, d *carDiary, level float64, state string, home bool) {
	p.t.Helper()
	d.level = level
	d.add(at, state, home)
	p.s.mu.Lock()
	p.s.car.Facts = slices.DeleteFunc(p.s.car.Facts, func(f carFact) bool { return f.Car == d.car })
	p.s.car.Facts = append(p.s.car.Facts,
		carFact{Car: d.car, Field: "Soc", Kind: "float", Value: strconv.FormatFloat(level, 'f', -1, 64), At: at.UnixMilli()},
		carFact{Car: d.car, Field: "DetailedChargeState", Kind: "enum", Value: "DetailedChargeState" + state})
	p.s.car.revision += "."
	facts := p.s.car
	p.s.mu.Unlock()
	p.s.lowChargeCards(facts)
	p.s.planCards(at)
}

func (p *planWorld) card(key string) contextTopic {
	p.s.topics.mu.Lock()
	defer p.s.topics.mu.Unlock()
	return p.s.topics.state.Context["notice:car/"+key]
}

func (p *planWorld) dismiss(at time.Time) {
	p.s.topics.mu.Lock()
	defer p.s.topics.mu.Unlock()
	id := "notice:car/" + carPlanKey
	if p.s.topics.state.Snoozes == nil {
		p.s.topics.state.Snoozes = map[string]snooze{}
	}
	p.s.topics.state.Snoozes[id] = snooze{Hash: p.s.topics.state.Context[id].Hash, Dismissed: true, At: at.UnixMilli()}
}

func (p *planWorld) shows() bool {
	_, dismissed, _ := p.s.carNotice(carPlanKey)
	return p.card(carPlanKey).Badge != "" && !dismissed
}

// The card through a week: it waits for the time, speaks for the low-charge
// card, goes when the car is plugged in or leaves, stays dismissed for the
// day unless it becomes urgent, and comes back the next.
func TestCarPlanCard(t *testing.T) {
	p := newPlanWorld(t, 3)
	// Monday 23 February, after three weeks. The household plugs in at 21:00.
	p.now(diaryAt(21, 18, 0), p.bluey, 90, "Disconnected", true)
	p.now(diaryAt(21, 18, 0), p.bingo, 48, "Disconnected", true)
	if c := p.card(carPlanKey); c.Badge != "" {
		t.Fatalf("a card before the time: %+v", c)
	}
	p.s.plan.mu.Lock()
	rows := slices.Clone(p.s.plan.rows)
	p.s.plan.mu.Unlock()
	if len(rows) != 2 || rows[0].Car != "bingo" || rows[0].Status != "ready" || rows[0].Role != "first" || rows[0].At != diaryAt(21, 21, 0).UnixMilli() {
		t.Fatalf("rows: %+v", rows)
	}
	p.now(diaryAt(21, 21, 0), p.bingo, 48, "Disconnected", true)
	c := p.card(carPlanKey)
	if c.Badge != "Put Bingo on the charger" || !strings.HasPrefix(c.Summary, "Bingo is at 48%, and Tuesday is usually a work day, which takes up to 30%.") {
		t.Fatalf("card: %q %q", c.Badge, c.Summary)
	}
	p.now(diaryAt(21, 21, 1), p.bingo, 47, "Disconnected", true)
	if got := p.card(carPlanKey); got.Summary != c.Summary || got.Hash != c.Hash {
		t.Fatalf("a point of charge changed the card: %q", got.Summary)
	}
	p.now(diaryAt(21, 21, 2), p.bingo, 28, "Disconnected", true)
	if low := p.card("bingo/low"); low.Badge != "" {
		t.Fatalf("the low-charge card beside the plan: %+v", low)
	}
	p.now(diaryAt(21, 21, 3), p.bingo, 48, "Charging", true)
	if p.shows() {
		t.Fatal("plugged in, and the card stands")
	}
	p.now(diaryAt(21, 21, 4), p.bingo, 48, "Disconnected", true)
	if !p.shows() {
		t.Fatal("unplugged again, and no card")
	}
	p.now(diaryAt(21, 21, 5), p.bingo, 48, "Disconnected", false)
	if p.shows() {
		t.Fatal("the car left, and the card stands")
	}

	// Dismissed: gone for the day, though it clears and would come back.
	p.now(diaryAt(21, 21, 10), p.bingo, 48, "Disconnected", true)
	p.dismiss(diaryAt(21, 21, 11))
	p.now(diaryAt(21, 21, 20), p.bingo, 48, "Disconnected", true)
	if p.shows() {
		t.Fatal("dismissed, and shown again")
	}
	p.now(diaryAt(21, 21, 30), p.bingo, 48, "Disconnected", false)
	p.now(diaryAt(21, 22, 0), p.bingo, 48, "Disconnected", true)
	if p.shows() {
		t.Fatal("dismissed, gone and back the same day")
	}
	// Too low for what is left of the day: that is worth saying again.
	p.now(diaryAt(22, 6, 0), p.bingo, 40, "Disconnected", true)
	if !p.shows() {
		t.Fatalf("urgent, and nothing shown: %+v", p.card(carPlanKey))
	}
	// Dismissed while urgent: that holds for the day too.
	p.dismiss(diaryAt(22, 6, 1))
	p.now(diaryAt(22, 6, 5), p.bingo, 39, "Disconnected", true)
	if p.shows() {
		t.Fatal("an urgent card dismissed came back")
	}
	p.now(diaryAt(23, 21, 0), p.bingo, 40, "Disconnected", true)
	if !p.shows() {
		t.Fatal("the next day, and still hidden")
	}
}

// Nothing is raised while the household sleeps unless it cannot wait.
func TestCarPlanCardAtNight(t *testing.T) {
	p := newPlanWorld(t, 3)
	p.now(diaryAt(21, 1, 0).AddDate(0, 0, 1), p.bingo, 56, "Disconnected", true)
	if p.shows() {
		t.Fatalf("raised at 1 am: %+v", p.card(carPlanKey))
	}
}

// Before there are 14 days there is no card, the rows say how far it has got,
// and the preview says the same.
func TestCarPlanLearning(t *testing.T) {
	p := newPlanWorld(t, 1)
	p.now(diaryAt(7, 21, 0), p.bingo, 30, "Disconnected", true)
	if c := p.card(carPlanKey); c.Badge != "" {
		t.Fatalf("a card while learning: %+v", c)
	}
	p.s.plan.mu.Lock()
	rows := slices.Clone(p.s.plan.rows)
	p.s.plan.mu.Unlock()
	if len(rows) != 2 || rows[0].Status != "learning" || rows[0].Summary != "Learning: 6 of 14 days" {
		t.Fatalf("rows: %+v", rows)
	}
	d, ok := p.s.decideCars(diaryAt(7, 21, 0))
	n := d.preview(diaryAt(7, 21, 0))
	if !ok || n.Title != "Learning: 6 of 14 days" || !strings.Contains(n.Body, "Bingo: Learning: 6 of 14 days.") || n.validate() != nil {
		t.Fatalf("preview: %v %+v", ok, n)
	}
}

// A tap on car/plan is answered once with a preview card.
func TestCarPlanTry(t *testing.T) {
	p := newPlanWorld(t, 1)
	device := clientLink(t, deviceDDL+"\nCREATE TABLE car_plan_try (pk INTEGER PRIMARY KEY, at INTEGER NOT NULL);", false)
	l := &session{feed: p.s.topics, device: device}
	p.s.topics.server = p.s
	take := func() contextTopic {
		t.Helper()
		if err := l.takeCarPlanTry(); err != nil {
			t.Fatal(err)
		}
		return p.card(carPlanTryKey)
	}
	if c := take(); c.Badge != "" {
		t.Fatal("a preview with no tap")
	}
	device.write(t, "INSERT INTO car_plan_try (pk, at) VALUES (1, "+strconv.FormatInt(time.Now().UnixMilli(), 10)+")")
	first := take()
	if first.Badge == "" || !strings.HasSuffix(first.Summary, "A preview, on the cars as they are now.") {
		t.Fatalf("preview: %+v", first)
	}
	if take().Hash != first.Hash {
		t.Fatal("the same tap raised it again")
	}
}

// The plan's rows reach a pad, and nothing in them says where a car is.
func TestCarPlanRowsReachThePad(t *testing.T) {
	p := newPlanWorld(t, 3)
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	first := p.s.openFor(t, "first")
	p.now(diaryAt(21, 21, 0), p.bingo, 48, "Disconnected", true)
	first.mu.Lock()
	directSync(t, first.chat, pad)
	first.mu.Unlock()
	got := pad.column(t, "SELECT car || ' ' || name || ' ' || status || ' ' || role FROM car_plan ORDER BY car")
	if want := []string{"bingo Bingo ready first", "bluey Bluey ready "}; !slices.Equal(got, want) {
		t.Fatalf("pad: %v, want %v", got, want)
	}
}

func TestCarSignalProjection(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	// 40,000 a day over 31 days is 1.24 million.
	if got := projectSignals(280_000, 0, carSignalsSince, now); got != 1_240_000 {
		t.Fatalf("a week: %d", got)
	}
	// An hour's record counts as a day: the first connection sends every field.
	if got := projectSignals(500, 0, time.Hour, now); got != 15_500 {
		t.Fatalf("an hour: %d", got)
	}
	if got := projectSignals(0, 1_300_000, carSignalsSince, now); got != 1_300_000 {
		t.Fatalf("a month already spent: %d", got)
	}
	if n := signalNotice(1_100_000, 0, false); n != nil {
		t.Fatalf("under: %+v", n)
	}
	n := signalNotice(1_240_000, 0, false)
	if n == nil || n.Op != "raise" || !strings.Contains(n.Body, "1.24 million") || !strings.Contains(n.Body, "recording stops") || n.validate() != nil {
		t.Fatalf("over: %+v", n)
	}
	if n := signalNotice(1_250_000, 1_240_000, true); n != nil {
		t.Fatalf("a small change: %+v", n)
	}
	if n := signalNotice(1_150_000, 1_240_000, true); n != nil {
		t.Fatalf("hovering: %+v", n)
	}
	if n := signalNotice(1_000_000, 1_240_000, true); n == nil || n.Op != "clear" {
		t.Fatalf("well under: %+v", n)
	}
}
