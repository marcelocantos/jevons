// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"
)

// Open on Mac for a web address (docs/design/open-on-mac.md, "A web
// address"): the owner holds a link on a pad and chooses Open on Mac, and the
// Mac's default browser opens it. The pad writes browse_request (the
// address is the pad's, unlike a terminal block's words, so everything about
// it is checked here); the service answers each once in browse_open, before
// and after it acts. It shares Open on Mac's allowed devices, ledger,
// freshness window and book, so a request is single-use by its id even
// across a restart. Nothing but the host name is ever logged.

const (
	// A second tap sooner than browseGap after the last, or more than
	// browseBurst pages in terminalWindow, is refused: a stolen pad token
	// must not be able to fill the Mac's screen.
	browseGap   = time.Second
	browseBurst = 10
	// browsePerSync is the most new requests one sync of a pad's facts looks
	// at.
	browsePerSync = 20
	// browseTimeout bounds the Mac's opening of the page.
	browseTimeout = 20 * time.Second
)

// browseProblem is why raw is not a web address the Mac may open, in words
// that repeat none of it, or "". http and https only, with a host and no
// credentials.
func browseProblem(raw string) (host, problem string) {
	return addressProblem(raw, "only http and https addresses open", "http", "https")
}

// takeBrowseRequests answers the pad's requests that have no answer yet, each
// once. The caller holds l.mu.
func (l *session) takeBrowseRequests(now time.Time) error {
	if l.chat == nil || !l.hasTable(l.chat, "browse_open") || !l.hasDeviceColumns("browse_request", "pk", "id", "url", "at") {
		return nil
	}
	book := l.terminalBook()
	device := l.deviceID()
	answered := map[string]bool{}
	for r := range l.chat.db.Rows("SELECT request FROM browse_open") {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = true
	}
	type request struct {
		id, url string
		at      int64
	}
	var asked []request
	present := map[string]bool{}
	for r := range l.device.db.Rows("SELECT id, url, at FROM browse_request ORDER BY pk DESC") {
		if err := r.Err(); err != nil {
			return err
		}
		q := request{id: r.Text(0), url: r.Text(1), at: r.Int64(2)}
		present[q.id] = true
		asked = append(asked, q)
	}
	for id := range answered {
		if !present[id] {
			if err := l.chat.db.Exec("DELETE FROM browse_open WHERE request = ?", id); err != nil {
				return err
			}
		}
	}
	if err := l.resumeBrowse(book, now); err != nil {
		return err
	}
	answer := func(id, state, problem string) error {
		return l.chat.db.Exec(`INSERT INTO browse_open (request, state, problem, at) VALUES (?, ?, ?, ?)
 ON CONFLICT(request) DO UPDATE SET state = excluded.state, problem = excluded.problem, at = excluded.at`, id, state, problem, now.UnixMilli())
	}
	looked := 0
	for _, q := range asked {
		if answered[q.id] {
			continue
		}
		if looked++; looked > browsePerSync {
			log.Printf("browse: device %s: more than %d new requests at once; the rest wait", device, browsePerSync)
			break
		}
		host, problem := "", ""
		key := device + "\x00" + q.id
		switch {
		case book == nil:
			problem = "Open on Mac is off for this device."
		case q.id == "" || len(q.id) > 128:
			problem = "The request was not understood."
		case now.Sub(time.UnixMilli(q.at)) > terminalFresh:
			problem = "That tap is too old to act on now. Tap again."
		case time.UnixMilli(q.at).Sub(now) > terminalAhead:
			problem = "That tap is dated ahead of the Mac's clock. Check the device's time and tap again."
		default:
			// Entered in the ledger before anything else is decided, so a
			// refused request is never taken up again.
			if fresh, err := book.seen(device, "browse:"+q.id, now, time.UnixMilli(q.at)); err != nil {
				log.Printf("browse: device %s: the ledger: %v", device, err)
				problem = "Open on Mac can't keep its record of taps, so it is off until that is fixed."
			} else if !fresh {
				problem = "That tap was already handled."
			} else if time.UnixMilli(q.at).Sub(now) > terminalFresh {
				problem = "That tap is dated ahead of the Mac's clock. Check the device's time and tap again."
			} else if host, problem = browseProblem(q.url); problem != "" {
				problem = "Not opened: " + problem + "."
			} else {
				problem = book.reserveBrowse(key, now)
			}
		}
		if problem != "" {
			log.Printf("browse: device %s request %q: refused: %s", device, terminalLogName(q.id), problem)
			if err := answer(q.id, "refused", problem); err != nil {
				return err
			}
			continue
		}
		// The answer is the service's before the Mac acts: a restart now
		// leaves it opening, which the next process refuses.
		if err := answer(q.id, "opening", ""); err != nil {
			book.releaseBrowse(key)
			return err
		}
		log.Printf("browse: device %s request %q: opening a page on %s", device, terminalLogName(q.id), terminalLogName(host))
		if !book.life.start(func(life context.Context) { book.finishBrowse(life, device, q.id, key, q.url) }) {
			book.releaseBrowse(key)
		}
	}
	return l.writeBrowseAnswers(book)
}

// resumeBrowse refuses what a process that has since stopped left "opening":
// never tried again. The caller holds l.mu.
func (l *session) resumeBrowse(book *terminalBook, now time.Time) error {
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "browse_open") {
		return nil
	}
	device := l.deviceID()
	var opening []string
	for r := range l.chat.db.Rows("SELECT request FROM browse_open WHERE state = 'opening'") {
		if err := r.Err(); err != nil {
			return err
		}
		opening = append(opening, r.Text(0))
	}
	for _, id := range opening {
		book.mu.Lock()
		busy := book.browsing[device+"\x00"+id] || book.browsed[device][id].State != ""
		book.mu.Unlock()
		if busy {
			continue
		}
		if err := l.chat.db.Exec(`UPDATE browse_open SET state = 'refused', problem = ?, at = ? WHERE request = ? AND state = 'opening'`,
			"Jevons restarted before the Mac answered. Look on the Mac before trying again.", now.UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

// reserveBrowse counts a page about to open against the rate and marks the
// request as being opened, or says why it may not.
func (b *terminalBook) reserveBrowse(key string, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.browseTimes = slices.DeleteFunc(b.browseTimes, func(t time.Time) bool { return now.Sub(t) >= terminalWindow })
	if n := len(b.browseTimes); n > 0 && now.Sub(b.browseTimes[n-1]) < browseGap {
		return "Another page opened a moment ago. Wait a second and try again."
	}
	if len(b.browseTimes) >= browseBurst {
		return "Many pages opened in the last few minutes. Wait a little and try again."
	}
	b.browseTimes = append(b.browseTimes, now)
	b.browsing[key] = true
	return ""
}

func (b *terminalBook) releaseBrowse(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.browsing, key)
}

// finishBrowse is the Mac's part of one request, on the book's own goroutine.
// url has passed browseProblem.
func (b *terminalBook) finishBrowse(life context.Context, device, id, key, url string) {
	o := terminalOutcome{State: "opened"}
	ctx, cancel := context.WithTimeout(life, browseTimeout)
	defer cancel()
	if b.browse == nil {
		o = terminalOutcome{State: "refused", Problem: "This Mac can't open pages."}
	} else if err := b.browse(ctx, url); err != nil {
		// The error can carry the address: neither the pad nor the log gets it.
		log.Printf("browse: device %s request %q: the Mac could not open it", device, terminalLogName(id))
		o = terminalOutcome{State: "refused", Problem: "The Mac couldn't open that page."}
	}
	o.At = time.Now().UnixMilli()
	b.mu.Lock()
	delete(b.browsing, key)
	if b.browsed[device] == nil {
		b.browsed[device] = map[string]terminalOutcome{}
	}
	b.browsed[device][id] = o
	wake := b.wake
	b.mu.Unlock()
	if wake != nil && life.Err() == nil {
		wake(device)
	}
}

// writeBrowseAnswers writes the Mac's answers waiting for this device into
// its chat database. The caller holds l.mu.
func (l *session) writeBrowseAnswers(book *terminalBook) error {
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "browse_open") {
		return nil
	}
	device := l.deviceID()
	book.mu.Lock()
	waiting := book.browsed[device]
	delete(book.browsed, device)
	book.mu.Unlock()
	for id, o := range waiting {
		if err := l.chat.db.Exec(`UPDATE browse_open SET state = ?, problem = ?, at = ? WHERE request = ? AND state = 'opening'`,
			o.State, strings.TrimSpace(o.Problem), o.At, id); err != nil {
			book.mu.Lock()
			if book.browsed[device] == nil {
				book.browsed[device] = map[string]terminalOutcome{}
			}
			book.browsed[device][id] = o
			book.mu.Unlock()
			return err
		}
	}
	return nil
}
