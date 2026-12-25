// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// An agent opens a web page on the pad the owner is using (the owner,
// 2026-12-24, from the Fold: "Can Jevons open web links, not just show me a
// link that I click?"). The request is a fact, not a message: a row in the
// target pad's chat database (open_request), keyed by its own id. The pad
// acts on a requested row before its deadline, claims it in its own
// database (open_outcome) before it touches the host, and writes how it
// ended there. The service copies that outcome onto the row, so the row says
// how the request stands to everyone, and nothing waits for an ack.
// docs/design/open-links.md.

// openWindow is how long a pad has to take a request. A pad that reconnects
// later finds the row past its deadline and leaves it alone.
const openWindow = 2 * time.Minute

// openAskWindow is how long an agent's ask waits on its card for the owner's
// tap. Nothing opens without it, so it may wait longer than a request that
// opens by itself.
const openAskWindow = 10 * time.Minute

// openKept is how long a finished request stays in the chat database.
const openKept = 24 * time.Hour

// maxOpenURL bounds an address, the way a browser's own limits do.
const maxOpenURL = 2048

// Request states. A pad opens a requested one by itself. An asked one it
// shows on a card, with its address whole, and opens on the owner's tap; a
// pad from before asked leaves it alone, and it lapses.
const (
	openRequested = "requested"
	openAsked     = "asked"
	// openShow is a place in the app to show, or a switch to throw, with no
	// tap (padshow.go): url is "jevons:" and the address, not a web page.
	openShow = "show"
	openOpened    = "opened"
	openRefused   = "refused"
	openLapsed    = "lapsed"
)

// OpenCommand is one call to the running service. Op is "open" (URL, and
// Device if the agent knows which pad), for a page the owner asked for;
// "ask", the same for one an agent wants opened, which the owner's tap opens
// or nothing does; "show", for a place in the app (URL is its address,
// padshow.go); or "status" (ID).
type OpenCommand struct {
	Op, URL, Device, ID string
}

// OpenStatus says how a request stands. It names the host, never the address
// (an address can carry more than the owner should see in a log or a
// transcript).
type OpenStatus struct {
	ID        string `json:"request_id"`
	Device    string `json:"device_id"`
	Name      string `json:"device,omitempty"`
	Host      string `json:"host"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Requested int64  `json:"requested_at"`
	Deadline  int64  `json:"deadline"`
}

// Done is whether the request has ended, however it did.
func (r OpenStatus) Done() bool {
	return r.State != openRequested && r.State != openAsked && r.State != openShow
}

// ControlOpen sends one command to the running service and returns its answer.
func ControlOpen(root string, cmd OpenCommand) (OpenStatus, error) {
	var result OpenStatus
	var reply json.RawMessage
	if err := localRequest(root, struct{ Open OpenCommand }{cmd}, &reply); err != nil {
		return result, err
	}
	var problem string
	if json.Unmarshal(reply, &problem) == nil {
		return result, errors.New(problem)
	}
	err := json.Unmarshal(reply, &result)
	return result, err
}

// openURLProblem is why raw is not an address a pad may be asked to open, in
// words that never repeat any of it (an address can carry a secret), or "".
// Only https, with a host, and no credentials in it.
func openURLProblem(raw string) (host, problem string) {
	return addressProblem(raw, "only https addresses open", "https")
}

// addressProblem is the one check of a web address before anything opens it:
// one of schemes, with "//" and a host, no credentials, and nothing that
// reads differently from how it looks (spaces, controls, invisible format
// characters, backslashes that a browser would take for slashes). A host or
// port a browser would not load is refused too: /usr/bin/open exits 0 for one
// and Chrome shows a blank tab, which would then be reported as opened.
func addressProblem(raw, wrongScheme string, schemes ...string) (host, problem string) {
	if raw == "" {
		return "", "give the address to open"
	}
	if len(raw) > maxOpenURL {
		return "", "the address is too long"
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", "the address has a space or a control character in it"
		}
		if unicode.Is(unicode.Cf, r) {
			return "", "the address contains an invisible character"
		}
		if r == '\\' {
			return "", "the address has a backslash in it"
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "the address does not parse"
	}
	if !slices.ContainsFunc(schemes, func(s string) bool { return strings.EqualFold(u.Scheme, s) }) ||
		!strings.HasPrefix(strings.ToLower(raw), strings.ToLower(u.Scheme)+"://") {
		return "", wrongScheme
	}
	if u.User != nil {
		return "", "the address carries a user name or password; never put credentials in an address"
	}
	host = strings.ToLower(u.Hostname())
	if host == "" {
		return "", "the address has no host"
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", "the port is not between 1 and 65535"
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		if a, err := netip.ParseAddr(host); err != nil || !a.Is6() || a.Zone() != "" {
			return "", "the host is not a valid IPv6 address"
		}
		return host, ""
	}
	return host, hostNameProblem(host)
}

// hostNameProblem is why a browser would not load this name (lower case, not
// bracketed), or "". Letters of any script are a name's (macOS writes them as
// punycode), with their combining marks.
func hostNameProblem(host string) string {
	word := false
	for _, r := range host {
		switch {
		case unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r):
			return "the address contains an invisible character"
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word = true
		case unicode.IsMark(r) || r == '.' || r == '-':
		default:
			return "the host has a character no web address uses"
		}
	}
	if !word {
		return "the host has no letters or digits"
	}
	// A name ending in a number is read as an IPv4 address.
	name := strings.TrimSuffix(host, ".")
	last := name[strings.LastIndexByte(name, '.')+1:]
	digits, hex := strings.CutPrefix(last, "0x")
	among := "0123456789"
	if hex {
		among = "0123456789abcdef"
	}
	if last != "" && strings.Trim(digits, among) == "" {
		if a, err := netip.ParseAddr(name); err != nil || !a.Is4() {
			return "the host is a number that is not an IP address"
		}
	}
	return ""
}

// openAskProblem is why an address cannot be put on a card for the owner to
// judge, or "". What they read must be what opens, so it is plain characters
// that show: no letter of another script that passes for one of these, and
// nothing invisible. An international name is written in its xn-- form.
func openAskProblem(raw string) string {
	for i := 0; i < len(raw); i++ {
		if raw[i] <= ' ' || raw[i] > '~' {
			return "the address has a character the owner could misread on the card: write it percent-encoded, and an international host name in its xn-- form"
		}
	}
	return ""
}

// A paired device the owner can be reached on, most recently used first.
type openCandidate struct {
	dev  Device
	used time.Time
}

// usedAt is when the owner last used the device: now, if the pad says it is
// in the foreground and has been in touch lately (a pad killed in the front
// would otherwise say so forever), else when it last came to the front or
// left it or last showed the owner a message. A device that has said nothing
// of either falls back to its last authenticated request.
func (s *Server) usedAt(id string, seen Seen, now time.Time) time.Time {
	used := seen.Used
	if seen.At.After(used) {
		used = seen.At
	}
	if seen.Front && s.inTouch(id, now) {
		return now
	}
	if used.IsZero() {
		return seen.Synced
	}
	return used
}

// openInTouch is how recently a pad must have exchanged facts to be believed
// when it says it is in front.
const openInTouch = 5 * time.Minute

func (s *Server) inTouch(id string, now time.Time) bool {
	l := s.sessionOf(id)
	if l == nil || !l.lockOpen(&l.mu) {
		return false
	}
	defer l.mu.Unlock()
	last := l.lastChat
	if l.lastDevice.After(last) {
		last = l.lastDevice
	}
	return now.Sub(last) < openInTouch
}

// openDevice names the pad to open on: the one asked for (by id, name or
// node), or else the chat-enabled pad the owner used most recently.
func (s *Server) openDevice(want string, now time.Time) (Device, error) {
	all, err := s.registry.Devices()
	if err != nil {
		return Device{}, err
	}
	var chat []Device
	for _, d := range all {
		if d.Chat {
			chat = append(chat, d)
		}
	}
	if len(chat) == 0 {
		return Device{}, errors.New("no pad is paired with chat enabled")
	}
	if want != "" {
		// An id is exact and wins over a name that happens to spell it.
		for _, d := range chat {
			if d.ID == want {
				return d, nil
			}
		}
		for _, d := range chat {
			if strings.EqualFold(d.Name, want) || (d.Node != "" && d.Node == want) {
				return d, nil
			}
		}
		return Device{}, fmt.Errorf("no chat pad is paired as %q (jevons pad list)", want)
	}
	ids := make([]string, len(chat))
	for i, d := range chat {
		ids[i] = d.ID
	}
	seen := Received(s.registry.Root, ids)
	best := openCandidate{dev: chat[0], used: s.usedAt(chat[0].ID, seen[chat[0].ID], now)}
	for _, d := range chat[1:] {
		if at := s.usedAt(d.ID, seen[d.ID], now); at.After(best.used) || (at.Equal(best.used) && d.ID < best.dev.ID) {
			best = openCandidate{dev: d, used: at}
		}
	}
	return best.dev, nil
}

func (s *Server) controlOpen(c OpenCommand, now time.Time) (OpenStatus, error) {
	var result OpenStatus
	switch c.Op {
	case "open", "ask":
		_, problem := openURLProblem(c.URL)
		if problem == "" && c.Op == "ask" {
			problem = openAskProblem(c.URL)
		}
		if problem != "" {
			return result, errors.New(problem)
		}
	case "show":
		address, problem := padAddress(c.URL)
		if problem != "" {
			return result, errors.New(problem)
		}
		c.URL = padAddressScheme + address
	case "status":
		if c.ID == "" {
			return result, errors.New("give the request id")
		}
	default:
		return result, errors.New("unknown open operation")
	}
	var dev Device
	state := openRequested
	if c.Op == "ask" {
		state = openAsked
	} else if c.Op == "show" {
		state = openShow
	}
	if c.Op != "status" {
		var err error
		if dev, err = s.openDevice(c.Device, now); err != nil {
			return result, err
		}
	} else {
		// A status names a request, not a pad: find the pad that holds it.
		all, err := s.registry.Devices()
		if err != nil {
			return result, err
		}
		for _, d := range all {
			if !d.Chat {
				continue
			}
			found := false
			err := s.padMaster(d.ID, func(l *session) error {
				r, ok, err := l.openRequestByID(c.ID)
				if err != nil || !ok {
					return err
				}
				found = true
				if r, err = l.reconcileOpen(r, now); err != nil {
					return err
				}
				result = r
				result.Name = d.Name
				return nil
			})
			if err != nil {
				return result, err
			}
			if found {
				return result, nil
			}
		}
		return result, fmt.Errorf("no open request %s", c.ID)
	}
	err := s.padMaster(dev.ID, func(l *session) error {
		r, err := l.newOpen(dev, c.URL, state, now)
		result = r
		return err
	})
	return result, err
}

// newOpen writes a request into this pad's chat database. What an earlier
// request came to is settled first: only one of each kind (state: requested
// or asked) is outstanding on a pad at a time, so a second cannot open a page
// the owner is still looking at the first of, and a card an agent put up does
// not hold up a page the owner asked for. The caller holds the session's lock.
func (l *session) newOpen(dev Device, address, state string, now time.Time) (OpenStatus, error) {
	open, err := l.pendingOpen(state, now)
	if err != nil {
		return OpenStatus{}, err
	}
	if state == openShow {
		return l.newShow(dev, address, open, now)
	}
	if open.ID != "" && state == openAsked {
		return OpenStatus{}, fmt.Errorf("another link already waits for the owner's tap on %s, until %s; ask again when it has ended", dev.Name, time.UnixMilli(open.Deadline).Format("15:04:05"))
	}
	if open.ID != "" {
		return OpenStatus{}, fmt.Errorf("an open is already waiting on %s (jevons open status %s)", dev.Name, open.ID)
	}
	host, problem := openURLProblem(address)
	if problem != "" {
		return OpenStatus{}, errors.New(problem)
	}
	window := openWindow
	if state == openAsked {
		window = openAskWindow
	}
	r := OpenStatus{
		ID: rand.Text(), Device: dev.ID, Name: dev.Name, Host: host, State: state,
		Requested: now.UnixMilli(), Deadline: now.Add(window).UnixMilli(),
	}
	if err := l.chat.db.Exec(`INSERT INTO open_request
		(request_id, device_id, url, host, requested_at, deadline, state)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Device, address, r.Host, r.Requested, r.Deadline, r.State); err != nil {
		return OpenStatus{}, err
	}
	if err := l.chat.db.Exec("DELETE FROM open_request WHERE requested_at < ?", now.Add(-openKept).UnixMilli()); err != nil {
		return OpenStatus{}, err
	}
	return r, nil
}

// A request, as the chat database holds it. The address stays in the row.
func (l *session) openRequests(where string, args ...any) ([]OpenStatus, error) {
	var out []OpenStatus
	for row := range l.chat.db.Rows(`SELECT request_id, device_id, host, requested_at, deadline, state, reason
		FROM open_request `+where, args...) {
		if err := row.Err(); err != nil {
			return nil, err
		}
		out = append(out, OpenStatus{
			ID: row.Text(0), Device: row.Text(1), Host: row.Text(2), Requested: row.Int64(3),
			Deadline: row.Int64(4), State: row.Text(5), Reason: row.Text(6),
		})
	}
	return out, nil
}

func (l *session) openRequestByID(id string) (OpenStatus, bool, error) {
	rows, err := l.openRequests("WHERE request_id = ?", id)
	if err != nil || len(rows) == 0 {
		return OpenStatus{}, false, err
	}
	return rows[0], true, nil
}

// pendingOpen is the request on this pad that is still waiting in state, if any,
// after settling every request that has an outcome or has run out of time.
func (l *session) pendingOpen(state string, now time.Time) (OpenStatus, error) {
	if err := l.settleOpens(now); err != nil {
		return OpenStatus{}, err
	}
	rows, err := l.openRequests("WHERE state = ? ORDER BY pk DESC LIMIT 1", state)
	if err != nil || len(rows) == 0 {
		return OpenStatus{}, err
	}
	return rows[0], nil
}

// settleOpens brings every recent request up to date with the pad's own
// facts and the clock. The caller holds the session's lock.
func (l *session) settleOpens(now time.Time) error {
	if l.chat == nil {
		return nil
	}
	recent := now.Add(-time.Hour).UnixMilli()
	rows, err := l.openRequests("WHERE state IN (?, ?, ?, ?) AND requested_at > ?", openRequested, openAsked, openShow, openLapsed, recent)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := l.reconcileOpen(r, now); err != nil {
			return err
		}
	}
	return nil
}

// reconcileOpen is the one rule that turns the pad's facts and the clock
// into a request's state. An outcome the pad wrote (open_outcome) decides
// the request, even one that arrives after it lapsed (a slow sync); a
// request nothing has decided by its deadline lapsed.
func (l *session) reconcileOpen(r OpenStatus, now time.Time) (OpenStatus, error) {
	if r.State == openOpened || r.State == openRefused {
		return r, nil
	}
	before := r
	if l.device != nil && l.hasDeviceColumns("open_outcome", "request_id", "outcome", "reason") {
		for row := range l.device.db.Rows("SELECT outcome, reason FROM open_outcome WHERE request_id = ?", r.ID) {
			if err := row.Err(); err != nil {
				return r, err
			}
			switch row.Text(0) {
			case openOpened:
				// A place shown may come with a word of how (a topic that
				// is put away opens its list): kept as the note.
				note := ""
				if r.State == openShow {
					note = openReasonOf(row.Text(1))
				}
				r.State, r.Reason = openOpened, note
			case openRefused:
				r.State, r.Reason = openRefused, openReasonOf(row.Text(1))
			}
		}
	}
	if (r.State == openRequested || r.State == openShow) && now.UnixMilli() >= r.Deadline {
		r.State, r.Reason = openLapsed, openLapsedReason()
	}
	if r.State == openAsked && now.UnixMilli() >= r.Deadline {
		r.State, r.Reason = openLapsed, "The owner did not tap the card in ten minutes. Nothing opened."
	}
	if r != before {
		if err := l.chat.db.Exec("UPDATE open_request SET state = ?, reason = ? WHERE request_id = ?", r.State, r.Reason, r.ID); err != nil {
			return r, err
		}
	}
	return r, nil
}

// openReasonOf keeps what a pad says it refused for to a line of words: the
// pad is a device, and what it says is ephemeral and untrusted.
func openReasonOf(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, reason)
	if len(reason) > 200 {
		reason = reason[:200]
	}
	return strings.TrimSpace(reason)
}

func openLapsedReason() string {
	return "No pad took the request in two minutes. Open Jevons on the pad and ask again."
}

// observeUse keeps when the owner last used this pad: the pad's own
// device_view row says whether it is in the foreground and when that last
// changed (topics.luau, observe_view). It is read to choose the pad an
// open goes to. The caller holds the session's lock.
func (l *session) observeUse() error {
	if l.user == nil || !l.hasDeviceColumns("device_view", "pk", "updated_at", "foreground") {
		return nil
	}
	p := l.user
	for r := range l.device.db.Rows("SELECT updated_at, foreground FROM device_view WHERE pk=1") {
		if err := r.Err(); err != nil {
			return err
		}
		used, front := time.UnixMilli(r.Int64(0)), r.Int64(1) == 1
		// A clock far ahead of the service's would win every choice of pad.
		if used.After(time.Now().Add(5 * time.Minute)) {
			return nil
		}
		if p.state.Used.Equal(used) && p.state.Front == front {
			return nil
		}
		prevUsed, prevFront := p.state.Used, p.state.Front
		p.state.Used, p.state.Front = used, front
		if err := p.persist(); err != nil {
			p.state.Used, p.state.Front = prevUsed, prevFront
			return err
		}
	}
	return nil
}
