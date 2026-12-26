// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// refTag is a pad message's own name on its machine line (messageRef).
var refTag = regexp.MustCompile(`( |\n)\[id [0-9a-f]{10}\]$`)

// stripRef is a pad message without its [id …], for tests of its other parts.
func stripRef(s string) string { return refTag.ReplaceAllString(s, "") }

func TestPadMessageCarriesItsRef(t *testing.T) {
	ref := messageRef("fold", "fold-g1-7")
	if len(ref) != 10 || ref != messageRef("fold", "fold-g1-7") || ref == messageRef("ipad", "fold-g1-7") {
		t.Fatalf("ref %q is not a stable short name", ref)
	}
	cases := []struct{ got, want string }{
		{padMessage(padMarker, "Fold", "gamea", "GameA", "More on it", ref), "📐 Fold › GameA: More on it\n[topic gamea] [id " + ref + "]"},
		{padMessage(padMarker, "Fold", "", "", "Hello", ref), "📐 Fold: Hello\n[id " + ref + "]"},
		{padMessage(padMarker, "Fold", "", "", "[id x]", ref), "📐 Fold: \\[id x]\n[id " + ref + "]"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestPadTopicReadsBackWhatTheAgentSaw(t *testing.T) {
	ref := messageRef("fold", "k")
	for _, c := range []struct {
		name, text, body, topic, card, ref string
		ok                                 bool
	}{
		{"card and ref", padMessage(padMarker, "Fold", "talkover", "Try talk-over", "Still GameA: more", ref), "Still GameA: more", "talkover", "Try talk-over", ref, true},
		{"card, colon in name", padMessage(padSpokenMarker, "Fold", "x", "Home: login", "a\nb", ""), "a\nb", "x", "Home: login", "", true},
		{"no card", padMessage(padMarker, "Fold", "", "", "hi", ref), "hi", "", "", ref, true},
		{"no card, before refs", padMessage(padMarker, "Fold", "", "", "hi", ""), "hi", "", "", "", true},
		{"words that look like a line", padMessage(padMarker, "Fold", "", "", "x\n[topic y]", ""), "x\n[topic y]", "", "", "", true},
		{"edit note", withMachineLine("📐✏️ Fold: «a» b", "message", "m1"), "b", "", "", "", false},
		{"not a pad message", "typed in T3", "typed in T3", "", "", "", false},
	} {
		topic, card, got, ok := padTopic(c.text, c.body)
		if topic != c.topic || card != c.card || got != c.ref || ok != c.ok {
			t.Errorf("%s: got (%q, %q, %q, %v), want (%q, %q, %q, %v)", c.name, topic, card, got, ok, c.topic, c.card, c.ref, c.ok)
		}
	}
}

func TestMessageTopicRowsFollowPageAndCorrections(t *testing.T) {
	chat, err := openLink(filepath.Join(t.TempDir(), "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()
	l := &session{chat: chat}
	type row struct {
		sent, sentName string
		agent          *string
		agentName      string
	}
	read := func() map[string]row {
		out := map[string]row{}
		for r := range chat.db.Rows("SELECT message_id, sent, sent_name, agent, agent_name FROM message_topic") {
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
			var agent *string
			if !r.IsNull(3) {
				s := r.Text(3)
				agent = &s
			}
			out[r.Text(0)] = row{r.Text(1), r.Text(2), agent, r.Text(4)}
		}
		return out
	}
	// The topic file before any page: no rows, not an empty table claimed.
	l.topicFixes = map[string]*string{"r2": ptr("gamea")}
	if err := l.writeMessageTopics(); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got) != 0 {
		t.Fatalf("rows before a page: %v", got)
	}
	l.topicNames = map[string]string{"gamea": "GameA", "talkover": "Try talk-over"}
	l.sentTopics = map[string]sentTopic{
		"m1": {Topic: "gamea", Name: "GameA", Ref: "r1"},
		"m2": {Topic: "talkover", Name: "Try talk-over", Ref: "r2"},
		"m3": {Topic: "", Ref: "r3"},
	}
	if err := l.writeMessageTopics(); err != nil {
		t.Fatal(err)
	}
	got := read()
	if len(got) != 3 || got["m1"].sent != "gamea" || got["m1"].agent != nil || got["m3"].sent != "" {
		t.Fatalf("rows: %v", got)
	}
	if a := got["m2"].agent; a == nil || *a != "gamea" || got["m2"].agentName != "GameA" || got["m2"].sent != "talkover" {
		t.Fatalf("m2's correction by ref: %+v", got["m2"])
	}
	// A correction to no topic, by T3 id; the ref's correction withdrawn.
	l.topicFixes = map[string]*string{"m3": nil, "m1": ptr("bad id")}
	if err := l.writeMessageTopics(); err != nil {
		t.Fatal(err)
	}
	got = read()
	if a := got["m3"].agent; a == nil || *a != "" {
		t.Fatalf("m3 corrected to no topic: %+v", got["m3"])
	}
	if got["m2"].agent != nil || got["m1"].agent != nil {
		t.Fatalf("withdrawn or invalid corrections stand: %+v %+v", got["m2"], got["m1"])
	}
	// A message off the page loses its row; a new run compares from the table.
	l.sentTopics = map[string]sentTopic{"m2": {Topic: "talkover", Name: "Try talk-over", Ref: "r2"}}
	l.wroteTopics = nil
	if err := l.writeMessageTopics(); err != nil {
		t.Fatal(err)
	}
	if got = read(); len(got) != 1 || got["m2"].sent != "talkover" {
		t.Fatalf("rows after the page moved on: %v", got)
	}
}

func ptr(s string) *string { return &s }

// The whole path on the service: a typed message about a card reaches T3
// with its ref, the service reads its topic back from T3's copy into the
// pad's chat replica, and the agent's correction in the topic file, by that
// ref, overrides it there.
func TestMessageTopicFromSendToCorrection(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	writeTopics(t, f.server, []record{
		{"id": "dimmer", "badge": "Mac dimmer", "title": "Dim the Mac screen", "state": "in_progress"},
		{"id": "lunch", "badge": "Lunch", "title": "Lunch out", "state": "in_progress"},
	})
	projectTopics(t, f.server)
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,about,about_name) VALUES('w1','scratch','Still about lunch',0,CAST(unixepoch('subsec')*1000 AS INTEGER),'dimmer','Mac dimmer')")
	a.sync("device", a.dev)
	var sent string
	for {
		if sent = <-f.messages; !strings.Contains(sent, "selected topic") {
			break
		}
	}
	m := refTag.FindStringSubmatch(sent)
	if m == nil {
		t.Fatalf("no ref on %q", sent)
	}
	ref := strings.TrimSuffix(strings.TrimPrefix(sent[strings.LastIndex(sent, "[id "):], "[id "), "]")
	wait := func(want string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for {
			a.sync("chat", a.chat)
			got := a.chat.scalar(t, "SELECT coalesce((SELECT sent || '|' || sent_name || '|' || coalesce(agent, '<null>') || '|' || agent_name FROM message_topic), '')")
			if got == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("message_topic is %q, want %q", got, want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait("dimmer|Mac dimmer|<null>|")
	if err := save(filepath.Join(f.server.registry.Root, "topics.json"), record{"topics": []record{
		{"id": "dimmer", "badge": "Mac dimmer", "title": "Dim the Mac screen", "state": "in_progress"},
		{"id": "lunch", "badge": "Lunch", "title": "Lunch out", "state": "in_progress"},
	}, "message_topics": record{ref: "lunch"}}); err != nil {
		t.Fatal(err)
	}
	projectTopics(t, f.server)
	wait("dimmer|Mac dimmer|lunch|Lunch")
}

// The owner, 2026-12-23, of the service's own voice warning: "the topic should
// have changed proactively because I selected it." A card a tool raised is a
// topic like any other: a message written about it carries its [topic <id>]
// line, message_topic records it, and the agent's correction may name it.
func TestMessageAboutANoticeIsAboutThatTopic(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	writeTopics(t, f.server, []record{{"id": "lunch", "badge": "Lunch", "title": "Lunch out", "state": "in_progress"}})
	const id = "notice:voice/runaway-audio"
	if err := f.server.changeNotice(NoticeChange{Op: "raise", Source: "voice", Key: "runaway-audio", Severity: "warning", Title: "Voice may be running away", Body: "Dictation streamed 10 min"}); err != nil {
		t.Fatal(err)
	}
	projectTopics(t, f.server)
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,about,about_name) VALUES('w1','scratch','Do I need to do anything?',0,CAST(unixepoch('subsec')*1000 AS INTEGER),'"+id+"','Voice may be running away')")
	a.sync("device", a.dev)
	var sent string
	for {
		if sent = <-f.messages; !strings.Contains(sent, "selected topic") {
			break
		}
	}
	if !strings.Contains(sent, "[topic "+id+"] [id ") {
		t.Fatalf("the agent was not told the topic: %q", sent)
	}
	ref := strings.TrimSuffix(strings.TrimPrefix(sent[strings.LastIndex(sent, "[id "):], "[id "), "]")
	wait := func(want string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for {
			a.sync("chat", a.chat)
			got := a.chat.scalar(t, "SELECT coalesce((SELECT sent || '|' || sent_name || '|' || coalesce(agent, '<null>') || '|' || agent_name FROM message_topic), '')")
			if got == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("message_topic is %q, want %q", got, want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(id + "|Voice may be running away|<null>|")
	// The agent moves it to the notice from another card, and names it.
	if err := save(filepath.Join(f.server.registry.Root, "topics.json"), record{"topics": []record{
		{"id": "lunch", "badge": "Lunch", "title": "Lunch out", "state": "in_progress"},
	}, "message_topics": record{ref: id}}); err != nil {
		t.Fatal(err)
	}
	projectTopics(t, f.server)
	wait(id + "|Voice may be running away|" + id + "|Voice may be running away")
}

// The owner, 2026-12-23: "typically if I'm switching topics, I'm going to
// start talking about that more." The agent's correction of the topic of the
// owner's newest message moves the open topic with it, as a change of topic
// only (how = "message", which pads take without opening its card), shared
// by every pad and not reported to the agent as a pick of the owner's. An
// older message's correction moves nothing, and nor does one over a choice
// the owner made after the message.
func TestCorrectionOfTheNewestMessageMovesTheOpenTopic(t *testing.T) {
	f := newFakeT3(t)
	f.server.topics.selectionPass = make(chan chan struct{})
	a, b := twoPads(t, f)
	cards := []record{
		{"id": "dimmer", "badge": "Mac dimmer", "title": "Dim the Mac screen", "state": "in_progress"},
		{"id": "lunch", "badge": "Lunch", "title": "Lunch out", "state": "in_progress"},
		{"id": "walk", "badge": "Walk", "title": "Walk", "state": "in_progress"},
	}
	writeFile := func(fixes record) {
		t.Helper()
		if err := save(filepath.Join(f.server.registry.Root, "topics.json"), record{"topics": cards, "message_topics": fixes}); err != nil {
			t.Fatal(err)
		}
		projectTopics(t, f.server)
	}
	writeFile(record{})
	selected := func(p topicPad) string {
		p.sync("chat", p.chat)
		return p.chat.scalar(t, "SELECT topic_id || '|' || how FROM topic_selected")
	}
	waitSelected := func(want string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for {
			projectTopics(t, f.server)
			if got := selected(a); got == want {
				if other := selected(b); other != want {
					t.Fatalf("the other pad has %q, want %q", other, want)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("selection is %q, want %q", selected(a), want)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// stamp is strictly after every message and pick already stored, so a
	// later choice cannot tie the message it follows on a fast clock.
	stamp := func() int64 {
		t.Helper()
		at := time.Now().UnixMilli()
		for _, q := range []string{
			"SELECT coalesce(max(written_at),0) FROM owner_message",
			"SELECT coalesce(max(at),0) FROM topic_pick",
		} {
			n, err := strconv.ParseInt(a.dev.scalar(t, q), 10, 64)
			if err == nil && n >= at {
				at = n + 1
			}
		}
		return at
	}
	// sendAbout is the owner's message about a card, and its ref.
	n := 0
	sendAbout := func(card, name string) string {
		t.Helper()
		n++
		a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,about,about_name) VALUES(?,'scratch',?,0,?,?,?)",
			"w"+strconv.Itoa(n), "Words "+strconv.Itoa(n), stamp(), card, name)
		a.sync("device", a.dev)
		for {
			sent := <-f.messages
			if strings.Contains(sent, "selected topic") {
				continue
			}
			if refTag.FindStringSubmatch(sent) == nil {
				t.Fatalf("no ref on %q", sent)
			}
			ref := strings.TrimSuffix(strings.TrimPrefix(sent[strings.LastIndex(sent, "[id "):], "[id "), "]")
			// The service has read the message back and noted it as the newest.
			deadline := time.Now().Add(patience)
			for {
				a.sync("chat", a.chat)
				f.server.topics.mu.Lock()
				followed := f.server.topics.state.Followed
				f.server.topics.mu.Unlock()
				if strings.HasSuffix(followed, "|") && followed != "|" && a.chat.scalar(t, "SELECT count(*) FROM message_topic") == strconv.Itoa(n) {
					return ref
				}
				if time.Now().After(deadline) {
					t.Fatalf("followed %q after message %d", followed, n)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	choose := func(id string) {
		t.Helper()
		a.dev.write(t, "INSERT OR REPLACE INTO topic_pick VALUES(1,?,?,'tap')", id, stamp())
		a.sync("device", a.dev)
	}
	noPickNote := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		defer cancel()
		done := make(chan struct{})
		select {
		case f.server.topics.selectionPass <- done:
		case <-ctx.Done():
			t.Fatal("the selection watcher did not take the request")
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("the selection watcher did not finish its pass")
		}
		select {
		case sent := <-f.messages:
			t.Fatalf("the agent was told of a pick: %q", sent)
		default:
		}
	}

	choose("dimmer")
	waitSelected("dimmer|tap")
	<-f.messages // its pick note, which the agent was owed: the owner chose it
	first := sendAbout("dimmer", "Mac dimmer")

	// The agent says the newest message was about lunch: the open topic follows.
	writeFile(record{first: "lunch"})
	waitSelected("lunch|message")
	noPickNote()

	// The owner chooses another later: that stands, whatever the agent says again.
	choose("dimmer")
	waitSelected("dimmer|tap")
	<-f.messages
	writeFile(record{first: "lunch"})
	if got := selected(a); got != "dimmer|tap" {
		t.Fatalf("a correction already followed moved it again: %q", got)
	}

	// A correction of an older message moves nothing.
	second := sendAbout("dimmer", "Mac dimmer")
	writeFile(record{first: "walk"})
	if got := selected(a); got != "dimmer|tap" {
		t.Fatalf("an older message's correction moved it: %q", got)
	}

	// The owner chose after the newest message: their choice wins.
	choose("lunch")
	waitSelected("lunch|tap")
	<-f.messages
	writeFile(record{first: "walk", second: "walk"})
	if got := selected(a); got != "lunch|tap" {
		t.Fatalf("a correction moved the topic over a later choice of the owner's: %q", got)
	}
	noPickNote()
}
