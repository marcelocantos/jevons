// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCmux stands in for cmux: it holds workspaces, records every close it is
// asked for, and closes nothing real.
type fakeCmux struct {
	mu     sync.Mutex
	tabs   map[string]cmuxTab
	busy   map[string]string // tty -> program
	closed []string
	looks  int
	down   error
	stuck  error
}

func (c *fakeCmux) executor() *terminalTabs {
	return &terminalTabs{
		look: func(context.Context) (map[string]cmuxTab, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.looks++
			if c.down != nil {
				return nil, c.down
			}
			seen := map[string]cmuxTab{}
			for id, tab := range c.tabs {
				seen[strings.ToUpper(id)] = tab
			}
			return seen, nil
		},
		busy: func(_ context.Context, tty string) (string, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.busy[tty], nil
		},
		close: func(_ context.Context, id string) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.stuck != nil {
				return c.stuck
			}
			c.closed = append(c.closed, id)
			delete(c.tabs, id)
			return nil
		},
	}
}

func (c *fakeCmux) set(id string, change func(*cmuxTab)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tab := c.tabs[id]
	change(&tab)
	c.tabs[id] = tab
}

func (c *fakeCmux) closes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.closed)
}

const (
	tabOurs   = "11111111-2222-4333-8444-555555555555"
	tabOther  = "AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE"
	tabForged = "99999999-8888-4777-8666-555555555555"
)

// closeFixture is a paired device with one workspace on record (request r1,
// made at made) and a cmux that holds it, idle and not selected, beside one
// Jevons has no record of and one that only wears a Jevons mark.
func closeFixture(t *testing.T, made time.Time) (*terminalPad, *Server, *fakeCmux) {
	t.Helper()
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	cmux := &fakeCmux{busy: map[string]string{}, tabs: map[string]cmuxTab{
		tabOurs:   {Mark: cmuxMark(terminalToken("fold", "r1")), Surfaces: 1, TTY: "ttys001"},
		tabOther:  {Surfaces: 1, TTY: "ttys002"},
		tabForged: {Mark: cmuxMark(terminalToken("fold", "r9")), Surfaces: 1, TTY: "ttys003"},
	}}
	s.terminal.tabs = cmux.executor()
	pad.l.chat.write(t, `INSERT INTO terminal_workspace (workspace_id, request, topic_id, part, n, hash, created) VALUES (?, 'r1', 't', 'p', 1, 'h', ?)`, tabOurs, made.UnixMilli())
	return pad, s, cmux
}

func (p *terminalPad) tabFact(t *testing.T) string {
	t.Helper()
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	return p.l.chat.scalar(t, "SELECT (closed IS NOT NULL) || ':' || closed_how FROM terminal_workspace WHERE request = 'r1'")
}

func (p *terminalPad) end(t *testing.T, at time.Time, code int) {
	t.Helper()
	p.l.chat.write(t, `UPDATE terminal_workspace SET ended = ?, code = ? WHERE request = 'r1'`, at.UnixMilli(), code)
}

// A command that exited 0 has its workspace closed two minutes after the
// exit, not before, once, and the close is a fact.
func TestAWorkspaceWhoseCommandSucceededClosesItself(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	ctx := context.Background()
	s.closeTerminalTabs(ctx, t0.Add(30*time.Minute)) // still running
	pad.end(t, t0.Add(40*time.Minute), 0)
	s.closeTerminalTabs(ctx, t0.Add(40*time.Minute+terminalCloseOK-time.Second))
	if got := cmux.closes(); len(got) != 0 {
		t.Fatalf("closed before its time: %v", got)
	}
	if cmux.looks != 0 {
		t.Fatalf("cmux was asked %d times with nothing due", cmux.looks)
	}
	s.closeTerminalTabs(ctx, t0.Add(40*time.Minute+terminalCloseOK))
	if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
		t.Fatalf("closed %v, want only the workspace on record", got)
	}
	if got := pad.tabFact(t); got != "1:closed" {
		t.Fatalf("fact %q", got)
	}
	s.closeTerminalTabs(ctx, t0.Add(48*time.Hour))
	if got := cmux.closes(); len(got) != 1 {
		t.Fatalf("closed again: %v", got)
	}
}

// The selected workspace is left alone, and closed on the pass after it stops
// being selected.
func TestTheSelectedWorkspaceWaitsUntilItLosesFocus(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	pad.end(t, t0, 0)
	cmux.set(tabOurs, func(tab *cmuxTab) { tab.Selected = true })
	s.closeTerminalTabs(context.Background(), t0.Add(10*time.Minute))
	if got := cmux.closes(); len(got) != 0 {
		t.Fatalf("closed the selected workspace: %v", got)
	}
	if got := pad.tabFact(t); got != "0:" {
		t.Fatalf("fact %q", got)
	}
	cmux.set(tabOurs, func(tab *cmuxTab) { tab.Selected = false })
	s.closeTerminalTabs(context.Background(), t0.Add(11*time.Minute))
	if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
		t.Fatalf("closed %v", got)
	}
}

// A failed command's workspace stays for a day, then goes.
func TestAFailedCommandsWorkspaceStaysForADay(t *testing.T) {
	t0 := time.Now().Add(-48 * time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	pad.end(t, t0, 3)
	s.closeTerminalTabs(context.Background(), t0.Add(terminalCloseFailed-time.Minute))
	if got := cmux.closes(); len(got) != 0 {
		t.Fatalf("a failure was closed early: %v", got)
	}
	s.closeTerminalTabs(context.Background(), t0.Add(terminalCloseFailed))
	if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
		t.Fatalf("closed %v", got)
	}
}

// A workspace that never reported an end (typed and never run) is collected a
// day after it was made.
func TestAWorkspaceThatNeverEndedIsCollectedAfterADay(t *testing.T) {
	t0 := time.Now().Add(-48 * time.Hour)
	_, s, cmux := closeFixture(t, t0)
	s.closeTerminalTabs(context.Background(), t0.Add(terminalCloseUnended-time.Minute))
	if got := cmux.closes(); len(got) != 0 {
		t.Fatalf("closed early: %v", got)
	}
	s.closeTerminalTabs(context.Background(), t0.Add(terminalCloseUnended))
	if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
		t.Fatalf("closed %v", got)
	}
}

// Whatever else is due, a workspace is left open when cmux says it is not as
// Jevons left it, and each is closed once that passes.
func TestAWorkspaceTheOwnerIsUsingIsLeftOpen(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(*fakeCmux)
		mend  func(*fakeCmux)
	}{
		"something runs in it": {
			func(c *fakeCmux) { c.busy["ttys001"] = "vim" },
			func(c *fakeCmux) { delete(c.busy, "ttys001") }},
		"the owner split it": {
			func(c *fakeCmux) { c.set(tabOurs, func(tab *cmuxTab) { tab.Surfaces, tab.TTY = 2, "" }) },
			func(c *fakeCmux) { c.set(tabOurs, func(tab *cmuxTab) { tab.Surfaces, tab.TTY = 1, "ttys001" }) }},
		"its mark was changed": {
			func(c *fakeCmux) { c.set(tabOurs, func(tab *cmuxTab) { tab.Mark = "mine now" }) },
			func(c *fakeCmux) {
				c.set(tabOurs, func(tab *cmuxTab) { tab.Mark = cmuxMark(terminalToken("fold", "r1")) })
			}},
		"cmux will not close it": {
			func(c *fakeCmux) { c.stuck = errors.New("no") },
			func(c *fakeCmux) { c.stuck = nil }},
		"cmux cannot be asked": {
			func(c *fakeCmux) { c.down = errors.New("No live cmux socket") },
			func(c *fakeCmux) { c.down = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			t0 := time.Now().Add(-time.Hour)
			pad, s, cmux := closeFixture(t, t0)
			pad.end(t, t0, 0)
			c.spoil(cmux)
			s.closeTerminalTabs(context.Background(), t0.Add(10*time.Minute))
			if got := cmux.closes(); len(got) != 0 {
				t.Fatalf("closed %v", got)
			}
			if got := pad.tabFact(t); got != "0:" {
				t.Fatalf("fact %q", got)
			}
			c.mend(cmux)
			s.closeTerminalTabs(context.Background(), t0.Add(11*time.Minute))
			if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
				t.Fatalf("closed %v once it could be", got)
			}
		})
	}
}

// A workspace the owner already closed is recorded as gone and cmux is not
// asked to close anything.
func TestAWorkspaceAlreadyGoneIsRecordedNotClosed(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	pad.end(t, t0, 0)
	cmux.mu.Lock()
	delete(cmux.tabs, tabOurs)
	cmux.mu.Unlock()
	s.closeTerminalTabs(context.Background(), t0.Add(10*time.Minute))
	if got := cmux.closes(); len(got) != 0 {
		t.Fatalf("closed %v", got)
	}
	if got := pad.tabFact(t); got != "1:gone" {
		t.Fatalf("fact %q", got)
	}
}

// The policy is in the facts: a process that starts after the command ended,
// with a new book that has seen nothing, closes the workspace.
func TestClosingResumesAfterARestart(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	pad.end(t, t0, 0)
	s.terminal.stop()
	next := newTerminalBook(nil)
	next.tabs = cmux.executor()
	s.terminal = next
	s.closeTerminalTabs(context.Background(), t0.Add(10*time.Minute))
	if got := cmux.closes(); !slices.Equal(got, []string{tabOurs}) {
		t.Fatalf("closed %v", got)
	}
	if got := pad.tabFact(t); got != "1:closed" {
		t.Fatalf("fact %q", got)
	}
}

// The watch started with the service does the same on its own clock. The
// test waits for cmux to be told, then for the watch to stop: a pass that has
// closed a workspace writes the fact before it looks at whether to stop.
func TestTheWatchClosesWhatIsDue(t *testing.T) {
	was := terminalClosePoll
	terminalClosePoll = time.Millisecond
	t.Cleanup(func() { terminalClosePoll = was })
	t0 := time.Now().Add(-time.Hour)
	pad, s, cmux := closeFixture(t, t0)
	pad.end(t, t0, 0)
	told := make(chan string, 1)
	tabs := cmux.executor()
	shut := tabs.close
	tabs.close = func(ctx context.Context, id string) error {
		err := shut(ctx, id)
		told <- id
		return err
	}
	s.terminal.tabs = tabs
	s.watchTerminalTabs()
	timer := time.NewTimer(patience)
	defer timer.Stop()
	select {
	case id := <-told:
		if id != tabOurs {
			t.Fatalf("closed %s", id)
		}
	case <-timer.C:
		t.Fatal("the watch never closed the workspace")
	}
	s.terminal.stop()
	if got := pad.tabFact(t); got != "1:closed" {
		t.Fatalf("fact %q", got)
	}
}

// Old rows go; a workspace still open and recent stays on record.
func TestOldWorkspaceRowsAreForgotten(t *testing.T) {
	now := time.Now()
	pad, _, _ := closeFixture(t, now.Add(-time.Hour))
	old := now.Add(-terminalKeep - time.Hour).UnixMilli()
	pad.l.chat.write(t, `INSERT INTO terminal_workspace (workspace_id, request, topic_id, part, n, hash, created, closed, closed_how) VALUES ('w2', 'r2', 't', 'p', 1, 'h', ?, ?, 'closed')`, old, old)
	pad.l.chat.write(t, `INSERT INTO terminal_workspace (workspace_id, request, topic_id, part, n, hash, created) VALUES ('w3', 'r3', 't', 'p', 1, 'h', ?)`, old)
	pad.l.mu.Lock()
	defer pad.l.mu.Unlock()
	if err := pad.l.forgetClosedTabs(now); err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.scalar(t, "SELECT group_concat(request) FROM terminal_workspace"); got != "r1" {
		t.Fatalf("rows left: %q", got)
	}
}

// cmux's own words, as it gave them on 2026-12-25 (trimmed to the fields read).
func TestCmuxTreeIsReadAsItIsGiven(t *testing.T) {
	const tree = `{"active":{"workspace_id":"89D8FC8A-FE73-4DBE-86F2-59E8B445CC56"},"windows":[{"id":"F281084F-6B35-40DA-A4C1-AE82AE2CA35A","selected_workspace_id":"89D8FC8A-FE73-4DBE-86F2-59E8B445CC56","workspaces":[
{"active":false,"selected":false,"description":"Opened by Jevons (1954e989d947)","id":"DAC1AFE7-6379-4525-824D-4018F56786C9","panes":[{"surfaces":[{"type":"terminal","tty":"ttys010"}]}]},
{"active":true,"selected":true,"description":null,"id":"89D8FC8A-FE73-4DBE-86F2-59E8B445CC56","panes":[{"surfaces":[{"type":"terminal","tty":"ttys005"}]}]},
{"active":false,"selected":false,"description":null,"id":"6355140b-d02c-4e72-8feb-ba97378ba9ff","panes":[{"surfaces":[{"type":"terminal","tty":"ttys007"}]},{"surfaces":[{"type":"browser","tty":null}]}]}]}]}`
	seen, err := parseCmuxTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]cmuxTab{
		"DAC1AFE7-6379-4525-824D-4018F56786C9": {Mark: "Opened by Jevons (1954e989d947)", Surfaces: 1, TTY: "ttys010"},
		"89D8FC8A-FE73-4DBE-86F2-59E8B445CC56": {Selected: true, Surfaces: 1, TTY: "ttys005"},
		"6355140B-D02C-4E72-8FEB-BA97378BA9FF": {Surfaces: 2},
	}
	if len(seen) != len(want) {
		t.Fatalf("read %v", seen)
	}
	for id, tab := range want {
		if seen[id] != tab {
			t.Errorf("%s: read %+v, want %+v", id, seen[id], tab)
		}
	}
	// Selected by the window's word alone.
	if seen, _ := parseCmuxTree(`{"windows":[{"selected_workspace_id":"a","workspaces":[{"id":"A"}]}]}`); !seen["A"].Selected {
		t.Error("the window's selected workspace was not read as selected")
	}
	// Nothing that is not a list of windows is "no workspaces".
	for _, bad := range []string{``, `{}`, `{"windows":[]}`, `Error: nope`, `{"windows":[{"workspaces":[{"id":""}]}]}`} {
		if seen, err := parseCmuxTree(bad); err == nil {
			t.Errorf("%q was read as %v", bad, seen)
		}
	}
}

func TestOnlyAShellAtRestCountsAsIdle(t *testing.T) {
	const idle = `Ss   /usr/bin/login
S+   -/bin/zsh
S    -/bin/zsh
S    /Users/owner/.cache/gitstatus/gitstatusd-darwin-arm64
Z    <defunct>
`
	if got := ttyRunning(idle); got != "" {
		t.Fatalf("an idle prompt read as running %q", got)
	}
	for ps, want := range map[string]string{
		idle + "S+   /usr/bin/vim\n":                           "vim",
		idle + "S    sleep\n":                                  "sleep",
		idle + "S+   /Applications/A B.app/Contents/MacOS/x\n": "x",
		"S+   -bash\n":                                         "bash",
	} {
		if got := ttyRunning(ps); got != want {
			t.Errorf("read %q, want %q, in:\n%s", got, want, ps)
		}
	}
}
