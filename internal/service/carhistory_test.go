// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

func carReadings(t *testing.T, h *carHistory, field string) []string {
	t.Helper()
	res, err := h.db.Query("SELECT kind || ' ' || value || ' ' || at FROM car_reading WHERE field = ? ORDER BY pk", field)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range res.Rows {
		out = append(out, text(r[0]))
	}
	return out
}

// Every value is kept in order, places and unknown fields included, even
// several of one field in one reply; a restart repeats nothing; and no VIN
// is written.
func TestCarHistoryKeepsEveryValue(t *testing.T) {
	feed := newFakeCarFeed(t, "token")
	web := httptest.NewServer(http.HandlerFunc(feed.ServeHTTP))
	t.Cleanup(web.Close)
	feed.set(t, "Soc", "float", "80", 1000)
	feed.set(t, "Location", "location", "-1,2", 1000)

	root := t.TempDir()
	path := filepath.Join(root, "car-history.db")
	key := carKey("0123456789abcdef0123456789abcdef")
	follow := func(until func(h *carHistory) bool) *carHistory {
		db, err := openServiceDB(filepath.Join(root, "car-replica.db"), "")
		if err != nil {
			t.Fatal(err)
		}
		h, err := openCarHistory(path, key)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		// Facts are shared after the reply that brought them is recorded.
		shared := make(chan struct{}, 1)
		go func() {
			defer close(done)
			followCar(ctx, db, key, carPipe{client: web.Client(), url: web.URL, token: "token", history: h}, func(carFacts) {
				select {
				case shared <- struct{}{}:
				default:
				}
			})
		}()
		t.Cleanup(func() { stop(); <-done; _ = db.Close(); h.close() })
		stuck := time.NewTimer(patience)
		defer stuck.Stop()
		for !until(h) {
			select {
			case <-shared:
			case <-stuck.C:
				t.Fatalf("Soc %v, connected %v", carReadings(t, h, "Soc"), carReadings(t, h, "vehicle.connected"))
			}
		}
		stop()
		<-done
		return h
	}
	sent := false
	first := follow(func(h *carHistory) bool {
		if !sent && len(carReadings(t, h, "Soc")) == 1 {
			sent = true
			feed.mu.Lock()
			defer feed.mu.Unlock()
			// Two values, each its own change, in one reply.
			for _, q := range []string{
				"UPDATE signal SET value = '79', created_at = 2000 WHERE field = 'Soc'",
				"UPDATE signal SET value = '78', created_at = 2001 WHERE field = 'Soc'",
				"UPDATE signal SET value = '-3,4', created_at = 2000 WHERE field = 'Location'",
				"UPDATE vehicle SET connected = 0, connected_changed_at = 3000",
			} {
				if err := feed.db.Exec(q); err != nil {
					t.Error(err)
				}
				out, err := feed.master.Flush()
				if err != nil {
					t.Error(err)
				}
				feed.queued = append(feed.queued, out...)
			}
		}
		return len(carReadings(t, h, "Soc")) >= 3 && len(carReadings(t, h, "vehicle.connected")) == 2
	})
	want := map[string][]string{
		"Soc":               {"float 80 1000", "float 79 2000", "float 78 2001"},
		"Location":          {"location -1,2 1000", "location -3,4 2000"},
		"vehicle.connected": {"bool true 1000", "bool false 3000"},
		"vehicle.seen":      {"bool true 1000"},
	}
	for f, w := range want {
		if got := carReadings(t, first, f); !slices.Equal(got, w) {
			t.Errorf("%s: %v, want %v", f, got, w)
		}
	}
	feed.set(t, "NewField", "invalid", "", 4000)
	feed.set(t, "Gear", "enum", "ShiftStateP", 4000) // one the pads are told of
	second := follow(func(h *carHistory) bool { return len(carReadings(t, h, "NewField")) == 1 })
	for f, w := range want {
		if got := carReadings(t, second, f); !slices.Equal(got, w) {
			t.Errorf("after a restart, %s: %v, want %v", f, got, w)
		}
	}
	if res, err := second.db.Query("SELECT DISTINCT car FROM car_reading"); err != nil || len(res.Rows) != 1 || text(res.Rows[0][0]) != key.id(testCarVIN) {
		t.Errorf("cars written: %v %v", res.Rows, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v", info.Mode(), err)
	}
}

// A write that fails is said once, and what it lost of the latest values is
// written when it works again.
func TestCarHistoryThatCannotBeWrittenSaysSo(t *testing.T) {
	replica, err := openServiceDB(filepath.Join(t.TempDir(), "replica.db"), carMasterDDL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = replica.Close() })
	h, err := openCarHistory(filepath.Join(t.TempDir(), "car-history.db"), carKey("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.close)
	var said []error
	h.health = func(err error) { said = append(said, err) }
	must := func(db *sqlpipe.Database, q string) {
		t.Helper()
		if err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	must(replica, "INSERT INTO signal (vin, field, kind, value, created_at) VALUES ('v', 'Soc', 'float', '50', 1)")
	must(h.db, "CREATE TRIGGER full BEFORE INSERT ON car_reading BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	h.take(replica, nil)
	h.take(replica, nil)
	if len(said) != 1 || said[0] == nil || !strings.Contains(said[0].Error(), "disk full") {
		t.Fatalf("said %v", said)
	}
	must(h.db, "DROP TRIGGER full")
	h.take(replica, nil)
	if len(said) != 2 || !errors.Is(said[1], nil) || len(carReadings(t, h, "Soc")) != 1 {
		t.Fatalf("said %v, kept %v", said, carReadings(t, h, "Soc"))
	}
}
