// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Revoked attestation certificates (docs/design/step-up.md, "Enrolment").
// Google publishes the hardware attestation certificates it no longer
// stands behind (leaked batch keys, mostly) as one JSON document, by serial
// number. A key whose chain holds one of them is not taken, and an enrolled
// key whose chain comes to hold one is dropped.
//
// The service keeps a copy in its private home and refreshes it daily. A
// refresh that fails leaves the last good copy in use, and everything that
// relies on it says how old it is. With no copy ever fetched, no key is
// taken on its attestation: an unchecked chain is refused, not accepted.

// stepUpStatusURL is Google's attestation status list.
const stepUpStatusURL = "https://android.googleapis.com/attestation/status"

const (
	// stepUpStatusFresh is how long a copy is used before another is
	// fetched, and stepUpStatusRetry how long after a failed fetch the next
	// is tried.
	stepUpStatusFresh = 24 * time.Hour
	stepUpStatusRetry = 15 * time.Minute
	// stepUpStatusBytes bounds the list (it was 186 KB in December 2026).
	stepUpStatusBytes = 16 << 20
	stepUpStatusWait  = 30 * time.Second
	// stepUpStatusKeptBytes bounds the kept copy when it is read back: the
	// most the fetch takes, and what the copy adds to it (its own date).
	stepUpStatusKeptBytes = stepUpStatusBytes + 4<<10
	// stepUpStatusSkew is how far ahead of this clock a copy's date may be
	// before it is not believed: a copy dated in the future (a clock that
	// was wrong when it was kept, or a file written by hand) would read as
	// fresh for as long as it takes the clock to catch up, and no fetch
	// would replace it.
	stepUpStatusSkew = 10 * time.Minute
	// stepUpStatusExpiry is how old a copy may be and still vouch for a new
	// key. An older one still drops a key it names, but a key is not newly
	// taken on a list nobody has been able to refresh for this long.
	stepUpStatusExpiry = 30 * 24 * time.Hour
)

// stepUpStatusEntry is what the list says of one certificate.
type stepUpStatusEntry struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// stepUpStatusCopy is the copy as the service keeps it: Google's entries,
// and when this service fetched them (Unix milliseconds).
type stepUpStatusCopy struct {
	Fetched int64                        `json:"fetched"`
	Entries map[string]stepUpStatusEntry `json:"entries"`
}

// stepUpStatusList is the copy in hand and how it is refreshed.
type stepUpStatusList struct {
	mu   sync.Mutex
	path string // "" keeps no copy on disk (tests)
	url  string
	// fetch gets the document; nil never fetches.
	fetch func(ctx context.Context, url string) ([]byte, error)
	now   func() time.Time
	// have says a copy was ever fetched; copy is it.
	have bool
	copy stepUpStatusCopy
	// tried is when a fetch was last attempted, and failed why the last one
	// failed ("" when it did not).
	tried  time.Time
	failed string
}

// stepUpStatusState is how the list stood when it was consulted.
type stepUpStatusState struct {
	// Have: there is a copy. Fetched: when it was fetched. Stale: it is
	// older than a day, because Failed (why the last refresh failed).
	Have    bool
	Fetched time.Time
	Stale   bool
	// Expired: the copy is older than stepUpStatusExpiry, so it does not
	// vouch for a key not yet taken.
	Expired bool
	Failed  string
	Entries int
}

// words is the state in a line, for the log and `jevons stepup keys`.
func (s stepUpStatusState) words() string {
	if !s.Have {
		why := "it has not been fetched yet"
		if s.Failed != "" {
			why = "the fetch failed: " + s.Failed
		}
		return "Google's list of revoked attestation certificates: none (" + why + "). No device's key is taken on its attestation until there is one."
	}
	said := fmt.Sprintf("Google's list of revoked attestation certificates: %d entries, fetched %s", s.Entries, s.Fetched.Format("2006-01-02 15:04"))
	if s.Expired {
		said += " (too old to take a new key on: " + s.Failed + "; it still drops a key it names, and new keys wait for a newer one)"
	} else if s.Stale {
		said += " (out of date: " + s.Failed + "; this copy is used until a newer one arrives)"
	}
	return said + "."
}

// stepUpStatusFetcher is how the service fetches the list. The tests set it
// to nil: no test asks Google for anything.
var stepUpStatusFetcher = stepUpFetchStatus

// stepUpFetchStatus is the fetch the service uses.
func stepUpFetchStatus(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, stepUpStatusWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	// The list is asked of the address above and nowhere it points.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, stepUpStatusBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > stepUpStatusBytes {
		return nil, errors.New("the list is too large")
	}
	return body, nil
}

// openStepUpStatus opens the list with the copy kept at path, if any. A
// copy that cannot be read is no copy.
func openStepUpStatus(path string) *stepUpStatusList {
	return openStepUpStatusAt(path, time.Now)
}

// openStepUpStatusAt is openStepUpStatus on the clock now (a test's).
func openStepUpStatusAt(path string, now func() time.Time) *stepUpStatusList {
	l := &stepUpStatusList{path: path, url: stepUpStatusURL, fetch: stepUpStatusFetcher, now: now}
	if path == "" {
		return l
	}
	var kept stepUpStatusCopy
	b, err := readPrivateFile(path, stepUpStatusKeptBytes)
	if err == nil && json.Unmarshal(b, &kept) != nil {
		err = errors.New("invalid Jevons file")
	}
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("step-up: the kept copy of Google's revocation list cannot be read (%v); it is fetched again", err)
		}
		return l
	}
	if kept.Entries != nil && kept.Fetched > 0 {
		if time.UnixMilli(kept.Fetched).After(l.now().Add(stepUpStatusSkew)) {
			// Not a copy: it would not be fetched again until its date came.
			log.Printf("step-up: the kept copy of Google's revocation list is dated %s, in the future; it is fetched again",
				time.UnixMilli(kept.Fetched).Format("2006-01-02 15:04"))
			return l
		}
		l.have, l.copy = true, kept
	}
	return l
}

// parseStepUpStatus reads Google's document: {"entries": {serial: {status,
// reason}}}. Anything else (an error page, a captive portal's answer) is
// not the list.
func parseStepUpStatus(body []byte) (map[string]stepUpStatusEntry, error) {
	var doc struct {
		Entries map[string]stepUpStatusEntry `json:"entries"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.Entries == nil {
		return nil, errors.New("the answer is not the list")
	}
	entries := make(map[string]stepUpStatusEntry, len(doc.Entries))
	for serial, e := range doc.Entries {
		// Google writes serials in lowercase; a key is compared as it is.
		entries[strings.ToLower(strings.TrimSpace(serial))] = e
	}
	return entries, nil
}

// state is how the list stands now.
func (l *stepUpStatusList) state() stepUpStatusState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stateLocked()
}

func (l *stepUpStatusList) stateLocked() stepUpStatusState {
	have := l.haveLocked()
	s := stepUpStatusState{Have: have, Failed: l.failed, Entries: len(l.copy.Entries)}
	if have {
		s.Fetched = time.UnixMilli(l.copy.Fetched)
		age := l.now().Sub(s.Fetched)
		s.Stale = age >= stepUpStatusFresh+stepUpStatusRetry
		s.Expired = age > stepUpStatusExpiry
		if s.Stale && s.Failed == "" {
			s.Failed = "it has not been fetched again yet"
		}
	}
	return s
}

// haveLocked says there is a copy that can be believed: one fetched, and
// not dated ahead of this clock. A copy that is dated ahead counts as no
// copy whenever it is looked at, not only when it is read from disk: the
// clock may have been put back since.
func (l *stepUpStatusList) haveLocked() bool {
	return l.have && !time.UnixMilli(l.copy.Fetched).After(l.now().Add(stepUpStatusSkew))
}

// due says a fetch should be tried now.
func (l *stepUpStatusList) due() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// A try dated ahead of the clock (a clock with no monotonic reading that
	// was stepped back) is no reason to wait: it fails closed, as due.
	if l.fetch == nil || (!l.tried.IsZero() && now.Sub(l.tried) >= 0 && now.Sub(l.tried) < stepUpStatusRetry) {
		return false
	}
	return !l.haveLocked() || now.Sub(time.UnixMilli(l.copy.Fetched)) >= stepUpStatusFresh
}

// refresh fetches the list and keeps it. It reports whether the copy in
// hand changed. A fetch that fails, or an answer that is not the list,
// leaves the last good copy as it was.
func (l *stepUpStatusList) refresh(ctx context.Context) bool {
	l.mu.Lock()
	fetch, url := l.fetch, l.url
	l.tried = l.now()
	l.mu.Unlock()
	if fetch == nil {
		return false
	}
	body, err := fetch(ctx, url)
	var entries map[string]stepUpStatusEntry
	if err == nil {
		entries, err = parseStepUpStatus(body)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		if l.failed != err.Error() {
			log.Printf("step-up: Google's revocation list could not be fetched: %v. %s", err, map[bool]string{
				true: "The last good copy stays in use.", false: "There is no copy yet, so no key is taken on its attestation."}[l.haveLocked()])
		}
		l.failed = err.Error()
		return false
	}
	fresh := stepUpStatusCopy{Fetched: l.now().UnixMilli(), Entries: entries}
	if l.path != "" {
		if err := save(l.path, fresh); err != nil {
			// In hand for this run all the same: it is the newest there is.
			log.Printf("step-up: Google's revocation list was fetched and could not be kept: %v", err)
		}
	}
	first := !l.haveLocked()
	l.have, l.copy, l.failed = true, fresh, ""
	if first {
		log.Printf("step-up: Google's revocation list fetched (%d entries)", len(entries))
	}
	return true
}

// watch keeps the copy fresh until ctx ends, and calls changed after each
// new copy.
func (l *stepUpStatusList) watch(ctx context.Context, changed func()) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if l.due() && l.refresh(ctx) && changed != nil {
			changed()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// stepUpSerials is how a certificate's serial number may be written in the
// list: lowercase hex with no leading zero, as Google documents it, and
// decimal, as some entries are. A serial is taken as revoked when either
// names an entry: where the two spellings could be confused, it is refused.
func stepUpSerials(c *x509.Certificate) []string {
	if c.SerialNumber == nil {
		return nil
	}
	return []string{c.SerialNumber.Text(16), c.SerialNumber.Text(10)}
}

// revoked says why a chain with these serials is not taken ("" when the
// list names none of them), and how the list stood. With no copy it is an
// error: the chain cannot be checked.
func (l *stepUpStatusList) revoked(serials []string) (string, stepUpStatusState, error) {
	if l == nil {
		return "", stepUpStatusState{}, errors.New("the Mac has no list of revoked hardware keys to check it against")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.stateLocked()
	if !state.Have {
		return "", state, errors.New("the Mac has not been able to fetch Google's list of revoked hardware keys yet, so it cannot check this one (it is tried again when the list arrives)")
	}
	for _, serial := range serials {
		if e, ok := l.copy.Entries[serial]; ok {
			status := strings.ToLower(e.Status)
			if status == "" {
				status = "listed"
			}
			why := "Google has " + status + " the hardware key that vouches for it"
			if e.Reason != "" {
				why += " (" + strings.ToLower(strings.ReplaceAll(e.Reason, "_", " ")) + ")"
			}
			return why, state, nil
		}
	}
	return "", state, nil
}
