// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A kept copy dated ahead of the clock is no copy: it would read as fresh
// until the clock caught up, and no fetch would replace it. The same when the
// clock is put back after the copy was believed.
func TestAKeptCopyDatedInTheFutureIsNoCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	future := time.Now().Add(48 * time.Hour)
	if err := save(path, stepUpStatusCopy{Fetched: future.UnixMilli(), Entries: map[string]stepUpStatusEntry{"77": {Status: "REVOKED"}}}); err != nil {
		t.Fatal(err)
	}
	l := openStepUpStatus(path)
	l.fetch = func(_ context.Context, _ string) ([]byte, error) { return nil, nil }
	if st := l.state(); st.Have {
		t.Fatalf("a copy dated %s was taken: %+v", future.Format(time.RFC3339), st)
	}
	if _, st, err := l.revoked([]string{"77"}); err == nil || st.Have {
		t.Fatalf("a future-dated copy vouched for a chain: %+v %v", st, err)
	}
	// A few minutes ahead is a clock a little fast, not a lie.
	if err := save(path, stepUpStatusCopy{Fetched: time.Now().Add(2 * time.Minute).UnixMilli(), Entries: map[string]stepUpStatusEntry{}}); err != nil {
		t.Fatal(err)
	}
	if st := openStepUpStatus(path).state(); !st.Have {
		t.Fatalf("a copy two minutes ahead was refused: %+v", st)
	}
	// Believed, then the clock is put back a day: no copy, and it is due.
	now := time.UnixMilli(1_800_000_000_000)
	l = &stepUpStatusList{now: func() time.Time { return now }, have: true, copy: stepUpStatusCopy{Fetched: now.UnixMilli(), Entries: map[string]stepUpStatusEntry{}}}
	l.fetch = func(_ context.Context, _ string) ([]byte, error) { return nil, nil }
	if !l.state().Have || l.due() {
		t.Fatal("a fresh copy was not fresh")
	}
	now = now.Add(-24 * time.Hour)
	if l.state().Have || !l.due() {
		t.Fatalf("a copy from the future is still a copy: %+v due=%v", l.state(), l.due())
	}
}

// The kept copy is read up to what the fetch takes, not up to the private
// file limit: a copy as large as a fetch may be is read, and a larger one is
// not.
func TestTheKeptCopyIsReadUpToTheFetchLimit(t *testing.T) {
	if stepUpStatusKeptBytes < stepUpStatusBytes || stepUpStatusKeptBytes > stepUpStatusBytes+(64<<10) {
		t.Fatalf("the kept copy's limit %d is not the fetch's %d", stepUpStatusKeptBytes, stepUpStatusBytes)
	}
	dir := t.TempDir()
	// A document of the largest size the fetch takes, padded inside a valid
	// entry, is still the copy.
	write := func(name string, size int) string {
		prefix := `{"fetched":` + "1" + `,"entries":{"x":{"status":"REVOKED","reason":"`
		suffix := `"}}}`
		pad := size - len(prefix) - len(suffix)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(prefix+strings.Repeat("a", pad)+suffix), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if st := openStepUpStatus(write("fits.json", stepUpStatusBytes)).state(); !st.Have || st.Entries != 1 {
		t.Fatalf("a copy at the fetch limit was not read: %+v", st)
	}
	if st := openStepUpStatus(write("big.json", stepUpStatusKeptBytes+1)).state(); st.Have {
		t.Fatalf("a copy past the limit was read: %+v", st)
	}
}

// A key is not newly taken on a list nobody has been able to refresh for
// thirty days, and the pad says why. Keys already taken stay, and a revocation
// the old list names still drops one.
func TestNoNewKeyIsTakenOnAListOlderThanThirtyDays(t *testing.T) {
	f := newStepUpFixture(t)
	at := func(age time.Duration, failed string) {
		f.book.policy.status = &stepUpStatusList{now: func() time.Time { return f.now }, have: true, failed: failed,
			copy: stepUpStatusCopy{Fetched: f.now.Add(-age).UnixMilli(), Entries: map[string]stepUpStatusEntry{}}}
	}
	day := 24 * time.Hour
	// Twenty-nine days: out of date, and still taken.
	at(29*day, "no network")
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	if v := f.book.view("pippa"); v.state != "enrolled" {
		t.Fatalf("29 days: %+v", v)
	}
	// Thirty-one days: not taken, with the reason on the pad.
	f.listed["quiet"] = true
	at(31*day, "no network")
	quiet := newStepUpFinger(t)
	f.enrol("quiet", quiet)
	v := f.book.view("quiet")
	if v.state != "waiting" || !strings.Contains(v.problem, "over 30 days ago") || !strings.Contains(v.problem, "cannot vouch for a new key") ||
		!strings.Contains(v.problem, "no network") {
		t.Fatalf("31 days: %+v", v)
	}
	// The same on the one that changes a key: it is not put up for approval.
	f.enrol("fold", newStepUpFinger(t))
	if v := f.book.view("fold"); v.state != "enrolled" || !strings.Contains(v.problem, "over 30 days ago") ||
		slices.ContainsFunc(f.book.view("pippa").records, func(c stepUpRecord) bool { return c.Status == "pending" }) {
		t.Fatalf("a changed key on an old list: %+v", v)
	}
	// What is enrolled stays on an old list, and the old list's revocation drops it.
	f.book.recheck()
	if len(f.book.keys()) != 2 {
		t.Fatalf("keys were dropped on an old list that names none: %+v", f.book.keys())
	}
	f.book.policy.status.copy.Entries["2"] = stepUpStatusEntry{Status: "REVOKED", Reason: "KEY_COMPROMISE"}
	f.book.recheck()
	if len(f.book.keys()) != 0 {
		t.Fatalf("an old list's revocation did not drop the keys: %+v", f.book.keys())
	}
	// The list refreshed: it is taken.
	at(time.Hour, "")
	f.enrol("quiet", quiet)
	if v := f.book.view("quiet"); v.state != "enrolled" {
		t.Fatalf("with a fresh list: %+v", v)
	}
	if !strings.Contains(stepUpStatusState{Have: true, Fetched: f.now, Expired: true, Stale: true, Failed: "no network"}.words(), "too old to take a new key on") {
		t.Fatal("`jevons stepup keys` does not say the list is too old")
	}
}

// A key offered with an attestation is checked against the list again when
// another device approves it: a certificate revoked in between means the key
// is not enrolled, the old key still stands, and the offer is withdrawn.
func TestAnOfferedKeyWhoseChainWasRevokedMeanwhileIsNotEnrolled(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	replaced := newStepUpFinger(t)
	f.enrol("fold", replaced)
	enrol := f.pendingEnrol(t, "fold")
	// Google revokes the batch certificate the offered key's chain hangs from.
	f.book.policy.status.copy.Entries["2"] = stepUpStatusEntry{Status: "REVOKED", Reason: "KEY_COMPROMISE"}
	problem := f.book.answer("pippa", enrol.ID, "approve", "", pippa.sign(enrol.Text))
	if !strings.Contains(problem, "not enrolled") || !strings.Contains(problem, "Google has revoked the hardware key") {
		t.Fatalf("the approval said %q", problem)
	}
	v := f.book.view("fold")
	if v.state != "enrolled" || v.key != stepUpKeyName(f.fold.public) {
		t.Fatalf("the old key does not stand: %+v", v)
	}
	if !strings.Contains(v.problem, "was not taken: Google has revoked") {
		t.Fatalf("the device is not told why: %q", v.problem)
	}
	if got := f.status(t, enrol.ID); got != "cancelled" {
		t.Fatalf("the enrolment is %s", got)
	}
	if k := f.book.state.Keys["fold"]; k.Offered != "" || k.Challenge != "" || k.OfferedSerials != "" {
		t.Fatalf("the offer stands: %+v", k)
	}
	if msg := f.book.view("pippa").results[enrol.ID]; msg != problem {
		t.Fatalf("the approving pad was told %q", msg)
	}
	// It is kept: the next process finds no offer, and the old key.
	f.open(t)
	if k := f.book.state.Keys["fold"]; k.PublicKey != f.fold.public || k.Offered != "" {
		t.Fatalf("not kept: %+v", k)
	}
	// With the list unable to say, the same approval is refused: a chain that cannot be checked is not taken.
	f2 := newStepUpFixture(t)
	p2 := newStepUpFinger(t)
	f2.enrolApproved(t, "pippa", p2)
	f2.enrol("fold", newStepUpFinger(t))
	e2 := f2.pendingEnrol(t, "fold")
	f2.book.policy.status = &stepUpStatusList{now: func() time.Time { return f2.now }}
	if problem := f2.book.answer("pippa", e2.ID, "approve", "", p2.sign(e2.Text)); !strings.Contains(problem, "cannot check") {
		t.Fatalf("an unchecked chain was enrolled: %q", problem)
	}
	// And a key whose chain stands is enrolled as before (the offer path's own test covers the whole flow).
	f3 := newStepUpFixture(t)
	p3 := newStepUpFinger(t)
	f3.enrolApproved(t, "pippa", p3)
	r3 := newStepUpFinger(t)
	f3.enrol("fold", r3)
	e3 := f3.pendingEnrol(t, "fold")
	if problem := f3.book.answer("pippa", e3.ID, "approve", "", p3.sign(e3.Text)); problem != "" {
		t.Fatal(problem)
	}
	if v := f3.book.view("fold"); v.key != stepUpKeyName(r3.public) {
		t.Fatalf("%+v", v)
	}
}

// A drop that cannot be kept still stands and still bumps the version, so
// every pad is told.
func TestADropThatCannotBeKeptStillTellsThePads(t *testing.T) {
	f := newStepUpFixture(t)
	f.enrolApproved(t, "pippa", newStepUpFinger(t))
	f.book.policy.status.copy.Entries["2"] = stepUpStatusEntry{Status: "REVOKED", Reason: "KEY_COMPROMISE"}
	// The book's file can no longer be written: its directory is gone.
	f.book.path = filepath.Join(t.TempDir(), "gone", "step-up.json")
	before := f.book.view("fold").version
	f.book.recheck()
	if len(f.book.keys()) != 0 {
		t.Fatalf("the revoked keys still approve: %+v", f.book.keys())
	}
	after := f.book.view("fold")
	if after.version == before {
		t.Fatalf("the pads were not told: version stays %d", before)
	}
	if len(f.warnings("revoked")) != 2 || !strings.Contains(after.problem, "was dropped") {
		t.Fatalf("%+v", after)
	}
}

// step_up_devices is read from the book's goroutines while a test or a
// reload changes it.
func TestStepUpDevicesAreReadUnderALock(t *testing.T) {
	s := &Server{}
	s.setStepUpDevices([]string{"fold"})
	got := s.stepUpDeviceList()
	got[0] = "tampered"
	if again := s.stepUpDeviceList(); len(again) != 1 || again[0] != "fold" {
		t.Fatalf("the list handed out is the service's own: %v", again)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s.setStepUpDevices([]string{"fold", "pippa"})
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = s.stepUpDeviceList()
			}
		}()
	}
	wg.Wait()
}
