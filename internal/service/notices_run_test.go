// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNoticeCommandsBecomeRunBlocksAndProseDoesNot(t *testing.T) {
	n := NoticeChange{Op: "raise", Source: "backup", Key: "escrow", Title: "t", Severity: "warning",
		Body: "```sh run\necho from-the-body\n```", Run: []string{"echo one", "echo two\necho three"}}
	if err := n.validate(); err != nil {
		t.Fatal(err)
	}
	item := toolTopic(n, 1)
	topic := withContext(nil, map[string]contextTopic{"notice:backup/escrow": item})[0]
	blocks := topicTerminalBlocks(topic)
	if len(blocks) != 2 || blocks[0].Text != "echo one" || blocks[1].Text != "echo two\necho three" || !blocks[0].Run || !blocks[1].Run {
		t.Fatalf("blocks %+v", blocks)
	}
	// Only a notice: another service card's words are never offered.
	for _, id := range []string{"context:t3/x", "context:pad/x/update", "context:outbound/x"} {
		topic["id"] = id
		if got := topicTerminalBlocks(topic); got != nil {
			t.Fatalf("%s offered %+v", id, got)
		}
	}
}

func TestNoticeThatTellsTheOwnerToRunSomethingIsNoticed(t *testing.T) {
	for body, want := range map[string]bool{
		"Run agent-backup-init-v2 --escrow with 1Password unlocked.": true,
		"To retry now run `spyder wifi_resume --device x`.":          true,
		"Run launchctl kickstart gui/501/x.":                         true,
		"Run ~/.config/agent-backup/bin/x.":                          true,
		"It runs on den-test-mac; see ~/.config/README.md.":          false,
		"The nightly run stopped.":                                   false,
		"Tap Allow on the Fold within 60 s":                          false,
	} {
		n := NoticeChange{Op: "raise", Body: body}
		if got := n.AsksForCommand(); got != want {
			t.Errorf("%q: %v", body, got)
		}
		n.Run = []string{"true"}
		if n.AsksForCommand() {
			t.Errorf("%q warned though it has a button", body)
		}
	}
}

// The whole path on the service side: a producer raises the notice, the pad
// is offered its block, taps it with a fingerprint and the Mac runs it.
func TestOwnerCanRunANoticesCommandFromThePad(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.topics.path = filepath.Join(t.TempDir(), "topic-state.json")
	const command = "launchctl kickstart gui/$(id -u)/com.example.backup"
	if err := s.changeNotice(NoticeChange{Op: "raise", Source: "backup", Key: "home", Title: "Stale", Body: "Old.", Severity: "warning", Run: []string{command}}); err != nil {
		t.Fatal(err)
	}
	const id = "notice:backup/home"
	if err := pad.l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.scalar(t, "SELECT text FROM terminal_block WHERE topic_id='"+id+"'"); got != command {
		t.Fatalf("offered %q", got)
	}
	pad.ask(t, "n1", id, "", 1, terminalDigest(command, true, ""), time.Now())
	if got := pad.answer(t, "n1"); got != "opened:" {
		t.Fatalf("answer %q", got)
	}
	if got := pad.typed(); len(got) != 1 || got[0] != command {
		t.Fatalf("ran %q", got)
	}
}

// A command that cannot be offered never hides the condition: the card goes up
// with the commands that can, says why the others have no button, and the
// producer is told. So is one whose words hold what does not show.
func TestAFaultInACommandStillRaisesTheNotice(t *testing.T) {
	// Long macOS temporary paths may not fit sun_path.
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	const id = "notice:backup/home"
	card := func() (contextTopic, []string) {
		t.Helper()
		s.topics.mu.Lock()
		defer s.topics.mu.Unlock()
		c, ok := s.topics.state.Context[id]
		if !ok {
			t.Fatal("the notice was not raised")
		}
		var commands []string
		for _, b := range fencedBlocks(c.Detail) {
			commands = append(commands, b.Text)
		}
		return c, commands
	}
	n := NoticeChange{Op: "raise", Source: "backup", Key: "home", Severity: "warning",
		Title: "Stale\u202e backup", Body: "Old.\u200b\r\nRun it.",
		Run: []string{"echo a\x1b[2J", "echo ok", "echo \u3164", "a\n```\nb", "echo fifth"}}
	warning, err := NotifyWarned(root, n)
	if err != nil {
		t.Fatal(err)
	}
	c, commands := card()
	if c.Title != "backup · Stale backup" || c.Summary != "Old.\nRun it." || !stepUpValue(c.Title, 512) || !slices.Equal(commands, []string{"echo ok"}) {
		t.Fatalf("card %+v", c)
	}
	for _, want := range []string{"Command 1 has no button.", "Command 3 has no button.", "Command 4 has no button.", "Only the first 4 commands"} {
		if !strings.Contains(c.Detail, want) || !strings.Contains(warning, want) {
			t.Errorf("%q missing from the card %q or the warning %q", want, c.Detail, warning)
		}
	}
	if !strings.Contains(warning, "the title held") || !strings.Contains(warning, "the body held") {
		t.Errorf("warning %q", warning)
	}
	// A producer that writes the socket itself is screened and told the same.
	var reply string
	n.Title, n.Body = "Stale", "Old."
	if err := localRequest(root, n, &reply); err != nil || !strings.HasPrefix(reply, noticeWarned) || !strings.Contains(reply, "Command 1 has no button.") {
		t.Fatalf("%q %v", reply, err)
	}
	// Commands too large to send with the rest, or at all, lose their buttons
	// and never the card.
	for _, run := range [][]string{
		{strings.Repeat("&", terminalMaxBytes), strings.Repeat("<", terminalMaxBytes), strings.Repeat(">", terminalMaxBytes)},
		{strings.Repeat("x", 4*maxNoticeBytes)},
	} {
		n.Run = run
		warning, err := NotifyWarned(root, n)
		if err != nil || !strings.Contains(warning, "has no button") {
			t.Fatalf("%q %v", warning, err)
		}
		if c, commands := card(); c.Badge != "Stale" || len(commands) >= 3 || !strings.Contains(c.Detail, "has no button") {
			t.Fatalf("%d commands, %q", len(commands), c.Badge)
		}
	}
	// Nothing left out, nothing said.
	n.Run = []string{"echo ok"}
	if warning, err := NotifyWarned(root, n); warning != "" || err != nil {
		t.Fatalf("%q %v", warning, err)
	}
}

// notifying is a terminal fixture whose notices are kept in a file.
func notifying(t *testing.T, topics []record) (*terminalPad, *Server, func(NoticeChange)) {
	t.Helper()
	pad, s := terminalFixture(t, topics, []string{"fold"}, "fold", nil)
	s.topics.path = filepath.Join(t.TempDir(), "topic-state.json")
	return pad, s, func(n NoticeChange) {
		t.Helper()
		n.Op, n.Source, n.Key, n.Severity = "raise", "backup", "home", "warning"
		if n.Title == "" {
			n.Title = "Stale"
		}
		if err := s.changeNotice(n); err != nil {
			t.Fatal(err)
		}
		if err := pad.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
	}
}

// One tap never runs a destructive command from a notice, though --run fences
// it as run: it is typed for the owner. --type-only does the same for any
// command. The stand-ins here are only ever recorded, never executed.
func TestADestructiveNoticeCommandIsTypedNeverRun(t *testing.T) {
	pad, _, raise := notifying(t, goLiveTopics())
	const id, destructive, safe = "notice:backup/home", `sudo rm -rf "$X"/`, "echo safe"
	const offered = "SELECT n || ':' || run FROM terminal_block WHERE topic_id='" + id + "' ORDER BY n"
	raise(NoticeChange{Run: []string{destructive, safe}})
	if got := strings.Join(pad.l.chat.column(t, offered), ","); got != "1:0,2:1" {
		t.Fatalf("offered %s", got)
	}
	now := time.Now()
	pad.ask(t, "run", id, "", 1, terminalDigest(destructive, true, ""), now)
	if got := pad.answer(t, "run"); !strings.Contains(got, "has changed") {
		t.Fatalf("%q", got)
	}
	pad.ask(t, "type", id, "", 1, terminalDigest(destructive, false, ""), now.Add(terminalGap))
	if got := pad.answer(t, "type"); got != "opened:" {
		t.Fatalf("%q", got)
	}
	pad.mu.Lock()
	jobs := slices.Clone(*pad.jobs)
	pad.mu.Unlock()
	if len(jobs) != 1 || jobs[0].Run || jobs[0].Text != destructive {
		t.Fatalf("jobs %+v", jobs)
	}
	raise(NoticeChange{Run: []string{safe}, TypeOnly: true})
	if got := strings.Join(pad.l.chat.column(t, offered), ","); got != "1:0" {
		t.Fatalf("type-only offered %s", got)
	}
	// The rule is the notice's: the Overseer's own word "run" stands.
	for card, run := range map[string]bool{"notice:a/b": false, "go-live": true} {
		blocks := topicTerminalBlocks(record{"id": card, "detail": "```sh run\nsudo true\n```"})
		if len(blocks) != 1 || blocks[0].Run != run {
			t.Errorf("%s: %+v", card, blocks)
		}
	}
}

// The same key raised with another command is a new ask: it is as new as it
// is, a dismissal of the old one does not hide it, and a tap on the old
// command's button runs nothing. The same command raised again is the same ask.
func TestAChangedNoticeCommandIsANewOccurrence(t *testing.T) {
	pad, s, raise := notifying(t, goLiveTopics())
	const id = "notice:backup/home"
	current := func() contextTopic {
		s.topics.mu.Lock()
		defer s.topics.mu.Unlock()
		return s.topics.state.Context[id]
	}
	raise(NoticeChange{Run: []string{"echo one"}})
	first := current()
	s.topics.mu.Lock()
	s.topics.state.Snoozes = map[string]snooze{id: {Dismissed: true, Hash: first.Hash}}
	// Raised some time ago, so that a new occurrence's time is told from it.
	first.Raised -= 60_000
	s.topics.state.Context[id] = first
	s.topics.mu.Unlock()
	raise(NoticeChange{Run: []string{"echo one"}, Body: "Still."})
	if c := current(); c.Raised != first.Raised || c.Hash != first.Hash || !s.topics.state.Snoozes[id].Dismissed {
		t.Fatalf("an edit was a new occurrence: %+v", c)
	}
	raise(NoticeChange{Run: []string{"echo two"}})
	if c := current(); c.Raised <= first.Raised || c.Hash == first.Hash || s.topics.state.Snoozes[id].Dismissed {
		t.Fatalf("a changed command kept the old occurrence: %+v", c)
	}
	pad.ask(t, "old", id, "", 1, terminalDigest("echo one", true, ""), time.Now())
	if got := pad.answer(t, "old"); !strings.Contains(got, "has changed") || len(pad.typed()) != 0 {
		t.Fatalf("%q, typed %q", got, pad.typed())
	}
}

// The fingerprint prompt says which card asks: the detail the pad signs over
// holds its title under the command.
func TestTheFingerprintDetailNamesTheCard(t *testing.T) {
	blocks := topicTerminalBlocks(record{"id": "notice:a/b", "title": "backup · Stale\u202e\nfolder", "detail": "```sh run\necho hi\n```"})
	want := []StepUpLine{{Label: "Command", Block: "echo hi"}, {Label: "Card", Text: "backup · Stale folder"}}
	if len(blocks) != 1 || !slices.Equal(blocks[0].Detail, want) || stepUpDrawn(blocks[0].Detail) != "" {
		t.Fatalf("%+v", blocks)
	}
	long := terminalDetail("make", strings.Repeat("é", 600))
	if stepUpDrawn(long) != "" || !strings.HasSuffix(long[1].Text, "…") {
		t.Fatalf("%+v %s", long, stepUpDrawn(long))
	}
}

// A topic file that cannot be read stops the Overseer's commands, whose words
// are in it, and not a notice's, whose words are the service's own.
func TestABrokenTopicFileDoesNotStopANoticesCommand(t *testing.T) {
	pad, s, raise := notifying(t, goLiveTopics())
	if err := os.WriteFile(s.config.Topics, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	raise(NoticeChange{Run: []string{"echo one"}})
	now := time.Now()
	pad.ask(t, "notice", "notice:backup/home", "", 1, terminalDigest("echo one", true, ""), now)
	if got := pad.answer(t, "notice"); got != "opened:" {
		t.Fatalf("%q", got)
	}
	pad.ask(t, "topic", "go-live", "", 1, terminalDigest(goLive, true, ""), now.Add(terminalGap))
	if got := pad.answer(t, "topic"); !strings.Contains(got, "can't be read") || len(pad.typed()) != 1 {
		t.Fatalf("%q, typed %q", got, pad.typed())
	}
}

// The names the service raises its own notices under are refused to a local
// producer, through the CLI's call and on the socket itself, whether it raises
// or clears; and the service raises no notice of its own that carries a
// command or whose name is not on the list. Nothing here runs a command.
func TestTheServicesOwnSourcesAreRefusedToAProducer(t *testing.T) {
	// Long macOS temporary paths may not fit sun_path.
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, source := range append([]string{"loadmon"}, ownNoticeSources...) {
		n := NoticeChange{Op: "raise", Source: source, Key: "own", Title: "The service's", Severity: "warning"}
		if source != "loadmon" { // loadmon's cards are written past changeNotice
			if err := s.changeNotice(n); err != nil {
				t.Fatalf("the service's own %s: %v", source, err)
			}
		}
		n.Title = "A producer's"
		command := n
		command.Run = []string{"echo hi"}
		for _, c := range []NoticeChange{n, command, {Op: "clear", Source: source, Key: "own"}} {
			err := Notify(root, c)
			var reply string
			if e := localRequest(root, c, &reply); e != nil {
				t.Fatal(e)
			}
			if err == nil || reply != err.Error() {
				t.Errorf("%s %s: %v, socket %q", c.Op, source, err, reply)
			}
			if source != "loadmon" && strings.HasPrefix(reply, noticeCommandRefused) != (c.Run != nil) {
				t.Errorf("%s %s with %q: %q", c.Op, source, c.Run, reply)
			}
		}
		if source != "loadmon" {
			s.topics.mu.Lock()
			card := s.topics.state.Context["notice:"+source+"/own"]
			s.topics.mu.Unlock()
			if card.Badge != "The service's" {
				t.Errorf("%s: a producer changed the card: %+v", source, card)
			}
		}
	}
	// A new source in the service's code has to join the list.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	literal := regexp.MustCompile(`NoticeChange\{[^\n]*\bSource: "([^"]+)"`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range literal.FindAllStringSubmatch(string(data), -1) {
			found[m[1]] = true
			if m[1] != "loadmon" && !slices.Contains(ownNoticeSources, m[1]) {
				t.Errorf("%s raises as %q, which ownNoticeSources does not hold", f, m[1])
			}
			// One command, a constant: no words from a device, T3, a person or
			// an agent reach a card the service itself raises.
			if strings.Contains(m[0], "Run:") && (m[1] != "signal" || !strings.Contains(m[0], "Run: []string{outboundInstallSelf}}")) {
				t.Errorf("%s raises its own notice with a command", f)
			}
		}
	}
	if len(found) != len(ownNoticeSources)+1 {
		t.Errorf("found %v in the code, reserved %v and loadmon", found, ownNoticeSources)
	}
}
