// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testFCM = "fcm-address-0123456789:abcdefghijklmnop"

func TestWakeAddressValid(t *testing.T) {
	for _, c := range []struct {
		a    wakeAddress
		want bool
	}{
		{wakeAddress{"android", testFCM, ""}, true},
		{wakeAddress{"android", "short", ""}, false},
		{wakeAddress{"android", strings.Repeat("a", 4097), ""}, false},
		{wakeAddress{"android", "has space in it 0123456789", ""}, false},
		{wakeAddress{"ios", strings.Repeat("ab", 32), ""}, true},
		{wakeAddress{"ios", strings.Repeat("AB", 32), ""}, false}, // the app writes lower-case hex
		{wakeAddress{"ios", strings.Repeat("a", 33), ""}, false},
		{wakeAddress{"web", testFCM, ""}, false},
	} {
		if got := c.a.valid(); got != c.want {
			t.Errorf("%s %.20q valid=%t, want %t", c.a.Platform, c.a.Token, got, c.want)
		}
	}
}

func TestWakeDecide(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	ask := map[string]string{"topic:walk": "h1@5"}

	// A first sighting is a baseline: the device registered while connected.
	if send, _ := b.decide("d", a, ask, false, now); send {
		t.Fatal("first sighting sent a wake")
	}
	if send, _ := b.decide("d", a, ask, false, now.Add(time.Minute)); send {
		t.Fatal("unchanged facts sent a wake")
	}
	// A pad in front is not woken, and a held read alone is not proof it has
	// the change: an exchange that completes records it.
	front := map[string]string{"topic:walk": "h2@6"}
	if send, _ := b.decide("d", a, front, true, now.Add(2*time.Minute)); send {
		t.Fatal("a pad in front was woken")
	}
	b.seen("d", front, now.Add(2*time.Minute))
	if send, _ := b.decide("d", a, front, false, now.Add(3*time.Minute)); send {
		t.Fatal("facts a pad in front already had sent a wake")
	}
	// A new ask while closed: high priority.
	asked := map[string]string{"topic:walk": "h3@7"}
	send, high := b.decide("d", a, asked, false, now.Add(4*time.Minute))
	if !send || !high {
		t.Fatalf("new ask: send=%t high=%t, want both", send, high)
	}
	// Not accepted (the send failed): the next pass, past the spacing, tries again.
	if send, _ := b.decide("d", a, asked, false, now.Add(4*time.Minute+time.Second)); send {
		t.Fatal("a retry inside the spacing went out")
	}
	if send, _ := b.decide("d", a, asked, false, now.Add(4*time.Minute+wakeSpacing)); !send {
		t.Fatal("a failed wake was not retried")
	}
	b.accepted("d", asked, true, now)
	// An answer elsewhere clears it: a wake, but only normal priority.
	send, high = b.decide("d", a, map[string]string{}, false, now.Add(10*time.Minute))
	if !send || high {
		t.Fatalf("cleared ask: send=%t high=%t, want send at normal priority", send, high)
	}
	// A new address starts over from the facts as they stand.
	other := wakeAddress{"android", testFCM + "x", ""}
	if send, _ := b.decide("d", other, asked, false, now.Add(20*time.Minute)); send {
		t.Fatal("a new address was woken for facts it registered with")
	}
	// The snapshot never holds the token.
	if strings.Contains(encoded(b.devices), testFCM) {
		t.Fatal("wake state holds an address")
	}
}

func TestWakeBudget(t *testing.T) {
	b := &wakeBook{}
	now := time.Unix(1_800_000_000, 0)
	for i := range wakeBudgetN {
		if !b.slot("d", now.Add(time.Duration(i)*wakeSpacing), true) {
			t.Fatalf("slot %d refused inside the budget", i)
		}
	}
	if b.slot("d", now.Add(wakeBudgetN*wakeSpacing), true) {
		t.Fatal("the hourly budget let one more through")
	}
	if !b.slot("d", now.Add(wakeBudgetWindow+time.Second), true) {
		t.Fatal("the budget did not free after the window")
	}
}

// F1. The budget is the device's, not its address's: a device that
// registers a new address cannot start over from a fresh budget or fresh
// spacing, in the service or in the lab (whose one device is "lab").
func TestWakeBudgetSurvivesAnAddressChange(t *testing.T) {
	for _, id := range []string{"d", "lab"} {
		b := &wakeBook{}
		now := time.Unix(1_800_000_000, 0)
		a := wakeAddress{"android", testFCM, ""}
		b.decide(id, a, map[string]string{}, false, now)
		for i := range wakeBudgetN {
			at := now.Add(time.Duration(i+1) * wakeSpacing)
			if send, _ := b.decide(id, a, map[string]string{"t": fmt.Sprint("h", i)}, false, at); !send {
				t.Fatalf("%s: wake %d held back inside the budget", id, i)
			}
		}
		at := now.Add((wakeBudgetN + 1) * wakeSpacing)
		// The device moves to a new address: it takes the facts as they
		// stand, and the next change must still find the budget spent.
		moved := wakeAddress{"android", testFCM + "x", ""}
		b.decide(id, moved, map[string]string{"t": "moved"}, false, at)
		if send, _ := b.decide(id, moved, map[string]string{"t": "after"}, false, at.Add(wakeSpacing)); send {
			t.Fatalf("%s: a new address started over with a fresh budget", id)
		}
		// Nor does it reset the spacing.
		b = &wakeBook{}
		b.decide(id, a, map[string]string{}, false, now)
		if send, _ := b.decide(id, a, map[string]string{"t": "1"}, false, now.Add(wakeSpacing)); !send {
			t.Fatalf("%s: first wake refused", id)
		}
		b.decide(id, moved, map[string]string{"t": "1"}, false, now.Add(wakeSpacing+time.Second))
		if send, _ := b.decide(id, moved, map[string]string{"t": "2"}, false, now.Add(wakeSpacing+2*time.Second)); send {
			t.Fatalf("%s: a new address reset the spacing", id)
		}
	}
}

// F1. One cap for the whole service, whatever the number of devices.
func TestWakeServiceBudget(t *testing.T) {
	b := &wakeBook{}
	now := time.Unix(1_800_000_000, 0)
	for i := range wakeServiceBudgetN {
		if !b.slot(fmt.Sprint("device", i), now, true) {
			t.Fatalf("device %d refused inside the service budget", i)
		}
	}
	if b.slot("another", now, true) {
		t.Fatal("the service-wide hourly cap let one more through")
	}
	if !b.slot("another", now.Add(wakeBudgetWindow+time.Second), true) {
		t.Fatal("the service budget did not free after the window")
	}
}

// The budgets survive a restart, and never hold the address.
func TestWakeBudgetIsPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wake-state.json")
	now := time.Now()
	b := &wakeBook{path: path}
	a := wakeAddress{"android", testFCM, ""}
	b.decide("d", a, map[string]string{}, false, now)
	b.decide("d", a, map[string]string{"t": "1"}, false, now.Add(wakeSpacing))
	b.save()
	again := &wakeBook{path: path}
	again.load()
	if again.slot("d", now.Add(wakeSpacing+time.Second), true) {
		t.Fatal("the spacing was forgotten across a restart")
	}
	if len(again.service) != 1 {
		t.Fatalf("service attempts %v after a restart", again.service)
	}
}

// F2. A held read proves the pad is listening, not that it has the change.
// A pad in front is not woken, and its facts are not taken as seen: when the
// hold ends without an exchange completing, the change still wakes it.
func TestWakeHeldReadIsNotProofOfSight(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{}, false, now)
	changed := map[string]string{"topic:walk": "h1@5"}
	if send, _ := b.decide("d", a, changed, true, now.Add(time.Minute)); send {
		t.Fatal("a pad in front was woken")
	}
	if send, high := b.decide("d", a, changed, false, now.Add(2*time.Minute)); !send || !high {
		t.Fatalf("the hold ended with the change unseen: send=%t high=%t, want a high wake", send, high)
	}
}

// F2. A completed exchange is what records sight; a read of facts made
// before it is older than what the device has and wakes nothing.
func TestWakeSeenByACompletedExchange(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{}, false, now)
	changed := map[string]string{"topic:walk": "h1@5"}
	b.seen("d", changed, now.Add(time.Minute))
	if send, _ := b.decide("d", a, changed, false, now.Add(2*time.Minute)); send {
		t.Fatal("facts an exchange delivered woke the device")
	}
	// The lock race: the pass read the facts at 10:00:00; an exchange then
	// completed at 10:00:01 with newer ones. The older read must not wake.
	older := map[string]string{"topic:walk": "h0@4"}
	if send, _ := b.decide("d", a, older, false, now.Add(30*time.Second)); send {
		t.Fatal("facts read before a completed exchange woke the device")
	}
	if got := b.devices["d"].Alerts["topic:walk"]; got != "h1@5" {
		t.Fatalf("the older read replaced what the device has: %q", got)
	}
}

// F2. Snooze expiry changes the facts with no write, so nothing signals the
// held read. The pad in front is not woken and nothing is recorded; once
// the hold ends unanswered, the alert that came due wakes it. An exchange
// that completes records what the replica holds.
func TestWakeSnoozeExpiryIsNotAdoptedByAHeldRead(t *testing.T) {
	l, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.mu.Lock()
	db := l.chat.db
	if err := db.Exec("DELETE FROM topic"); err != nil {
		l.mu.Unlock()
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	err = db.Exec(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail,
		answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret,
		ephemeral, severity, raised_at)
		VALUES ('topic:nap', 0, '', 't', 'waiting_on_owner', '', 'w', 'h1', '', '', '', ?, '', '', '', '', '', '', '', '', '', 0, '', 3)`,
		now.Add(time.Hour).UnixMilli())
	if err != nil {
		l.mu.Unlock()
		t.Fatal(err)
	}
	asleep, err := alertFacts(db, now.UnixMilli())
	awake, err2 := alertFacts(db, now.Add(2*time.Hour).UnixMilli())
	l.mu.Unlock()
	if err != nil || err2 != nil || len(asleep) != 0 || len(awake) != 1 {
		t.Fatalf("snooze facts: %v %v (%v, %v)", asleep, awake, err, err2)
	}
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	b.decide("d", a, asleep, false, now)
	if send, _ := b.decide("d", a, awake, true, now.Add(2*time.Hour)); send {
		t.Fatal("a pad in front was woken")
	}
	if len(b.devices["d"].Alerts) != 0 {
		t.Fatal("a held read recorded facts no exchange delivered")
	}
	if send, _ := b.decide("d", a, awake, false, now.Add(2*time.Hour+time.Minute)); !send {
		t.Fatal("the alert that came due never woke a pad whose hold ended")
	}
}

// F2 through the real exchange path: a chat exchange that completes records
// what the replica holds, and a held read does not.
func TestWakeExchangeRecordsWhatTheDeviceHas(t *testing.T) {
	lab, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	lab.token = "synthetic"
	lab.apkDir = t.TempDir()
	address := wakeAddress{"android", testFCM, ""}
	lab.labWake = &wakeBook{devices: map[string]*wakeSnapshot{
		"lab": {Address: digest(address.Platform + "\n" + address.Token), Alerts: map[string]string{}}}}
	server := httptest.NewServer(lab)
	defer server.Close()
	c := client{t: t, url: server.URL, token: lab.token, replica: "first"}
	chat := clientLink(t, chatDDL, false)

	lab.mu.Lock()
	want, err := alertFacts(lab.chat.db, time.Now().UnixMilli())
	lab.mu.Unlock()
	if err != nil || len(want) == 0 {
		t.Fatalf("the lab holds no alert (%v, %v)", want, err)
	}
	have := func() map[string]string {
		lab.labWake.mu.Lock()
		defer lab.labWake.mu.Unlock()
		return maps.Clone(lab.labWake.devices["lab"].Alerts)
	}
	if len(have()) != 0 {
		t.Fatal("recorded before any exchange")
	}
	c.sync("chat", chat)
	if got := have(); !maps.Equal(got, want) {
		t.Fatalf("a completed exchange recorded %v, want %v", got, want)
	}
}

// wakeSyncLab is a lab whose one device already has an address and a
// baseline with no alerts, so any alert the lab holds is news to it, and
// the HTTP client of a pad on replica "first".
func wakeSyncLab(t *testing.T) (lab *session, c *client, address wakeAddress, want map[string]string) {
	t.Helper()
	lab, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lab.Close)
	lab.token = "synthetic"
	lab.apkDir = t.TempDir()
	address = wakeAddress{"android", testFCM, ""}
	lab.labWake = &wakeBook{devices: map[string]*wakeSnapshot{
		"lab": {Address: digest(address.Platform + "\n" + address.Token), Alerts: map[string]string{}}}}
	server := httptest.NewServer(lab)
	t.Cleanup(server.Close)
	c = &client{t: t, url: server.URL, token: lab.token, replica: "first"}
	lab.mu.Lock()
	want, err = alertFacts(lab.chat.db, time.Now().UnixMilli())
	lab.mu.Unlock()
	if err != nil || len(want) == 0 {
		t.Fatalf("the lab holds no alert (%v, %v)", want, err)
	}
	return lab, c, address, want
}

func wakeSnapshotOf(lab *session) (alerts, pending map[string]string) {
	lab.labWake.mu.Lock()
	defer lab.labWake.mu.Unlock()
	snap := lab.labWake.devices["lab"]
	return maps.Clone(snap.Alerts), maps.Clone(snap.pending)
}

// Review items 1 and 2. A handshake round carries none of the pad's data,
// so a sync the pad abandons after its first round has delivered nothing,
// and the pad must still be woken for the alert it never received.
func TestWakeSyncAbandonedAfterFirstRoundStillWakes(t *testing.T) {
	lab, c, address, want := wakeSyncLab(t)
	chat := clientLink(t, chatDDL, false)
	// Round one: the pad's hello, and the service's answer. Then the pad is
	// gone (app killed, network lost).
	hello, err := chat.exchange(nil)
	if err != nil {
		t.Fatal(err)
	}
	c.pipe("chat", hello, 200)
	alerts, pending := wakeSnapshotOf(lab)
	if len(alerts) != 0 || pending != nil {
		t.Fatalf("a handshake round was taken as delivery: seen %v, pending %v", alerts, pending)
	}
	send, high := lab.labWake.decide("lab", address, want, false, time.Now().Add(time.Minute))
	if !send || !high {
		t.Fatalf("the pad that abandoned its sync was not woken: send=%t high=%t", send, high)
	}
}

// Review items 1 and 2. A response that carries the data is the pad's only
// once the pad's next request on that replica says it arrived. Until then
// the pass waits a moment for that request, and then wakes; a request on
// another replica does not count.
func TestWakeResponseCountsOnlyWhenTheNextRequestArrives(t *testing.T) {
	lab, c, address, want := wakeSyncLab(t)
	chat := clientLink(t, chatDDL, false)
	req, err := chat.exchange(nil)
	if err != nil {
		t.Fatal(err)
	}
	var response []byte
	for range 16 {
		response = c.pipe("chat", req, 200)
		if _, pending := wakeSnapshotOf(lab); pending != nil {
			break
		}
		if req, err = chat.exchange(response); err != nil {
			t.Fatal(err)
		}
	}
	alerts, pending := wakeSnapshotOf(lab)
	if pending == nil || len(alerts) != 0 {
		t.Fatalf("the data response was recorded as seen before any request followed it: seen %v, pending %v", alerts, pending)
	}
	if !maps.Equal(pending, want) {
		t.Fatalf("the response is noted as carrying %v, want %v", pending, want)
	}
	// The response was written but nothing says it arrived. For a moment the
	// pass holds off; then it wakes.
	at := time.Now()
	if send, _ := lab.labWake.decide("lab", address, want, false, at.Add(time.Second)); send {
		t.Fatal("the pass woke the pad inside the wait for its acknowledgement")
	}
	send, high := lab.labWake.decide("lab", address, want, false, at.Add(wakeAckWait+time.Second))
	if !send || !high {
		t.Fatalf("a response nobody acknowledged never woke the pad: send=%t high=%t", send, high)
	}
	// A request on another replica acknowledges nothing.
	other := &client{t: t, url: c.url, token: c.token, replica: "second"}
	other.pipe("chat", nil, 200)
	if alerts, _ := wakeSnapshotOf(lab); len(alerts) != 0 {
		t.Fatalf("a request on another replica acknowledged the response: %v", alerts)
	}
	// The pad's next request on its own replica does.
	if req, err = chat.exchange(response); err != nil {
		t.Fatal(err)
	}
	c.pipe("chat", req, 200)
	if alerts, _ := wakeSnapshotOf(lab); !maps.Equal(alerts, want) {
		t.Fatalf("the next request did not record what the response carried: %v, want %v", alerts, want)
	}
	if send, _ := lab.labWake.decide("lab", address, want, false, time.Now().Add(time.Hour)); send {
		t.Fatal("facts the pad acknowledged woke it")
	}
}

// F5. Identical failures in a row back a device off, and the log says so
// once, not every retry. A success or a new address ends it.
func TestWakeBacksOffRepeatedRefusals(t *testing.T) {
	logged := captureLog(t)
	var calls int
	var failing atomic.Bool
	failing.Store(true)
	b := &wakeBook{senders: map[string]wakeSender{"android": func(context.Context, wakeAddress, wakeMessage) error {
		calls++
		if failing.Load() {
			return wakeStatus{code: 400, reason: "INVALID_ARGUMENT"}
		}
		return nil
	}}}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{}, false, now)
	alerts := map[string]string{"t": "h@1"}
	end := now.Add(30 * time.Minute)
	for at := now.Add(wakeSpacing); at.Before(end); at = at.Add(wakeSpacing + time.Second) {
		if send, high := b.decide("d", a, alerts, false, at); send {
			b.wakeOne(context.Background(), "d", a, alerts, high, at, nil)
		}
	}
	if calls < wakeRefusalsBeforeBackoff || calls > 8 {
		t.Fatalf("%d attempts in 30 minutes of one refusal, want %d to 8", calls, wakeRefusalsBeforeBackoff)
	}
	if lines := strings.Count(logged.String(), "closed-app wake to"); lines != 2 {
		t.Fatalf("the log has %d lines for a refusal that repeated, want 2 (new, then backing off):\n%s", lines, logged)
	}
	if strings.Contains(logged.String(), testFCM) {
		t.Fatal("the log names an address")
	}
	// The refusal ends: the device is tried again once its wait is over, and
	// the log says it works again.
	failing.Store(false)
	at := end.Add(2 * wakeBackoffMax)
	send, high := b.decide("d", a, alerts, false, at)
	if !send {
		t.Fatal("a device whose backoff ended was not tried")
	}
	before := calls
	b.wakeOne(context.Background(), "d", a, alerts, high, at, nil)
	if calls != before+1 || !strings.Contains(logged.String(), "accepted again") {
		t.Fatalf("recovery: %d calls, log:\n%s", calls-before, logged)
	}
	// Failing again starts from nothing, not from the old run.
	failing.Store(true)
	next := map[string]string{"t": "h@2"}
	for i := range wakeRefusalsBeforeBackoff {
		at = at.Add(wakeSpacing + time.Second)
		send, high := b.decide("d", a, next, false, at)
		if !send {
			t.Fatalf("failure %d after recovery held back", i)
		}
		b.wakeOne(context.Background(), "d", a, next, high, at, nil)
	}
	// A new address is a new chance.
	moved := wakeAddress{"android", testFCM + "x", ""}
	b.decide("d", moved, next, false, at)
	failing.Store(false)
	if send, _ := b.decide("d", moved, map[string]string{"t": "h@3"}, false, at.Add(wakeSpacing+time.Second)); !send {
		t.Fatal("a new address stayed backed off")
	}
}

// Review item 4. Failures in a row back a device off whatever their kind:
// the wording is only for the log. A device whose attempts alternate between
// two failures used to start its run over each time and never back off.
func TestWakeAlternatingFailuresBackOff(t *testing.T) {
	b := &wakeBook{}
	now := time.Unix(1_800_000_000, 0)
	alternating := []error{
		wakeStatus{code: 400, reason: "BadDeviceToken"},
		wakeStatus{code: 500},
		wakeStatus{code: 400, reason: "BadDeviceToken"},
		wakeStatus{code: 500},
	}
	var backed int
	for i, err := range alternating {
		newFailure, backing, _ := b.failed("d", err, now)
		if !newFailure {
			t.Fatalf("failure %d (%v) was not new to the log after a different one", i, err)
		}
		if backing {
			backed = i + 1
		}
	}
	if backed != wakeRefusalsBeforeBackoff {
		t.Fatalf("backoff began at failure %d, want %d: alternating failures never counted as a run", backed, wakeRefusalsBeforeBackoff)
	}
	if b.refusals["d"].until.IsZero() {
		t.Fatal("no wait was set")
	}
	// Alike failures are still logged once, not each time.
	if newFailure, _, _ := b.failed("d", alternating[3], now); newFailure {
		t.Fatal("the same failure twice in a row was new to the log")
	}
}

// Review item 3. Only a refusal (a 4xx that is not a timeout or a "slow
// down") takes the long ladder. A transport error, 429 or 5xx is the
// provider or the network having a bad moment, and waits at most
// wakeTransientMax however long it lasts.
func TestWakeTransientFailuresBackOffBriefly(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	transient := map[string]error{
		"transport": errors.New("wake transport unavailable"),
		"429":       wakeStatus{code: 429, reason: "TooManyRequests"},
		"408":       wakeStatus{code: 408},
		"500":       wakeStatus{code: 500},
		"503":       wakeStatus{code: 503, reason: "UNAVAILABLE"},
	}
	for name, err := range transient {
		if wakeRefused(err) {
			t.Fatalf("%s counted as a refusal", name)
		}
		b := &wakeBook{}
		var longest time.Duration
		for range 20 {
			_, _, wait := b.failed("d", err, now)
			longest = max(longest, wait)
		}
		if longest != wakeTransientMax {
			t.Fatalf("%s: the longest wait was %v, want it capped at %v", name, longest, wakeTransientMax)
		}
	}
	for name, err := range map[string]error{
		"BadDeviceToken": wakeStatus{code: 400, reason: "BadDeviceToken"},
		"403":            wakeStatus{code: 403, reason: "Forbidden"},
		"404":            wakeStatus{code: 404},
		"unregistered":   errUnregistered,
	} {
		if !wakeRefused(err) {
			t.Fatalf("%s was not counted as a refusal", name)
		}
		b := &wakeBook{}
		var longest time.Duration
		for range 20 {
			_, _, wait := b.failed("d", err, now)
			longest = max(longest, wait)
		}
		if longest != wakeBackoffMax {
			t.Fatalf("%s: the longest wait was %v, want the ladder to reach %v", name, longest, wakeBackoffMax)
		}
	}
	// A run that turns from refusals to a transient failure waits the short
	// time: it is that failure that is current.
	b := &wakeBook{}
	for range 6 {
		b.failed("d", wakeStatus{code: 400, reason: "BadDeviceToken"}, now)
	}
	if _, _, wait := b.failed("d", errors.New("wake transport unavailable"), now); wait > wakeTransientMax {
		t.Fatalf("a transport error after refusals waited %v", wait)
	}
}

// Review item 5. A wake the provider accepted must not put back facts older
// than what an exchange that finished while it was in flight recorded.
func TestWakeAcceptedKeepsNewerSeenFacts(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{}, false, now)
	older := map[string]string{"topic:walk": "h1@5"}
	newer := map[string]string{"topic:walk": "h2@6"}
	// The pass read older at now; before the provider answered, an exchange
	// delivered newer, and the pad took it in.
	b.seen("d", newer, now.Add(5*time.Second))
	b.accepted("d", older, true, now)
	if got := b.devices["d"].Alerts["topic:walk"]; got != "h2@6" {
		t.Fatalf("an accepted wake replaced newer seen facts with %q", got)
	}
	// With nothing newer, the accepted wake records its facts as before.
	b.accepted("d", older, true, now.Add(time.Minute))
	if got := b.devices["d"].Alerts["topic:walk"]; got != "h1@5" {
		t.Fatalf("an accepted wake did not record its facts: %q", got)
	}
	// And a seen never moves the facts backwards in time.
	b.seen("d", newer, now.Add(2*time.Minute))
	b.seen("d", older, now.Add(time.Minute))
	if got := b.devices["d"].Alerts["topic:walk"]; got != "h2@6" {
		t.Fatalf("an older exchange replaced newer facts with %q", got)
	}
}

// Nit. The top of the service's budget is for high-priority wakes.
func TestWakeServiceBudgetKeepsAReserveForHighPriority(t *testing.T) {
	b := &wakeBook{}
	now := time.Unix(1_800_000_000, 0)
	for i := range wakeServiceBudgetN - wakeServiceReserve {
		if !b.slot(fmt.Sprint("quiet", i), now, false) {
			t.Fatalf("quiet wake %d refused inside its share", i)
		}
	}
	if b.slot("one-more-quiet", now, false) {
		t.Fatal("quiet wakes spent the reserve")
	}
	for i := range wakeServiceReserve {
		if !b.slot(fmt.Sprint("urgent", i), now, true) {
			t.Fatalf("high-priority wake %d refused though the reserve was left for it", i)
		}
	}
	if b.slot("one-more-urgent", now, true) {
		t.Fatal("the service-wide cap let one more through")
	}
}

func TestWakeTokenLifetime(t *testing.T) {
	for in, want := range map[int64]time.Duration{
		0: time.Hour, -5: time.Hour, 1: time.Minute, 59: time.Minute, 60: time.Minute,
		1800: 30 * time.Minute, 3600: time.Hour, 86400 * 365: time.Hour,
	} {
		if got := fcmLifetime(in); got != want {
			t.Errorf("expires_in %d trusted for %v, want %v", in, got, want)
		}
	}
}

// A 403 from Apple says the provider token is no good: the next wake signs
// a new one. Other refusals leave the cached token alone.
func TestAPNsProviderTokenDroppedOn403(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	var bearers []string
	status := []int{403, 200, 400, 200, 403, 200, 403, 200}
	// Apple's reason for each answer: only the two about the provider token
	// drop it; a 403 for another reason (the certificate, forbidden) keeps it.
	reasons := []string{"ExpiredProviderToken", "", "BadDeviceToken", "", "Forbidden", "", "InvalidProviderToken", ""}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		bearers = append(bearers, r.Header.Get("Authorization"))
		code := status[len(bearers)-1]
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"reason":"` + reasons[len(bearers)-1] + `"}`))}, nil
	})}
	send, err := apnsSender(client, pemKey, "ABCDEFGHIJ", "KLMNOPQRST", false)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("ab", 32)
	for range status {
		_ = send(context.Background(), wakeAddress{"ios", token, ""}, wakeMessage{})
	}
	if bearers[0] == bearers[1] {
		t.Fatal("the provider token Apple refused with 403 was used again")
	}
	if bearers[1] != bearers[2] {
		t.Fatal("a 400 dropped the cached provider token")
	}
	if bearers[2] != bearers[3] {
		t.Fatal("a success dropped the cached provider token")
	}
	if bearers[3] != bearers[4] || bearers[4] != bearers[5] {
		t.Fatal("a 403 for a reason other than the provider token dropped the cached provider token")
	}
	if bearers[6] == bearers[7] {
		t.Fatal("a 403 InvalidProviderToken did not drop the provider token")
	}
}

// Reading a device's master with no session does not hold the server lock
// across the disk open, and does not touch a master that is not there.
func TestWakeReadsAMasterOutsideTheServerLock(t *testing.T) {
	s := recognitionServer(t)
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	dev, _, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, _, ok := s.deviceAlerts(dev, now); ok {
		t.Fatal("alerts read from a master that does not exist")
	}
	if _, err := os.Stat(s.chatMasterPath(dev.ID)); err == nil {
		t.Fatal("reading alerts created a master")
	}
	chat, err := s.openChatMaster(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = chat.db.Exec(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail,
		answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret,
		ephemeral, severity, raised_at)
		VALUES ('topic:ask', 0, '', 't', 'waiting_on_owner', '', 'w', 'h1', '', '', '', 0, '', '', '', '', '', '', '', '', '', 0, '', 3)`)
	chat.close()
	if err != nil {
		t.Fatal(err)
	}
	var free bool
	wakeReadHook = func() {
		if free = s.mu.TryLock(); free {
			s.mu.Unlock()
		}
	}
	defer func() { wakeReadHook = nil }()
	alerts, inFront, ok := s.deviceAlerts(dev, now)
	if !ok || inFront || alerts["topic:ask"] != "h1@3" {
		t.Fatalf("alerts %v inFront=%t ok=%t", alerts, inFront, ok)
	}
	if !free {
		t.Fatal("the server lock was held while the master was read")
	}
}

func TestAlertFacts(t *testing.T) {
	l, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	db := l.chat.db
	if err := db.Exec("DELETE FROM topic"); err != nil {
		t.Fatal(err)
	}
	now := int64(1_800_000_000_000)
	insert := func(id, state, askHash, answered string, snoozed int64, severity string, ephemeral int, raised int64) {
		t.Helper()
		err := db.Exec(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail,
			answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret,
			ephemeral, severity, raised_at)
			VALUES (?, 0, '', 'The title', ?, '', 'The words', ?, '', '', ?, ?, '', '', '', '', '', '', '', '', '', ?, ?, ?)`,
			id, state, askHash, answered, snoozed, ephemeral, severity, raised)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("topic:ask", "waiting_on_owner", "h1", "", 0, "", 0, 7)
	insert("topic:answered", "waiting_on_owner", "h2", "h2", 0, "", 0, 0)
	insert("topic:snoozed", "waiting_on_owner", "h3", "", now+1, "", 0, 0)
	insert("topic:woke", "waiting_on_owner", "h4", "", now-1, "", 0, 0)
	insert("topic:working", "working", "h5", "", 0, "", 0, 0)
	insert("notice:disk", "", "", "", 0, "critical", 1, 9)
	insert("notice:info", "", "", "", 0, "info", 1, 0)
	insert("notice:later", "", "", "", now+1, "warning", 1, 0)
	got, err := alertFacts(db, now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"topic:ask": "h1@7", "topic:woke": "h4@0", "notice:disk": "@9"}
	if encoded(got) != encoded(want) {
		t.Fatalf("alert facts %v, want %v", got, want)
	}
	// The facts carry ids and hashes only: no title or words.
	if s := encoded(got); strings.Contains(s, "title") || strings.Contains(s, "words") {
		t.Fatalf("alert facts carry content: %s", s)
	}
}

// The push carries nothing but "sync now".
func TestWakeRequestsCarryNoContent(t *testing.T) {
	req, err := fcmRequest(context.Background(), "proj", testFCM, true)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.String() != "https://fcm.googleapis.com/v1/projects/proj/messages:send" {
		t.Fatalf("FCM url %s", req.URL)
	}
	body, _ := io.ReadAll(req.Body)
	var fcm struct {
		Message struct {
			Token   string
			Data    map[string]string
			Android struct {
				Priority    string
				CollapseKey string `json:"collapse_key"`
			}
			Notification any
		}
	}
	if err := json.Unmarshal(body, &fcm); err != nil {
		t.Fatal(err)
	}
	m := fcm.Message
	if m.Token != testFCM || encoded(m.Data) != `{"sync":"1"}` || m.Notification != nil ||
		m.Android.Priority != "HIGH" || m.Android.CollapseKey != "sync" {
		t.Fatalf("FCM message %s", body)
	}
	low, _ := fcmRequest(context.Background(), "proj", testFCM, false)
	if b, _ := io.ReadAll(low.Body); !strings.Contains(string(b), `"NORMAL"`) {
		t.Fatalf("normal FCM message %s", b)
	}

	token := strings.Repeat("ab", 32)
	req, err = apnsRequest(context.Background(), "api.sandbox.push.apple.com", token, wakeMessage{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(req.Body)
	if string(body) != `{"aps":{"content-available":1}}` {
		t.Fatalf("APNs body %s", body)
	}
	for k, v := range map[string]string{"apns-topic": "com.canticode.jevons", "apns-push-type": "background",
		"apns-priority": "5", "apns-collapse-id": "sync"} {
		if got := req.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestWakeRetiresOnlyDeadAddresses(t *testing.T) {
	const apple, google = "api.push.apple.com", "fcm.googleapis.com"
	fcmGone := `{"error":{"status":"NOT_FOUND","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`
	for _, c := range []struct {
		host   string
		status int
		body   string
		want   bool
	}{
		{apple, 410, `{"reason":"Unregistered"}`, true},
		{apple, 410, `{"reason":"ExpiredToken"}`, true},
		{apple, 400, `{"reason":"BadDeviceToken"}`, false},
		{apple, 400, `{"reason":"DeviceTokenNotForTopic"}`, false},
		{apple, 403, `{"reason":"InvalidProviderToken"}`, false},
		{google, 404, fcmGone, true},
		{google, 404, `{"error":{"status":"NOT_FOUND"}}`, false}, // a missing project, not a dead address
		{google, 400, fcmGone, false},
		{"example.com", 410, `{"reason":"Unregistered"}`, false},
	} {
		if got := unregistered(c.host, c.status, []byte(c.body)); got != c.want {
			t.Errorf("%s %d %s retired=%t, want %t", c.host, c.status, c.body, got, c.want)
		}
	}
}

func TestWakeRefusalNamesOnlyTheReason(t *testing.T) {
	for body, want := range map[string]string{
		`{"reason":"DeviceTokenNotForTopic"}`:                  "wake refused (HTTP 400 DeviceTokenNotForTopic)",
		`{"error":{"status":"INVALID_ARGUMENT"}}`:              "wake refused (HTTP 400 INVALID_ARGUMENT)",
		`{"reason":"token ` + testFCM + ` is bad"}`:            "wake refused (HTTP 400)",
		`not json ` + testFCM:                                  "wake refused (HTTP 400)",
		`{"error":{"status":"x","message":"` + testFCM + `"}}`: "wake refused (HTTP 400 x)",
	} {
		got := wakeStatus{code: 400, reason: refusalReason([]byte(body))}.Error()
		if got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}

func TestWakeTransportIsPinned(t *testing.T) {
	var reached []string
	pinned := hostPinned{base: roundTrip(func(r *http.Request) (*http.Response, error) {
		reached = append(reached, r.URL.String())
		return nil, errors.New("stop")
	})}
	for _, raw := range []string{
		"https://fcm.googleapis.com/v1/projects/p/messages:send",
		"https://api.sandbox.push.apple.com/3/device/ab",
		"https://oauth2.googleapis.com/token",
		"http://fcm.googleapis.com/v1/projects/p/messages:send",
		"https://example.com/",
		"https://oauth2.googleapis.com/elsewhere",
		"https://user@api.push.apple.com/3/device/ab",
	} {
		u, _ := url.Parse(raw)
		_, _ = pinned.RoundTrip(&http.Request{URL: u})
	}
	want := []string{
		"https://fcm.googleapis.com/v1/projects/p/messages:send",
		"https://api.sandbox.push.apple.com/3/device/ab",
		"https://oauth2.googleapis.com/token",
	}
	if strings.Join(reached, " ") != strings.Join(want, " ") {
		t.Fatalf("reached %v, want %v", reached, want)
	}
}

// A transport failure names neither the address nor the URL.
func TestWakeTransportErrorHidesTheAddress(t *testing.T) {
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial " + r.URL.String())
	})}
	req, _ := fcmRequest(context.Background(), "proj", testFCM, true)
	err := postWake(client, req, "secret-bearer")
	if err == nil || strings.Contains(err.Error(), testFCM) || strings.Contains(err.Error(), "secret-bearer") {
		t.Fatalf("transport error %v", err)
	}
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(
			`{"error":{"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`))}, nil
	})
	req, _ = fcmRequest(context.Background(), "proj", testFCM, true)
	if err := postWake(client, req, "b"); !wakeGone(err) {
		t.Fatalf("UNREGISTERED gave %v, want a retirement", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A device that cannot post the missed-call notification never records it,
// so the fact never clears. It is woken a few times, not for a week at the
// whole hourly budget, and real asks keep their slots.
func TestWakeForAMissedCallIsBounded(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"android", testFCM, ""}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{}, false, now)
	missed := map[string]string{"missed-call:one": "missed"}
	sent := 0
	for i := 1; i <= 360; i++ {
		at := now.Add(time.Duration(i) * wakeSpacing)
		if send, high := b.decide("d", a, missed, false, at); send {
			if !high {
				t.Fatal("a missed call woke at normal priority")
			}
			sent++
			b.accepted("d", missed, high, at)
			b.seen("d", missed, at.Add(time.Second))
		}
	}
	if sent != wakeMissedTries {
		t.Fatalf("an unshown missed call woke %d times in an hour, want %d", sent, wakeMissedTries)
	}
	// Later changes are what they are, not high priority because of it.
	later := now.Add(2 * time.Hour)
	cleared := map[string]string{"missed-call:one": "missed", "topic:walk": "h1@1"}
	if send, high := b.decide("d", a, cleared, false, later); !send || !high {
		t.Fatalf("a new ask: send=%t high=%t", send, high)
	}
	b.accepted("d", cleared, true, later)
	if send, high := b.decide("d", a, missed, false, later.Add(time.Minute)); !send || high {
		t.Fatalf("a cleared ask beside a spent missed call: send=%t high=%t, want normal", send, high)
	}
	b.accepted("d", missed, false, later.Add(time.Minute))
	// Another missed call is another few tries.
	two := map[string]string{"missed-call:one": "missed", "missed-call:two": "missed"}
	if send, high := b.decide("d", a, two, false, later.Add(2*time.Minute)); !send || !high {
		t.Fatalf("a second missed call: send=%t high=%t", send, high)
	}
}
