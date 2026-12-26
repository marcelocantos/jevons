// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The owner's cars, from Tesla's Fleet Telemetry (docs/design/tesla.md).
//
// A car streams to the owner's Fly app (issuepipe), which keeps each
// field's latest value in car.db, a sqlpipe master. This service is that
// master's one replica: it follows car.db over POST /v1/pipe/car (a long
// poll, bearer token from the login keychain), and writes the facts the
// pads need into each chat database: car_vehicle, car_fact and
// car_source, keyed by the car's id and the field. The pads read them;
// nothing is asked of the car or of Tesla by a pad.
//
// The VIN stays on this Mac. A car's id on the pads is a keyed digest of
// it (HMAC-SHA256 under a random key kept in the service's private
// directory), so no one who holds a pad's database can work the VIN out
// from the id. What reaches the pads is the allow-listed fields below,
// which include the destination's name (the pads are the owner's own
// devices, and "trip status" speaks it) and the time and distance to
// arrival. Coordinates never do: every field of kind "location" (the
// car's position, the destination's coordinates) is dropped when the
// facts are read, whatever its name.

const (
	teslaService     = "com.canticode.jevons.tesla"
	teslaPipeAccount = "car-pipe"
	// teslaPipeTimeout is above the server's 25 s long poll.
	teslaPipeTimeout = 40 * time.Second
	teslaMaxReply    = 16 << 20
	// teslaIDKeyFile holds the install's random key for car ids, in the
	// service's private directory (0700), never on a pad.
	teslaIDKeyFile = "car-id.key"
	// What the car.db replica may put on the pads. A row outside these
	// bounds is untrusted input and is left out.
	teslaMaxCars  = 8
	teslaMaxBytes = 256
	// teslaMaxSignals is every field the pads take, for every car they
	// take: the most rows a well-formed replica can hold for them. A
	// replica with far more is not the feed this build was written for.
	teslaMaxSignalRows = 4096
)

// The feed's retry delays: every failure path waits and doubles from
// teslaBackoffMin to teslaBackoffMax (variables so tests can shrink them).
var (
	teslaBackoffMin = 2 * time.Second
	teslaBackoffMax = 2 * time.Minute
	// teslaProblemAfter is how long failures must last before the pads are
	// told the feed is down. issuepipe holds the follower's place for 10 s
	// after its last request, and that request can be a 25 s long poll, so
	// a restarted Jevons is refused (409) for up to 35 s by its own
	// previous run. Failures shorter than that are not news.
	teslaProblemAfter = 45 * time.Second
)

// waitCarBackoff waits out one backoff, or returns false when ctx has ended.
func waitCarBackoff(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// carKinds are the value kinds that reach the pads. "location" is not one:
// coordinates never leave the Mac.
var carKinds = map[string]bool{"string": true, "int": true, "float": true, "bool": true, "enum": true, "invalid": true}

// carPadFields are the fields written to the pads, by Tesla's names
// (fleet-telemetry vehicle_data.proto). Tesla's units: minutes, miles,
// percent, hours (TimeToFullCharge).
var carPadFields = map[string]bool{
	"VehicleName":                        true,
	"Gear":                               true,
	"DestinationName":                    true,
	"MinutesToArrival":                   true,
	"MilesToArrival":                     true,
	"RouteTrafficMinutesDelay":           true,
	"ExpectedEnergyPercentAtTripArrival": true,
	"Soc":                                true,
	"BatteryLevel":                       true,
	"EstBatteryRange":                    true,
	"DetailedChargeState":                true,
	"TimeToFullCharge":                   true,
	"ChargeLimitSoc":                     true,
}

type carVehicle struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Streaming bool   `json:"streaming"`
	SeenAt    int64  `json:"seen_at"`
	// vinDigest matches tesla-auth's account of the car; no pad gets it.
	vinDigest string
}

type carFact struct {
	Car   string `json:"car"`
	Field string `json:"field"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
	At    int64  `json:"at"`
}

// carFacts is what the pads hold, with a revision that changes only when
// a fact does.
type carFacts struct {
	Vehicles []carVehicle
	Facts    []carFact
	revision string
	// problem says the feed is not being followed; the last facts stay.
	problem string
	since   int64
}

// carKey is the install's secret for car ids.
type carKey []byte

// id is a car's name on the pads: a keyed digest of its VIN. Without the
// key it cannot be computed from, or checked against, a guessed VIN.
func (k carKey) id(vin string) string {
	m := hmac.New(sha256.New, k)
	m.Write([]byte("jevons-car:" + vin))
	return hex.EncodeToString(m.Sum(nil))[:16]
}

// loadCarKey reads the install's car-id key from root, making it on first
// use. It is made once, whole and private (a temporary file linked into
// place, so a crash leaves no short key and a race has one winner).
func loadCarKey(root string) (carKey, error) {
	path := filepath.Join(root, teslaIDKeyFile)
	read := func() (carKey, error) {
		b, err := readPrivateFile(path, 1024)
		if err != nil {
			return nil, err
		}
		if len(b) != 32 {
			return nil, fmt.Errorf("%s is damaged; delete it to make a new one (car ids change)", teslaIDKeyFile)
		}
		return b, nil
	}
	if k, err := read(); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return k, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(root, ".car-id-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(key); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return read()
}

// carText is whether s may reach a pad as text: valid UTF-8 within the
// bound, with no control, format (bidirectional overrides and isolates,
// zero-width marks), line or paragraph separator, or private-use characters.
// The one format character let through is the zero-width joiner, which
// emoji sequences need and which reorders nothing.
func carText(s string) bool {
	return len(s) <= teslaMaxBytes && utf8.ValidString(s) && strings.IndexFunc(s, carUnsafeRune) < 0
}

func carUnsafeRune(r rune) bool {
	switch {
	case r == '\u200d':
		return false
	case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r):
		return true
	}
	return r == '\u2028' || r == '\u2029'
}

// carValue is whether a row from car.db is fit for the pads: a known kind,
// text within bounds, and a number that is a finite number.
func carValue(kind, value string) bool {
	if !carKinds[kind] || !carText(value) {
		return false
	}
	switch kind {
	case "int":
		_, err := strconv.ParseInt(value, 10, 64)
		return err == nil
	case "float":
		f, err := strconv.ParseFloat(value, 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case "bool":
		_, err := strconv.ParseBool(value)
		return err == nil
	case "invalid":
		return value == ""
	}
	return true
}

// readCarFacts reads the replica's state as the pads should see it. The
// replica's rows come from outside: a row with an unknown kind, a value out
// of bounds, or a car beyond the first teslaMaxCars is left out, and no
// location is ever kept.
func readCarFacts(db *sqlpipe.Database, key carKey) (carFacts, error) {
	var f carFacts
	if err := checkCarSchema(db); err != nil {
		return f, err
	}
	veh, err := db.Query("SELECT vin, connected, seen_at FROM vehicle ORDER BY vin LIMIT ?", teslaMaxCars)
	if err != nil {
		return f, err
	}
	ids := map[string]string{}
	for _, r := range veh.Rows {
		vin := text(r[0])
		ids[vin] = key.id(vin)
	}
	names := map[string]string{}
	// The replica is the master's to fill, so what is read from it is
	// bounded in the query: only the first teslaMaxCars cars' rows, only
	// fields the pads take, no location, no value over the bound.
	// (One row per car and field; the LIMIT is that product.)
	fields := make([]string, 0, len(carPadFields))
	for name := range carPadFields {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	args := []any{teslaMaxCars}
	for _, name := range fields {
		args = append(args, name)
	}
	args = append(args, teslaMaxBytes, teslaMaxCars*len(fields))
	sig, err := db.Query(`SELECT vin, field, kind, value, created_at FROM signal
		WHERE vin IN (SELECT vin FROM vehicle ORDER BY vin LIMIT ?)
		AND field IN (?`+strings.Repeat(", ?", len(fields)-1)+`)
		AND kind != 'location' AND length(CAST(value AS BLOB)) <= ?
		ORDER BY vin, field LIMIT ?`, args...)
	if err != nil {
		return f, err
	}
	for _, r := range sig.Rows {
		vin, field, kind, value := text(r[0]), text(r[1]), text(r[2]), text(r[3])
		id, ok := ids[vin]
		// A location is dropped by kind, not by name: coordinates stay on
		// the Mac whatever field carries them.
		if !ok || kind == "location" || !carPadFields[field] || !carValue(kind, value) {
			continue
		}
		if field == "VehicleName" && kind == "string" {
			names[vin] = value
		}
		f.Facts = append(f.Facts, carFact{Car: id, Field: field, Kind: kind, Value: value, At: integer(r[4])})
	}
	for _, r := range veh.Rows {
		vin := text(r[0])
		sum := sha256.Sum256([]byte(vin))
		f.Vehicles = append(f.Vehicles, carVehicle{ID: ids[vin], Name: names[vin], Streaming: integer(r[1]) != 0, SeenAt: integer(r[2]), vinDigest: hex.EncodeToString(sum[:])})
	}
	sort.Slice(f.Facts, func(i, j int) bool {
		if f.Facts[i].Car != f.Facts[j].Car {
			return f.Facts[i].Car < f.Facts[j].Car
		}
		return f.Facts[i].Field < f.Facts[j].Field
	})
	data, _ := json.Marshal(struct {
		V []carVehicle
		F []carFact
	}{f.Vehicles, f.Facts})
	f.revision = digest(string(data))
	return f, nil
}

// carSchema is the part of issuepipe's car.db this build reads, by table
// and column. The replica adopts whatever schema the master sends, so it is
// checked on every read: a master that changes it (or a replica whose
// "vehicle" is a view) is a visible failure, not a surprise from a query.
var carSchema = map[string][]string{
	"vehicle": {"vin", "connected", "seen_at"},
	"signal":  {"vin", "field", "kind", "value", "created_at"},
}

func checkCarSchema(db *sqlpipe.Database) error {
	types, err := db.Query("SELECT name, type FROM sqlite_master WHERE name IN ('vehicle', 'signal')")
	if err != nil {
		return err
	}
	kind := map[string]string{}
	for _, r := range types.Rows {
		kind[text(r[0])] = text(r[1])
	}
	for _, table := range []string{"vehicle", "signal"} {
		if kind[table] != "table" {
			return fmt.Errorf("the car feed's schema is not the one this build reads: no table %q", table)
		}
		cols, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
		if err != nil {
			return err
		}
		have := map[string]bool{}
		for _, r := range cols.Rows {
			have[text(r[0])] = true
		}
		for _, want := range carSchema[table] {
			if !have[want] {
				return fmt.Errorf("the car feed's schema is not the one this build reads: %q has no column %q", table, want)
			}
		}
	}
	n, err := db.Query("SELECT count(*) FROM signal")
	if err != nil {
		return err
	}
	if len(n.Rows) == 1 && integer(n.Rows[0][0]) > teslaMaxSignalRows {
		return fmt.Errorf("the car feed holds %d signals, more than the %d a car feed has", integer(n.Rows[0][0]), teslaMaxSignalRows)
	}
	return nil
}

func text(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	}
	return ""
}

func integer(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case float64:
		return int64(t)
	}
	return 0
}

// carPipe is the HTTP side of the replica: one batch out, one batch back.
type carPipe struct {
	client *http.Client
	url    string
	token  string
	// follower names this process to the feed, which serves one follower
	// at a time and refuses a second visibly (issuepipe docs/tesla.md).
	follower string
	// history writes down what the feed brings; nil keeps none.
	history     *carHistory
	waitBackoff func(context.Context, time.Duration) bool // set by a test before following
}

func (p carPipe) exchange(ctx context.Context, out []sqlpipe.Message) ([]sqlpipe.Message, error) {
	body := make([]sqlpipe.OutMessage, len(out))
	for i, m := range out {
		body[i] = sqlpipe.OutMessage{Msg: m}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(batch(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	if p.follower != "" {
		req.Header.Set("X-Follower", p.follower)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, teslaMaxReply+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("car feed answered HTTP %d", resp.StatusCode)
	}
	if len(data) > teslaMaxReply {
		return nil, errors.New("car feed reply is too large")
	}
	return unpack(data)
}

// followCar keeps the replica level with car.db and calls share whenever
// the facts or the feed's health change. It returns when ctx ends.
//
// Every way a round can fail (the transport, a message the replica
// refuses, a replica left in an error state, a reset or converge that
// fails) takes the same road: say so once, wait the backoff, double it,
// and start the round again. Only a round that leaves the replica healthy
// resets the backoff, so a feed that answers but cannot be followed is
// retried slowly, not in a loop.
func followCar(ctx context.Context, db *sqlpipe.Database, key carKey, pipe carPipe, share func(carFacts)) {
	// The issuepipe car master speaks protocol 9. Start convergence in
	// that format so the older service can read the request.
	rep, err := sqlpipe.NewReplica(db, sqlpipe.ReplicaConfig{
		SchemaPolicy: sqlpipe.SchemaAdopt, ProtocolVersion: sqlpipe.PartialDiffProtocolVersion,
	})
	if err != nil {
		log.Printf("car feed: %v", err)
		return
	}
	defer rep.Close()
	var shared carFacts
	publish := func(next carFacts) {
		if next.revision == shared.revision && next.problem == shared.problem {
			return
		}
		shared = next
		share(next)
	}
	// What the replica already holds is the last known state.
	if f, err := readCarFacts(db, key); err == nil && len(f.Vehicles) > 0 {
		publish(f)
	}
	backoff := teslaBackoffMin
	wait := pipe.waitBackoff
	if wait == nil {
		wait = waitCarBackoff
	}
	// failingSince is when the current run of failures began; zero while
	// rounds succeed.
	var failingSince time.Time
	// fail reports a failed round and waits the backoff; false means ctx
	// ended while waiting. The pads hear of it once the failures have
	// lasted teslaProblemAfter.
	fail := func(why string, err error) bool {
		log.Printf("car feed: %s: %v", why, err)
		if failingSince.IsZero() {
			failingSince = time.Now()
		}
		if shared.problem == "" && time.Since(failingSince) >= teslaProblemAfter {
			next := shared
			next.problem, next.since = "Car feed unavailable.", failingSince.UnixMilli()
			publish(next)
		}
		if !wait(ctx, backoff) {
			return false
		}
		backoff = min(backoff*2, teslaBackoffMax)
		return true
	}
	var out []sqlpipe.Message
	// begin is whether a round must be started (hello sent); reset says the
	// replica must be reset first.
	begin, reset := true, false
	for ctx.Err() == nil {
		if begin {
			if reset {
				if err := rep.Reset(); err != nil {
					if !fail("reset", err) {
						return
					}
					continue
				}
			}
			hello, err := rep.Converge()
			if err != nil {
				if !fail("converge", err) {
					return
				}
				continue
			}
			out = []sqlpipe.Message{hello.Msg}
			begin, reset = false, false
			pipe.history.restart()
		}
		in, err := pipe.exchange(ctx, out)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !fail("exchange", err) {
				return
			}
			// The master may have restarted; start the round again.
			begin = true
			continue
		}
		res, err := rep.HandleMessages(in)
		if err != nil {
			if !fail("the replica refused a message; converging again", err) {
				return
			}
			begin, reset = true, true
			continue
		}
		out = out[:0]
		for _, m := range res.Messages {
			out = append(out, m.Msg)
		}
		if st := rep.State(); st == sqlpipe.ReplicaError || st == sqlpipe.ReplicaInit {
			if !fail("the replica is not following; converging again", fmt.Errorf("state %d", st)) {
				return
			}
			begin, reset = true, true
			continue
		}
		if rep.State() == sqlpipe.ReplicaLive {
			pipe.history.take(db, res.Changes)
			// A replica that is live but cannot be read as car facts (a
			// schema this build does not know, too many rows) is a failed
			// round like any other: it waits the backoff, and the pads are
			// told once it has lasted.
			f, err := readCarFacts(db, key)
			if err != nil {
				if !fail("reading the replica", err) {
					return
				}
				continue
			}
			backoff, failingSince = teslaBackoffMin, time.Time{}
			publish(f)
			continue
		}
		backoff, failingSince = teslaBackoffMin, time.Time{}
	}
}

// carPipeURL is the feed's endpoint on the origin jevons.json names.
func carPipeURL(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return "", errors.New("tesla_pipe must be an https origin, such as https://example.fly.dev")
	}
	return "https://" + u.Host + "/v1/pipe/car", nil
}

// UseTeslaCar follows the car feed when jevons.json names one
// (tesla_pipe) and the login keychain holds its token. Without either it
// does nothing, and says so once.
func (s *Server) UseTeslaCar(ctx context.Context) {
	if s.config.TeslaPipe == "" {
		return
	}
	// feedOff is every way the feed cannot start: a log line, and the pads
	// are told (without a secret or a path), because a configured feed that
	// is silently off leaves the owner with stale or no facts.
	feedOff := func(why string, err error) {
		log.Printf("car feed: %v", err)
		s.shareCar(carFacts{problem: "Car feed off: " + why + ".", since: time.Now().UnixMilli()})
	}
	endpoint, err := carPipeURL(s.config.TeslaPipe)
	if err != nil {
		feedOff("tesla_pipe is not an https origin", err)
		return
	}
	token, err := loadSecret(teslaService, teslaPipeAccount)
	if err != nil {
		feedOff("its token is not in the keychain", err)
		return
	}
	_, keyErr := os.Stat(filepath.Join(s.registry.Root, teslaIDKeyFile))
	_, replicaErr := os.Stat(filepath.Join(s.registry.Root, "car-replica.db"))
	key, err := loadCarKey(s.registry.Root)
	if err != nil {
		// Without the key no car can be named.
		feedOff("its id key is damaged", err)
		return
	}
	if errors.Is(keyErr, fs.ErrNotExist) {
		// A key made now names every car afresh: a notice raised under an
		// old id could never be cleared by the new ones (nothing else knows
		// the old ids), so every car notice goes, and the pads drop the old
		// ids on the first read.
		if replicaErr == nil {
			log.Printf("car feed: %s was missing and has been made again; every car's id changes", teslaIDKeyFile)
		}
		s.clearCarNotices()
	}
	s.clearRetiredCarNotices()
	db, err := openServiceDB(filepath.Join(s.registry.Root, "car-replica.db"), "")
	if err != nil {
		feedOff("its replica cannot be opened", err)
		return
	}
	var self [8]byte
	if _, err := rand.Read(self[:]); err != nil {
		feedOff("it could not make a follower name", err)
		_ = db.Close()
		return
	}
	pipe := carPipe{
		client:   &http.Client{Timeout: teslaPipeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		url:      endpoint,
		token:    token,
		follower: hex.EncodeToString(self[:]),
	}
	// Without its history the feed still runs, and the owner is told.
	pipe.history, err = openCarHistory(filepath.Join(s.registry.Root, "car-history.db"), key)
	if err != nil {
		log.Printf("car history: not recording: %v", err)
		s.carHistoryNotice(err)
	} else {
		pipe.history.health = s.carHistoryNotice
		s.carHistoryNotice(nil)
	}
	s.carFollowers.Add(1)
	go func() {
		defer s.carFollowers.Done()
		defer db.Close()
		defer pipe.history.close()
		if pipe.history != nil {
			stop := s.planCarsFrom(ctx, pipe.history, teslaReconciler())
			defer stop() // before the history closes
		}
		followCar(ctx, db, key, pipe, s.shareCar)
	}()
}

// planCarsFrom runs the planner and the signal guard on the history until
// the returned stop: at each change the follower writes, and every minute.
// It also keeps the cars' telemetry config (carconfig.go) with reconcile,
// which may be nil.
func (s *Server) planCarsFrom(ctx context.Context, h *carHistory, reconcile func(context.Context) ([]carConfigReport, error)) (stop func()) {
	s.plan.mu.Lock()
	s.plan.history = h
	s.plan.mu.Unlock()
	// Until the feed has been read once, the record may be hours old: a card
	// decided on it could be wrong. A feed that is down does not hold the
	// planner for ever.
	var read atomic.Bool
	h.wrote = func(caughtUp bool) {
		read.Store(true)
		if caughtUp {
			s.relearnCars()
		}
		s.planCards(time.Now())
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		started := time.Now()
		var guarded time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if !read.Load() && time.Since(started) < 5*time.Minute {
				continue
			}
			now := time.Now()
			s.planCards(now)
			s.keepCarConfig(ctx, h, now, reconcile)
			if now.Sub(guarded) >= time.Hour {
				guarded = now
				s.guardCarSignals(h, now)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// clearCarNotices clears every notice the car source holds, whatever its
// key.
func (s *Server) clearCarNotices() {
	s.clearCarKeys(func(string) bool { return true })
}

// clearRetiredCarNotices clears what an earlier build raised and this one
// never clears: "has finished charging", a happy state that asked nothing of
// the owner and could not be put away (the owner, 2026-12-25).
func (s *Server) clearRetiredCarNotices() {
	s.clearCarKeys(func(key string) bool { return strings.HasSuffix(key, "/charging") })
}

func (s *Server) clearCarKeys(which func(key string) bool) {
	var keys []string
	for k := range s.carCards() {
		if which(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := s.changeNotice(NoticeChange{Op: "clear", Source: "car", Key: k}); err != nil {
			log.Printf("car notice: %v", err)
		}
	}
}

func (s *Server) shareCar(f carFacts) {
	s.mu.Lock()
	s.car = f
	s.mu.Unlock()
	s.plan.mu.Lock()
	s.plan.vehicles = f.Vehicles
	s.plan.mu.Unlock()
	s.lowChargeCards(f)
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeCar(f)
		if err != nil {
			log.Printf("share car facts: %v", err)
		}
	}
}

// roundPercent is a percentage to the nearest whole number, or "" when v
// is not a number between 0 and 100.
func roundPercent(v string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > 100 {
		return ""
	}
	return fmt.Sprintf("%.0f", f)
}

// writeCar writes the car facts into this pad's chat database when they
// changed. The caller holds l.mu.
func (l *session) writeCar(f carFacts) error {
	if l.closed || l.chat == nil || (f.revision == "" && f.problem == "") || !l.hasTable(l.chat, "car_fact") {
		return nil
	}
	stamp := f.revision + "|" + f.problem
	if l.carWritten == stamp {
		return nil
	}
	err := l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`INSERT INTO car_source (pk, problem, problem_since) VALUES (1, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET problem = excluded.problem, problem_since = excluded.problem_since
			WHERE problem IS NOT excluded.problem`, f.problem, f.since); err != nil {
			return err
		}
		for _, v := range f.Vehicles {
			if err := tx.Exec(`INSERT INTO car_vehicle (id, name, streaming, seen_at) VALUES (?, ?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET (name, streaming, seen_at) = (excluded.name, excluded.streaming, excluded.seen_at)
				WHERE (name, streaming, seen_at) IS NOT (excluded.name, excluded.streaming, excluded.seen_at)`,
				v.ID, v.Name, planFlag(v.Streaming), v.SeenAt); err != nil {
				return err
			}
		}
		// The pads mirror the feed: a car or a field it no longer holds (or
		// holds under another id, after the key changes) goes from them too.
		// A failure before any facts were read (no revision) prunes nothing:
		// the last facts stay.
		if f.revision != "" {
			if err := pruneCars(tx, "car_vehicle", "id", func(i int) string { return f.Vehicles[i].ID }, len(f.Vehicles)); err != nil {
				return err
			}
			if err := pruneCars(tx, "car_fact", "car || '|' || field", func(i int) string { return f.Facts[i].Car + "|" + f.Facts[i].Field }, len(f.Facts)); err != nil {
				return err
			}
		}
		for _, c := range f.Facts {
			if err := tx.Exec(`INSERT INTO car_fact (car, field, kind, value, at) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(car, field) DO UPDATE SET (kind, value, at) = (excluded.kind, excluded.value, excluded.at)
				WHERE (kind, value, at) IS NOT (excluded.kind, excluded.value, excluded.at)`,
				c.Car, c.Field, c.Kind, c.Value, c.At); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		l.carWritten = stamp
	}
	return err
}

// pruneCars deletes the rows of table whose key (an SQL expression) is not
// among the n keys given.
func pruneCars(tx *sqlpipe.Tx, table, expr string, key func(int) string, n int) error {
	if n == 0 {
		return tx.Exec("DELETE FROM " + table)
	}
	args := make([]any, n)
	for i := range args {
		args[i] = key(i)
	}
	return tx.Exec("DELETE FROM "+table+" WHERE "+expr+" NOT IN (?"+strings.Repeat(", ?", n-1)+")", args...)
}
