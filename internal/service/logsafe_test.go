// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What the owner wrote, and what opens something, as hostile values. None
// may reach the service log by any path that carries a pad's line or a
// topic's link (logsafe.go).
const (
	hostileWords    = "Tell Dana the surgery moved to Tuesday"
	hostileSecret   = "p4ssw0rd-9f3k"
	hostileFtp      = "ftp://alice:" + hostileSecret + "@files.example/private"
	hostileNoScheme = "alice:" + hostileSecret + "@files.example"
)

func mustNotAppear(t *testing.T, log string, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(log, v) {
			t.Errorf("the service log carries %q:\n%s", v, log)
		}
	}
}

// A topic whose link is refused is logged by why, never by the link: the
// refused URL can hold credentials, and the label is the clerk's words for the
// owner. This is the real path: the topics file, the feed's poll, the log.
func TestRefusedTopicLinksReachTheLogWithoutTheLink(t *testing.T) {
	f := newFakeT3(t)
	writeTopics(t, f.server, []record{{
		"id": "walk", "title": "Sunday walk", "state": "result_ready",
		"links": []any{
			record{"label": hostileWords, "url": hostileFtp},
			record{"label": hostileWords, "url": hostileNoScheme},
			record{"label": hostileWords, "url": "https://ok.example/?token=" + hostileSecret + " with a space"},
			record{"label": hostileWords, "url": "https://"},
			record{"label": hostileWords, "url": 7},
			record{"label": hostileWords, "url": "https://good.example/read"},
		},
	}})
	if err := f.server.topics.poll(); err != nil {
		t.Fatal(err)
	}
	got := f.logged.String()
	if n := strings.Count(got, "topics: problem: walk: links["); n != 5 {
		t.Fatalf("want a line for each of the five refused links, got %d:\n%s", n, got)
	}
	mustNotAppear(t, got, hostileSecret, "alice", "files.example", "ftp://", "token=", hostileWords)
	for _, want := range []string{"links[0] is not an http(s) url (its scheme is not http or https)", "links[2] is not an http(s) url (it has a space in it)", "links[3] is not an http(s) url (it has no host)", "links[4] is not an http(s) url (none given)"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log does not say %q:\n%s", want, got)
		}
	}
	// Cleared, too, goes through the same words.
	writeTopics(t, f.server, []record{{"id": "walk", "state": "in_progress"}})
	f.server.topics.mu.Lock()
	f.server.topics.file = nil
	f.server.topics.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	if err := f.server.topics.poll(); err != nil {
		t.Fatal(err)
	}
	got = f.logged.String()
	if !strings.Contains(got, "topics: cleared after") {
		t.Fatalf("the problems were not cleared:\n%s", got)
	}
	mustNotAppear(t, got, hostileSecret, "alice", "files.example", hostileWords)
}

// The same words come from the clerk's own check and the old log path.
func TestRefusedLinkProblemsNameNoLinkWhoeverAsks(t *testing.T) {
	topic := record{"id": "walk", "links": []any{record{"label": hostileWords, "url": hostileFtp}, record{"label": "x", "url": hostileNoScheme}}}
	text := strings.Join(prepareTopicLinks(topic), "\n")
	mustNotAppear(t, text, hostileSecret, "alice", "files.example", hostileWords)
	if !strings.Contains(text, "walk: links[0] is not an http(s) url (") {
		t.Fatal(text)
	}
	// A problem that did come with a link in it is cleaned where it is logged.
	var p problemLog
	p.begin()
	p.seen("walk: " + hostileFtp + " and " + hostileNoScheme)
	f := newFakeT3(t)
	p.settle(time.Now())
	mustNotAppear(t, f.logged.String(), hostileSecret, "alice", "files.example")
	if !strings.Contains(f.logged.String(), "topics: problem:") {
		t.Fatalf("nothing was logged:\n%s", f.logged.String())
	}
}

// Every line a pad writes under client.* or topics.* reaches the Mac. A pad
// module that puts a link in its summary, or the owner's text under a key
// the log does not know, is held back at the relay.
func TestThePadsLinesReachTheLogWithoutWhatItMustNotCarry(t *testing.T) {
	f := newFakeT3(t)
	dev := clientLink(t, deviceDDL, true)
	now := time.Now().UnixMilli()
	// The pad writes its detail in the order it likes; the relay keeps it.
	row := func(at int64, kind, summary, detail string) {
		t.Helper()
		text, err := json.Marshal(summary)
		if err != nil {
			t.Fatal(err)
		}
		dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", at, `{"kind":"`+kind+`","source":"pad","summary":`+string(text)+`,"detail":`+detail+`}`)
	}
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	row(now, "topics.option_duplicate", "an answer repeats an earlier label and is not shown", `{"label":`+quoted(hostileWords)+`,"index":2}`)
	row(now+1, "client.paired", "pad paired", `{"device":"dev-1","name":`+quoted(hostileWords)+`}`)
	row(now+2, "topics.replica_row", "a row failed near "+hostileFtp, `{"text":`+quoted(hostileWords)+`,"reason":`+quoted("see "+hostileNoScheme)+`}`)
	row(now+3, "client.apk", "Android update: x", `{"words":[`+quoted(hostileWords)+`,4],"nested":{"status":`+quoted(hostileWords)+`},"heard":`+quoted(hostileWords)+`}`)
	row(now+4, "client.error", "could not reach "+hostileFtp, `{}`)
	row(now+5, "topics.answer_unsaved", "the daemon did not keep the answer to walk", `{"topic":"walk","status":502}`)
	f.c.sync("device", dev)
	got := f.logged.String()
	mustNotAppear(t, got, hostileWords, hostileSecret, "alice", "files.example", "ftp://")
	for _, want := range []string{
		`an answer repeats an earlier label and is not shown {"label":"(withheld)","index":2}`,
		`pad paired {"device":"dev-1","name":"(withheld)"}`,
		`{"text":"(withheld)","reason":"see (link)"}`,
		`{"words":["(withheld)",4],"nested":"(withheld)","heard":"(withheld)"}`,
		`reports at pad`,
		`the daemon did not keep the answer to walk {"topic":"walk","status":502}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the log does not carry %q:\n%s", want, got)
		}
	}
}

// What the relay lets through keeps the shape the pad gave it.
func TestPadSafeDetailKeepsNumbersIdsAndOrder(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{"published":150,"installed_at":210,"running":42}`, `{"published":150,"installed_at":210,"running":42}`},
		{`{"stopped":false,"after":null,"ms":12.5}`, `{"stopped":false,"after":null,"ms":12.5}`},
		{`{"installed":["en-AU","en-US"],"pending":[]}`, `{"installed":["en-AU","en-US"],"pending":[]}`},
		{`{"why":"a < b & c"}`, `{"why":"a < b & c"}`},
		{`{}`, ``}, {`null`, ``}, {`[]`, ``}, {`"text"`, ``}, {``, ``},
		{`{"label":"x"`, `{"label":"(withheld)"}`},
	} {
		if got := padSafeDetail(json.RawMessage(c.in)); got != c.want {
			t.Errorf("detail %s: got %s, want %s", c.in, got, c.want)
		}
	}
	long := `{"why":"` + strings.Repeat("w", 500) + `"}`
	if got := padSafeDetail(json.RawMessage(long)); len(got) > maxDetailString+40 {
		t.Errorf("a long detail string was not cut: %d bytes", len(got))
	}
}

// The pad's modules write a line to the log only through host.event (or the
// trace/log helpers that call it), and the Mac's log carries what they say. A
// call that joins the owner's text into a summary, or names it in a detail,
// is the class this file exists to stop: it is read here, in the module
// source, so a new site fails before it ships. A line may say ids, counts and
// states. (The relay's own check, above, is for what a module did anyway.)
func TestPadModulesNeverLogOwnerTextOrNames(t *testing.T) {
	owned := regexp.MustCompile(`\.\.\s*(tostring\()?[\w.\[\]]*\b(label|text|title|words|heard|name|url|body|ask|detail)\b|\b(label|text|title|words|heard|name|url|body)\s*=\s*[^#=\s]`) // a count (#words) is fine
	files, err := filepath.Glob("../padmod/bundle/*.luau")
	if err != nil || len(files) == 0 {
		t.Fatalf("no pad modules found: %v", err)
	}
	seen := 0
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range strings.Split(string(source), "\n") {
			at := strings.Index(line, "host.event(")
			if at < 0 {
				continue
			}
			seen++
			if call := line[at:]; owned.MatchString(call) {
				t.Errorf("%s:%d logs text the owner may have written or named: %s", file, n+1, strings.TrimSpace(line))
			}
		}
	}
	if seen < 20 {
		t.Fatalf("read only %d host.event calls: the pattern no longer finds the modules' log calls", seen)
	}
}
