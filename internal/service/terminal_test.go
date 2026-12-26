// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const terminalRequestDDL = `CREATE TABLE terminal_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  topic_id TEXT NOT NULL,
  part TEXT NOT NULL,
  n INTEGER NOT NULL,
  hash TEXT NOT NULL,
  at INTEGER NOT NULL,
  run INTEGER NOT NULL DEFAULT 0,
  challenge TEXT NOT NULL DEFAULT '',
  signature TEXT NOT NULL DEFAULT ''
);`

func TestFencedBlocksAreNumberedAsThePadNumbersThem(t *testing.T) {
	text := "Intro\n\n```\ncd ~/work\nmake\n```\n\nThen:\n\n  ```bash \r\necho one\r\n```\n```json\n{}\n```\n```\nunclosed"
	got := fencedBlocks(text)
	want := []fencedBlock{
		{N: 1, Lang: "", Text: "cd ~/work\nmake", Closed: true},
		{N: 2, Lang: "bash", Text: "echo one", Closed: true},
		{N: 3, Lang: "json", Text: "{}", Closed: true},
		{N: 4, Lang: "", Text: "unclosed", Closed: false},
	}
	if len(got) != len(want) {
		t.Fatalf("blocks: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("block %d: %+v, want %+v", i+1, got[i], want[i])
		}
	}
	blocks := topicTerminalBlocks(record{"id": "t", "detail": text})
	if len(blocks) != 2 || blocks[0].N != 1 || blocks[1].N != 2 {
		t.Fatalf("only the closed shell blocks can be opened: %+v", blocks)
	}
}

// Nothing typed or pasted may act on its own, or show as something it is
// not: the words reach the Terminal only if every character is what it looks
// like and none is a control but a line break or a tab.
func TestTerminalWordsThatCouldActOrHideAreRefused(t *testing.T) {
	for _, ok := range []string{"ls -la", "cd ~/x && \\\n  make\tgo", "echo 'héllo' # ✓", "sudo make install"} {
		if p := terminalProblem(ok); p != "" {
			t.Errorf("%q refused: %s", ok, p)
		}
	}
	for name, bad := range map[string]string{
		"carriage return":      "ls\rrm -rf ~",
		"escape":               "ls\x1b[201~rm -rf ~",
		"bracketed paste end":  "echo \x1b[201~",
		"nul":                  "ls\x00",
		"delete":               "ls\x7f",
		"C1 CSI":               "ls\u009b201~",
		"bidi override":        "echo \u202Etxt.exe",
		"bidi isolate":         "echo \u2066x\u2069",
		"zero width space":     "rm\u200b -rf",
		"byte order mark":      "\ufeffls",
		"line separator":       "ls\u2028rm",
		"no-break space":       "rm\u00a0-rf",
		"invalid UTF-8":        "ls \xff",
		"empty":                " \n\t",
		"too long":             strings.Repeat("x", terminalMaxBytes+1),
		"too many lines":       strings.Repeat("ls\n", terminalMaxLines) + "ls",
		"vertical tab":         "ls\vrm",
		"form feed":            "ls\frm",
		"backspace to conceal": "rm -rf ~\b\b\b\b\b\b\b\bls      ",
	} {
		if terminalProblem(bad) == "" {
			t.Errorf("%s: %q accepted", name, bad)
		}
	}
}

type terminalPad struct {
	l      *session
	opened *[]string
	jobs   *[]terminalJob
	mu     *sync.Mutex
	// finger is the pad's step-up key, enrolled for its device: ask signs
	// each tap with it, as the pad's host does after a fingerprint.
	finger *stepUpFinger
}

// terminalFixture is a service whose topic file holds a command, with one
// allowed pad. open is the Mac's part; it records what it was asked to type.
func terminalFixture(t *testing.T, topics []record, allowed []string, device string, fail error) (*terminalPad, *Server) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "topics.json")
	if err := save(path, record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
	s := &Server{config: Config{Topics: path, TerminalDevices: allowed}, registry: Registry{Root: home}, sessions: map[string]*session{}}
	var mu sync.Mutex
	var opened []string
	var jobs []terminalJob
	s.terminal = newTerminalBook(func(_ context.Context, job terminalJob) (terminalOpened, error) {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, job.Text)
		jobs = append(jobs, job)
		return terminalOpened{Via: "cmux", Window: "workspace:7"}, fail
	})
	l := &session{
		user:   &personal{service: s, dev: Device{ID: device, Chat: true}},
		chat:   clientLink(t, chatDDL, true),
		device: clientLink(t, deviceDDL+"\n"+terminalRequestDDL, false),
	}
	l.feed = &topicFeed{server: s}
	s.topics = l.feed
	s.sessions[device] = l
	s.terminal.wake = s.wakeTerminal
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	// Every device of the fixture is enrolled to approve with a fingerprint.
	finger := newStepUpFinger(t)
	s.stepup, _ = openStepUpBook("", func(string) bool { return true }, func(id string) string { return id })
	s.stepup.policy = testAttestPolicy()
	s.stepup.offer(device, finger.offer(attestKey{challenge: s.stepup.view(device).ask}))
	// The Mac's part runs on the book's own goroutines, which write into the
	// session's databases: they are stopped and waited for before the links
	// close (background). Registered last, so it runs first. The book a test
	// swaps in for "a new process" is the one stopped; the one it replaced
	// has finished by then.
	first := s.terminal
	t.Cleanup(func() {
		first.stop()
		s.terminal.stop()
	})
	return &terminalPad{l: l, opened: &opened, jobs: &jobs, mu: &mu, finger: finger}, s
}

// ask writes the pad's request at its time at, and the service reads it at
// at too unless the pad's clock is off (skew: how far the Mac's is behind).
func (p *terminalPad) ask(t *testing.T, id, topic, part string, n int, hash string, at time.Time, skew ...time.Duration) {
	t.Helper()
	// The pad says its button runs the command: the service runs it only
	// when the topic file says so too.
	// And the owner's fingerprint is on the tap: the challenge the pad makes
	// from the block as the service offered it, signed by its enrolled key.
	challenge, signature := p.approve(id, topic, part, n, hash, at)
	p.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run, challenge, signature) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)", id, topic, part, n, hash, at.UnixMilli(), challenge, signature)
	now := at
	for _, d := range skew {
		now = now.Add(-d)
	}
	p.l.mu.Lock()
	err := p.l.takeTerminalRequests(now)
	p.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

// approve is the pad's fingerprint approval of a tap on the block: its
// challenge and signature. A block the pad was not offered has no prompt to
// copy, and gets one that will not verify.
func (p *terminalPad) approve(id, topic, part string, n int, hash string, at time.Time) (string, string) {
	prompt := "Run on the Mac: a block this pad was not offered"
	var detail []StepUpLine
	// The pad copies the prompt and the command it draws from the block as
	// the service offers it now.
	p.l.mu.Lock()
	_ = p.l.loadTopics()
	topics := p.l.topics
	p.l.mu.Unlock()
	for _, tp := range topics {
		for _, b := range topicTerminalBlocks(tp) {
			if b.Topic == topic && b.Part == part && b.N == n {
				prompt, detail = b.Prompt, b.Detail
			}
		}
	}
	c := StepUpChallenge{Action: stepUpRunOnMac, Subject: hash, Summary: prompt, Detail: stepUpDetailDigest(detail), Nonce: id, Expires: at.Add(time.Minute).UnixMilli()}
	if c.valid() != nil {
		return "", "" // an id or digest no pad would write: the tap is unsigned
	}
	return c.Text(), p.finger.sign(c.Text())
}

// answer waits for the Mac's answer to the request, as the pad would read it.
func (p *terminalPad) answer(t *testing.T, id string) string {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		p.l.mu.Lock()
		var got string
		for r := range p.l.chat.db.Rows("SELECT state || ':' || problem FROM terminal_open WHERE request = ?", id) {
			got = r.Text(0)
		}
		p.l.mu.Unlock()
		if (got != "" && !strings.HasPrefix(got, "opening")) || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *terminalPad) typed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), *p.opened...)
}

const goLive = "cd ~/work/github.com/canticode/storetool\nuv run python tools/go_live.py --tenant gamea2"

func goLiveTopics() []record {
	return []record{
		{"id": "go-live", "title": "Go live", "state": "waiting_on_owner", "ask": "Ready?",
			"detail": "**In Terminal:**\n\n```sh\n" + goLive + "\n```\n\nAnd the config:\n\n```json\n{\"a\": 1}\n```",
			"asks":   []any{record{"id": "q1", "ask": "Installed?", "detail": "```zsh\nbrew install jq\n```", "options": []any{record{"label": "Yes", "send": "Yes"}}}}},
		{"id": "plain", "title": "Plain", "state": "in_progress", "detail": "Nothing to run."},
	}
}

// The words typed on the Mac are the topic file's, found by the block's
// number and checked against the digest the pad was shown; the pad never
// sends words. An allowed pad is offered every shell block, and only those.
func TestOpenOnMacTypesTheTopicFilesWordsOnly(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	if got := strings.Join(pad.l.chat.column(t, "SELECT topic_id || '/' || part || '/' || n FROM terminal_block ORDER BY topic_id, part, n"), ","); got != "go-live//1,go-live/q1/1" {
		t.Fatalf("blocks offered: %s", got)
	}
	if got := pad.l.chat.scalar(t, "SELECT text FROM terminal_block WHERE topic_id='go-live' AND part=''"); got != goLive {
		t.Fatalf("block text %q", got)
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatalf("answer %q", got)
	}
	pad.ask(t, "r2", "go-live", "q1", 1, terminalDigest("brew install jq", true, ""), time.Now().Add(3*time.Second))
	if got := pad.answer(t, "r2"); got != "opened:" {
		t.Fatalf("question block: %q", got)
	}
	if got := pad.typed(); len(got) != 2 || got[0] != goLive || got[1] != "brew install jq" {
		t.Fatalf("typed %q", got)
	}
	// A sync with nothing new acts on nothing, and the answers stand.
	pad.l.mu.Lock()
	if err := pad.l.takeTerminalRequests(time.Now()); err != nil {
		t.Fatal(err)
	}
	pad.l.mu.Unlock()
	if got := pad.typed(); len(got) != 2 {
		t.Fatalf("a request was acted on twice: %q", got)
	}
}

func TestOpenOnMacRefusesWhatItCannotVouchFor(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	now := time.Now()
	cases := []struct {
		id, topic, part string
		n               int
		hash            string
		skew            time.Duration
		want            string
	}{
		{"changed", "go-live", "", 1, terminalDigest("rm -rf ~", true, ""), 0, "has changed"},
		{"json", "go-live", "", 2, terminalDigest(`{"a": 1}`, true, ""), 0, "can't be opened"},
		{"gone", "nowhere", "", 1, terminalDigest(goLive, true, ""), 0, "has gone"},
		{"context", "context:pad/x", "", 1, terminalDigest(goLive, true, ""), 0, "That card's commands can't be run on the Mac"},
		{"old", "go-live", "", 1, terminalDigest(goLive, true, ""), -2 * time.Minute, "too old"},
		{"ahead", "go-live", "", 1, terminalDigest(goLive, true, ""), 2 * time.Minute, "dated ahead of the Mac's clock"},
		{"far ahead", "go-live", "", 1, terminalDigest(goLive, true, ""), 24 * time.Hour, "dated ahead of the Mac's clock"},
		{"zero", "go-live", "", 0, terminalDigest(goLive, true, ""), 0, "not understood"},
		{"short hash", "go-live", "", 1, "abc", 0, "not understood"},
	}
	for i, c := range cases {
		pad.ask(t, c.id, c.topic, c.part, c.n, c.hash, now.Add(time.Duration(i)*terminalGap), c.skew)
		if got := pad.answer(t, c.id); !strings.HasPrefix(got, "refused:") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want a refusal saying %q", c.id, got, c.want)
		}
	}
	if got := pad.typed(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
	// A request dated a little ahead is remembered, so it cannot run when its
	// time comes; one dated far ahead is refused with no line in the ledger.
	ledger := pad.l.terminalBook().ledger
	if _, ok := ledger.seen[terminalToken("fold", "ahead")]; !ok {
		t.Error("a request dated a little ahead was not remembered")
	}
	if _, ok := ledger.seen[terminalToken("fold", "far ahead")]; ok {
		t.Error("a request dated far ahead was entered in the ledger")
	}
}

// A device not named in terminal_devices is offered no block, and a request
// it writes anyway opens nothing.
func TestOpenOnMacIsOnlyForTheNamedDevices(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "stranger", nil)
	if got := pad.l.chat.column(t, "SELECT n FROM terminal_block"); len(got) != 0 {
		t.Fatalf("a device not named was offered %v", got)
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); !strings.Contains(got, "off for this device") {
		t.Fatalf("answer %q", got)
	}
	if got := pad.typed(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
}

func TestOpenOnMacIsRateLimited(t *testing.T) {
	pad, _ := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	hash := terminalDigest(goLive, true, "")
	pad.ask(t, "a", "go-live", "", 1, hash, time.Now())
	pad.ask(t, "b", "go-live", "q1", 1, terminalDigest("brew install jq", true, ""), time.Now())
	if got := pad.answer(t, "b"); !strings.Contains(got, "a moment ago") {
		t.Fatalf("second tap at once: %q", got)
	}
	if got := pad.answer(t, "a"); got != "opened:" {
		t.Fatalf("first tap: %q", got)
	}
	book := pad.l.terminalBook()
	start := time.Now()
	book.mu.Lock()
	book.opened = nil
	book.mu.Unlock()
	for i := range terminalBurst {
		if p := book.reserve("r"+strconv.Itoa(i), "", false, start.Add(time.Duration(i)*terminalGap)); p != "" {
			t.Fatalf("window %d refused: %s", i+1, p)
		}
	}
	if p := book.reserve("late", "", false, start.Add(terminalBurst*terminalGap)); p == "" {
		t.Fatal("more than the burst admitted")
	}
	if p := book.reserve("later", "", false, start.Add(terminalWindow+terminalBurst*terminalGap)); p != "" {
		t.Fatalf("still refused after the window: %s", p)
	}
}

// The Mac's failure is the owner's to read, and a request the service had
// begun when it stopped is refused by the next process, never run again.
func TestOpenOnMacFailuresAreToldAndNeverRetried(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", errors.New("cmux didn't respond; tap to try again."))
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "refused:cmux didn't respond; tap to try again." {
		t.Fatalf("answer %q", got)
	}
	// As if the service stopped between "opening" and the Mac's answer.
	pad.l.chat.write(t, "INSERT INTO terminal_open (request, state, problem, at) VALUES ('r2', 'opening', '', 1)")
	pad.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at) VALUES ('r2', 'go-live', '', 1, ?, ?)", terminalDigest(goLive, true, ""), time.Now().UnixMilli())
	s.terminal = newTerminalBook(s.terminal.open) // a new process
	before := len(pad.typed())
	pad.l.mu.Lock()
	err := pad.l.takeTerminalRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "r2"); !strings.Contains(got, "restarted before the Mac answered") {
		t.Fatalf("interrupted: %q", got)
	}
	if len(pad.typed()) != before {
		t.Fatal("an interrupted request was run again")
	}
	// The pad drops its old requests; their answers go with them.
	pad.l.device.write(t, "DELETE FROM terminal_request")
	pad.l.mu.Lock()
	err = pad.l.takeTerminalRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.column(t, "SELECT request FROM terminal_open"); len(got) != 0 {
		t.Fatalf("answers kept: %v", got)
	}
}

func TestTerminalLogNameCapsWhatADeviceWrote(t *testing.T) {
	if got := terminalLogName("go-live"); got != "go-live" {
		t.Errorf("short name changed: %q", got)
	}
	long := strings.Repeat("é", 5000)
	if got := terminalLogName(long); len([]rune(got)) > 70 {
		t.Errorf("long name kept %d runes", len([]rune(got)))
	}
}

// The owner presses Return in the window, so the service learns how the command
// ended only from the window's own note of it, and writes it as a fact keyed by
// the request: where it opened, and, once it has ended, its status and time.
// The words and the output are never in it.
func TestOpenOnMacReportsHowTheCommandEnded(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	var mu sync.Mutex
	ends := map[string]terminalEnd{}
	s.terminal.ended = func(token string) (terminalEnd, bool) {
		mu.Lock()
		defer mu.Unlock()
		e, ok := ends[token]
		delete(ends, token)
		return e, ok
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	if got := pad.answer(t, "r1"); got != "opened:" {
		t.Fatalf("answer %q", got)
	}
	run := func() string {
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		var got string
		for r := range pad.l.chat.db.Rows("SELECT via || '|' || note || '|' || ended || '|' || code || '|' || took FROM terminal_run WHERE request = 'r1'") {
			got = r.Text(0)
		}
		return got
	}
	if got := run(); got != "cmux||0|0|0" {
		t.Fatalf("a window not yet run: %q", got)
	}
	mu.Lock()
	ends[terminalToken("fold", "r1")] = terminalEnd{Code: 3, Took: 1250, At: 777}
	mu.Unlock()
	deadline := time.Now().Add(patience)
	for run() != "cmux||777|3|1250" {
		if time.Now().After(deadline) {
			t.Fatalf("the end was never written: %q", run())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTypedShellCompletionSurvivesRequestRemoval(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	topics := []record{{"id": "install", "title": "Install", "detail": "```sh type-only\nprintf ready\n```\n\n```console\noutput\n```"}}
	pad, s := terminalFixture(t, topics, []string{"fold"}, "fold", nil)
	store, err := openPresence(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.terminal.stop(); _ = store.close() })
	if err := s.topics.followStore(store); err != nil {
		t.Fatal(err)
	}
	s.store = store
	s.terminal.store = store
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{}, false }
	pad.ask(t, "typed", "install", "", 1, terminalDigest("printf ready", false, ""), time.Now())
	if got := pad.answer(t, "typed"); got != "opened:" {
		t.Fatalf("answer %q", got)
	}
	s.terminal.stop()
	s.terminal = newTerminalBook(s.terminal.open)
	s.terminal.store, s.terminal.wake = store, s.wakeTerminal
	s.terminal.ended = func(string) (terminalEnd, bool) { return terminalEnd{At: 1000, Code: 0}, true }
	pad.l.mu.Lock()
	pad.l.device.write(t, "DELETE FROM terminal_request WHERE id='typed'")
	err = pad.l.takeTerminalRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the resumed shell completion reached the shared store", func() bool {
		pad.l.mu.Lock()
		defer pad.l.mu.Unlock()
		if err := pad.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		return slices.Equal(pad.l.chat.column(t, "SELECT n || ':' || done FROM terminal_command WHERE topic_id='install' ORDER BY n"), []string{"1:1"})
	})
}

// A service that restarts between the window and the command's end still hears
// of the end; and a pad that drops the request takes its run with it.
func TestOpenOnMacWatchesForAnEndAfterARestart(t *testing.T) {
	old := terminalPoll
	terminalPoll = 10 * time.Millisecond
	t.Cleanup(func() { terminalPoll = old })
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	pad.l.chat.write(t, "INSERT INTO terminal_open (request, state, problem, at) VALUES ('r9', 'opened', '', 1)")
	pad.l.chat.write(t, "INSERT INTO terminal_run (request, via, note, ended, code, took) VALUES ('r9', 'Terminal', 'cmux isn''t running.', 0, 0, 0)")
	pad.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at) VALUES ('r9', 'go-live', '', 1, ?, ?)", terminalDigest(goLive, true, ""), time.Now().UnixMilli())
	var once sync.Once
	s.terminal = newTerminalBook(s.terminal.open) // a new process
	s.terminal.wake = s.wakeTerminal
	s.terminal.ended = func(token string) (terminalEnd, bool) {
		if token != terminalToken("fold", "r9") {
			return terminalEnd{}, false
		}
		var e terminalEnd
		var ok bool
		once.Do(func() { e, ok = terminalEnd{Code: 0, Took: 40, At: 5}, true })
		return e, ok
	}
	pad.l.mu.Lock()
	err := pad.l.takeTerminalRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(patience)
	for {
		pad.l.mu.Lock()
		got := pad.l.chat.scalar(t, "SELECT via || '|' || note || '|' || ended || '|' || code FROM terminal_run WHERE request = 'r9'")
		pad.l.mu.Unlock()
		if got == "Terminal|cmux isn't running.|5|0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	pad.l.device.write(t, "DELETE FROM terminal_request")
	pad.l.mu.Lock()
	err = pad.l.takeTerminalRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.column(t, "SELECT request FROM terminal_run"); len(got) != 0 {
		t.Fatalf("runs kept: %v", got)
	}
}

// Where the window opens and what it is called come from the topic file's own
// topic, are checked, and are never typed. A repo the topic names that is not
// a folder in the owner's home, symlinks followed, is an error: the command is
// never run elsewhere in its place.
func TestTerminalWorkDirAndNameComeFromTheTopicOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(real, "work", "github.com", "org", "app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "work", "github.com", "org", "has space"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	// A link inside home that leads out of it.
	if err := os.Symlink(outside, filepath.Join(home, "work", "github.com", "org", "away")); err != nil {
		t.Fatal(err)
	}
	for repoName, want := range map[string]string{
		"org/app":                       repo,
		"github.com/org/app":            repo, // the form live topics write
		"github.com/github.com/org/app": "error",
		repo:                            repo,
		"":                              "",
		"org/nothing":                   "error",
		outside:                         "error",
		"../../etc":                     "error",
		home:                            "error",
		"org/away":                      "error",
		"org/has space":                 "error",
	} {
		got, err := terminalWorkDir(repoName)
		if want == "error" {
			if err == nil || got != "" {
				t.Errorf("terminalWorkDir(%q) = %q, %v; want an error", repoName, got, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("terminalWorkDir(%q) = %q, %v; want %q", repoName, got, err, want)
		}
	}
	if got := terminalWorkName("Go live\x1b[2J \u202eneat"); strings.ContainsAny(got, "\x1b\u202e") || !strings.HasPrefix(got, "Jevons · Go live") {
		t.Errorf("name %q", got)
	}
	if got := terminalWorkName(strings.Repeat("é", 500)); len([]rune(got)) > 60 {
		t.Errorf("long name kept %d runes", len([]rune(got)))
	}
	if got := terminalWorkName(" \x01 "); got != "Jevons" {
		t.Errorf("empty name %q", got)
	}
}

// Blocker 2 (re-review, 2026-12-23): live topics write github.com/org/name,
// which was joined under ~/work/github.com twice. The forms a repo may take
// are one table, testdata/terminal-repo-forms.json, which the Overseer's record
// tool checks its own reading against (it keeps a copy, and fails when the two
// differ), so what the tool lets the Overseer write the service can open.
func TestTerminalRepoFormsAreTheSharedTable(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "terminal-repo-forms.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			Repo      string  `json:"repo"`
			UnderWork *string `json:"under_work"`
			Absolute  bool    `json:"absolute"`
			Refused   bool    `json:"refused"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &table); err != nil || len(table.Cases) == 0 {
		t.Fatalf("the table: %v", err)
	}
	for _, c := range table.Cases {
		under, abs, problem := terminalRepoPath(c.Repo)
		switch {
		case c.Refused:
			if problem == "" || !strings.Contains(problem, "github.com/org/name") {
				t.Errorf("%q: accepted (%q %v), or refused without saying what to write: %q", c.Repo, under, abs, problem)
			}
		case c.Absolute:
			if problem != "" || !abs {
				t.Errorf("%q: %q %v %q, want a full path", c.Repo, under, abs, problem)
			}
		case c.UnderWork != nil:
			if problem != "" || abs || under != *c.UnderWork {
				t.Errorf("%q: %q %v %q, want ~/work/%s", c.Repo, under, abs, problem, *c.UnderWork)
			}
		default:
			t.Errorf("%q: the case says nothing", c.Repo)
		}
	}
}

func TestReadTerminalEndTakesTheNoteOnce(t *testing.T) {
	dir := t.TempDir()
	token := terminalToken("fold", "r1")
	if _, ok := readTerminalEnd(dir, token); ok {
		t.Fatal("an end before there was one")
	}
	if err := os.WriteFile(filepath.Join(dir, terminalDoneName(token)), []byte("2 100.5 103.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, ok := readTerminalEnd(dir, token)
	if !ok || e.Code != 2 || e.Took != 2750 {
		t.Fatalf("end %+v %v", e, ok)
	}
	if _, ok := readTerminalEnd(dir, token); ok {
		t.Fatal("an end read twice")
	}
	if err := os.WriteFile(filepath.Join(dir, terminalDoneName(token)), []byte("not a note"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readTerminalEnd(dir, token); ok {
		t.Fatal("a malformed note was believed")
	}
	if a, b := terminalToken("fold", "r1"), terminalToken("pippa", "r1"); a == b || len(a) != 32 {
		t.Fatalf("tokens %q %q", a, b)
	}
}

func TestTerminalCompletionRetriesAfterStoreFailure(t *testing.T) {
	t.Parallel()
	store, err := openPresence(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.close() })
	book := newTerminalBook(nil)
	book.store = store
	now := time.Now()
	w := terminalWatching{
		device: "fold", request: "typed", token: terminalToken("fold", "typed"),
		block: "install\x00\x00" + terminalOccurrencePrefix + "1\x00hash", since: now,
	}
	book.watching[w.device+"\x00"+w.request] = w
	consumed := false
	book.ended = func(string) (terminalEnd, bool) {
		return terminalEnd{Code: 0, At: now.UnixMilli()}, !consumed
	}
	book.consumeEnd = func(string) { consumed = true }
	l := &session{chat: clientLink(t, chatDDL, true)}
	l.chat.write(t, "INSERT INTO terminal_run (request, via, note, ended, code, took) VALUES (?, 'cmux', '', 0, 0, 0)", w.request)
	padResult := func(query string) string { return l.chat.scalar(t, query) }
	if err := store.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if book.pollOnce(func() time.Time { return now }) {
		t.Error("polling stopped after a failed completion save")
	}
	if err := l.writeTerminalEnds(book, w.device); err != nil {
		t.Fatal(err)
	}
	if got := padResult("SELECT ended || ':' || completion_problem FROM terminal_run WHERE request = 'typed'"); !strings.HasPrefix(got, strconv.FormatInt(now.UnixMilli(), 10)+":Jevons couldn't save Done") {
		t.Errorf("the requesting pad was not told how its command ended: %q", got)
	}
	if consumed {
		t.Error("the shell's completion note was removed before the shared save")
	}
	if err := store.db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	if !book.pollOnce(func() time.Time { return now.Add(terminalPoll) }) {
		t.Error("polling kept going after the completion was saved")
	}
	if err := l.writeTerminalEnds(book, w.device); err != nil {
		t.Fatal(err)
	}
	if got := padResult("SELECT ended || ':' || completion_problem FROM terminal_run WHERE request = 'typed'"); got != strconv.FormatInt(now.UnixMilli(), 10)+":" || !consumed {
		t.Errorf("the requesting pad was not told saving recovered, or the shell note was kept: row %q, consumed %t", got, consumed)
	}
	var saved bool
	for row := range store.db.Rows("SELECT topic_id FROM terminal_block_completion") {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		saved = row.Text(0) == "install"
	}
	if !saved {
		t.Fatal("the next poll did not record the successful completion")
	}
}
