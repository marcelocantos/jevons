// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A fence's language may be followed by the marker that keeps a block from
// running on a tap. Anything else after the language also keeps it from
// running: a misspelt marker must not run a command the Overseer meant to hold.
func TestTheTypeOnlyMarkerAndWhatFailsSafeAroundIt(t *testing.T) {
	for line, run := range map[string]bool{
		"```":                   false,
		"```   ":                false,
		"```console":            false,
		"```text":               false,
		"``` run":               false,
		"```console run":        false,
		"```sh":                 true,
		"```bash   ":            true,
		"```shell run":          true,
		"```ZSH Run":            true,
		"```sh type-only":       false,
		"```sh   TYPE-ONLY  ":   false,
		"  ```zsh type-only":    false,
		"```sh typeonly":        false,
		"```sh type_only":       false,
		"```sh {.x}":            false,
		"```sh type-only extra": false,
		"```sh `type-only`":     false,
	} {
		blocks := fencedBlocks(line + "\ncmd\n```")
		if len(blocks) != 1 || !blocks[0].Closed {
			t.Fatalf("%q: %+v", line, blocks)
		}
		if got := blocks[0].run(); got != run {
			t.Errorf("%q: run %v, want %v (extra %q)", line, got, run, blocks[0].Extra)
		}
	}
	// A marker where the language goes is a language that is not a shell: no
	// button at all.
	if blocks := fencedBlocks("```type-only\ncmd\n```"); terminalLanguages[blocks[0].Lang] {
		t.Fatal("type-only is a shell language")
	}
	// The marker changes nothing about which block is which.
	text := "```sh type-only\none\n```\n```sh\ntwo\n```"
	blocks := topicTerminalBlocks(record{"id": "t", "detail": text})
	if len(blocks) != 2 || blocks[0].N != 1 || blocks[0].Run || blocks[1].N != 2 || !blocks[1].Run {
		t.Fatalf("%+v", blocks)
	}
	if blocks[0].Hash == terminalDigest("one", true, "") || blocks[0].Hash != terminalDigest("one", false, "") {
		t.Fatal("the digest does not say what a tap will do with the words")
	}
}

func holdTopics() []record {
	return []record{{"id": "install", "title": "Install", "state": "waiting_on_owner", "ask": "Done?",
		"detail": "Check:\n\n```sh\necho check\n```\n\nThen:\n\n```sh type-only\nsudo make install\n```"}}
}

// A tap runs a block the Overseer did not mark; a marked one is only typed.
// The pad is told which, in the block's digest: a pad that was shown a block
// as "not run" can never have it run.
func TestATapRunsOnlyWhatWasShownAsRunning(t *testing.T) {
	pad, _ := terminalFixture(t, holdTopics(), []string{"fold"}, "fold", nil)
	if got := strings.Join(pad.l.chat.column(t, "SELECT n || ':' || run FROM terminal_block ORDER BY n"), ","); got != "1:1,2:0" {
		t.Fatalf("blocks offered: %s", got)
	}
	now := time.Now()
	pad.ask(t, "run", "install", "", 1, terminalDigest("echo check", true, ""), now)
	pad.ask(t, "type", "install", "", 2, terminalDigest("sudo make install", false, ""), now.Add(terminalGap))
	for _, id := range []string{"run", "type"} {
		if got := pad.answer(t, id); got != "opened:" {
			t.Fatalf("%s: %q", id, got)
		}
	}
	pad.mu.Lock()
	jobs := append([]terminalJob(nil), *pad.jobs...)
	pad.mu.Unlock()
	slices.SortFunc(jobs, func(a, b terminalJob) int { return strings.Compare(b.Text, a.Text) })
	if len(jobs) != 2 || jobs[0].Text != "sudo make install" || jobs[0].Run || jobs[1].Text != "echo check" || !jobs[1].Run {
		t.Fatalf("jobs %+v", jobs)
	}
	if got := strings.Join(pad.l.chat.column(t, "SELECT request || ':' || mode FROM terminal_run ORDER BY request"), ","); got != "run:starting,type:type" {
		t.Fatalf("runs: %s", got)
	}
	// The digest of the block as running, for the block the pad drew as typed
	// only (or the other way round), is not the file's.
	pad.ask(t, "swap1", "install", "", 2, terminalDigest("sudo make install", true, ""), now.Add(2*terminalGap))
	pad.ask(t, "swap2", "install", "", 1, terminalDigest("echo check", false, ""), now.Add(3*terminalGap))
	for _, id := range []string{"swap1", "swap2"} {
		if got := pad.answer(t, id); !strings.HasPrefix(got, "refused:") || !strings.Contains(got, "has changed") {
			t.Fatalf("%s: %q", id, got)
		}
	}
	if len(pad.typed()) != 2 {
		t.Fatalf("typed %q", pad.typed())
	}
}

// The marker the Overseer takes away after the pad drew the block "not run"
// must not turn the tap into a run, and one it adds must stop one.
func TestAMarkerChangedSinceTheBlockWasShownRefusesTheTap(t *testing.T) {
	pad, s := terminalFixture(t, holdTopics(), []string{"fold"}, "fold", nil)
	shown := terminalDigest("sudo make install", false, "")
	topics := holdTopics()
	// Taking the marker away no longer makes a sudo block run (an unmarked
	// destructive block is typed, terminal_destructive.go): saying run does.
	topics[0]["detail"] = strings.Replace(topics[0]["detail"].(string), "```sh type-only", "```sh run", 1)
	if err := save(s.config.Topics, record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
	pad.ask(t, "r1", "install", "", 2, shown, time.Now())
	if got := pad.answer(t, "r1"); !strings.Contains(got, "has changed") {
		t.Fatalf("a marker removed after the pad drew the block: %q", got)
	}
	if len(pad.typed()) != 0 {
		t.Fatalf("typed %q", pad.typed())
	}
}

// Replay. One request id is one request: the pad's row, dropped and brought
// back by a catch-up sync, is refused, not run again; and so is a request that
// was refused for a reason that has since passed.
func TestARequestIsSingleUseByItsID(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	hash := terminalDigest(goLive, true, "")
	now := time.Now()
	pad.ask(t, "r1", "go-live", "", 1, hash, now)
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	// Refused for the rate limit: a second block a moment after.
	pad.ask(t, "r2", "go-live", "q1", 1, terminalDigest("brew install jq", true, ""), now.Add(time.Millisecond))
	if got := pad.answer(t, "r2"); !strings.Contains(got, "a moment ago") {
		t.Fatalf("r2: %q", got)
	}
	// The pad drops both rows (its newest-20 trim, a reset) and the service
	// tidies its answers.
	pad.l.device.write(t, "DELETE FROM terminal_request")
	pad.l.mu.Lock()
	err := pad.l.takeTerminalRequests(now.Add(5 * time.Second))
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.column(t, "SELECT request FROM terminal_open"); len(got) != 0 {
		t.Fatalf("answers kept: %v", got)
	}
	// The same rows come back, still fresh, long after the gap.
	pad.ask(t, "r1", "go-live", "", 1, hash, now.Add(10*time.Second))
	pad.ask(t, "r2", "go-live", "q1", 1, terminalDigest("brew install jq", true, ""), now.Add(20*time.Second))
	for _, id := range []string{"r1", "r2"} {
		if got := pad.answer(t, id); got != "refused:That tap was already handled." {
			t.Fatalf("%s came back: %q", id, got)
		}
	}
	if got := pad.typed(); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
	// A new id is a new tap.
	pad.ask(t, "r3", "go-live", "", 1, hash, now.Add(30*time.Second))
	if got := pad.answer(t, "r3"); got != "opened:" {
		t.Fatalf("a new tap: %q", got)
	}
}

// The record outlives the process, is its own file, and is never silently
// reset.
func TestTheLedgerOfRequestsSurvivesAndIsNeverReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terminal-requests")
	now := time.Now()
	g, err := openTerminalLedger(path, now)
	if err != nil {
		t.Fatal(err)
	}
	a, b := terminalToken("fold", "r1"), terminalToken("fold", "r2")
	if fresh, err := g.enter(a, now, now); err != nil || !fresh {
		t.Fatalf("first: %v %v", fresh, err)
	}
	if fresh, _ := g.enter(a, now, now); fresh {
		t.Fatal("the same request was new twice")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("ledger file: %v %v", info, err)
	}
	again, err := openTerminalLedger(path, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if fresh, _ := again.enter(a, now, now); fresh {
		t.Fatal("a request was new after a restart")
	}
	if fresh, _ := again.enter(b, now, now); !fresh {
		t.Fatal("another request was not new")
	}
	// Should-fix (re-review, 2026-12-23): a request dated ahead is kept until
	// long after its own time, so a replay when that time comes is not new.
	ahead := terminalToken("fold", "ahead")
	if fresh, _ := again.enter(ahead, now, now.Add(60*24*time.Hour)); !fresh {
		t.Fatal("a request dated ahead was not new")
	}
	later, err := openTerminalLedger(path, now.Add(59*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if fresh, _ := later.enter(ahead, now.Add(59*24*time.Hour), now.Add(60*24*time.Hour)); fresh {
		t.Fatal("a request dated ahead was forgotten before its time came")
	}
	// Old entries go; a torn last line (never acted on: the entry is written
	// first) is ignored; any other malformed line is an error.
	old := terminalToken("fold", "old")
	if err := os.WriteFile(path, []byte("1 "+old+"\n"+strconvMs(now)+" "+a+"\n"+strconvMs(now)+" abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err = openTerminalLedger(path, now)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, _ := g.enter(old, now, now); !fresh {
		t.Fatal("an entry older than the keep was remembered")
	}
	if fresh, _ := g.enter(a, now, now); fresh {
		t.Fatal("a recent entry was forgotten")
	}
	if err := os.WriteFile(path, []byte("garbage\n"+strconvMs(now)+" "+a+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openTerminalLedger(path, now); err == nil {
		t.Fatal("a malformed ledger was read as empty")
	}
}

func strconvMs(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }

// A ledger that cannot be kept turns Open on Mac off: nothing runs on a tap
// that cannot be promised single-use.
func TestWithoutALedgerNothingRuns(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.terminal.ledgerErr = os.ErrPermission
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); !strings.Contains(got, "can't keep its record") {
		t.Fatalf("answer %q", got)
	}
	if len(pad.typed()) != 0 {
		t.Fatal("a command ran with no ledger")
	}
}

// Stale topics. The topic file is read again for the tap: a topic the Overseer
// has retired, or whose words changed, is not run from the copy the watcher
// held; and a file that cannot be read vouches for nothing.
func TestAStaleTopicIsNeverRun(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	path := s.config.Topics
	hash := terminalDigest(goLive, true, "")
	now := time.Now()
	n := 0
	ask := func(want string) {
		t.Helper()
		n++
		id := "r" + strconv.Itoa(n)
		pad.ask(t, id, "go-live", "", 1, hash, now.Add(time.Duration(n)*terminalGap))
		if got := pad.answer(t, id); !strings.Contains(got, want) {
			t.Fatalf("%s: %q, want %q", id, got, want)
		}
	}
	// Retired: the topic is gone from the file, before the watcher's tick.
	retired := goLiveTopics()[1:]
	if err := save(path, record{"topics": retired}); err != nil {
		t.Fatal(err)
	}
	ask("has gone")
	// Rewritten with other words under the same id.
	rewritten := goLiveTopics()
	rewritten[0]["detail"] = "```\necho something else\n```"
	if err := save(path, record{"topics": rewritten}); err != nil {
		t.Fatal(err)
	}
	ask("has changed")
	// The file half-written, or malformed: the last good copy is not trusted.
	if err := os.WriteFile(path, []byte(`{"topics": [{"id": "go-li`), 0o600); err != nil {
		t.Fatal(err)
	}
	ask("can't be read")
	// And the file missing altogether.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ask("has gone")
	if got := pad.typed(); len(got) != 0 {
		t.Fatalf("a stale topic ran: %q", got)
	}
	// The topic as it was shown, back in the file, runs.
	if err := save(path, record{"topics": goLiveTopics()}); err != nil {
		t.Fatal(err)
	}
	ask("opened")
	if got := pad.typed(); len(got) != 1 || got[0] != goLive {
		t.Fatalf("typed %q", got)
	}
}

// The same button, tapped again while its command is still going, is
// refused; once it has ended, or the owner has had terminalAgain, it is not.
func TestTheSameCommandIsNotRunTwiceAtOnce(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	store, err := openPresence(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.close() })
	s.terminal.store = store
	if err := pad.l.feed.followStore(store); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	ends := map[string]terminalEnd{}
	s.terminal.ended = func(token string) (terminalEnd, bool) {
		mu.Lock()
		defer mu.Unlock()
		e, ok := ends[token]
		delete(ends, token)
		return e, ok
	}
	s.terminal.started = func(string) (string, bool) { return terminalModeRun, true }
	hash := terminalDigest(goLive, true, "")
	now := time.Now()
	pad.ask(t, "r1", "go-live", "", 1, hash, now)
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	pad.ask(t, "r2", "go-live", "", 1, hash, now.Add(5*time.Second))
	if got := pad.answer(t, "r2"); !strings.Contains(got, "still running") {
		t.Fatalf("a second tap while it ran: %q", got)
	}
	mu.Lock()
	ends[terminalToken("fold", "r1")] = terminalEnd{Code: 0, Took: 10, At: 1}
	mu.Unlock()
	deadline := time.Now().Add(patience)
	for {
		pad.l.mu.Lock()
		got := pad.l.chat.scalar(t, "SELECT ended FROM terminal_run WHERE request = 'r1'")
		pad.l.mu.Unlock()
		if got == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the end was never written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	topics := goLiveTopics()
	topics[0]["detail"] = "```text\noutput\n```\n\n" + topics[0]["detail"].(string)
	writeTopics(t, s, topics)
	projectTopics(t, s)
	if got := pad.l.chat.scalar(t, "SELECT done FROM terminal_command WHERE n=2"); got != "1" {
		t.Fatalf("successful command after the edit: done=%q, want 1", got)
	}
	pad.ask(t, "r3", "go-live", "", 2, hash, now.Add(10*time.Second))
	if got := pad.answer(t, "r3"); got != "opened:" {
		t.Fatalf("a tap after it ended: %q", got)
	}
	if got := len(pad.typed()); got != 2 {
		t.Fatalf("ran %d times", got)
	}
	mu.Lock()
	ends[terminalToken("fold", "r3")] = terminalEnd{Code: 0, Took: 10, At: 2}
	mu.Unlock()
	waitUntilQuiet(t, s.terminal)
}

func TestAShellEndReachesThePadWhenSavingDoneFails(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.terminal.store = &factStore{} // closed, so a completion cannot be saved
	s.terminal.ended = func(string) (terminalEnd, bool) {
		return terminalEnd{Code: 0, At: 5}, true
	}
	reported := make(chan struct{}, 1)
	s.terminal.wake = func(device string) {
		s.wakeTerminal(device)
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		if pad.l.chat.scalar(t, "SELECT ended FROM terminal_run WHERE request = 'r1'") == "5" {
			select {
			case reported <- struct{}{}:
			default:
			}
		}
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	select {
	case <-reported:
	case <-ctx.Done():
		t.Fatal("the pad was never told the command ended")
	}
	pad.l.mu.Lock()
	defer pad.l.mu.Unlock()
	if got := pad.l.chat.scalar(t, "SELECT completion_problem FROM terminal_run WHERE request = 'r1'"); !strings.Contains(got, "couldn't save Done") {
		t.Fatalf("the pad got no completion failure: %q", got)
	}
}

// A command asked to run that the shell did not start is not left saying
// "running": the pad is told it is typed and waiting (held), and told again if
// it does start.
func TestACommandThatDidNotStartIsHeldAndIsToldWhenItDoes(t *testing.T) {
	oldPoll, oldStart := terminalPoll, terminalStart
	terminalPoll, terminalStart = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { terminalPoll, terminalStart = oldPoll, oldStart })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	var mu sync.Mutex
	var note string
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	s.terminal.started = func(string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		got := note
		note = ""
		return got, got != ""
	}
	mode := func() string {
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		return pad.l.chat.scalar(t, "SELECT mode FROM terminal_run WHERE request = 'r1'")
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for mode() != want {
			if time.Now().After(deadline) {
				t.Fatalf("mode %q, want %q", mode(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	waitFor(terminalModeUnheard) // nothing said for terminalStart: not known, not "held"
	mu.Lock()
	note = terminalModeHeld // the shell then says it left it typed
	mu.Unlock()
	waitFor(terminalModeHeld)
	mu.Lock()
	note = terminalModeRun // the owner pressed Return after all
	mu.Unlock()
	waitFor(terminalModeRun)
	s.terminal.mu.Lock()
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{Code: 0, At: 3}, true }
	s.terminal.mu.Unlock()
	waitUntilQuiet(t, s.terminal)
}

// Blocker (re-review, 2026-12-23): a line the shell accepted and did not run
// as shown (notrun) ends the watch with no end, so the pad never reads "Ran",
// and the block may be tapped again at once.
func TestACommandTheShellDidNotRunAsShownEndsWithoutAnEnd(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	s.terminal.started = func(string) (string, bool) { return terminalModeNotRun, true }
	hash := terminalDigest(goLive, true, "")
	now := time.Now()
	pad.ask(t, "r1", "go-live", "", 1, hash, now)
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	for deadline := time.Now().Add(patience); ; {
		pad.l.mu.Lock()
		got := pad.l.chat.scalar(t, "SELECT mode || ' ' || ended FROM terminal_run WHERE request = 'r1'")
		pad.l.mu.Unlock()
		if got == terminalModeNotRun+" 0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal_run: %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitUntilQuiet(t, s.terminal)
	pad.ask(t, "r2", "go-live", "", 1, hash, now.Add(3*time.Second))
	if got := pad.answer(t, "r2"); got != "opened:" {
		t.Fatalf("a tap after it did not run: %q", got)
	}
	waitUntilQuiet(t, s.terminal)
}

// waitUntilQuiet waits for the book's polling goroutine to stop, which it does
// once every command it watched has ended, so a test that changes the poll
// timing does not put it back while the goroutine still reads it.
func waitUntilQuiet(t *testing.T, book *terminalBook) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		book.mu.Lock()
		polling := book.polling
		book.mu.Unlock()
		if !polling {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher never stopped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Blocker (security review, 2026-12-22): a pad whose bundle predates the
// request's run column drew every button "Open on Mac, not run", and echoes
// whatever digest it was given. Its tap only ever types, even on a block the
// file says runs; so does a new pad's tap that says its button did not run.
func TestAnOldBundlesTapNeverRuns(t *testing.T) {
	pad, _ := terminalFixture(t, holdTopics(), []string{"fold"}, "fold", nil)
	// The old bundle's table: no run column.
	old := clientLink(t, deviceDDL+"\n"+strings.Replace(terminalRequestDDL, ",\n  run INTEGER NOT NULL DEFAULT 0", "", 1), false)
	pad.l.mu.Lock()
	pad.l.device, pad.l.deviceColumns = old, nil
	pad.l.mu.Unlock()
	if pad.l.hasDeviceColumns("terminal_request", "run") {
		t.Fatal("the old table has run")
	}
	now := time.Now()
	old.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at) VALUES ('old', 'install', '', 1, ?, ?)", terminalDigest("echo check", true, ""), now.UnixMilli())
	pad.l.mu.Lock()
	err := pad.l.takeTerminalRequests(now)
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "old"); got != "opened:" {
		t.Fatalf("old bundle: %q", got)
	}
	if got := pad.l.chat.scalar(t, "SELECT mode FROM terminal_run WHERE request = 'old'"); got != terminalModeType {
		t.Fatalf("old bundle's mode %q", got)
	}
	// A new pad whose button said "not run".
	newer := clientLink(t, deviceDDL+"\n"+terminalRequestDDL, false)
	pad.l.mu.Lock()
	pad.l.device, pad.l.deviceColumns = newer, nil
	pad.l.mu.Unlock()
	newer.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run) VALUES ('said-no', 'install', '', 1, ?, ?, 0)", terminalDigest("echo check", true, ""), now.Add(terminalGap).UnixMilli())
	pad.l.mu.Lock()
	err = pad.l.takeTerminalRequests(now.Add(terminalGap))
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "said-no"); got != "opened:" {
		t.Fatalf("run 0: %q", got)
	}
	pad.mu.Lock()
	jobs := append([]terminalJob(nil), *pad.jobs...)
	pad.mu.Unlock()
	if len(jobs) != 2 || jobs[0].Run || jobs[1].Run || jobs[0].Text != "echo check" {
		t.Fatalf("jobs %+v", jobs)
	}
	if got := pad.l.chat.scalar(t, "SELECT mode FROM terminal_run WHERE request = 'said-no'"); got != terminalModeType {
		t.Fatalf("run 0's mode %q", got)
	}
}

// Blocker: only a fence that names a shell runs. A bare fence (a log, a file
// tree, a quoted message), a console transcript, or any other word is only
// ever typed, whatever its fence line says and whatever the pad asks.
func TestABareFenceNeverRuns(t *testing.T) {
	topics := []record{{"id": "mixed", "title": "Mixed", "state": "in_progress", "detail": "" +
		"```\nrm -rf build\n```\n" +
		"``` run\ngit push --force\n```\n" + // "run" is its language: no button

		"```console\n$ make clean\n```\n" +
		"```sh\necho ok\n```\n" +
		"```bash run\necho marked\n```\n" +
		"````sh\n```sh\nnested example\n```\n````\n"}}
	pad, _ := terminalFixture(t, topics, []string{"fold"}, "fold", nil)
	if got := strings.Join(pad.l.chat.column(t, "SELECT n || ':' || run FROM terminal_block ORDER BY n"), ","); got != "1:0,3:0,4:1,5:1,6:1" {
		t.Fatalf("blocks offered: %s", got)
	}
	if got := pad.l.chat.scalar(t, "SELECT text FROM terminal_block WHERE n = 6"); got != "```sh\nnested example\n```" {
		t.Fatalf("a four-backtick block: %q", got)
	}
	now := time.Now()
	for i, text := range []string{"rm -rf build", "git push --force", "$ make clean"} {
		if i == 1 {
			continue
		}
		id := "bare" + strconv.Itoa(i)
		// The pad asks to run, with the digest of the block as running: it
		// is not the file's, so the tap is refused...
		pad.ask(t, id+"-run", "mixed", "", i+1, terminalDigest(text, true, ""), now.Add(time.Duration(2*i)*terminalGap))
		if got := pad.answer(t, id+"-run"); !strings.Contains(got, "has changed") {
			t.Fatalf("%s as running: %q", text, got)
		}
		// ...and with the digest it was shown, it is typed, not run.
		pad.ask(t, id, "mixed", "", i+1, terminalDigest(text, false, ""), now.Add(time.Duration(2*i+1)*terminalGap))
		if got := pad.answer(t, id); got != "opened:" {
			t.Fatalf("%s: %q", text, got)
		}
	}
	pad.mu.Lock()
	defer pad.mu.Unlock()
	if len(*pad.jobs) != 2 {
		t.Fatalf("jobs %+v", *pad.jobs)
	}
	for _, j := range *pad.jobs {
		if j.Run {
			t.Fatalf("a bare or console block ran: %+v", j)
		}
	}
}

// Blocker: a topic whose repo is not on the Mac refuses the tap: its command
// was written for that folder, and never runs in the home folder instead.
// A repo that is there is where the window opens, cmux or Terminal (the
// window's own shell goes there: TestTheHookGoesToTheFolderOrStops).
func TestARepoThatIsNotThereRefusesTheTap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(real, "work", "github.com", "org", "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	topics := []record{
		{"id": "here", "title": "Here", "repo": "org/app", "state": "in_progress", "detail": "```sh\nmake\n```"},
		// The form live topics write (re-review, 2026-12-23).
		{"id": "live", "title": "Live", "repo": "github.com/org/app", "state": "in_progress", "detail": "```sh\nmake\n```"},
		// A repo that is not text never runs in the default folder.
		{"id": "number", "title": "Number", "repo": 7.0, "state": "in_progress", "detail": "```sh\nmake\n```"},
		{"id": "worktree", "title": "Worktree", "repo": "/Volumes/Storage/worktrees/app-task", "state": "in_progress", "detail": "```sh\nmake\n```"},
		{"id": "gone", "title": "Gone", "repo": "org/moved", "state": "in_progress", "detail": "```sh\nmake\n```"},
		{"id": "gone-typed", "title": "Gone", "repo": "org/moved", "state": "in_progress", "detail": "```sh type-only\nmake\n```"},
	}
	pad, _ := terminalFixture(t, topics, []string{"fold"}, "fold", nil)
	now := time.Now()
	pad.ask(t, "here", "here", "", 1, terminalDigest("make", true, "org/app"), now)
	if got := pad.answer(t, "here"); got != "opened:" {
		t.Fatalf("here: %q", got)
	}
	// The digest of the block as it would run somewhere else: changed.
	pad.ask(t, "moved", "here", "", 1, terminalDigest("make", true, ""), now.Add(terminalGap))
	if got := pad.answer(t, "moved"); !strings.Contains(got, "has changed") {
		t.Fatalf("a repo changed since it was shown: %q", got)
	}
	pad.ask(t, "number", "number", "", 1, terminalDigest("make", true, ""), now.Add(2*terminalGap))
	if got := pad.answer(t, "number"); !strings.Contains(got, "refused:The topic's repo isn't text.") {
		t.Fatalf("number: %q", got)
	}
	pad.ask(t, "worktree", "worktree", "", 1, terminalDigest("make", true, "/Volumes/Storage/worktrees/app-task"), now.Add(3*terminalGap))
	if got := pad.answer(t, "worktree"); !strings.Contains(got, "isn't inside your home folder. Write it as github.com/org/name") {
		t.Fatalf("worktree: %q", got)
	}
	pad.ask(t, "live", "live", "", 1, terminalDigest("make", true, "github.com/org/app"), now.Add(4*terminalGap))
	if got := pad.answer(t, "live"); got != "opened:" {
		t.Fatalf("live: %q", got)
	}
	now = now.Add(4 * terminalGap)
	pad.ask(t, "gone", "gone", "", 1, terminalDigest("make", true, "org/moved"), now.Add(terminalGap))
	if got := pad.answer(t, "gone"); !strings.Contains(got, "refused:The topic's folder (org/moved) isn't on the Mac.") {
		t.Fatalf("gone: %q", got)
	}
	pad.ask(t, "gone-typed", "gone-typed", "", 1, terminalDigest("make", false, "org/moved"), now.Add(2*terminalGap))
	if got := pad.answer(t, "gone-typed"); !strings.Contains(got, "isn't on the Mac") {
		t.Fatalf("gone, typed: %q", got)
	}
	pad.mu.Lock()
	defer pad.mu.Unlock()
	if len(*pad.jobs) != 2 || (*pad.jobs)[0].Dir != app || (*pad.jobs)[1].Dir != app {
		t.Fatalf("jobs %+v", *pad.jobs)
	}
}

// Should-fix: a service that restarts while a command runs keeps saying it is
// running. The window's note that it started stays on disk until its end is
// read; the new process takes the watch up when the session opens, not at the
// pad's next write, and never turns "running" into "didn't start".
func TestARestartMidRunKeepsRunning(t *testing.T) {
	oldPoll, oldStart := terminalPoll, terminalStart
	terminalPoll, terminalStart = 10*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { terminalPoll, terminalStart = oldPoll, oldStart })
	dir := t.TempDir()
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.terminal.ended = func(token string) (terminalEnd, bool) { return peekTerminalEnd(dir, token) }
	s.terminal.consumeEnd = func(token string) { consumeTerminalEnd(dir, token) }
	const workspace = "b69d0d38-1756-45a2-b4fe-c8a3c5f6ff38"
	s.terminal.open = func(_ context.Context, job terminalJob) (terminalOpened, error) {
		if err := job.recordWorkspace(workspace); err != nil {
			return terminalOpened{}, err
		}
		return terminalOpened{Via: "cmux", Window: workspace}, nil
	}
	s.terminal.started = func(token string) (string, bool) { return readTerminalStart(dir, token) }
	token := terminalToken("fold", "r1")
	mode := func() string {
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		return pad.l.chat.scalar(t, "SELECT mode || ':' || ended FROM terminal_run WHERE request = 'r1'")
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(patience)
		for mode() != want {
			if time.Now().After(deadline) {
				t.Fatalf("mode %q, want %q", mode(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	if err := writeSynced(filepath.Join(dir, terminalStartName(token)), []byte("ran\n")); err != nil {
		t.Fatal(err)
	}
	waitFor("run:0")

	// The process stops; a new one, with a new book, opens the session.
	s.terminal.stop()
	next := newTerminalBook(nil)
	next.ended, next.started, next.wake = s.terminal.ended, s.terminal.started, s.wakeTerminal
	next.consumeEnd = s.terminal.consumeEnd
	// This book is driven by the test. Resume still registers the watch;
	// stopping its background group prevents it from starting a second driver.
	next.stop()
	s.terminal = next
	pad.l.mu.Lock()
	err := pad.l.resumeTerminal(next, nil, time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	next.mu.Lock()
	watch, watched := next.watching["fold\x00r1"]
	next.mu.Unlock()
	if !watched {
		t.Fatal("the new process does not watch the running command")
	}
	// The resumed watch remembers that the command ran, even if the
	// start note is temporarily unreadable after the deadline.
	started := next.started
	next.started = func(string) (string, bool) { return "", false }
	pastStart := watch.since.Add(terminalStart + time.Second)
	next.pollOnce(func() time.Time { return pastStart })
	next.started = started
	if got := mode(); got != "run:0" {
		t.Fatalf("past terminalStart it is %q, want run:0", got)
	}
	// It ends, and the new process says so.
	// Whole or not at all, as the window's shell writes it.
	if err := writeSynced(filepath.Join(dir, terminalDoneName(token)), []byte("0 100 101\n")); err != nil {
		t.Fatal(err)
	}
	if !next.pollOnce(time.Now) || strings.HasSuffix(mode(), ":0") {
		t.Fatalf("the end was never written: %s", mode())
	}
	if _, err := os.Stat(filepath.Join(dir, terminalStartName(token))); !os.IsNotExist(err) {
		t.Fatal("the start note outlived the end")
	}
	waitUntilQuiet(t, next)
	pad.l.mu.Lock()
	defer pad.l.mu.Unlock()
	if got := pad.l.chat.scalar(t, "SELECT workspace_id || '|' || started || '|' || ended || '|' || code FROM terminal_workspace WHERE request = 'r1'"); got != workspace+"|100000|101000|0" {
		t.Fatalf("workspace fact after restart: %q", got)
	}
}

// Should-fix: an answer left "opening" by a process that stopped is refused
// when the session opens, not only at the pad's next write.
func TestAnInterruptedOpenIsSettledWhenTheSessionOpens(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	pad.l.chat.write(t, "INSERT INTO terminal_open (request, state, problem, at) VALUES ('r9', 'opening', '', 1)")
	pad.l.mu.Lock()
	err := pad.l.resumeTerminal(pad.l.terminalBook(), nil, time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "r9"); !strings.HasPrefix(got, "refused:Jevons restarted") {
		t.Fatalf("answer %q", got)
	}
}

// Should-fix: a flood of requests in one sync looks at no more than
// terminalPerSync, newest first, and a request too old to act on never
// reaches the ledger.
func TestAFloodOfRequestsIsBounded(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	now := time.Now()
	for i := range 50 {
		pad.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run) VALUES (?, 'go-live', '', 1, ?, ?, 1)",
			"old"+strconv.Itoa(i), terminalDigest(goLive, true, ""), now.Add(-time.Hour).UnixMilli())
	}
	pad.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run) VALUES ('mine', 'go-live', '', 1, ?, ?, 1)", terminalDigest(goLive, true, ""), now.UnixMilli())
	pad.l.mu.Lock()
	err := pad.l.takeTerminalRequests(now)
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "mine"); got != "opened:" {
		t.Fatalf("the owner's tap: %q", got)
	}
	if got := pad.l.chat.scalar(t, "SELECT count(*) FROM terminal_open"); got != strconv.Itoa(terminalPerSync) {
		t.Fatalf("answered %s at once", got)
	}
	s.terminal.mu.Lock()
	entered := len(s.terminal.ledger.seen)
	s.terminal.mu.Unlock()
	if entered != 1 {
		t.Fatalf("the ledger holds %d entries; only the fresh tap belongs there", entered)
	}
}

// Should-fix: a block the pad is no longer shown (its topic dismissed, its
// question answered) cannot be run from a digest the pad kept.
func TestABlockThePadIsNotShownCannotRun(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.topics.mu.Lock()
	if s.topics.state.Snoozes == nil {
		s.topics.state.Snoozes = map[string]snooze{}
	}
	hash := ""
	for _, t := range s.topics.source.Topics {
		if t["id"] == "go-live" {
			hash, _ = t["ask_hash"].(string)
		}
	}
	s.topics.state.Snoozes["go-live"] = snooze{Dismissed: true, Hash: hash}
	s.topics.revision++
	s.topics.mu.Unlock()
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); !strings.Contains(got, "has gone") {
		t.Fatalf("a dismissed topic: %q", got)
	}
	if len(pad.typed()) != 0 {
		t.Fatal("a dismissed topic's block ran")
	}
}

// Blocker: what the topics file says is run, so only the owner may have
// written it: a file, or a folder, that others can write is refused.
func TestATopicsFileOthersCanWriteIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "topics.json")
	if err := os.WriteFile(path, []byte(`{"topics": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var file topicFile
	if err := readShared(path, &file); err != nil {
		t.Fatalf("the owner's own file: %v", err)
	}
	for _, mode := range []os.FileMode{0o664, 0o646} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := readShared(path, &file); err == nil {
			t.Fatalf("a file of mode %o was read", mode)
		}
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := readShared(path, &file); err == nil {
		t.Fatal("a file in a folder anyone can write was read")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Nit (re-review, 2026-12-23): the file is opened once and checked as
	// opened: a link to it, or a pipe in its place, is refused, and a pipe
	// does not hold the read.
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := readShared(link, &file); err == nil {
		t.Fatal("a link to the topics file was read")
	}
	fifo := filepath.Join(dir, "fifo.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := readShared(fifo, &file); err == nil {
		t.Fatal("a pipe was read as the topics file")
	}
}

// Should-fix: a lab session's feed has no server and no file; a tap there
// is looked up among its topics, never panics.
func TestALabFeedPollsWithoutAServer(t *testing.T) {
	if err := (&topicFeed{}).poll(); err != nil {
		t.Fatal(err)
	}
}

// Should-fix (re-review, 2026-12-23): when the Mac has opened a window, the
// block is watched in the same step that it stops being in flight. Before, the
// watch began only when a session wrote the answer, and a second tap between
// the two ran the block again.
func TestNoMomentBetweenOpeningAndWatchingLetsABlockRunTwice(t *testing.T) {
	b := newTerminalBook(func(context.Context, terminalJob) (terminalOpened, error) {
		return terminalOpened{Via: "Terminal", Window: "w"}, nil
	})
	t.Cleanup(b.stop)
	b.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	b.started = func(string) (string, bool) { return terminalModeRun, true }
	now := time.Now()
	block := terminalBlockKey("go-live", "", 1, terminalDigest(goLive, true, ""))
	if why := b.reserve("fold\x00r1", block, true, now); why != "" {
		t.Fatal(why)
	}
	// No session writes the answer (none is open, or it has not synced yet).
	b.finishOpen(context.Background(), "fold", "r1", "go-live", "", 1, "fold\x00r1", block, terminalBlock{Text: goLive, Run: true}, nil)
	if why := b.reserve("fold\x00r2", block, true, now.Add(terminalGap)); !strings.Contains(why, "still running") {
		t.Fatalf("a second tap after the window opened and before its answer was written: %q", why)
	}
}

// Should-fix (re-review, 2026-12-23): after a restart a window is watched
// again with its block, so a second tap on it is refused while it may be
// running; a window whose mode ended the watch (nodir, notrun) or whose request
// is older than the watch is not watched again on every sync.
func TestAResumedWatchKnowsItsBlockAndItsAge(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	now := time.Now()
	hash := terminalDigest(goLive, true, "")
	for _, r := range []struct {
		id, mode string
		at       time.Time
	}{
		{"running", terminalModeRun, now.Add(-30 * time.Second)},
		{"nodir", terminalModeNoDir, now.Add(-30 * time.Second)},
		{"notrun", terminalModeNotRun, now.Add(-30 * time.Second)},
		{"typed-long-ago", terminalModeType, now.Add(-terminalWatch - time.Hour)},
	} {
		pad.l.chat.write(t, "INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', ?)", r.id, r.at.UnixMilli())
		pad.l.chat.write(t, "INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, 'Terminal', '', 0, 0, 0, ?)", r.id, r.mode)
		pad.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run) VALUES (?, 'go-live', '', 1, ?, ?, 1)", r.id, hash, r.at.UnixMilli())
	}
	s.terminal = newTerminalBook(s.terminal.open) // a new process
	s.terminal.wake = s.wakeTerminal
	t.Cleanup(s.terminal.stop)
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	s.terminal.started = func(string) (string, bool) { return terminalModeRun, true }
	pad.l.mu.Lock()
	err := pad.l.resumeTerminal(s.terminal, nil, now)
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s.terminal.mu.Lock()
	var watched []string
	for _, w := range s.terminal.watching {
		watched = append(watched, w.request+"@"+strconv.FormatBool(w.block != ""))
	}
	s.terminal.mu.Unlock()
	if len(watched) != 1 || watched[0] != "running@true" {
		t.Fatalf("watched again: %v", watched)
	}
	pad.ask(t, "again", "go-live", "", 1, hash, now)
	if got := pad.answer(t, "again"); !strings.Contains(got, "still running") {
		t.Fatalf("a tap on a block running before the restart: %q", got)
	}
}

// The pad read "Running" (and "Not in cmux" notes) from the service's guess.
// A command asked to run is only "starting" until its window's shell reports,
// and cmux's "didn't confirm" note goes once the shell has.
func TestNothingIsCalledRunningUntilTheShellSaysSo(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	var mu sync.Mutex
	said := ""
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	s.terminal.started = func(string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return said, said != ""
	}
	read := func() string {
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		return pad.l.chat.scalar(t, "SELECT mode || '|' || note FROM terminal_run WHERE request = 'r1'")
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatal(got)
	}
	if got := read(); got != "starting|" {
		t.Fatalf("before the shell reports: %q", got)
	}
	pad.l.mu.Lock()
	pad.l.chat.write(t, "UPDATE terminal_run SET note = ? WHERE request = 'r1'", terminalUnconfirmed+", so Jevons did not try again.")
	pad.l.mu.Unlock()
	mu.Lock()
	said = terminalModeRun
	mu.Unlock()
	waitUntil(t, "the shell's report was never written", func() bool { return read() == "run|" })
	s.terminal.mu.Lock()
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{Code: 0, At: 3}, true }
	s.terminal.mu.Unlock()
	waitUntilQuiet(t, s.terminal)
}
