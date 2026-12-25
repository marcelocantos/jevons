// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const browseRequestDDL = `CREATE TABLE browse_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  url TEXT NOT NULL,
  at INTEGER NOT NULL,
  seen INTEGER NOT NULL DEFAULT 0
);`

// browsePad is a pad with the Mac's opener replaced by a record of what it
// was asked to open: nothing is ever really opened.
func browsePad(t *testing.T, allowed []string, fail error) (*terminalPad, *[]string) {
	t.Helper()
	pad, s := terminalFixture(t, nil, allowed, "pad-1", nil)
	pad.l.device.write(t, browseRequestDDL)
	var asked []string
	s.terminal.browse = func(_ context.Context, url string) error {
		pad.mu.Lock()
		defer pad.mu.Unlock()
		asked = append(asked, url)
		return fail
	}
	return pad, &asked
}

func (p *terminalPad) browse(t *testing.T, id, url string, at, now time.Time) {
	t.Helper()
	p.l.device.write(t, "INSERT OR IGNORE INTO browse_request (id, url, at) VALUES (?, ?, ?)", id, url, at.UnixMilli())
	p.l.mu.Lock()
	err := p.l.takeBrowseRequests(now)
	p.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func (p *terminalPad) browsed(t *testing.T, id string) string {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		p.l.mu.Lock()
		var got string
		for r := range p.l.chat.db.Rows("SELECT state || ':' || problem FROM browse_open WHERE request = ?", id) {
			got = r.Text(0)
		}
		p.l.mu.Unlock()
		if (got != "" && !strings.HasPrefix(got, "opening")) || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *terminalPad) asks(asked *[]string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(*asked)
}

// Each web address a pad chooses is handed to the Mac whole, as one value,
// and answered; nothing else ever is.
func TestOpenOnMacOpensOnlyWebAddresses(t *testing.T) {
	pad, asked := browsePad(t, []string{"pad-1"}, nil)
	now := time.Now()
	good := []string{"https://example.com/a?q=1&b=%20#f", "http://localhost:8080/x", "HTTPS://Example.COM/y",
		"https://[::1]:65535/", "http://127.0.0.1:1/", "https://bücher.example/a", "https://हिन्दी.भारत/", "https://xn--bcher-kva.example./"}
	for i, url := range good {
		id := "g" + strconv.Itoa(i)
		at := now.Add(time.Duration(i) * 2 * browseGap)
		pad.browse(t, id, url, at, at)
		if got := pad.browsed(t, id); got != "opened:" {
			t.Fatalf("%s: %q", url, got)
		}
	}
	if got := pad.asks(asked); !slices.Equal(got, good) {
		t.Fatalf("opened %q", got)
	}
	bad := []string{
		"file:///etc/passwd", "javascript:alert(1)", "intent://x#Intent;end", "vscode://file/x", "mailto:a@b.com",
		"ftp://example.com/", "https://user:pw@example.com/", "https://user@example.com/", "http:example.com",
		"https:///nohost", "-a Calculator", "example.com", "https://exa mple.com/", "https://example.com/\nrm",
		"https://example.com\\@evil.com/", "https://exam\u202eple.com/",
		"https://a<b.com/", "https://a>b.com/", "https://a\"b.com/", "https://a_b.com/", "https://exa%2Cmple.com/",
		"https://example.com:65536/", "https://example.com:0/", "https://[zz]/", "https://[fe80::1%25en0]/",
		"https://999999999999/", "https://1.2.3.4.5/", "https://a\ufe0f.com/", "https://" + strings.Repeat("a", maxOpenURL), "",
	}
	for i, url := range bad {
		id := "b" + strconv.Itoa(i)
		at := now.Add(time.Duration(10+i) * 2 * browseGap)
		pad.browse(t, id, url, at, at)
		if got := pad.browsed(t, id); !strings.HasPrefix(got, "refused:Not opened:") {
			t.Errorf("%q: %q", url, got)
		}
	}
	if got := pad.asks(asked); !slices.Equal(got, good) {
		t.Fatalf("a refused address reached the Mac: %q", got[len(good):])
	}
}

func TestOpenOnMacRefusesWithAReason(t *testing.T) {
	const url = "https://example.com/secret-token"
	now := time.Now()
	t.Run("device not allowed", func(t *testing.T) {
		pad, asked := browsePad(t, []string{"other"}, nil)
		pad.browse(t, "r1", url, now, now)
		if got := pad.browsed(t, "r1"); got != "refused:Open on Mac is off for this device." || len(pad.asks(asked)) != 0 {
			t.Fatal(got)
		}
	})
	t.Run("a tap is used once, and an old one not at all", func(t *testing.T) {
		pad, asked := browsePad(t, []string{"pad-1"}, nil)
		pad.browse(t, "r1", url, now, now)
		pad.browsed(t, "r1")
		// The answer row lost and the request brought back by a sync.
		pad.l.chat.write(t, "DELETE FROM browse_open")
		pad.browse(t, "r1", url, now, now.Add(2*browseGap))
		if got := pad.browsed(t, "r1"); got != "refused:That tap was already handled." {
			t.Fatal(got)
		}
		pad.browse(t, "old", url, now.Add(-2*terminalFresh), now)
		if got := pad.browsed(t, "old"); !strings.HasPrefix(got, "refused:That tap is too old") {
			t.Fatal(got)
		}
		if n := len(pad.asks(asked)); n != 1 {
			t.Fatalf("opened %d times", n)
		}
	})
	t.Run("the Mac fails", func(t *testing.T) {
		pad, _ := browsePad(t, []string{"pad-1"}, errors.New("open "+url+": no"))
		pad.browse(t, "r1", url, now, now)
		if got := pad.browsed(t, "r1"); got != "refused:The Mac couldn't open that page." {
			t.Fatal(got)
		}
	})
	t.Run("a flood", func(t *testing.T) {
		pad, asked := browsePad(t, []string{"pad-1"}, nil)
		for i := range browseBurst + 1 {
			id := "f" + strconv.Itoa(i)
			at := now.Add(time.Duration(i) * 2 * browseGap)
			pad.browse(t, id, url, at, at)
			pad.browsed(t, id)
		}
		if n := len(pad.asks(asked)); n != browseBurst {
			t.Fatalf("opened %d", n)
		}
		at := now.Add(time.Duration(browseBurst+1) * 2 * browseGap)
		pad.browse(t, "again", url, at, at)
		if got := pad.browsed(t, "again"); !strings.HasPrefix(got, "refused:Many pages") {
			t.Fatal(got)
		}
	})
	t.Run("interrupted by a restart", func(t *testing.T) {
		pad, asked := browsePad(t, []string{"pad-1"}, nil)
		pad.l.chat.write(t, "INSERT INTO browse_open (request, state, problem, at) VALUES ('r1', 'opening', '', 1)")
		pad.browse(t, "r1", url, now, now)
		if got := pad.browsed(t, "r1"); !strings.HasPrefix(got, "refused:Jevons restarted") || len(pad.asks(asked)) != 0 {
			t.Fatal(got)
		}
	})
}

// What an agent or a topic may open on a pad goes through the same check.
func TestSharedAddressCheckStillTakesRealLinks(t *testing.T) {
	for _, url := range []string{"https://github.com/a/b?c=d#e", "https://demo.example.com/", "https://mac.example.ts.net:18750/x/", "https://[2001:db8::1]/", "https://10.0.0.1:8443/", "https://en.wikipedia.org/wiki/Foo_(bar)"} {
		if _, problem := openURLProblem(url); problem != "" {
			t.Errorf("%s: %s", url, problem)
		}
	}
	if _, problem := browseProblem("https://exam\u200bple.com/"); problem != "the address contains an invisible character" {
		t.Errorf("zero width: %q", problem)
	}
}

// Every pad is told whether it may open on the Mac.
func TestAPadIsToldWhetherItMayOpenOnTheMac(t *testing.T) {
	for _, c := range []struct{ allowed, want string }{{"pad-1", "1"}, {"other", "0"}} {
		pad, _ := browsePad(t, []string{c.allowed}, nil)
		pad.l.mu.Lock()
		err := pad.l.writeOpenOnMac()
		pad.l.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if got := pad.l.chat.scalar(t, "SELECT allowed FROM open_on_mac WHERE pk = 1"); got != c.want {
			t.Errorf("%s: %q", c.allowed, got)
		}
	}
}

// A book made for a test or the lab has no opener until one is given to it,
// so no path to it can open anything real.
func TestABookOpensNoPageUntilGivenAnOpener(t *testing.T) {
	b := newTerminalBook(nil)
	defer b.stop()
	if b.browse != nil {
		t.Fatal("a new book can open pages")
	}
}
