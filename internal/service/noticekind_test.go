// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kindWorld is a pad on the service's feed that raises, looks and dismisses
// as the owner does: through the same rows, tokens and projection.
type kindWorld struct {
	*testing.T
	w  *secretWorld
	at int64
}

func newKindWorld(t *testing.T) *kindWorld {
	w := newSecretWorld(t, nil)
	w.server.topics.path = filepath.Join(t.TempDir(), "topic-state.json")
	return &kindWorld{t, w, time.Now().UnixMilli()}
}

func (k *kindWorld) put(id string, items map[string]contextTopic) {
	k.Helper()
	if err := k.w.server.topics.replaceContext(id, false, items); err != nil {
		k.Fatal(err)
	}
}

func (k *kindWorld) raise(n NoticeChange) string {
	k.Helper()
	id := "notice:tool/k"
	n.Op, n.Source, n.Key = "raise", "tool", "k"
	if n.Severity == "" {
		n.Severity = "warning"
	}
	if err := n.fromProducer(); err != nil {
		k.Fatal(err)
	}
	k.put(id, map[string]contextTopic{id: toolTopic(n, time.Now().UnixMilli())})
	return id
}

func (k *kindWorld) shown(id string) bool {
	k.Helper()
	k.w.l.mu.Lock()
	defer k.w.l.mu.Unlock()
	if err := k.w.l.projectTopics(); err != nil {
		k.Fatal(err)
	}
	return k.w.l.chat.scalar(k.T, "SELECT count(*) FROM topic WHERE id = '"+id+"'") == "1"
}

func (k *kindWorld) wish(id, choice string) {
	k.Helper()
	if !k.shown(id) {
		k.Fatalf("%s is not there to put away", id)
	}
	k.at++
	k.w.l.mu.Lock()
	defer k.w.l.mu.Unlock()
	if err := k.w.l.snoozeTopic(id, choice, k.at, k.w.l.known[id]); err != nil {
		k.Fatal(err)
	}
}

func (k *kindWorld) want(id string, up bool, why string) {
	k.Helper()
	if k.shown(id) != up {
		k.Errorf("%s: shown is %v, want %v", why, !up, up)
	}
}

// A dismissed state is back when it changes or comes back, however the tool
// says so, and stays away while it is the same.
func TestADismissedStateComesBackWhenItChanges(t *testing.T) {
	half := NoticeChange{Title: "Disk", Kind: "state", Revision: "50%", Body: "a"}
	for name, c := range map[string]struct {
		first, then NoticeChange
		back        bool
	}{
		"another revision":     {half, NoticeChange{Title: "Disk", Kind: "state", Revision: "80%"}, true},
		"the same, new words":  {half, NoticeChange{Title: "Disk filling", Kind: "state", Revision: "50%", Body: "b"}, false},
		"worse":                {NoticeChange{Title: "Disk", Severity: "info"}, NoticeChange{Title: "Disk", Severity: "warning"}, true},
		"better":               {NoticeChange{Title: "Disk"}, NoticeChange{Title: "Disk", Severity: "info"}, false},
		"undeclared, 80 to 95": {NoticeChange{Title: "Disk 80% full"}, NoticeChange{Title: "Disk 95% full"}, true},
		"undeclared, new body": {NoticeChange{Title: "Disk", Body: "a"}, NoticeChange{Title: "Disk", Body: "b"}, false},
		"now an event":         {half, NoticeChange{Title: "Disk", Kind: "event", Revision: "50%"}, true},
		"other commands":       {half, NoticeChange{Title: "Disk", Kind: "state", Revision: "50%", Run: []string{"echo x"}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKindWorld(t)
			id := k.raise(c.first)
			k.wish(id, "dismiss")
			k.raise(c.first)
			k.want(id, false, "the same raised again")
			k.raise(c.then)
			k.want(id, c.back, "changed")
			if c.back {
				k.wish(id, "dismiss")
				k.raise(c.then)
				k.want(id, false, "dismissed again")
			}
			k.put(id, nil)
			k.raise(c.first)
			k.want(id, true, "a state that ended and came back")
		})
	}
}

// A dismissed event is gone for good: cleared and raised again, after a
// restart, and with another event under its key in between. Another shows.
func TestADismissedEventStaysGone(t *testing.T) {
	k := newKindWorld(t)
	one := NoticeChange{Title: "Build 1 done", Kind: "event", Revision: "1"}
	two := NoticeChange{Title: "Build 2 done", Kind: "event", Revision: "2"}
	id := k.raise(one)
	k.wish(id, "dismiss")
	worded := one
	worded.Title, worded.Severity = "Build 1 is done", "critical"
	k.raise(worded)
	k.want(id, false, "the same event in other words")
	k.put(id, nil)
	k.raise(one)
	k.want(id, false, "cleared and raised again")
	k.raise(two)
	k.want(id, true, "another event")
	k.raise(one)
	k.want(id, false, "the first again")
	k.raise(two)
	k.want(id, true, "the second, never dismissed")

	var saved topicState
	if err := readPrivate(k.w.server.topics.path, &saved); err != nil {
		t.Fatal(err)
	}
	k.w.server.topics.mu.Lock()
	k.w.server.topics.state = saved
	k.w.server.topics.mu.Unlock()
	k.raise(one)
	k.want(id, false, "the first after a restart")

	// Without a revision nothing says it is the same event once it was
	// cleared, so it shows rather than being hidden for good.
	plain := NoticeChange{Title: "Backup done", Kind: "event"}
	k.raise(plain)
	k.wish(id, "dismiss")
	k.raise(plain)
	k.want(id, false, "an unnamed event raised again")
	k.put(id, nil)
	k.raise(plain)
	k.want(id, true, "an unnamed event after a clear")
}

// A dismissal made of what the pad showed does not hide what the service has
// since been told.
func TestALateDismissalHidesNoNewerState(t *testing.T) {
	k := newKindWorld(t)
	id := k.raise(NoticeChange{Title: "Disk", Revision: "50%"})
	k.shown(id)
	k.w.l.mu.Lock()
	seen := k.w.l.known[id]
	k.w.l.mu.Unlock()
	k.raise(NoticeChange{Title: "Disk", Revision: "80%"})
	k.w.l.mu.Lock()
	err := k.w.l.snoozeTopic(id, "dismiss", k.at+1, seen)
	k.w.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	k.want(id, true, "80%, after a dismissal of 50%")
}

// A snooze by time ends by itself, so a changed state does not wake it.
func TestASnoozeOutlastsAChangedState(t *testing.T) {
	k := newKindWorld(t)
	id := k.raise(NoticeChange{Title: "Disk", Severity: "info", Revision: "50%"})
	k.wish(id, "4h")
	asleep := func() bool {
		k.shown(id)
		return k.w.l.chat.scalar(t, "SELECT snoozed_until > 0 FROM topic WHERE id = '"+id+"'") == "1"
	}
	k.raise(NoticeChange{Title: "Disk", Severity: "warning", Revision: "80%"})
	if !asleep() {
		t.Error("a changed state ended the owner's snooze")
	}
	k.w.server.topics.mu.Lock()
	err := k.w.server.topics.expire()
	k.w.server.topics.mu.Unlock()
	if err != nil || !asleep() {
		t.Errorf("the snooze did not last: %v", err)
	}
	k.raise(NoticeChange{Title: "Disk", Severity: "critical", Revision: "80%"})
	if asleep() {
		t.Error("an escalation to critical did not wake it")
	}
}

// A dismissal made before notices had kinds holds: the first raise after the
// update is the same card, not a changed one.
func TestADismissalFromBeforeKindsHolds(t *testing.T) {
	k := newKindWorld(t)
	id := k.raise(NoticeChange{Title: "Disk"})
	k.wish(id, "dismiss")
	f := k.w.server.topics
	// The feed's maps are read without its lock, so they are replaced and
	// never written in place.
	fromBefore := func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		kept := cloneContext(f.state.Context)
		c := kept[id]
		c.Kind, c.Revision = "", ""
		kept[id] = c
		f.state.Context = kept
	}
	fromBefore()
	k.raise(NoticeChange{Title: "Disk", Kind: "state", Revision: "50%"})
	k.want(id, false, "dismissed before the update")
	k.raise(NoticeChange{Title: "Disk", Kind: "state", Revision: "80%"})
	k.want(id, true, "changed since")
	k.wish(id, "dismiss")
	fromBefore()
	k.raise(NoticeChange{Title: "Another disk", Kind: "state", Revision: "50%"})
	k.want(id, true, "a card from before the update, now about something else")
}

// The service's own scales: a rise shows again, a fall does not.
func TestTheServicesOwnLevels(t *testing.T) {
	now := time.Now()
	car := func(pct int) contextTopic {
		return toolTopic(lowChargeNotice("c/low", "Rosie", pct, now), now.UnixMilli())
	}
	budget := func(level int) contextTopic {
		u := &usage{Month: "2026-12"}
		rows := []budgetRow{{Key: sonioxBudget.key, Name: "Soniox", Does: "dictation", Month: "2026-12", limitExact: 10, crossed: level}}
		return budgetNotices(u, rows, nil, now)["notice:voice/"+sonioxBudget.key+"-budget"]
	}
	signals := func(n int) contextTopic { return toolTopic(*signalNotice(n, 0, true), now.UnixMilli()) }
	for name, c := range map[string]struct{ first, same, worse contextTopic }{
		"notice:car/c/low":     {car(28), car(24), car(19)},
		"notice:car/low":       {car(19), car(22), car(9)},
		"notice:voice/budget":  {budget(50), budget(50), budget(80)},
		"notice:voice/budget2": {budget(80), budget(50), budget(100)},
		"notice:car/signals":   {signals(1_300_000), signals(1_450_000), signals(1_600_000)},
	} {
		k := newKindWorld(t)
		put := func(c contextTopic) { k.put(name, map[string]contextTopic{name: c}) }
		put(c.first)
		k.wish(name, "dismiss")
		put(c.same)
		k.want(name, false, name+" no worse")
		put(c.worse)
		k.want(name, true, name+" worse")
	}
}

// Cards that read the same are told apart, and putting one away renames no
// other.
func TestCardsAlikeAreToldApart(t *testing.T) {
	at := time.Date(2026, 12, 25, 15, 4, 0, 0, time.Local)
	card := func(d time.Duration) contextTopic {
		return contextTopic{Title: "Approval needed", Badge: "Approve?", Raised: at.Add(d).UnixMilli()}
	}
	got := toldApart(map[string]contextTopic{"a": card(0), "b": card(time.Second), "c": card(time.Minute), "d": {Title: "Other"}})
	for id, want := range map[string]string{"a": "Approve? · 3:04 pm", "b": "Approve? · 3:04 pm (2)", "c": "Approve? · 3:05 pm", "d": ""} {
		if got[id].Badge != want {
			t.Errorf("%s reads %q, want %q", id, got[id].Badge, want)
		}
	}
	if one := toldApart(map[string]contextTopic{"a": card(0)}); one["a"].Badge != "Approve?" {
		t.Errorf("a card on its own reads %q", one["a"].Badge)
	}
	title, badge := unsentName("Please buy   milk and\nbread on the way home", at.UnixMilli())
	if title != "Message not sent, 3:04 pm: “Please buy milk and bread on the way home”" || badge != "Not sent: “Please buy milk and…”" {
		t.Errorf("%q, %q", title, badge)
	}
}

// Every card the service puts up says which kind it is, so that what Dismiss
// does to it was somebody's decision.
func TestEveryOwnCardSaysItsKind(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			// An imported notice is from before kinds (importTopics).
			if f, ok := n.(*ast.FuncDecl); ok && f.Name.Name == "importTopics" {
				return false
			}
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if kind, ok := lit.Type.(*ast.Ident); !ok || kind.Name != "contextTopic" && kind.Name != "NoticeChange" {
				return true
			}
			fields := map[string]ast.Expr{}
			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					fields[kv.Key.(*ast.Ident).Name] = kv.Value
				}
			}
			op, _ := fields["Op"].(*ast.BasicLit)
			if len(fields) == 0 || op != nil && op.Value == `"clear"` {
				return true
			}
			seen++
			if fields["Kind"] == nil {
				t.Errorf("%s: this card does not say whether it is an event or a state", set.Position(lit.Pos()))
			}
			return true
		})
	}
	if seen < 25 {
		t.Fatalf("found only %d cards", seen)
	}
}
