// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Closed-app alerts (docs/design/wake.md). A device's notifications are a
// projection of its chat replica, raised by the bundle. A device whose app
// is not running cannot project anything, so the service wakes it when the
// facts it would project have changed since it was last woken, and the app
// syncs and projects them itself. Nothing here is a queue: each pass
// compares what a device's replica holds now with what the device was last
// woken for, and the newest facts are the only ones that count.

// wakeAddress is a device's push address, written by the device as its own
// fact (pad_state key "push") and kept in its settings so a device that is
// not connected can still be woken.
type wakeAddress struct {
	Platform string `json:"platform"`
	Token    string `json:"token"`
	// Env is the APNs environment the iOS build is signed for, read by the
	// app from its own aps-environment entitlement: "development" or
	// "production". "" for a row from a build before it was sent; the
	// service's wake_apns_production stands in for it.
	Env string `json:"env,omitempty"`
}

var fcmAddress = regexp.MustCompile(`^[A-Za-z0-9_:-]{16,}$`)
var apnsAddress = regexp.MustCompile(`^([0-9a-f]{2}){16,256}$`)

func (a wakeAddress) valid() bool {
	return a.Platform == "ios" && apnsAddress.MatchString(a.Token) && (a.Env == "" || a.Env == "development" || a.Env == "production") ||
		a.Platform == "android" && len(a.Token) <= 4096 && fcmAddress.MatchString(a.Token) && a.Env == ""
}

// digest names the address without holding it. An address without Env
// keeps the name it had before Env existed.
func (a wakeAddress) digest() string {
	if a.Env == "" {
		return digest(a.Platform + "\n" + a.Token)
	}
	return digest(a.Platform + "\n" + a.Token + "\n" + a.Env)
}

// alertFacts is what a device's bundle would raise an alert for, read from
// that device's chat database: id → what makes this alert this alert. The
// rules are topicnotice.luau's and notices.luau's: an ask waiting on the
// owner, unanswered and not asleep (by a time of its own, or held:
// hold.sql), a warning or critical notice, and a card of the service's that
// waits for the owner (testdata/card-alerts.json). A card being open on some
// pad is view state and does not count.
func alertFacts(db linkDB, now int64) (map[string]string, error) {
	got := map[string]string{}
	rows, err := db.Query(`SELECT id, ask_hash, raised_at FROM topic
		WHERE (state = 'waiting_on_owner' AND ask_hash <> '' AND answered_hash <> ask_hash AND snoozed_until <= ?1
		       AND NOT EXISTS (SELECT 1 FROM hold WHERE hold.topic = topic.id AND (hold.until = 0 OR hold.until > ?1)))
		   OR (id LIKE 'notice:%' AND severity IN ('warning', 'critical') AND snoozed_until = 0 AND ephemeral = 1
		       AND NOT EXISTS (SELECT 1 FROM hold WHERE hold.topic = topic.id))
		   OR (id LIKE 'context:%' AND id NOT LIKE 'context:pad/%' AND ephemeral = 1 AND snoozed_until <= ?1
		       AND (severity IN ('warning', 'critical') OR purpose IN ('answer', 'entry') AND severity <> 'info')
		       AND NOT EXISTS (SELECT 1 FROM hold WHERE hold.topic = topic.id AND (hold.until = 0 OR hold.until > ?1)))`, now)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows {
		id, _ := r[0].(string)
		hash, _ := r[1].(string)
		got[id] = fmt.Sprint(hash, "@", r[2])
	}
	// Offline masters are opened read-only and may not have migrated yet.
	// An absent call table cannot suppress the pad's existing alerts.
	hasCalls, err := db.Query("SELECT name FROM pragma_table_info('owner_call')")
	if err != nil {
		return nil, err
	}
	if len(hasCalls.Rows) > 0 {
		// Android is woken by the same opaque sync-only push as other alerts.
		for row := range db.Rows(`SELECT call_id, scheduled_at FROM owner_call
			WHERE state IN ('scheduled', 'ringing') AND scheduled_at <= ?1 AND expires_at > ?1`, now) {
			if err := row.Err(); err != nil {
				return nil, err
			}
			got["call:"+row.Text(0)] = fmt.Sprintf("call@%d", row.Int64(1))
		}
		for _, column := range hasCalls.Rows {
			if column[0] != "missed_shown" {
				continue
			}
			// Time itself can change this projection while the master is
			// closed. Keep waking until the device records the notification.
			for row := range db.Rows(`SELECT call_id FROM owner_call
				WHERE missed_shown = 0 AND (state = 'missed'
					OR state IN ('scheduled', 'ringing') AND expires_at <= ?)`, now) {
				if err := row.Err(); err != nil {
					return nil, err
				}
				got["missed-call:"+row.Text(0)] = "missed"
			}
			break
		}
	}
	return got, nil
}

// Spacing and an hourly cap per device, and one for the whole service. A
// topic that keeps changing must not spend the provider's patience (iOS
// stops delivering background pushes to an app that gets too many). A wake
// held back here is not lost: the next pass compares the facts again and the
// latest set goes when a slot frees. The budgets belong to the device, never
// to its address: a device that registers a new address every few seconds
// starts over from the facts as they stand, but not from a fresh budget.
const (
	wakeTick           = 3 * time.Second
	wakeSpacing        = 10 * time.Second
	wakeBudgetN        = 20
	wakeServiceBudgetN = 120
	// The top of the service's budget is kept for high-priority wakes (a
	// new ask or notice), so a burst of quiet ones (an alert cleared
	// elsewhere) cannot leave a new ask with nothing to send.
	wakeServiceReserve = 20
	wakeBudgetWindow   = time.Hour
	// A response that carried facts counts as seen once the pad's next
	// request on the same replica says it arrived (see delivered). The pass
	// waits this long for that request before it wakes the device for
	// those same facts.
	wakeAckWait = 20 * time.Second
	// A missed call is woken for until the device records its notification,
	// and no more than this many times: a device that cannot post it (its
	// channel is off) would otherwise spend its whole budget on it.
	wakeMissedTries = 3
)

// After this many failures in a row, of any kind, a device is left alone for
// a while. A refused address (APNs BadDeviceToken, FCM INVALID_ARGUMENT or
// SENDER_ID_MISMATCH: a 4xx other than 408 and 429) stays refused, and
// trying it at full budget forever only spends the provider's patience; its
// wait doubles to wakeBackoffMax. A transport error, 408, 429 or a 5xx is the
// provider or the network having a bad moment: the wait doubles only to
// wakeTransientMax, so the device is not left silent for an hour by an
// outage that ended in a minute. Either wait ends with the device's next
// success or a new address.
const (
	wakeRefusalsBeforeBackoff = 3
	wakeBackoffFirst          = time.Minute
	wakeBackoffMax            = time.Hour
	wakeTransientMax          = 2 * time.Minute
)

// wakeSnapshot is what a device was last woken for (or, for a device that
// was connected and in front, what it already had), at which address.
type wakeSnapshot struct {
	Address string            // digest of the address, never the token itself
	Alerts  map[string]string `json:",omitempty"`
	// seenAt is when Alerts was last recorded by a completed exchange. Facts
	// read before it are older than what the device has.
	seenAt time.Time
	// pending is what the last response that carried facts held, sent to
	// pendingReplica at pendingAt. It becomes Alerts and seenAt when that
	// replica's next request arrives (acknowledged), and never before: a
	// response written is not a response delivered.
	pending        map[string]string
	pendingAt      time.Time
	pendingReplica string
	// Missed counts the wakes the provider took for each missed call the
	// device has not yet recorded showing.
	Missed map[string]int `json:",omitempty"`
}

// wakeRefusal is the run of consecutive failures for one device. key is the
// latest failure's wording, for the log only: the count and the wait do not
// depend on it, so failures that alternate still back off.
type wakeRefusal struct {
	key   string
	n     int
	until time.Time
}

// slot takes one of device id's attempts, if its spacing, its hourly budget
// and the service's hourly budget all allow one. A wake that is not high
// priority leaves the last wakeServiceReserve of the service's budget alone.
func (b *wakeBook) slot(id string, now time.Time, high bool) bool {
	mine := b.attempts[id]
	if n := len(mine); n > 0 && now.Sub(mine[n-1]) < wakeSpacing {
		return false
	}
	fresh := func(in []time.Time) []time.Time {
		out := in[:0]
		for _, at := range in {
			if now.Sub(at) < wakeBudgetWindow {
				out = append(out, at)
			}
		}
		return out
	}
	mine, b.service = fresh(mine), fresh(b.service)
	if b.attempts == nil {
		b.attempts = map[string][]time.Time{}
	}
	b.attempts[id] = mine
	service := wakeServiceBudgetN
	if !high {
		service -= wakeServiceReserve
	}
	if len(mine) >= wakeBudgetN || len(b.service) >= service {
		return false
	}
	b.attempts[id] = append(mine, now.UTC())
	b.service = append(b.service, now.UTC())
	return true
}

// wakeBook holds the senders and each device's snapshot. path is where the
// snapshots survive a restart ("" in the lab), so a change made while the
// service was down still wakes a device.
type wakeBook struct {
	mu      sync.Mutex
	path    string
	senders map[string]wakeSender
	devices map[string]*wakeSnapshot
	// attempts is each device's recent wakes, and service all of them.
	attempts map[string][]time.Time
	service  []time.Time
	refusals map[string]*wakeRefusal
	// sent counts wakes the provider accepted, for the lab's report.
	sent, high int
	lastSent   time.Time
	// refKey makes the opaque names alert wakes carry (ref). Kept with the
	// snapshots, so a wake sent before a restart can still be read after.
	refKey []byte
}

func (b *wakeBook) ready(platform string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.senders[platform] != nil
}

func (b *wakeBook) sender(platform string) wakeSender {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.senders[platform]
}

// decide says whether to wake device id, whose replica now holds alerts,
// read at readAt. A new address, or a device seen for the first time, takes
// the facts as they stand: the device registered while connected, so it has
// them.
//
// A device in front is never woken, but nothing is recorded for it either:
// a held read proves the pad is listening, not that it has the change. Facts
// become seen when the pad's next request on the same replica arrives. If the
// held read ends first, the next pass finds the facts still unseen and wakes.
func (b *wakeBook) decide(id string, a wakeAddress, alerts map[string]string, inFront bool, readAt time.Time) (send, high bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.devices == nil {
		b.devices = map[string]*wakeSnapshot{}
	}
	address := a.digest()
	snap := b.devices[id]
	if snap == nil || snap.Address != address {
		b.devices[id] = &wakeSnapshot{Address: address, Alerts: alerts}
		delete(b.refusals, id)
		return false, false
	}
	pendingMiss := false
	for key := range alerts {
		if strings.HasPrefix(key, "missed-call:") && snap.Missed[key] < wakeMissedTries {
			pendingMiss = true
			break
		}
	}
	if (!pendingMiss && maps.Equal(snap.Alerts, alerts)) || inFront {
		return false, false
	}
	// An exchange completed after these facts were read: they are older
	// than what the device has. The next pass reads again.
	if snap.seenAt.After(readAt) {
		return false, false
	}
	// A response carried exactly these facts and the pad's next request,
	// which says it arrived, is not in yet: give it a moment.
	if snap.pending != nil && maps.Equal(snap.pending, alerts) && readAt.Sub(snap.pendingAt) < wakeAckWait {
		return false, false
	}
	if r := b.refusals[id]; r != nil && readAt.Before(r.until) {
		return false, false
	}
	high = pendingMiss
	for k, v := range alerts {
		if snap.Alerts[k] != v {
			high = true
		}
	}
	if !b.slot(id, readAt, high) {
		return false, false
	}
	return true, high
}

// delivered notes that a response to device id's replica carried its chat
// as it stood with these facts, read at the time the response was made. It
// proves nothing yet: the response may never arrive (a write that returned
// no error is not a delivery), or may be one round of a handshake that the
// pad then abandons. Only the pad's next request on the same replica says
// the response arrived (acknowledged).
func (b *wakeBook) delivered(id, replica string, alerts map[string]string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if snap := b.devices[id]; snap != nil {
		snap.pending, snap.pendingAt, snap.pendingReplica = alerts, at, replica
	}
}

// acknowledged is the pad's next request on replica: whatever the last
// response carried to that replica arrived, so the pad has those facts. A
// request on another replica acknowledges nothing and leaves the note.
func (b *wakeBook) acknowledged(id, replica string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snap := b.devices[id]
	if snap == nil || snap.pending == nil || snap.pendingReplica != replica {
		return
	}
	b.seenLocked(snap, snap.pending, snap.pendingAt)
	snap.pending, snap.pendingReplica = nil, ""
}

// seen records that the pad has these facts as of at.
func (b *wakeBook) seen(id string, alerts map[string]string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if snap := b.devices[id]; snap != nil {
		b.seenLocked(snap, alerts, at)
	}
}

// seenLocked never moves what the pad has back to something older.
func (b *wakeBook) seenLocked(snap *wakeSnapshot, alerts map[string]string, at time.Time) {
	if at.Before(snap.seenAt) {
		return
	}
	snap.Alerts, snap.seenAt = alerts, at
}

// accepted records that the provider took a wake for these facts, read at
// now. A wake that failed leaves the old facts, so the next pass tries again.
// An exchange that completed while the wake was in flight left the device
// newer facts than these; those stay. It reports whether the device had been
// failing, so the caller can say it recovered.
func (b *wakeBook) accepted(id string, alerts map[string]string, high bool, now time.Time) (recovered bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if snap := b.devices[id]; snap != nil {
		if !snap.seenAt.After(now) {
			snap.Alerts = alerts
		}
		missed := map[string]int{}
		for key := range alerts {
			if strings.HasPrefix(key, "missed-call:") {
				missed[key] = snap.Missed[key] + 1
			}
		}
		snap.Missed = missed
	}
	b.sent++
	if high {
		b.high++
	}
	b.lastSent = now
	recovered = b.refusals[id] != nil
	delete(b.refusals, id)
	return recovered
}

// wakeRefused is a failure that says the address or the credentials are
// wrong, as opposed to the provider or the network having a bad moment: a
// 4xx, except 408 (the request timed out) and 429 (slow down).
func wakeRefused(err error) bool {
	if errors.Is(err, errUnregistered) {
		return true
	}
	var refusal wakeStatus
	return errors.As(err, &refusal) && refusal.code >= 400 && refusal.code < 500 &&
		refusal.code != http.StatusRequestTimeout && refusal.code != http.StatusTooManyRequests
}

// failed records a failed wake. Failures in a row, of any kind, back the
// device off. It says what the log should say, once per change of state: a
// new kind of failure (the key, which decides nothing else), and the start of
// a backoff.
func (b *wakeBook) failed(id string, err error, now time.Time) (newFailure, backingOff bool, wait time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refusals == nil {
		b.refusals = map[string]*wakeRefusal{}
	}
	key := err.Error()
	r := b.refusals[id]
	if r == nil {
		r = &wakeRefusal{}
		b.refusals[id] = r
	}
	newFailure = r.n == 0 || r.key != key
	r.key = key
	r.n++
	if r.n >= wakeRefusalsBeforeBackoff {
		wait = wakeBackoffFirst << min(r.n-wakeRefusalsBeforeBackoff, 20)
		wait = min(wait, wakeBackoffMax)
		if !wakeRefused(err) {
			wait = min(wait, wakeTransientMax)
		}
		r.until = now.Add(wait)
		backingOff = r.n == wakeRefusalsBeforeBackoff
	}
	return newFailure, backingOff, wait
}

func (b *wakeBook) forget(keep map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.devices {
		if !keep[id] {
			delete(b.devices, id)
			delete(b.attempts, id)
			delete(b.refusals, id)
		}
	}
}

// wakeFile is what survives a restart: what each device was woken for, and
// the wakes that count against the budgets.
type wakeFile struct {
	Devices  map[string]*wakeSnapshot
	Attempts map[string][]time.Time `json:",omitempty"`
	Service  []time.Time            `json:",omitempty"`
	RefKey   []byte                 `json:",omitempty"`
}

func (b *wakeBook) load() {
	if b.path == "" {
		return
	}
	var file wakeFile
	if err := readPrivate(b.path, &file); err != nil {
		if !os.IsNotExist(err) {
			log.Print("wake state unreadable; starting from what devices hold now")
		}
		return
	}
	b.mu.Lock()
	b.devices, b.attempts, b.service = file.Devices, file.Attempts, file.Service
	if len(file.RefKey) == wakeRefKeyBytes {
		b.refKey = file.RefKey
	}
	b.mu.Unlock()
}

func (b *wakeBook) save() {
	if b.path == "" {
		return
	}
	b.mu.Lock()
	file := wakeFile{maps.Clone(b.devices), maps.Clone(b.attempts), slices.Clone(b.service), slices.Clone(b.refKey)}
	data := encoded(file)
	b.mu.Unlock()
	var on wakeFile
	if readPrivate(b.path, &on) == nil && encoded(on) == data {
		return
	}
	if err := save(b.path, file); err != nil {
		log.Print("could not save wake state")
	}
}

// startSenders reads the provider credentials off the start-up path: a
// keychain that hangs or refuses leaves that platform without wakes and
// says so, and never holds up or stops the service.
func (b *wakeBook) startSenders(ctx context.Context, keys wakeKeys, load func(string, string) (string, error)) {
	if keys.FCM == "" && keys.APNs == "" {
		return
	}
	senders, problems := wakeProviders(ctx, keys, load, newWakeClient())
	for _, p := range problems {
		log.Printf("closed-app wake: %v", p)
	}
	for platform := range senders {
		log.Printf("closed-app wake: %s sender ready", platform)
	}
	b.mu.Lock()
	b.senders = senders
	b.mu.Unlock()
}

// wakeOne sends one wake and records the outcome. The address never
// reaches a log: only its platform and whether it was high priority. A
// failure is logged when it is new, and again when a backoff starts; the
// retries inside a run of identical failures stay quiet.
func (b *wakeBook) wakeOne(ctx context.Context, id string, a wakeAddress, alerts map[string]string, high bool, now time.Time, gone func()) {
	send := b.sender(a.Platform)
	if send == nil {
		return
	}
	m := wakeMessage{High: high}
	if high {
		m.Ref = b.ref(id, b.lead(id, alerts))
	}
	call, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := send(call, a, m); err != nil {
		newFailure, backingOff, wait := b.failed(id, err, now)
		if newFailure {
			log.Printf("closed-app wake to a %s device failed: %v", a.Platform, err)
		}
		if backingOff {
			log.Printf("closed-app wake to a %s device failed %d times in a row; trying again in %v at the earliest", a.Platform, wakeRefusalsBeforeBackoff, wait)
		}
		if wakeGone(err) && gone != nil {
			gone()
		}
		return
	}
	if b.accepted(id, alerts, high, now) {
		log.Printf("closed-app wake to a %s device is accepted again", a.Platform)
	}
	log.Printf("closed-app wake sent to a %s device (high=%t, alert=%t, %d alerts)", a.Platform, high, m.Ref != "" && a.Platform == "ios", len(alerts))
}

// --- The service: every paired device with chat and an address. ---

// UseWakes starts the senders and the pass. Nothing when jevons.json names
// no wake credential.
func (s *Server) UseWakes(ctx context.Context) {
	keys := s.config.wakeKeys
	if keys.FCM == "" && keys.APNs == "" {
		return
	}
	s.wake.path = filepath.Join(s.registry.Root, "wake-state.json")
	s.wake.load()
	go func() {
		s.wake.startSenders(ctx, keys, loadSecret)
		tick := time.NewTicker(wakeTick)
		defer tick.Stop()
		for {
			s.checkWakes(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func (s *Server) checkWakes(ctx context.Context, now time.Time) {
	devices, err := s.chatDevices()
	if err != nil {
		faultOnce(&s.wakeFailed, "closed-app wake: devices unreadable, so no device is woken until they are: %v", err)
		return
	}
	faultCleared(&s.wakeFailed, "closed-app wake: devices read again")
	paired := map[string]bool{}
	var group sync.WaitGroup
	for _, dev := range devices {
		if !dev.Chat {
			continue
		}
		paired[dev.ID] = true
		var st settings
		if err := readPrivate((&personal{service: s, dev: dev}).path(), &st); err != nil {
			continue
		}
		a := st.Push
		if !a.valid() || !s.wake.ready(a.Platform) {
			continue
		}
		alerts, inFront, ok := s.deviceAlerts(dev, now)
		if !ok {
			continue
		}
		send, high := s.wake.decide(dev.ID, a, alerts, inFront, now)
		if !send {
			continue
		}
		dev, at := dev, st.PushAt
		group.Go(func() {
			s.wake.wakeOne(ctx, dev.ID, a, alerts, high, now, func() { s.retireWake(dev, a, at) })
		})
	}
	group.Wait()
	s.wake.forget(paired)
	s.wake.save()
}

// deviceAlerts reads what device dev would alert for from its own chat
// database (readDeviceChat), and whether it is in front.
func (s *Server) deviceAlerts(dev Device, now time.Time) (map[string]string, bool, bool) {
	var alerts map[string]string
	var inFront bool
	ok := s.readDeviceChat(dev, func(db linkDB, live *session) error {
		var err error
		alerts, err = alertFacts(db, now.UnixMilli())
		inFront = live != nil && live.chatInFront()
		return err
	})
	return alerts, inFront, ok
}

// readDeviceChat runs read on the device's own chat database: its live
// session's when it has one (live, with its lock held), else the master that
// projectOfflineTopics keeps (live nil). The server lock is held only to
// look the session up. The master is read through a handle of its own after
// letting go of it: opening it as a master (migrating, tracking) would not
// be safe beside a session, and that is not needed to read a table.
//
// The handle is as read-only as sqlpipe lets it be. sqlpipe.OpenDatabase
// calls sqlite3_open, which opens read-write and creates a file that is not
// there, and the wrapper has no read-only open (a "file:...?mode=ro" name is
// not parsed as a URI, so it is taken as a path and fails). So the file must
// already exist (the stat below, so nothing is created) and the connection
// refuses writes (PRAGMA query_only, set before the first read). What it
// cannot refuse is the housekeeping a read-write open of a WAL database does
// when the last connection closes (a checkpoint). A true read-only open is
// sqlpipe work: a sqlite3_open_v2 constructor.
func (s *Server) readDeviceChat(dev Device, read func(db linkDB, live *session) error) bool {
	l := s.sessionOf(dev.ID)
	if l == nil {
		if wakeReadHook != nil {
			wakeReadHook()
		}
		path, err := s.pairedChatPath(dev.ID)
		if err != nil {
			return false
		}
		if _, err := os.Stat(path); err != nil {
			return false
		}
		if wakeOpenHook != nil {
			wakeOpenHook()
		}
		db, err := sqlpipe.OpenDatabase(path)
		if err != nil {
			return false
		}
		defer db.Close()
		// A revoke between the check and the open deleted the file, and the
		// open made it again: judge the device once more, and delete what the
		// open made (the revoke has already run its own deletion).
		if _, err := s.pairedChatPath(dev.ID); err != nil {
			// Delete only on a clean "revoked": a registry that cannot be
			// read now says nothing about the device.
			if errors.Is(err, errRevoked) {
				removeDeviceFiles(s.registry.Root, dev.ID)
			} else {
				log.Printf("wake: not deleting %s's conversation, its pairing could not be read: %v", dev.ID, err)
			}
			return false
		}
		if db.Exec("PRAGMA busy_timeout = 1000") != nil || db.Exec("PRAGMA query_only = 1") != nil {
			return false
		}
		return read(db, nil) == nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	return read(l.chat.db, l) == nil
}

// wakeReadHook is for the test that the server lock is free while the
// master is read.
var wakeReadHook func()

// wakeOpenHook runs between the check of the file and its open: a test revokes
// the device there.
var wakeOpenHook func()

// retireGap runs in retireWake between its look at a device's settings and
// the write: a test revokes the device there.
var retireGap func()

// wakeTarget is the book and the device id this session's exchanges are
// recorded against: the service's for a paired device, the lab's own.
func (l *session) wakeTarget() (*wakeBook, string) {
	if l.user != nil && l.user.service != nil {
		return &l.user.service.wake, l.user.dev.ID
	}
	return l.labWake, "lab"
}

// chatAcknowledged is called as a chat request arrives, with the session
// lock held: the pad asking again on the same replica is its word that the
// previous response arrived and was taken in, whatever that response
// carried (wake.go's delivered).
func (l *session) chatAcknowledged(replica string) {
	if book, id := l.wakeTarget(); book != nil {
		book.acknowledged(id, replica)
	}
}

// chatDelivered notes what a response that carried changes to the pad's
// replica held. Called with the session lock held, which makes the facts
// read here the ones the exchange carried. A handshake round carries none
// (link.carried), and nothing counts until chatAcknowledged.
func (l *session) chatDelivered(replica string, now time.Time) {
	book, id := l.wakeTarget()
	if book == nil || !l.chat.carried {
		return
	}
	if alerts, err := alertFacts(l.chat.db, now.UnixMilli()); err == nil {
		book.delivered(id, replica, alerts, now)
	}
}

// chatInFront is a pad holding a read with its app in front: it is
// connected and sees every change as it happens.
func (l *session) chatInFront() bool {
	w := l.chat.watch
	return w != nil && w.waiting != nil && !w.background
}

// observeWakeAddress projects this device's own push row into its
// settings, like Running. Replaying the row of an address a provider
// retired does not revive it; registering it again (a newer row) does.
func (l *session) observeWakeAddress() {
	p := l.user
	if p == nil {
		return
	}
	a, at, ok := l.readWakeAddress()
	if !ok {
		return
	}
	if a.Token == p.state.PushRetired && at <= p.state.PushAt {
		return
	}
	if a == p.state.Push && at == p.state.PushAt {
		return
	}
	prev := p.state
	p.state.Push, p.state.PushAt, p.state.PushRetired = a, at, ""
	if p.persist() != nil {
		p.state = prev
		log.Print("could not save a push address")
	}
}

// readWakeAddress is the device's latest push row. An empty token is the
// device withdrawing its address (notifications turned off, or signed out
// of its push service).
func (l *session) readWakeAddress() (wakeAddress, int64, bool) {
	for r := range l.device.db.Rows("SELECT value, at FROM pad_state WHERE key='push' ORDER BY at DESC LIMIT 1") {
		if r.Err() != nil {
			return wakeAddress{}, 0, false
		}
		var row struct {
			Platform string
			Token    *string
			Env      string
		}
		// A row without a token (a registration that failed) says nothing
		// about the address the device had: keep it.
		if json.Unmarshal([]byte(r.Text(0)), &row) != nil || row.Token == nil {
			return wakeAddress{}, 0, false
		}
		a := wakeAddress{row.Platform, *row.Token, row.Env}
		if a.Token == "" {
			return wakeAddress{}, r.Int64(1), true
		}
		if !a.valid() {
			return wakeAddress{}, 0, false
		}
		return a, r.Int64(1), true
	}
	return wakeAddress{}, 0, false
}

// retireWake forgets an address the provider says is dead. The live
// session owns the settings when there is one: writing only the file
// would let its next save put the dead address back.
//
// A device that is revoked, or tombstoned here, has no file written for it:
// its settings file is deleted by the revoke and a write would make it again.
func (s *Server) retireWake(dev Device, address wakeAddress, at int64) {
	if _, gone := s.revoked.Load(dev.ID); gone {
		return
	}
	live := s.sessionOf(dev.ID)
	if live == nil {
		// None to own the settings: hold the lock that makes sessions while
		// the file is rewritten, so none is made on a stale copy.
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.hasSession(dev.ID) {
			return // one made just now, or closed (its device was revoked): not written here
		}
		// A revoke made by the Mac's command line is another process, and
		// tombstones only when the sweep sees it: judge the device now, and
		// write nothing for one that is gone or cannot be judged. The judging
		// and the write are one hold of the registry lock, so a revoke cannot
		// land between them and have its deletion of the file undone.
		p := &personal{service: s, dev: dev}
		retired := false
		_, err := s.registry.whilePaired(dev.ID, func() error {
			if readPrivate(p.path(), &p.state) != nil {
				return nil
			}
			if p.state.Push != address || p.state.PushAt != at {
				return nil
			}
			if retireGap != nil {
				retireGap()
			}
			p.state.Push, p.state.PushRetired = wakeAddress{}, address.Token
			if err := p.persist(); err != nil {
				log.Printf("could not retire a push address: %v", err)
				return nil
			}
			retired = true
			return nil
		})
		if err != nil {
			why := "its pairing could not be read"
			if errors.Is(err, errPairedWork) {
				why = "the retirement failed"
			}
			log.Printf("closed-app wake: not retiring %s's push address, %s: %v", dev.ID, why, err)
		}
		if retired {
			log.Printf("closed-app wake: a %s device's address was retired by its provider", address.Platform)
		}
		return
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closed {
		return // its device was revoked: its settings are not written again
	}
	p := live.user
	if p.state.Push != address || p.state.PushAt != at {
		return
	}
	prev := p.state
	p.state.Push, p.state.PushRetired = wakeAddress{}, address.Token
	if err := p.persist(); err != nil {
		p.state = prev
		log.Printf("could not retire a push address: %v", err)
		return
	}
	log.Printf("closed-app wake: a %s device's address was retired by its provider", address.Platform)
}

// --- The lab: its one session, with credentials named on the command line. ---

// UseWakes, in the lab, wakes the lab's one device from the lab's own chat.
// Real providers and real credentials: a lab proof of the closed app.
func (l *session) UseWakes(ctx context.Context, fcm, apns, team string) {
	l.labWake = &wakeBook{}
	keys := wakeKeys{FCM: fcm, APNs: apns, APNsTeam: team}
	go func() {
		l.labWake.startSenders(ctx, keys, loadSecret)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			l.labCheckWake(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func (l *session) labCheckWake(ctx context.Context, now time.Time) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	a, _, ok := l.readWakeAddress()
	if !ok || !a.valid() || !l.labWake.ready(a.Platform) {
		l.mu.Unlock()
		return
	}
	alerts, err := alertFacts(l.chat.db, now.UnixMilli())
	inFront := l.chatInFront()
	l.mu.Unlock()
	if err != nil {
		return
	}
	if send, high := l.labWake.decide("lab", a, alerts, inFront, now); send {
		l.labWake.wakeOne(ctx, "lab", a, alerts, high, now, nil)
	}
}

func (l *session) labWakeReport() record {
	if l.labWake == nil {
		return record{"enabled": false}
	}
	b := l.labWake
	b.mu.Lock()
	defer b.mu.Unlock()
	platforms := []string{}
	for p := range b.senders {
		platforms = append(platforms, p)
	}
	return record{"enabled": true, "senders": platforms, "sent": b.sent, "high": b.high, "last_sent": b.lastSent.UnixMilli()}
}
