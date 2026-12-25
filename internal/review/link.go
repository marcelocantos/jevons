// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/spyderauth"
)

// AppSession is one live app-channel session of the game.
type AppSession struct {
	ID string
	// Device is the device as spyder's listener names it (its id).
	Device string
	// DialIn says the app connected to spyder on its own, as a build the
	// reviewer opened by hand does. Spyder mutes such an app at the first
	// call it carries to it, taking the caller for a lab run.
	DialIn bool
}

// AppState is the game's `review` state slice (ge src/review.cpp).
type AppState struct {
	Boot        string `json:"boot"`
	Run         int64  `json:"run"`
	Active      bool   `json:"active"`
	Seq         uint64 `json:"seq"`
	Speech      string `json:"speech"`
	SpeechError string `json:"speech_error"`
	VolumeZero  bool   `json:"volume_zero"`
	Caption     bool   `json:"caption"`
	Pill        string `json:"pill"`
	TapCount    uint64 `json:"tap_count"`
	Taps        []struct {
		N      uint64 `json:"n"`
		Button string `json:"button"`
		Seq    uint64 `json:"seq"`
	} `json:"taps"`
}

// Link is the conductor's way to the game: spyder's app channel.
type Link interface {
	// Sessions lists the live sessions of the app.
	Sessions(ctx context.Context, app string) ([]AppSession, error)
	// DeviceNames returns every name spyder has for a device id, lower
	// case: its id, name, alias and model.
	DeviceNames(ctx context.Context, id string) []string
	// State reads the `review` slice.
	State(ctx context.Context, session string) (AppState, error)
	// Call invokes review_state or review_step; both answer with the slice.
	Call(ctx context.Context, session, method string, params map[string]any) (AppState, error)
	// Ready reports whether a call to an app would be let through, without
	// an app to call.
	Ready(ctx context.Context) error
}

// How long spyder's device list is trusted, and how soon after one ask it
// may be asked again. A device spyder had not listed yet is looked up again
// at the shorter interval, not left until the list expires: the phone that
// was plugged in a moment ago must be found within seconds. Spyder's own
// list expires in 1.5 s, so asking more often than namesRetry gains nothing.
const (
	namesTTL   = 30 * time.Second
	namesRetry = 2 * time.Second
)

// SpyderLink reaches the game through the spyder daemon's HTTP tool
// surface (app_channel_list, app_call), on this Mac only.
type SpyderLink struct {
	origin string
	client *http.Client
	now    func() time.Time // the clock (a test sets it)
	// credential proves to spyder that this is the Mac's owner: it carries
	// a call to an app for nobody else. It goes with that call alone.
	credential func() (string, error)
	mu         sync.Mutex // guards the fields below: sessions are attended in parallel
	names      map[string][]string
	namesT     time.Time
	// namesTry is when the devices were last asked for, successfully or not:
	// a spyder that is not answering is not asked on every poll.
	namesTry time.Time
	// asking is set while one caller is asking spyder for its devices; the
	// others use what is known and are not held up behind the slow call.
	asking bool
}

// NewSpyderLink returns a link to the spyder daemon at origin (empty: the
// standard one). The origin must be loopback: what goes over it steers an
// app on the owner's device.
func NewSpyderLink(origin string) (*SpyderLink, error) {
	if origin == "" {
		origin = "http://127.0.0.1:3030"
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return nil, errors.New("review: spyder must be an http origin")
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("review: spyder must be on this Mac (loopback)")
	}
	return &SpyderLink{origin: strings.TrimRight(origin, "/"), now: time.Now, credential: spyderauth.Credential,
		// The credential goes to spyder and nowhere spyder points.
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// untrustedLabel opens spyder's warning item (its internal/mcp,
// frameUntrustedAppOutput; spyder's TestDialInSessionAddressedAndFramed
// pins the words).
const untrustedLabel = "[untrusted app output from dial-in peer "

// tool calls one spyder tool and returns the text of its answer.
func (l *SpyderLink) tool(ctx context.Context, name string, args map[string]any, wait time.Duration) (string, error) {
	body, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.origin+"/api/v1/"+name, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	// Spyder's other verbs used here (devices, app_channel_list, app_state)
	// are open: they are not sent what they do not ask for.
	if name == "app_call" {
		cred, err := l.credential()
		if err != nil {
			return "", fmt.Errorf("spyder %s: %w", name, err)
		}
		req.Header.Set(spyderauth.Header, cred)
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("spyder is not answering: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("spyder %s: %d %s", name, resp.StatusCode, quoted(strings.TrimSpace(string(raw))))
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("spyder %s: %w", name, err)
	}
	text := ""
	for i, c := range out.Content {
		if c.Type != "text" {
			continue
		}
		// Before the words of an app that dialled in, spyder puts an item
		// of its own that warns an agent to treat them as data. Nothing
		// here is taken as an instruction: the answer is the next item.
		if i == 0 && len(out.Content) > 1 && strings.HasPrefix(c.Text, untrustedLabel) {
			continue
		}
		text = c.Text
		break
	}
	if out.IsError {
		return "", fmt.Errorf("spyder %s: %s", name, quoted(text)) // the app may have chosen it
	}
	return text, nil
}

// maxShown bounds how much of an app's own words one line carries.
const maxShown = 300

// quoted is text an app had a hand in, as a log or status line carries it:
// quoted, so it cannot pass for a line of the conductor's or drive the
// terminal, and short.
func quoted(s string) string {
	if len(s) <= maxShown {
		return strconv.Quote(s)
	}
	cut := maxShown
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%q (cut, %d bytes in all)", s[:cut], len(s))
}

func (l *SpyderLink) Sessions(ctx context.Context, app string) ([]AppSession, error) {
	text, err := l.tool(ctx, "app_channel_list", map[string]any{}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var list struct {
		Listeners []struct {
			DeviceID string `json:"device_id"`
			BundleID string `json:"bundle_id"`
			Sessions []struct {
				SessionID string `json:"session_id"`
				Transport string `json:"transport"`
			} `json:"sessions"`
		} `json:"listeners"`
	}
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		return nil, fmt.Errorf("spyder app_channel_list: %w", err)
	}
	var out []AppSession
	for _, ln := range list.Listeners {
		// A development build installed beside the store app carries the
		// app's id with ".dev" after it (ge's iOS dev identity).
		if ln.BundleID != app && ln.BundleID != app+".dev" {
			continue
		}
		for _, s := range ln.Sessions {
			out = append(out, AppSession{ID: s.SessionID, Device: ln.DeviceID, DialIn: s.Transport == "dial-in"})
		}
	}
	return out, nil
}

// DeviceNames answers from the device list spyder gave, which is kept for
// namesTTL. An id the list does not hold is not an answer to keep: it is
// looked up again, at most once every namesRetry, so a device that appears
// after the list was read is found as soon as spyder lists it. A list that
// cannot be read leaves the one already held.
func (l *SpyderLink) DeviceNames(ctx context.Context, id string) []string {
	key := strings.ToLower(id)
	l.mu.Lock()
	now := l.now()
	expired := l.names == nil || now.Sub(l.namesT) > namesTTL
	_, known := l.names[key]
	if (expired || !known) && !l.asking && now.Sub(l.namesTry) >= namesRetry {
		l.namesTry = now
		l.asking = true
		l.mu.Unlock()
		devs, ok := l.askDevices(ctx)
		l.mu.Lock()
		l.asking = false
		if ok {
			l.names = devs
			l.namesT = l.now()
		}
	}
	names := l.names[key]
	l.mu.Unlock()
	if names != nil {
		return names
	}
	return lower(id)
}

// askDevices reads spyder's device list, keyed by every name a device has.
func (l *SpyderLink) askDevices(ctx context.Context) (map[string][]string, bool) {
	text, err := l.tool(ctx, "devices", map[string]any{}, 15*time.Second)
	if err != nil {
		return nil, false
	}
	var devs []struct {
		UUID  string `json:"uuid"`
		Name  string `json:"name"`
		Alias string `json:"alias"`
		Model string `json:"model"`
	}
	if json.Unmarshal([]byte(text), &devs) != nil {
		return nil, false
	}
	names := map[string][]string{}
	for _, d := range devs {
		for _, k := range []string{d.UUID, d.Name, d.Alias} {
			if k != "" {
				names[strings.ToLower(k)] = lower(d.UUID, d.Name, d.Alias, d.Model)
			}
		}
	}
	return names, true
}

func lower(in ...string) []string {
	var out []string
	for _, s := range in {
		if s != "" {
			out = append(out, strings.ToLower(s))
		}
	}
	return out
}

func (l *SpyderLink) State(ctx context.Context, session string) (AppState, error) {
	// A bounded read: an app in the background answers nothing until it
	// comes back, and the conductor must notice that it went quiet.
	text, err := l.tool(ctx, "app_state", map[string]any{"session_id": session, "slice": "review"}, 2*time.Second)
	if err != nil {
		return AppState{}, err
	}
	var st AppState
	if err := json.Unmarshal([]byte(text), &st); err != nil {
		return AppState{}, fmt.Errorf("the app's review slice: %s", quoted(err.Error()))
	}
	if st.Boot == "" {
		return AppState{}, errors.New("the app has no review slice (it needs a ge with review mode)")
	}
	return st, nil
}

// Ready makes the call that shows the pill, to a session that cannot be. The
// answer that there is no such session comes only after spyder has let the
// caller through.
func (l *SpyderLink) Ready(ctx context.Context) error {
	_, err := l.Call(ctx, "review-self-check", "review_state", map[string]any{"run": 0})
	if err == nil {
		return errors.New("spyder answered for an app that is not there")
	}
	if strings.Contains(err.Error(), "no such session") {
		return nil
	}
	return err
}

func (l *SpyderLink) Call(ctx context.Context, session, method string, params map[string]any) (AppState, error) {
	text, err := l.tool(ctx, "app_call", map[string]any{"session_id": session, "method": method, "params": params, "timeout_ms": 4000}, 6*time.Second)
	if err != nil {
		return AppState{}, err
	}
	var out struct {
		Result AppState `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return AppState{}, fmt.Errorf("the app's answer to %s: %s", method, quoted(err.Error()))
	}
	return out.Result, nil
}
