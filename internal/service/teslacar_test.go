// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const testCarVIN = "5YJ3TEST000000001"

// carMasterDDL is issuepipe's car.db (internal/tesla/store.go), the
// master this service follows.
const carMasterDDL = `
CREATE TABLE vehicle (pk INTEGER PRIMARY KEY, vin TEXT NOT NULL UNIQUE, connected INTEGER NOT NULL,
  connected_changed_at INTEGER NOT NULL, seen_at INTEGER NOT NULL);
CREATE TABLE signal (pk INTEGER PRIMARY KEY, vin TEXT NOT NULL, field TEXT NOT NULL, kind TEXT NOT NULL,
  value TEXT NOT NULL, created_at INTEGER NOT NULL, UNIQUE (vin, field));`

// fakeCarFeed stands in for issuepipe's POST /v1/pipe/car: the same batch
// framing, the same bearer check, a short long poll.
type fakeCarFeed struct {
	mu     sync.Mutex
	db     *sqlpipe.Database
	master *sqlpipe.Master
	token  string
}

func newFakeCarFeed(t *testing.T, token string) *fakeCarFeed {
	t.Helper()
	db, err := openServiceDB(filepath.Join(t.TempDir(), "car.db"), carMasterDDL)
	if err != nil {
		t.Fatal(err)
	}
	m, err := sqlpipe.NewMaster(db, sqlpipe.MasterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(); _ = db.Close() })
	return &fakeCarFeed{db: db, master: m, token: token}
}

func (f *fakeCarFeed) set(t *testing.T, field, kind, value string, at int64) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	err := f.db.Tx(func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`INSERT INTO vehicle (vin, connected, connected_changed_at, seen_at) VALUES (?, 1, ?, ?)
			ON CONFLICT(vin) DO NOTHING`, testCarVIN, at, at); err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO signal (vin, field, kind, value, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(vin, field) DO UPDATE SET kind = excluded.kind, value = excluded.value, created_at = excluded.created_at`,
			testCarVIN, field, kind, value, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fakeCarFeed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	msgs, err := unpack(body)
	if err != nil {
		http.Error(w, "bad batch", http.StatusBadRequest)
		return
	}
	for _, msg := range msgs {
		if sqlpipe.SessionVersion(msg, 0) > sqlpipe.PartialDiffProtocolVersion {
			http.Error(w, "unsupported car feed protocol", http.StatusBadRequest)
			return
		}
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		f.mu.Lock()
		out, err := f.master.Flush()
		for _, m := range msgs {
			switch m.(type) {
			case sqlpipe.HelloMsg, sqlpipe.BucketHashesMsg:
				out = nil
			}
			reply, herr := f.master.HandleMessage(m)
			if herr != nil {
				err = herr
			}
			out = append(out, reply...)
		}
		f.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if len(out) > 0 || len(msgs) > 0 || time.Now().After(deadline) {
			_, _ = w.Write(batch(out))
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCarFeedReachesThePadsAndSaysWhenChargingEnds(t *testing.T) {
	const token = "test-token-0123456789abcdef0123456789"
	feed := newFakeCarFeed(t, token)
	now := time.Now().UnixMilli()
	feed.set(t, "VehicleName", "string", "Rosie", now)
	feed.set(t, "DestinationName", "string", "Home", now)
	feed.set(t, "MinutesToArrival", "float", "12.5", now)
	feed.set(t, "ExpectedEnergyPercentAtTripArrival", "int", "41", now)
	feed.set(t, "Location", "location", "-33.5,151.25", now)
	feed.set(t, "DetailedChargeState", "enum", "DetailedChargeStateCharging", now)
	feed.set(t, "Soc", "float", "79.6", now)
	srv := httptest.NewServer(feed)
	defer srv.Close()

	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	first := s.openFor(t, "first")

	replica, err := openServiceDB(filepath.Join(t.TempDir(), "car-replica.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	key := carKey(bytes.Repeat([]byte{7}, 32))
	go func() {
		defer close(done)
		followCar(ctx, replica, key, carPipe{client: srv.Client(), url: srv.URL, token: token}, s.shareCar)
	}()
	defer func() { cancel(); <-done }()

	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	waitFor := func(what string, sql string, want []string) {
		t.Helper()
		var got []string
		for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			// The topics watcher's turn, as for every other notice
			// (notice_socket.go raises through the same changeNotice).
			projectTopics(t, s)
			first.mu.Lock()
			directSync(t, first.chat, pad)
			first.mu.Unlock()
			if got = pad.column(t, sql); reflect.DeepEqual(got, want) {
				return
			}
		}
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	id := key.id(testCarVIN)
	waitFor("pad car facts", "SELECT car || ' ' || field || '=' || value FROM car_fact ORDER BY field", []string{
		id + " DestinationName=Home",
		id + " DetailedChargeState=DetailedChargeStateCharging",
		id + " ExpectedEnergyPercentAtTripArrival=41",
		id + " MinutesToArrival=12.5",
		id + " Soc=79.6",
		id + " VehicleName=Rosie",
	})
	waitFor("pad cars", "SELECT id || ' ' || name || ' ' || streaming FROM car_vehicle", []string{id + " Rosie 1"})

	// The VIN and the car's whereabouts stay on the Mac.
	for _, q := range []string{"SELECT id || name FROM car_vehicle", "SELECT car || field || value FROM car_fact"} {
		for _, v := range pad.column(t, q) {
			if strings.Contains(v, testCarVIN) || strings.Contains(v, "151.25") {
				t.Fatalf("the pad holds %q", v)
			}
		}
	}

	// Charging ends while the feed is followed: a notice says so.
	feed.set(t, "DetailedChargeState", "enum", "DetailedChargeStateComplete", now+1000)
	waitFor("charge notice", "SELECT id FROM topic WHERE id LIKE 'notice:car/%'", []string{"notice:car/" + id + "/charging"})
	// Unplugged: the notice goes.
	feed.set(t, "DetailedChargeState", "enum", "DetailedChargeStateDisconnected", now+2000)
	waitFor("cleared notice", "SELECT id FROM topic WHERE id LIKE 'notice:car/%'", nil)
}

func TestCarFeedRefusedSaysSoAndKeepsTheFacts(t *testing.T) {
	feed := newFakeCarFeed(t, "right-token-0123456789abcdef012345")
	srv := httptest.NewServer(feed)
	defer srv.Close()
	replica, err := openServiceDB(filepath.Join(t.TempDir(), "car-replica.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	got := make(chan carFacts, 4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	oldMin, oldAfter := teslaBackoffMin, teslaProblemAfter
	teslaBackoffMin, teslaProblemAfter = 50*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { teslaBackoffMin, teslaProblemAfter = oldMin, oldAfter })
	began := time.Now()
	go func() {
		defer close(done)
		followCar(ctx, replica, carKey(bytes.Repeat([]byte{7}, 32)), carPipe{client: srv.Client(), url: srv.URL, token: "wrong"}, func(f carFacts) { got <- f })
	}()
	defer func() { cancel(); <-done }()
	select {
	case f := <-got:
		if f.problem != "Car feed unavailable." || f.since == 0 {
			t.Fatalf("shared %+v", f)
		}
		// Said only once the failures outlasted teslaProblemAfter, and
		// dated from the first of them.
		// Measured against the failure's own time, not the test's start: a
		// loaded machine can start the first failure late, and the claim is
		// that the report came teslaProblemAfter after it.
		first := time.UnixMilli(f.since)
		if first.Before(began.Add(-time.Millisecond)) || time.Since(first) < teslaProblemAfter-5*time.Millisecond {
			t.Fatalf("said after %v, since %v after the start", time.Since(began), first.Sub(began))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a refused feed said nothing")
	}
}

func TestChargeNoticeNeedsALiveChange(t *testing.T) {
	charged := carFacts{Facts: []carFact{{Car: "c", Field: "DetailedChargeState", Value: "DetailedChargeStateComplete"}}}
	if n := chargeNotices(carFacts{}, charged); len(n) != 0 {
		t.Fatalf("a restart that found the car charged raised %v", n)
	}
	charging := carFacts{Facts: []carFact{{Car: "c", Field: "DetailedChargeState", Value: "DetailedChargeStateCharging"}}}
	n := chargeNotices(charging, charged)
	if len(n) != 1 || n[0].Op != "raise" || n[0].validate() != nil {
		t.Fatalf("charging to complete gave %+v", n)
	}
}

func TestCarPipeURLTakesOnlyAnHTTPSOrigin(t *testing.T) {
	if got, err := carPipeURL("https://example.fly.dev"); err != nil || got != "https://example.fly.dev/v1/pipe/car" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"http://example.fly.dev", "https://user@example.fly.dev", "https://example.fly.dev/x", "example.fly.dev", ""} {
		if _, err := carPipeURL(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestCarIDCannotBeDerivedFromTheVINWithoutTheKey(t *testing.T) {
	// The old scheme: an unkeyed digest of the VIN, which anyone holding a
	// pad's database could check a guessed VIN against.
	old := digest("jevons-car:" + testCarVIN)[:16]
	keyA := carKey(bytes.Repeat([]byte{1}, 32))
	keyB := carKey(bytes.Repeat([]byte{2}, 32))
	if keyA.id(testCarVIN) == old || keyB.id(testCarVIN) == old {
		t.Fatal("a car id is still the unkeyed digest of its VIN")
	}
	if keyA.id(testCarVIN) == keyB.id(testCarVIN) {
		t.Fatal("two installs name the same car alike")
	}
	if keyA.id(testCarVIN) != keyA.id(testCarVIN) || len(keyA.id(testCarVIN)) != 16 {
		t.Fatal("a car id is not stable")
	}
	if keyA.id(testCarVIN) == keyA.id("5YJ3TEST000000002") {
		t.Fatal("two cars share an id")
	}
}

func TestCarKeyIsMadeOnceAndKeptPrivate(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	a, err := loadCarKey(root)
	if err != nil || len(a) != 32 {
		t.Fatalf("made %d bytes, %v", len(a), err)
	}
	b, err := loadCarKey(root)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("a second load gave another key (%v)", err)
	}
	fi, err := os.Stat(filepath.Join(root, teslaIDKeyFile))
	if err != nil || fi.Mode().Perm()&0077 != 0 {
		t.Fatalf("the key file is not private: %v %v", fi, err)
	}
	other := t.TempDir()
	if err := os.Chmod(other, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := loadCarKey(other)
	if err != nil || bytes.Equal(a, c) {
		t.Fatalf("two installs got the same key (%v)", err)
	}
	// A short or loose file is refused, not used.
	if err := os.WriteFile(filepath.Join(other, teslaIDKeyFile), []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCarKey(other); err == nil {
		t.Fatal("a damaged key was used")
	}
}

func TestCarFactsAreBoundedAndNeverCarryALocation(t *testing.T) {
	db, err := openServiceDB(filepath.Join(t.TempDir(), "replica.db"), carMasterDDL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	put := func(vin, field, kind, value string) {
		t.Helper()
		if err := db.Exec("INSERT INTO vehicle (vin, connected, connected_changed_at, seen_at) VALUES (?, 1, 1, 1) ON CONFLICT(vin) DO NOTHING", vin); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO signal (vin, field, kind, value, created_at) VALUES (?, ?, ?, ?, 1)", vin, field, kind, value); err != nil {
			t.Fatal(err)
		}
	}
	put(testCarVIN, "VehicleName", "string", "Rosie")
	put(testCarVIN, "Soc", "float", "80")
	// A location is dropped by kind, even under a name the pads take.
	put(testCarVIN, "DestinationName", "location", "-33.5,151.25")
	put(testCarVIN, "Location", "location", "-33.5,151.25")
	put(testCarVIN, "DestinationLocation", "location", "-33.5,151.25")
	// Rows outside the bounds are left out.
	put(testCarVIN, "MinutesToArrival", "weird", "5")
	put(testCarVIN, "MilesToArrival", "float", "NaN")
	put(testCarVIN, "EstBatteryRange", "float", "+Inf")
	put(testCarVIN, "ChargeLimitSoc", "int", "eighty")
	put(testCarVIN, "Gear", "enum", strings.Repeat("x", teslaMaxBytes+1))
	put(testCarVIN, "DetailedChargeState", "enum", "Detailed\nChargeState")
	// More cars than a house has: only the first teslaMaxCars are kept.
	for i := range 2 * teslaMaxCars {
		put(fmt.Sprintf("5YJ3ZZZZ%09d", i), "Soc", "float", "50")
	}
	key := carKey(bytes.Repeat([]byte{3}, 32))
	f, err := readCarFacts(db, key)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range f.Facts {
		if c.Car == key.id(testCarVIN) {
			got = append(got, c.Field+"="+c.Value)
		}
		if strings.Contains(c.Value, "151.25") || c.Kind == "location" {
			t.Fatalf("a location reached the pads: %+v", c)
		}
	}
	if !reflect.DeepEqual(got, []string{"Soc=80", "VehicleName=Rosie"}) {
		t.Fatalf("facts = %v", got)
	}
	if len(f.Vehicles) != teslaMaxCars {
		t.Fatalf("%d cars, want %d", len(f.Vehicles), teslaMaxCars)
	}
}

// feedStub answers every request with the same body and counts them.
func feedStub(t *testing.T, status int, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// Every way a round can fail waits the backoff: a feed that answers but
// cannot be followed is not retried in a loop.
func TestCarFeedFailuresAllBackOff(t *testing.T) {
	oldMin, oldMax := teslaBackoffMin, teslaBackoffMax
	teslaBackoffMin, teslaBackoffMax = 100*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { teslaBackoffMin, teslaBackoffMax = oldMin, oldMax })

	protocolError := batch([]sqlpipe.OutMessage{{Msg: sqlpipe.ErrorMsg{Code: sqlpipe.ErrorCode(1), Detail: "no"}}})
	for name, c := range map[string]struct {
		status int
		body   []byte
	}{
		"transport failure":           {http.StatusInternalServerError, nil},
		"a message the replica fails": {http.StatusOK, protocolError},
		"an unreadable batch":         {http.StatusOK, []byte{9, 9, 9}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, n := feedStub(t, c.status, c.body)
			replica, err := openServiceDB(filepath.Join(t.TempDir(), "car-replica.db"), "")
			if err != nil {
				t.Fatal(err)
			}
			defer replica.Close()
			// Run until it has been refused three times, however long a
			// loaded machine takes; a fixed run time is a flake.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				for deadline := time.Now().Add(30 * time.Second); n.Load() < 3 && time.Now().Before(deadline); {
					time.Sleep(5 * time.Millisecond)
				}
				cancel()
			}()
			began := time.Now()
			followCar(ctx, replica, carKey(bytes.Repeat([]byte{7}, 32)), carPipe{client: srv.Client(), url: srv.URL, token: "t"}, func(carFacts) {})
			// Backoff waits (100, 200, ... ms) separate the rounds: a loop
			// with no wait would make three in microseconds.
			if got := n.Load(); got < 3 || time.Since(began) < 100*time.Millisecond {
				t.Fatalf("%d rounds in %v", got, time.Since(began))
			}
		})
	}
}

// The pads mirror the feed: a car it no longer holds goes from them, and
// a failure before any facts were read takes nothing away.
func TestPadsLoseACarTheFeedNoLongerHolds(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	first := s.openFor(t, "first")
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	write := func(f carFacts) {
		t.Helper()
		first.mu.Lock()
		defer first.mu.Unlock()
		if err := first.writeCar(f); err != nil {
			t.Fatal(err)
		}
		directSync(t, first.chat, pad)
	}
	two := carFacts{
		Vehicles: []carVehicle{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}},
		Facts:    []carFact{{Car: "a", Field: "Soc", Kind: "float", Value: "1"}, {Car: "b", Field: "Soc", Kind: "float", Value: "2"}, {Car: "b", Field: "Gear", Kind: "enum", Value: "G"}},
		revision: "1",
	}
	write(two)
	if got := pad.column(t, "SELECT id FROM car_vehicle ORDER BY id"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("cars = %v", got)
	}
	one := carFacts{Vehicles: two.Vehicles[:1], Facts: two.Facts[:1], revision: "2"}
	write(one)
	if got := pad.column(t, "SELECT id FROM car_vehicle ORDER BY id"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("cars = %v", got)
	}
	if got := pad.column(t, "SELECT car || field FROM car_fact"); !reflect.DeepEqual(got, []string{"aSoc"}) {
		t.Fatalf("facts = %v", got)
	}
	// The feed fails before it says anything: the last facts stay.
	write(carFacts{problem: "Car feed unavailable.", since: 1})
	if got := pad.column(t, "SELECT id FROM car_vehicle"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("a failure took the cars: %v", got)
	}
}

func TestChargeNoticeBodyIsOnlyARealPercentage(t *testing.T) {
	for in, want := range map[string]string{"79.6": "80", "0": "0", "100": "100", "+Inf": "", "NaN": "", "1e30": "", "-5": "", "": "", "x": ""} {
		if got := roundPercent(in); got != want {
			t.Errorf("roundPercent(%q) = %q, want %q", in, got, want)
		}
	}
}

// A restarted Jevons is refused for a while by its own previous run's place
// at issuepipe (409). Failures shorter than teslaProblemAfter do not reach
// the pads.
func TestCarFeedBriefRefusalSaysNothing(t *testing.T) {
	oldMin, oldAfter := teslaBackoffMin, teslaProblemAfter
	teslaBackoffMin, teslaProblemAfter = 50*time.Millisecond, time.Hour
	t.Cleanup(func() { teslaBackoffMin, teslaProblemAfter = oldMin, oldAfter })
	srv, n := feedStub(t, http.StatusConflict, nil)
	replica, err := openServiceDB(filepath.Join(t.TempDir(), "car-replica.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	// Stop once it has been refused twice, however long a loaded machine
	// takes to get there; a fixed run time is a flake.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for deadline := time.Now().Add(30 * time.Second); n.Load() < 2 && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	var shared []carFacts
	followCar(ctx, replica, carKey(bytes.Repeat([]byte{7}, 32)), carPipe{client: srv.Client(), url: srv.URL, token: "t"}, func(f carFacts) { shared = append(shared, f) })
	if n.Load() < 2 {
		t.Fatalf("only %d rounds", n.Load())
	}
	if len(shared) != 0 {
		t.Fatalf("a brief refusal reached the pads: %+v", shared)
	}
}

// A car the feed no longer holds (gone, or renamed by a new id key) gets its
// charging notice cleared, since nothing else ever would. A failure before
// any read clears nothing.
func TestChargeNoticeOfAGoneCarIsCleared(t *testing.T) {
	prev := carFacts{revision: "1", Facts: []carFact{
		{Car: "old", Field: "DetailedChargeState", Value: "DetailedChargeStateComplete"},
		{Car: "kept", Field: "DetailedChargeState", Value: "DetailedChargeStateComplete"},
	}}
	next := carFacts{revision: "2", Facts: []carFact{{Car: "kept", Field: "DetailedChargeState", Value: "DetailedChargeStateComplete"}}}
	n := chargeNotices(prev, next)
	if len(n) != 1 || n[0].Op != "clear" || n[0].Key != "old/charging" || n[0].validate() != nil {
		t.Fatalf("gone car gave %+v", n)
	}
	if n := chargeNotices(prev, carFacts{problem: "Car feed unavailable."}); len(n) != 0 {
		t.Fatalf("a failure before any read cleared %+v", n)
	}
}

// A damaged id key turns the feed off and the pads are told, rather than
// keeping stale facts with only a log line.
func TestCarFeedWithADamagedIDKeySaysSo(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", TeslaPipe: "https://example.fly.dev", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, teslaIDKeyFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	standInSecurity(t, `echo test-token-0123456789abcdef0123456789`)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	first := s.openFor(t, "first")
	feedCtx, stopFeed := context.WithCancel(context.Background())
	t.Cleanup(func() { stopFeed(); s.carFollowers.Wait() })
	s.UseTeslaCar(feedCtx)
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	first.mu.Lock()
	directSync(t, first.chat, pad)
	first.mu.Unlock()
	if got := pad.column(t, "SELECT problem FROM car_source"); len(got) != 1 || !strings.Contains(got[0], "damaged") {
		t.Fatalf("car_source.problem = %v", got)
	}
}

// Text from the feed that could reorder or hide what the owner reads (a
// bidirectional override, a zero-width mark, a line separator) is not
// shown, while an ordinary name, accents and an emoji sequence are.
func TestCarTextRefusesFormatCharacters(t *testing.T) {
	for _, bad := range []string{
		"Rosie\u202eDaor", "\u202aRosie", "Ro\u2066sie\u2069", "Ro\u200bsie", "Ro\u200esie", "Ro\u061csie",
		"Rosie\u2028x", "Rosie\u2029", "Ro\ufeffsie", "Ro\ue000sie", "Ro\x00sie", "Ro\nsie", "Ro\x85sie", "\xff",
	} {
		if carText(bad) {
			t.Errorf("carText(%q) = true", bad)
		}
	}
	for _, good := range []string{"Rosie", "José's Model Y", "車 🚗", "👨\u200d👩\u200d👧 car", ""} {
		if !carText(good) {
			t.Errorf("carText(%q) = false", good)
		}
	}
}

// What is read from the replica is bounded in the query, and a replica that
// is not the schema this build reads is an error, not a surprise.
func TestCarReplicaIsReadWithinItsBounds(t *testing.T) {
	newDB := func(ddl string) *sqlpipe.Database {
		db, err := openServiceDB(filepath.Join(t.TempDir(), "replica.db"), ddl)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	key := carKey(bytes.Repeat([]byte{4}, 32))

	db := newDB(carMasterDDL)
	if err := db.Exec("INSERT INTO vehicle (vin, connected, connected_changed_at, seen_at) VALUES (?, 1, 1, 1)", testCarVIN); err != nil {
		t.Fatal(err)
	}
	// Rows no pad takes, under a VIN that sorts first, must not crowd out
	// the real ones, however many there are.
	for i := range 500 {
		if err := db.Exec("INSERT INTO signal (vin, field, kind, value, created_at) VALUES (?, ?, 'string', 'x', 1)", "0AAAAAAAAAAAAAAAA", fmt.Sprintf("Junk%d", i)); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO signal (vin, field, kind, value, created_at) VALUES (?, ?, 'string', 'x', 1)", testCarVIN, fmt.Sprintf("Aaa%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for field, value := range map[string]string{"Soc": "80", "VehicleName": "Rosie", "Gear": strings.Repeat("g", teslaMaxBytes+1)} {
		if err := db.Exec("INSERT INTO signal (vin, field, kind, value, created_at) VALUES (?, ?, 'string', ?, 1)", testCarVIN, field, value); err != nil {
			t.Fatal(err)
		}
	}
	f, err := readCarFacts(db, key)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range f.Facts {
		got[c.Field] = true
	}
	if len(f.Facts) != 2 || !got["Soc"] || !got["VehicleName"] {
		t.Fatalf("facts = %+v", f.Facts)
	}

	// Far more rows than a car feed has is refused whole.
	for i := range teslaMaxSignalRows {
		if err := db.Exec("INSERT INTO signal (vin, field, kind, value, created_at) VALUES ('X', ?, 'string', 'x', 1)", fmt.Sprintf("Bulk%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readCarFacts(db, key); err == nil || !strings.Contains(err.Error(), "signals") {
		t.Fatalf("an oversized replica read as %v", err)
	}

	// A schema this build does not know.
	for name, ddl := range map[string]string{
		"a column gone": `CREATE TABLE vehicle (pk INTEGER PRIMARY KEY, vin TEXT, connected INTEGER, seen_at INTEGER);
			CREATE TABLE signal (pk INTEGER PRIMARY KEY, vin TEXT, field TEXT, value TEXT, created_at INTEGER);`,
		"a table gone": `CREATE TABLE vehicle (pk INTEGER PRIMARY KEY, vin TEXT, connected INTEGER, seen_at INTEGER);`,
		"a view in place of a table": `CREATE TABLE vehicle (pk INTEGER PRIMARY KEY, vin TEXT, connected INTEGER, seen_at INTEGER);
			CREATE TABLE other (vin TEXT, field TEXT, kind TEXT, value TEXT, created_at INTEGER);
			CREATE VIEW signal AS SELECT * FROM other;`,
	} {
		if _, err := readCarFacts(newDB(ddl), key); err == nil || !strings.Contains(err.Error(), "schema") {
			t.Errorf("%s: read as %v", name, err)
		}
	}
}

// A master whose schema this build cannot read leaves the feed failing
// visibly (the pads are told once it has lasted), not spinning unbacked.
func TestCarFeedWithAForeignSchemaFailsVisibly(t *testing.T) {
	oldMin, oldMax, oldAfter := teslaBackoffMin, teslaBackoffMax, teslaProblemAfter
	teslaBackoffMin, teslaBackoffMax, teslaProblemAfter = 50*time.Millisecond, 100*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { teslaBackoffMin, teslaBackoffMax, teslaProblemAfter = oldMin, oldMax, oldAfter })

	const token = "test-token-0123456789abcdef0123456789"
	db, err := openServiceDB(filepath.Join(t.TempDir(), "car.db"), `
		CREATE TABLE vehicle (pk INTEGER PRIMARY KEY, vin TEXT NOT NULL UNIQUE, connected INTEGER NOT NULL, seen_at INTEGER NOT NULL);
		CREATE TABLE signal (pk INTEGER PRIMARY KEY, vin TEXT NOT NULL, field TEXT NOT NULL, value TEXT NOT NULL, created_at INTEGER NOT NULL, UNIQUE (vin, field));`)
	if err != nil {
		t.Fatal(err)
	}
	m, err := sqlpipe.NewMaster(db, sqlpipe.MasterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close(); _ = db.Close() })
	feed := &fakeCarFeed{db: db, master: m, token: token}
	srv := httptest.NewServer(feed)
	t.Cleanup(srv.Close)
	replica, err := openServiceDB(filepath.Join(t.TempDir(), "car-replica.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()

	var mu sync.Mutex
	var problem string
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			mu.Lock()
			p := problem
			mu.Unlock()
			if p != "" {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	followCar(ctx, replica, carKey(bytes.Repeat([]byte{7}, 32)), carPipe{client: srv.Client(), url: srv.URL, token: token}, func(f carFacts) {
		mu.Lock()
		problem = f.problem
		mu.Unlock()
	})
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(problem, "unavailable") {
		t.Fatalf("the pads were told %q of a feed that cannot be read", problem)
	}
}

func carRoot(t *testing.T, pipe string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", TeslaPipe: pipe, Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	return root
}

func carNoticeKeys(s *Server) []string {
	s.topics.mu.Lock()
	defer s.topics.mu.Unlock()
	var keys []string
	for id := range s.topics.state.Context {
		if strings.HasPrefix(id, "notice:car/") {
			keys = append(keys, id)
		}
	}
	return keys
}

// A key made afresh (lost, or first use beside old state) clears every car
// notice: none of the old ids can come back to clear their own.
func TestRemadeIDKeyClearsEveryCarNotice(t *testing.T) {
	root := carRoot(t, "https://example.fly.dev")
	standInSecurity(t, `echo test-token-0123456789abcdef0123456789`)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, k := range []string{"oldidone/charging", "oldidtwo/charging"} {
		if err := s.changeNotice(NoticeChange{Op: "raise", Source: "car", Key: k, Title: "Rosie has finished charging", Severity: "info"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.changeNotice(NoticeChange{Op: "raise", Source: "other", Key: "keep", Title: "Another source", Severity: "info"}); err != nil {
		t.Fatal(err)
	}
	if got := carNoticeKeys(s); len(got) != 2 {
		t.Fatalf("setup: car notices %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	// The follower writes its replica in the test's directory: stop it, and
	// wait for it, before the directory is removed.
	t.Cleanup(func() { cancel(); s.carFollowers.Wait() })
	s.UseTeslaCar(ctx) // no key file yet: it is made, and the old notices go
	if got := carNoticeKeys(s); len(got) != 0 {
		t.Fatalf("car notices after the key was remade: %v", got)
	}
	s.topics.mu.Lock()
	_, other := s.topics.state.Context["notice:other/keep"]
	s.topics.mu.Unlock()
	if !other {
		t.Fatal("another source's notice was cleared")
	}
	// With the key in place a restart keeps what is raised.
	if err := s.changeNotice(NoticeChange{Op: "raise", Source: "car", Key: "newid/charging", Title: "Rosie has finished charging", Severity: "info"}); err != nil {
		t.Fatal(err)
	}
	s.UseTeslaCar(ctx)
	if got := carNoticeKeys(s); len(got) != 1 {
		t.Fatalf("car notices after a restart with the key in place: %v", got)
	}
}

// Every way the configured feed cannot start tells the pads, like a
// damaged key does.
func TestCarFeedThatCannotStartSaysSo(t *testing.T) {
	for name, c := range map[string]struct {
		pipe, security, want string
	}{
		"tesla_pipe is not an https origin": {"http://example.fly.dev", `echo test-token-0123456789abcdef0123456789`, "https origin"},
		"no token in the keychain":          {"https://example.fly.dev", `exit 44`, "token"},
	} {
		t.Run(name, func(t *testing.T) {
			root := carRoot(t, c.pipe)
			standInSecurity(t, c.security)
			s, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Close)
			first := s.openFor(t, "first")
			s.UseTeslaCar(context.Background())
			pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
			first.mu.Lock()
			directSync(t, first.chat, pad)
			first.mu.Unlock()
			if got := pad.column(t, "SELECT problem FROM car_source"); len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Fatalf("car_source.problem = %v, want it to say %q", got, c.want)
			}
		})
	}
}
