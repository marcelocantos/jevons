// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// No test asks Google for its list: a service a test opens has no fetch.
func init() { stepUpStatusFetcher = nil }

// A key whose attestation chain holds a certificate Google has revoked or
// suspended is not taken: the key's own certificate or any issuer's, by its
// serial number as the list writes it (lowercase hex, and decimal for the
// entries that are). The test chain is the key's certificate (the serial
// the test gives it), the batch certificate (2) and the root (1).
func TestARevokedAttestationIsNotTaken(t *testing.T) {
	finger := newStepUpFinger(t)
	const ask = "ASKEDBYTHEMAC0123456789AB"
	offer := finger.offer(attestKey{challenge: ask, serial: 0xab12cd})
	with := func(entries map[string]stepUpStatusEntry) stepUpAttestPolicy {
		p := testAttestPolicy()
		p.status = testStatusList()
		p.status.copy.Entries = entries
		return p
	}
	for name, try := range map[string]struct {
		entries map[string]stepUpStatusEntry
		why     string
	}{
		"the key's own certificate, in hex":   {map[string]stepUpStatusEntry{"ab12cd": {Status: "REVOKED", Reason: "KEY_COMPROMISE"}}, "Google has revoked the hardware key that vouches for it (key compromise)"},
		"the key's own certificate, decimal":  {map[string]stepUpStatusEntry{"11211469": {Status: "REVOKED", Reason: "SOFTWARE_FLAW"}}, "revoked"},
		"the batch certificate":               {map[string]stepUpStatusEntry{"2": {Status: "REVOKED", Reason: "KEY_COMPROMISE"}}, "revoked"},
		"the root":                            {map[string]stepUpStatusEntry{"1": {Status: "REVOKED"}}, "revoked"},
		"a suspended certificate":             {map[string]stepUpStatusEntry{"ab12cd": {Status: "SUSPENDED"}}, "suspended"},
		"a status this service does not know": {map[string]stepUpStatusEntry{"ab12cd": {Status: "WITHDRAWN"}}, "withdrawn"},
		"an entry that says nothing":          {map[string]stepUpStatusEntry{"ab12cd": {}}, "listed"},
	} {
		if _, err := with(try.entries).verify(offer.Attestation, finger.public, ask); err == nil || !strings.Contains(err.Error(), try.why) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Other certificates' entries are not this chain's.
	got, err := with(map[string]stepUpStatusEntry{"ab12ce": {Status: "REVOKED"}, "ab12c": {Status: "REVOKED"}, "3": {Status: "REVOKED"}}).verify(offer.Attestation, finger.public, ask)
	if err != nil || got.Checked.Stale || !got.Checked.Have || len(got.Serials) != 6 {
		t.Fatalf("%+v %v", got, err)
	}
	// With no list, or no copy of it yet, nothing is taken, and the reason says what is missing.
	none := testAttestPolicy()
	none.status = nil
	if _, err := none.verify(offer.Attestation, finger.public, ask); err == nil || !strings.Contains(err.Error(), "no list of revoked hardware keys") {
		t.Errorf("no list: %v", err)
	}
	none.status = &stepUpStatusList{now: time.Now}
	if _, err := none.verify(offer.Attestation, finger.public, ask); err == nil || !strings.Contains(err.Error(), "has not been able to fetch Google's list") {
		t.Errorf("no copy: %v", err)
	}
	// An out-of-date copy is used, and what was taken on it says so.
	old := testAttestPolicy()
	old.status.copy.Fetched = time.Now().Add(-72 * time.Hour).UnixMilli()
	old.status.failed = "dial tcp: no route to host"
	got, err = old.verify(offer.Attestation, finger.public, ask)
	if err != nil || !got.Checked.Stale || got.Checked.Failed != "dial tcp: no route to host" {
		t.Fatalf("an out-of-date copy: %+v %v", got, err)
	}
	old.status.copy.Entries["ab12cd"] = stepUpStatusEntry{Status: "REVOKED"}
	if _, err := old.verify(offer.Attestation, finger.public, ask); err == nil {
		t.Error("an out-of-date copy that revokes the key was not used")
	}
	// A lab's emulator chain is nobody's to revoke: it is not looked up.
	lab := stepUpAttestPolicy{lab: true}
	if _, err := lab.verify(finger.offer(attestKey{challenge: ask, levels: []int{0, 0}}).Attestation, finger.public, ask); err != nil {
		t.Errorf("the lab: %v", err)
	}
}

// The list is fetched, kept in the service's home, used from there by the
// next process without a fetch, and refreshed daily. A fetch that fails, or
// an answer that is not the list, leaves the last good copy in use and says
// so; with no copy ever there is nothing to check against.
func TestTheRevocationListIsKeptAndALostFetchUsesTheLastGoodCopy(t *testing.T) {
	answer, status, asked := `{"entries":{"AB12":{"status":"REVOKED","reason":"KEY_COMPROMISE"},"77":{"status":"SUSPENDED"}}}`, http.StatusOK, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "status.json")
	now := time.UnixMilli(1_800_000_000_000)
	open := func() *stepUpStatusList {
		l := openStepUpStatusAt(path, func() time.Time { return now })
		l.url, l.fetch = server.URL, stepUpFetchStatus
		return l
	}
	ctx := context.Background()

	// No copy, and the fetch fails: nothing is taken, with why.
	status = http.StatusServiceUnavailable
	l := open()
	if !l.due() || l.refresh(ctx) {
		t.Fatal("a failed fetch gave a copy")
	}
	if _, state, err := l.revoked([]string{"ab12"}); err == nil || state.Have || !strings.Contains(state.words(), "none (the fetch failed: status 503)") {
		t.Fatalf("%+v %v", state, err)
	}
	// It is not hammered: the next try waits.
	if l.due() {
		t.Fatal("a failed fetch is tried again at once")
	}
	now = now.Add(stepUpStatusRetry)
	// An answer that is not the list is not a copy either.
	status = http.StatusOK
	for _, body := range []string{`<html>Sign in to the network</html>`, `{}`, `{"entries":null}`, `[]`} {
		answer = body
		if l.refresh(ctx) || l.state().Have {
			t.Fatalf("%s was taken as the list", body)
		}
	}
	// The list arrives: it is used, in either spelling of a serial, and kept.
	answer = `{"entries":{"AB12":{"status":"REVOKED","reason":"KEY_COMPROMISE"},"77":{"status":"SUSPENDED"}}}`
	now = now.Add(stepUpStatusRetry)
	if !l.due() || !l.refresh(ctx) {
		t.Fatal("the list was not fetched")
	}
	fetched := now
	for serial, want := range map[string]string{"ab12": "revoked", "77": "suspended", "ab13": ""} {
		why, state, err := l.revoked([]string{"zz", serial})
		if err != nil || !state.Have || state.Stale || state.Entries != 2 || (want == "") != (why == "") || !strings.Contains(why, want) {
			t.Fatalf("%s: %q %+v %v", serial, why, state, err)
		}
	}
	if l.due() {
		t.Fatal("a fresh copy is fetched again")
	}
	// The next process has it without asking.
	was := asked
	l = open()
	if why, state, err := l.revoked([]string{"ab12"}); err != nil || why == "" || !state.Fetched.Equal(fetched) || l.due() || asked != was {
		t.Fatalf("%q %+v %v (asked %d times, was %d)", why, state, err, asked, was)
	}
	// A day on it is fetched again. That fetch fails, and so do the ones after: the
	// last good copy is used, and says it is out of date and why.
	now = now.Add(stepUpStatusFresh)
	status = http.StatusBadGateway
	if !l.due() || l.refresh(ctx) {
		t.Fatal("the daily refresh was not tried, or a failed one changed the copy")
	}
	now = now.Add(stepUpStatusRetry)
	answer, status = `not the list`, http.StatusOK
	if !l.due() || l.refresh(ctx) {
		t.Fatal("an answer that is not the list replaced the copy")
	}
	why, state, err := l.revoked([]string{"ab12"})
	if err != nil || why == "" || !state.Stale || !state.Fetched.Equal(fetched) || !strings.Contains(state.words(), "out of date: the answer is not the list") {
		t.Fatalf("%q %+v %v", why, state, err)
	}
	// A newer list replaces it: what it no longer names is no longer revoked.
	now = now.Add(stepUpStatusRetry)
	answer = `{"entries":{"99":{"status":"REVOKED"}}}`
	if !l.refresh(ctx) {
		t.Fatal("the newer list was not taken")
	}
	if why, state, _ := l.revoked([]string{"ab12"}); why != "" || state.Stale || state.Entries != 1 {
		t.Fatalf("%q %+v", why, state)
	}
	// A fetch that cannot even be made is a failed fetch.
	l.fetch = func(context.Context, string) ([]byte, error) { return nil, errors.New("no network") }
	now = now.Add(stepUpStatusFresh)
	if l.refresh(ctx) || !l.state().Have || l.state().Failed != "no network" {
		t.Fatalf("%+v", l.state())
	}
}

// A device's key is refused while the Mac has no copy of the list, with
// the reason on the pad, and taken when the list has arrived. Taken on an
// out-of-date copy, its warning says which copy.
func TestEnrolmentWaitsForTheRevocationListAndSaysWhenItIsOutOfDate(t *testing.T) {
	f := newStepUpFixture(t)
	f.book.policy.status = &stepUpStatusList{now: func() time.Time { return f.now }}
	pippa := newStepUpFinger(t)
	f.enrol("pippa", pippa)
	if v := f.book.view("pippa"); v.state != "waiting" || !strings.Contains(v.problem, "has not been able to fetch Google's list of revoked hardware keys") {
		t.Fatalf("with no list: %+v", v)
	}
	if reply := f.book.command(StepUpCommand{Op: "keys"}); !strings.Contains(reply.Revocation, "none (it has not been fetched yet)") {
		t.Fatalf("%q", reply.Revocation)
	}
	// The list arrives, three days old by the time the pad presents its key again.
	f.book.policy.status.have = true
	f.book.policy.status.copy = stepUpStatusCopy{Fetched: f.now.Add(-72 * time.Hour).UnixMilli(), Entries: map[string]stepUpStatusEntry{}}
	f.book.policy.status.failed = "no network"
	// With nobody who approves (the fold is not listed just now), it is
	// taken on its attestation alone: the case the warning is for.
	f.listed["fold"] = false
	f.enrol("pippa", pippa)
	f.listed["fold"] = true
	if v := f.book.view("pippa"); v.state != "enrolled" || v.problem != "" {
		t.Fatalf("with the list: %+v", v)
	}
	var said string
	for _, w := range f.warnings("enrolled") {
		if w.Device == "pippa" {
			said = w.words()
		}
	}
	if !strings.Contains(said, "could not be refreshed, so it was checked against the copy of "+f.now.Add(-72*time.Hour).Format("2 January 2006")) {
		t.Fatalf("the warning does not say the list was out of date: %q", said)
	}
	// The fold's, checked against a current copy, says nothing of it.
	if w := f.warnings("enrolled")[0]; w.Device != "fold" || strings.Contains(w.words(), "refreshed") {
		t.Fatalf("%q", w.words())
	}
	if reply := f.book.command(StepUpCommand{Op: "keys"}); !strings.Contains(reply.Revocation, "out of date: no network") {
		t.Fatalf("%q", reply.Revocation)
	}
}

// An enrolled key whose chain Google comes to revoke stops approving when
// the list that says so arrives: it is dropped, every pad is warned, and the
// same hardware's next key is refused with the reason.
func TestAnEnrolledKeyWhoseAttestationIsRevokedIsDropped(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	asked := f.ask(t, "repo=app;head=1")
	f.book.recheck()
	if len(f.book.heldKeys()) != 2 || len(f.warnings("revoked")) != 0 {
		t.Fatal("a key no list revokes was dropped")
	}
	// The batch certificate both chains hang from is revoked.
	f.book.policy.status.copy.Entries["2"] = stepUpStatusEntry{Status: "REVOKED", Reason: "KEY_COMPROMISE"}
	f.book.recheck()
	if keys := f.book.heldKeys(); len(keys) != 0 {
		t.Fatalf("still enrolled: %+v", keys)
	}
	got := f.warnings("revoked")
	if len(got) != 2 || !strings.Contains(got[0].words(), "no longer approves: Google has revoked the hardware key that vouches for it (key compromise)") ||
		!strings.Contains(got[0].prompt(), "was dropped as revoked") {
		t.Fatalf("%+v", got)
	}
	v := f.book.view("fold")
	if v.state != "waiting" || !strings.Contains(v.problem, "was dropped: Google has revoked") {
		t.Fatalf("%+v", v)
	}
	// Its signature approves nothing now, and its next key is refused the same way.
	if why := f.book.answer("fold", asked.ID, "approve", "", f.fold.sign(asked.Text)); why == "" || f.status(t, asked.ID) != "pending" {
		t.Fatalf("a dropped key approved (%q)", why)
	}
	again := newStepUpFinger(t)
	f.enrol("fold", again)
	if v := f.book.view("fold"); v.state != "waiting" || !strings.Contains(v.problem, "Google has revoked the hardware key") {
		t.Fatalf("%+v", v)
	}
	// It is kept: the next process finds no key either.
	f.open(t)
	if len(f.book.heldKeys()) != 0 || len(f.warnings("revoked")) != 2 {
		t.Fatal("the drop was not kept")
	}
}

// A try dated ahead of the clock (a clock with no monotonic reading, put
// back) is not a reason to wait out the retry gap: the list is due.
func TestAStatusTryDatedAheadOfTheClockIsDue(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	l := openStepUpStatusAt(filepath.Join(t.TempDir(), "status.json"), func() time.Time { return now })
	l.fetch = func(context.Context, string) ([]byte, error) { return nil, errors.New("down") }
	l.mu.Lock()
	l.tried = now.Add(time.Hour)
	l.mu.Unlock()
	if !l.due() {
		t.Fatal("a try dated ahead of the clock held the next one off")
	}
	l.mu.Lock()
	l.tried = now.Add(-time.Second)
	l.mu.Unlock()
	if l.due() {
		t.Fatal("a try a second ago was not waited out")
	}
}
