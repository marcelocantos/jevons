// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/chargeplan"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Which car to put on the one charger, and when (the owner, 2026-12-25:
// docs/design/tesla.md "Which car to plug in"). chargeplan learns each
// car's habits from car-history.db and decides; this file runs it, writes a
// row a car for the pads (car_plan), and keeps the one card that asks the
// owner to plug a car in (notice car/plan).
//
// It decides again when a car's charge, charge port or "at home" changes,
// and every minute, which covers the suggested time and a new day. Habits
// are learned once a car day, and again after the feed is read afresh.

const (
	carPlanKey     = "plan"
	carPlanTryKey  = "sample/plan"
	settingCarPlan = "car_plan_card"      // the card as raised
	settingPlanNo  = "car_plan_dismissed" // the dismissal that holds today
	settingPlanTry = "car_plan_try_at"

	// The card is not newly raised while the household sleeps, unless a car
	// is too low for the rest of the day.
	carPlanQuietFrom = 23
	carPlanQuietTo   = 7
	// A standing card's words change when its first car's charge has moved
	// by this much: each change can notify again.
	carPlanMoved = 5
	// How much of the past habits are learned from.
	carPlanPast = 200 * 24 * time.Hour
)

// carPlanFields are the recorded fields the planner reads. The last two say
// how long a charge takes before one has been seen.
var carPlanFields = map[string]bool{
	"Soc": true, "DetailedChargeState": true, "LocatedAtHome": true,
	"TimeToFullCharge": true, "ChargeLimitSoc": true,
}

// carPlanRow is what the pads hold of one car's plan. It says nothing of
// where the car is.
type carPlanRow struct {
	Car, Name, Status, Summary, Role, Night string
	Days, Needed, Wait                      int
	Level, Target                           float64
	At, SwapAt                              int64
}

// carPlanState is the planner's own, under mu, which is held only briefly
// (a session may hold its lock while taking it). run serialises decisions.
type carPlanState struct {
	run     sync.Mutex
	mu      sync.Mutex
	history *carHistory
	// vehicles are the cars the feed holds (shareCar).
	vehicles []carVehicle
	habits  map[string]chargeplan.Habits
	day     time.Time
	rows    []carPlanRow
	version int
	quiet   map[string]bool // cars the plan card speaks for
}

// carDecision is one run of the planner.
type carDecision struct {
	plan chargeplan.Plan
	cars []chargeplan.Now
	name map[string]string
	// unsaid are cars that have never said whether they are at home.
	unsaid map[string]bool
}

func (d carDecision) called(id string) string {
	if n := d.name[id]; n != "" && len(n) <= 60 {
		return n
	}
	return "The car"
}

// relearn drops what was learned: the past has changed.
func (s *Server) relearnCars() {
	s.plan.mu.Lock()
	s.plan.habits = nil
	s.plan.mu.Unlock()
}

// decideCars runs the planner on the cars the feed holds, as recorded up to
// now. ok is false when there is nothing to run it on.
func (s *Server) decideCars(now time.Time) (carDecision, bool) {
	d := carDecision{name: map[string]string{}, unsaid: map[string]bool{}}
	// Only leaf locks: a pad's preview tap comes here under its session's.
	s.plan.mu.Lock()
	vehicles, h := s.plan.vehicles, s.plan.history
	if day := chargeplan.DayOf(now, time.Local); s.plan.habits == nil || !day.Equal(s.plan.day) {
		s.plan.habits, s.plan.day = map[string]chargeplan.Habits{}, day
	}
	habits := s.plan.habits
	s.plan.mu.Unlock()
	if h == nil || len(vehicles) == 0 {
		return d, false
	}
	for _, v := range vehicles {
		values, err := h.values(v.ID, now.Add(-carPlanPast).UnixMilli())
		if err != nil {
			log.Printf("car plan: %v", err)
			return d, false
		}
		c := chargeplan.Now{Car: v.ID}
		d.name[v.ID], d.unsaid[v.ID] = v.Name, true
		for _, x := range values {
			if x.At.After(now) {
				break
			}
			switch x.Field {
			case "LocatedAtHome":
				d.unsaid[v.ID] = false
			case "TimeToFullCharge":
				if hours, err := strconv.ParseFloat(x.Value, 64); err == nil && hours >= 0 && hours < 100 {
					c.FullIn = time.Duration(hours * float64(time.Hour))
				}
			case "ChargeLimitSoc":
				if limit, err := strconv.ParseFloat(x.Value, 64); err == nil && limit > 0 && limit <= 100 {
					c.Limit = limit
				}
			}
		}
		readings := chargeplan.Readings(values)
		for len(readings) > 0 && readings[len(readings)-1].At.After(now) {
			readings = readings[:len(readings)-1]
		}
		if n := len(readings); n > 0 {
			c.Level, c.State, c.Where = readings[n-1].Level, readings[n-1].State, readings[n-1].Where
		}
		s.plan.mu.Lock()
		learned, ok := habits[v.ID]
		s.plan.mu.Unlock()
		if !ok {
			learned = chargeplan.Learn(readings, now, time.Local)
			s.plan.mu.Lock()
			habits[v.ID] = learned
			s.plan.mu.Unlock()
		}
		c.Habits = learned
		d.cars = append(d.cars, c)
	}
	d.plan = chargeplan.Decide(d.cars, now, time.Local)
	return d, true
}

func learning(days int) string {
	return fmt.Sprintf("Learning: %d of %d days", min(days, chargeplan.MinDays), chargeplan.MinDays)
}

// standing is how one car stands, in a sentence.
func (d carDecision) standing(o chargeplan.Outlook) string {
	name := d.called(o.Car)
	switch {
	case !o.Known && d.unsaid[o.Car]:
		return name + ": " + learning(o.Days) + ". It has not yet said whether it is at home, which the plan needs."
	case !o.Known:
		return name + ": " + learning(o.Days) + "."
	case o.Wait >= chargeplan.Nights:
		return fmt.Sprintf("%s is at %.0f%% and fine for the week.", name, o.Level)
	case o.Wait > 0:
		return fmt.Sprintf("%s is at %.0f%% and can wait until %s.", name, o.Level, o.Night.Weekday())
	}
	return fmt.Sprintf("%s is at %.0f%% and needs charge tonight.", name, o.Level)
}

func (d carDecision) rows(now time.Time) []carPlanRow {
	var out []carPlanRow
	for _, o := range d.plan.Cars {
		r := carPlanRow{Car: o.Car, Name: d.name[o.Car], Status: "learning", Summary: learning(o.Days),
			Days: min(o.Days, chargeplan.MinDays), Needed: chargeplan.MinDays, Level: math.Round(o.Level)}
		if o.Known {
			r.Status, r.Summary, r.Wait, r.Target = "ready", d.standing(o), o.Wait, math.Ceil(o.Target)
			r.Night = o.Night.Format("2006-01-02")
		}
		switch o.Car {
		case d.plan.First:
			r.Role, r.At = "first", d.plan.At.Truncate(time.Minute).UnixMilli()
			if !d.plan.At.After(now) {
				r.At = 0 // now
			}
		case d.plan.Then:
			r.Role = "then"
			if !d.plan.SwapAt.IsZero() {
				r.SwapAt = d.plan.SwapAt.Round(15 * time.Minute).UnixMilli()
			}
		}
		out = append(out, r)
	}
	return out
}

// urgent is whether a car the plan names is too low for the rest of today.
func (d carDecision) urgent() bool {
	return slices.ContainsFunc(d.plan.Cars, func(o chargeplan.Outlook) bool {
		return o.Urgent && (o.Car == d.plan.First || o.Car == d.plan.Then)
	})
}

// carPlanCard is the card as it was raised.
type carPlanCard struct {
	Shape  string  `json:"shape"`
	Level  float64 `json:"level"`
	Urgent bool    `json:"urgent"`
}

// shape is everything a change of which is worth new words.
func (d carDecision) shape() carPlanCard {
	p := d.plan
	c := carPlanCard{Urgent: d.urgent()}
	c.Shape = fmt.Sprint(p.First, "|", p.Then, "|", p.Off, "|", p.FirstOn, p.Short, c.Urgent)
	for _, o := range p.Cars {
		if o.Car == p.First {
			c.Level = o.Level
		} else if o.Known {
			c.Shape += fmt.Sprint("|", o.Car, o.Wait >= chargeplan.Nights, o.Night.Format("0102"))
		}
	}
	return c
}

// carNotice is a car notice as it stands: whether there is one, and whether
// the owner has dismissed it, and when.
func (s *Server) carNotice(key string) (up, dismissed bool, at int64) {
	id := "notice:car/" + key
	f := s.topics
	f.mu.Lock()
	defer f.mu.Unlock()
	c, up := f.state.Context[id]
	w := f.state.Snoozes[id]
	return up, up && w.Dismissed && w.Hash == c.Hash, w.At
}

func (s *Server) planSetting(name string) string {
	if s.store == nil {
		return ""
	}
	v, err := s.store.setting(name)
	if err != nil {
		log.Printf("car plan: %v", err)
	}
	return v
}

func (s *Server) keepPlanSetting(name, value string) {
	if s.store == nil {
		return
	}
	if err := s.store.setSetting(name, value); err != nil {
		log.Printf("car plan: %v", err)
	}
}

// planCards runs the planner and brings the rows, the card and the
// low-charge cards into line with it.
func (s *Server) planCards(now time.Time) {
	s.plan.run.Lock()
	defer s.plan.run.Unlock()
	d, ok := s.decideCars(now)
	if !ok {
		return
	}
	change := func(n NoticeChange) {
		if err := s.changeNotice(n); err != nil {
			log.Printf("car plan notice: %v", err)
		}
	}
	up, dismissed, dismissedAt := s.carNotice(carPlanKey)
	var was carPlanCard
	_ = json.Unmarshal([]byte(s.planSetting(settingCarPlan)), &was)
	// A dismissal holds for the car day it was made in.
	if dismissed {
		no := strconv.FormatInt(dismissedAt, 10) + "|" + strconv.FormatBool(was.Urgent)
		if no != s.planSetting(settingPlanNo) {
			s.keepPlanSetting(settingPlanNo, no)
		}
	}
	at, urgentThen, _ := strings.Cut(s.planSetting(settingPlanNo), "|")
	noAt, _ := strconv.ParseInt(at, 10, 64)
	refused := noAt > 0 && chargeplan.DayOf(time.UnixMilli(noAt), time.Local).Equal(chargeplan.DayOf(now, time.Local))

	title, body := chargeplan.Say(d.plan, d.called, time.Local)
	is := d.shape()
	sameCar := up && strings.HasPrefix(was.Shape, d.plan.First+"|")
	show := title != "" && (!d.plan.At.After(now) || sameCar)
	mute := refused && !(is.Urgent && urgentThen != "true")
	hour := now.In(time.Local).Hour()
	asleep := !up && !is.Urgent && (hour >= carPlanQuietFrom || hour < carPlanQuietTo)
	switch {
	case !show:
		if up {
			change(NoticeChange{Op: "clear", Source: "car", Key: carPlanKey})
			up = false
		}
	case asleep, mute && (!up || dismissed):
	case up && !dismissed && is.Shape == was.Shape && math.Abs(is.Level-was.Level) < carPlanMoved:
	default:
		n := NoticeChange{Op: "raise", Source: "car", Key: carPlanKey, Title: title, Body: body, Severity: "warning",
			Kind: noticeState, Revision: d.plan.First}
		// Another car's card, or one put back after a dismissal, is new.
		n.Anew = !sameCar || dismissed
		change(n)
		data, _ := json.Marshal(is)
		s.keepPlanSetting(settingCarPlan, string(data))
		up = true
	}
	_, dismissed, _ = s.carNotice(carPlanKey)

	quiet := map[string]bool{}
	if up && !dismissed {
		for i, o := range d.plan.Cars {
			if o.Known && d.cars[i].Where == chargeplan.Home {
				quiet[o.Car] = true
			}
		}
	}
	rows := d.rows(now)
	s.plan.mu.Lock()
	changed := !slices.Equal(rows, s.plan.rows)
	if changed {
		s.plan.rows, s.plan.version = rows, s.plan.version+1
	}
	s.plan.quiet = quiet
	s.plan.mu.Unlock()
	s.mu.Lock()
	facts := s.car
	s.mu.Unlock()
	s.lowChargeCards(facts)
	if changed {
		for l := range s.eachOpenSession() { // l.mu held, session open
			if err := l.writeCarPlan(); err != nil {
				log.Printf("share car plan: %v", err)
			}
		}
	}
}

// writeCarPlan writes the plan's rows into this pad's chat database when
// they changed. The caller holds l.mu.
func (l *session) writeCarPlan() error {
	s := l.feed.server
	if s == nil || l.closed || l.chat == nil || !l.hasTable(l.chat, "car_plan") {
		return nil
	}
	s.plan.mu.Lock()
	rows, version := s.plan.rows, s.plan.version
	s.plan.mu.Unlock()
	if l.carPlanWritten == version {
		return nil
	}
	err := l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		if err := pruneCars(tx, "car_plan", "car", func(i int) string { return rows[i].Car }, len(rows)); err != nil {
			return err
		}
		for _, r := range rows {
			if err := tx.Exec(`INSERT INTO car_plan (car, name, status, summary, days, needed, level, role, at, swap_at, wait, night, target)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(car) DO UPDATE SET (name, status, summary, days, needed, level, role, at, swap_at, wait, night, target) =
					(excluded.name, excluded.status, excluded.summary, excluded.days, excluded.needed, excluded.level,
					 excluded.role, excluded.at, excluded.swap_at, excluded.wait, excluded.night, excluded.target)
				WHERE (name, status, summary, days, needed, level, role, at, swap_at, wait, night, target) IS NOT
					(excluded.name, excluded.status, excluded.summary, excluded.days, excluded.needed, excluded.level,
					 excluded.role, excluded.at, excluded.swap_at, excluded.wait, excluded.night, excluded.target)`,
				r.Car, r.Name, r.Status, r.Summary, r.Days, r.Needed, r.Level, r.Role, r.At, r.SwapAt, r.Wait, r.Night, r.Target); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		l.carPlanWritten = version
	}
	return err
}

// preview is the card the planner would raise on the cars as they are now,
// or how far it has got learning them.
func (d carDecision) preview(now time.Time) NoticeChange {
	title, body := chargeplan.Say(d.plan, d.called, time.Local)
	days, ready := chargeplan.MinDays, false
	var cars []string
	for _, o := range d.plan.Cars {
		ready = ready || o.Known
		if !o.Known {
			days = min(days, o.Days)
		}
		cars = append(cars, d.standing(o))
	}
	switch {
	case title != "":
		if d.plan.At.After(now) {
			body += " The card would appear at " + d.plan.At.In(time.Local).Format("3:04 pm") + "."
		}
		for _, o := range d.plan.Cars {
			if !o.Known {
				body += " " + d.standing(o)
			}
		}
		title = "Preview: " + title
	case !ready:
		title, body = learning(days), strings.Join(cars, " ")
	default:
		title, body = "Preview: no car needs plugging in now", strings.Join(cars, " ")
	}
	return NoticeChange{Op: "raise", Source: "car", Key: carPlanTryKey, Title: title, Severity: "info", Kind: noticeEvent,
		Body: body + "\n\nA preview, on the cars as they are now.", Anew: true}
}

// takeCarPlanTry answers this pad's car/plan tap (targets.luau) with a
// preview card. Like takeCarSample, it must not share the topics itself:
// this pad's lock is held.
func (l *session) takeCarPlanTry() error {
	s := l.feed.server
	if s == nil || s.store == nil || l.device == nil || !l.hasDeviceColumns("car_plan_try", "at") {
		return nil
	}
	var at int64
	for r := range l.device.db.Rows("SELECT at FROM car_plan_try") {
		if err := r.Err(); err != nil {
			return err
		}
		at = max(at, r.Int64(0))
	}
	before, _ := strconv.ParseInt(s.planSetting(settingPlanTry), 10, 64)
	now := time.Now()
	if at <= before || at < now.Add(-time.Hour).UnixMilli() || l.aheadOfClock("car plan try", carPlanTryKey, at, now) {
		return nil
	}
	if err := s.store.setSetting(settingPlanTry, strconv.FormatInt(at, 10)); err != nil {
		return err
	}
	d, ok := s.decideCars(now)
	n := NoticeChange{Op: "raise", Source: "car", Key: carPlanTryKey, Title: "No car to plan for yet", Severity: "info", Kind: noticeEvent, Anew: true,
		Body: "The Mac has no record from a car. It needs the car feed."}
	if ok {
		n = d.preview(now)
	}
	id := "notice:" + n.Source + "/" + n.Key
	return l.feed.replaceContext(id, false, map[string]contextTopic{id: toolTopic(n, now.UnixMilli())})
}
