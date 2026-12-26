// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"time"
)

// Closing the cmux workspaces Run on Mac opened (docs/design/open-on-mac.md,
// "Closing its workspaces"). A workspace is closed only on the facts in
// terminal_workspace: its UUID as cmux returned it at create, how its command
// ended and when, and whether it has been closed. Nothing is timed in memory,
// so a service that restarts takes the policy up where it was.
//
//   - Its command exited 0: closed terminalCloseOK after the exit.
//   - Its command failed: left for the owner to read, closed
//     terminalCloseFailed after the exit.
//   - No end was ever reported (only typed and never run, held, the window
//     could not be set up): closed terminalCloseUnended after it was made.
//
// And then only when cmux says, at that moment, that it is still what Jevons
// left: it carries the request's mark, it is not the selected workspace of any
// window, it holds the one terminal it was made with, and nothing but the
// shell runs in that terminal. Any of those failing leaves it open and it is
// asked about again on the next pass. A workspace with no row here is never
// closed, whatever it is called.
const (
	terminalCloseOK      = 2 * time.Minute
	terminalCloseFailed  = 24 * time.Hour
	terminalCloseUnended = terminalWatch
	// terminalClosePass bounds one pass's talk with cmux: room for its list
	// asked twice (cmuxStep) and the closes.
	terminalClosePass = 2 * time.Minute
)

// terminalClosePoll is how often the facts are read for a workspace that is
// due. A pass with none due asks cmux nothing. While a due workspace stays open
// (the owner is looking at it, say) cmux is asked less often, down to once in
// terminalCloseSlow polls: it is the owner's terminal, and slow to answer when
// the Mac is busy.
var terminalClosePoll = 15 * time.Second

const terminalCloseSlow = 4

// What became of a workspace (terminal_workspace.closed_how): Jevons closed
// it, or it was already gone from cmux (the owner closed it) when it came due.
const (
	terminalClosedByJevons = "closed"
	terminalClosedGone     = "gone"
)

// cmuxMark is the description of the workspace made for the request of this
// token.
func cmuxMark(token string) string {
	if len(token) > 12 {
		token = token[:12]
	}
	return "Opened by Jevons (" + token + ")"
}

// cmuxTab is what cmux says of one workspace now.
type cmuxTab struct {
	// Selected: it is the workspace some window shows.
	Selected bool
	// Mark is its description.
	Mark string
	// Surfaces is how many surfaces it holds, of any kind; TTY the terminal's
	// when it holds exactly one surface and that is a terminal.
	Surfaces int
	TTY      string
}

// terminalTabs is how cmux is asked and told (terminal_darwin.go). Tests
// replace all three with a fake that records and closes nothing real.
type terminalTabs struct {
	// look is every workspace cmux has, by UUID in upper case. An error is
	// "cmux could not be asked", and nothing is decided on it.
	look func(ctx context.Context) (map[string]cmuxTab, error)
	// busy names a program running in the terminal on tty, "" when only its
	// shell is there.
	busy func(ctx context.Context, tty string) (string, error)
	// close closes the workspace of that UUID.
	close func(ctx context.Context, workspace string) error
}

// terminalTabFact is one row of terminal_workspace that has not been closed.
type terminalTabFact struct {
	device, workspace, request string
	created, ended             int64
	code                       int
	hasEnd                     bool
}

// due is when the workspace may be closed.
func (f terminalTabFact) due() time.Time {
	switch {
	case !f.hasEnd:
		return time.UnixMilli(f.created).Add(terminalCloseUnended)
	case f.code == 0:
		return time.UnixMilli(f.ended).Add(terminalCloseOK)
	}
	return time.UnixMilli(f.ended).Add(terminalCloseFailed)
}

// terminalTabsDue are this device's workspaces that may be closed now. The
// caller holds l.mu.
func (l *session) terminalTabsDue(now time.Time) ([]terminalTabFact, error) {
	if l.chat == nil || !l.hasTable(l.chat, "terminal_workspace") {
		return nil, nil
	}
	device := l.deviceID()
	var due []terminalTabFact
	for r := range l.chat.db.Rows(`SELECT workspace_id, request, created, COALESCE(ended, 0), COALESCE(code, 0), ended IS NOT NULL
 FROM terminal_workspace WHERE closed IS NULL`) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		f := terminalTabFact{device: device, workspace: r.Text(0), request: r.Text(1), created: r.Int64(2), ended: r.Int64(3), code: int(r.Int64(4)), hasEnd: r.Int64(5) == 1}
		if !now.Before(f.due()) {
			due = append(due, f)
		}
	}
	return due, nil
}

// settle closes the workspace if cmux says it is still what Jevons left, and
// says what became of it (how: terminalClosedByJevons, terminalClosedGone, or
// "" when it stays, with why).
func (t *terminalTabs) settle(ctx context.Context, seen map[string]cmuxTab, f terminalTabFact) (how, why string) {
	tab, ok := seen[strings.ToUpper(f.workspace)]
	switch {
	case !ok:
		return terminalClosedGone, ""
	case tab.Mark != cmuxMark(terminalToken(f.device, f.request)):
		return "", "its description is no longer the one Jevons gave it"
	case tab.Selected:
		return "", "it is the selected workspace"
	case tab.Surfaces != 1 || tab.TTY == "":
		return "", "it no longer holds just the one terminal Jevons opened"
	}
	running, err := t.busy(ctx, tab.TTY)
	if err != nil {
		return "", "what runs in it could not be read: " + err.Error()
	}
	if running != "" {
		return "", running + " is running in it"
	}
	if err := t.close(ctx, f.workspace); err != nil {
		return "", "cmux did not close it: " + err.Error()
	}
	return terminalClosedByJevons, ""
}

// closeTerminalTabs is one pass: every open session's workspaces that are
// due, asked about in cmux once, closed or left, and the outcome written back
// as a fact. It keeps nothing between passes but what it last logged. waiting
// is that cmux was asked and at least one workspace that is due stayed open.
func (s *Server) closeTerminalTabs(ctx context.Context, now time.Time) (waiting bool) {
	book := s.terminal
	if book == nil || book.tabs == nil {
		return false
	}
	var due []terminalTabFact
	for l := range s.eachOpenSession() { // l.mu held, session open
		if l.user == nil {
			continue
		}
		facts, err := l.terminalTabsDue(now)
		if err != nil {
			log.Printf("terminal: device %s: reading its cmux workspaces: %v", l.deviceID(), err)
			continue
		}
		due = append(due, facts...)
	}
	if len(due) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, terminalClosePass)
	defer cancel()
	seen, err := book.tabs.look(ctx)
	if err != nil {
		book.tabSaid("", "terminal: cmux could not be asked about the workspaces to close: "+err.Error())
		return true
	}
	book.tabSaid("", "")
	for _, f := range due {
		if ctx.Err() != nil {
			return true
		}
		how, why := book.tabs.settle(ctx, seen, f)
		if how == "" {
			book.tabSaid(f.workspace, "terminal: cmux workspace "+f.workspace+" stays open: "+why)
			waiting = true
			continue
		}
		book.tabSaid(f.workspace, "")
		if how == terminalClosedByJevons {
			log.Printf("terminal: closed cmux workspace %s (request %q, %s)", f.workspace, terminalLogName(f.request), f.ending())
		} else {
			log.Printf("terminal: cmux workspace %s was already closed (request %q)", f.workspace, terminalLogName(f.request))
		}
		// The close comes first: were this write lost, the next pass finds the
		// workspace gone and records that, so the fact is never ahead of cmux.
		l := s.sessionOf(f.device)
		if l == nil || !l.lockOpen(&l.mu) {
			continue
		}
		if err := l.chat.db.Exec(`UPDATE terminal_workspace SET closed = ?, closed_how = ? WHERE workspace_id = ? AND closed IS NULL`, time.Now().UnixMilli(), how, f.workspace); err != nil {
			log.Printf("terminal: device %s: recording the close of %s: %v", f.device, f.workspace, err)
		}
		l.mu.Unlock()
	}
	return waiting
}

// ending says how the workspace's command ended, for the log.
func (f terminalTabFact) ending() string {
	switch {
	case !f.hasEnd:
		return "no end reported"
	case f.code == 0:
		return "exit 0"
	}
	return "failed"
}

// tabSaid logs line for the workspace ("" for cmux as a whole) when it is not
// what was last logged for it, so a workspace that stays open for a day says
// why once, not every pass. An empty line forgets it.
func (b *terminalBook) tabSaid(workspace, line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if line == "" {
		delete(b.tabWhy, workspace)
		return
	}
	if b.tabWhy[workspace] == line {
		return
	}
	if b.tabWhy == nil {
		b.tabWhy = map[string]string{}
	}
	b.tabWhy[workspace] = line
	log.Print(line)
}

// forgetClosedTabs drops the rows of workspaces closed, or made and never
// closed, more than terminalKeep ago. The caller holds l.mu.
func (l *session) forgetClosedTabs(now time.Time) error {
	if l.chat == nil || !l.hasTable(l.chat, "terminal_workspace") {
		return nil
	}
	return l.chat.db.Exec(`DELETE FROM terminal_workspace WHERE COALESCE(closed, created) < ?`, now.Add(-terminalKeep).UnixMilli())
}

// watchTerminalTabs runs the passes until the book stops. Started once, when
// the service opens with a cmux to ask.
func (s *Server) watchTerminalTabs() {
	book := s.terminal
	if book == nil || book.tabs == nil {
		return
	}
	book.life.start(func(ctx context.Context) {
		var forgot time.Time
		skip, gap := 0, 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(terminalClosePoll):
			}
			now := time.Now()
			if now.Sub(forgot) > time.Hour {
				forgot = now
				for l := range s.eachOpenSession() { // l.mu held, session open
					if l.user == nil {
						continue
					}
					if err := l.forgetClosedTabs(now); err != nil {
						log.Printf("terminal: device %s: forgetting old cmux workspaces: %v", l.deviceID(), err)
					}
				}
			}
			if skip > 0 {
				skip--
				continue
			}
			if s.closeTerminalTabs(ctx, now) {
				gap = min(max(2*gap, 1), terminalCloseSlow)
				skip = gap - 1
			} else {
				gap = 0
			}
		}
	})
}

// parseCmuxTree reads `cmux --json --id-format uuids tree --all`. A reply
// that names no window is an error, never "no workspaces": on that reading
// every workspace on record would be taken as gone.
func parseCmuxTree(out string) (map[string]cmuxTab, error) {
	var tree struct {
		Windows []struct {
			Selected   string `json:"selected_workspace_id"`
			Workspaces []struct {
				ID          string `json:"id"`
				Description string `json:"description"`
				Selected    bool   `json:"selected"`
				Active      bool   `json:"active"`
				Panes       []struct {
					Surfaces []struct {
						Type string `json:"type"`
						TTY  string `json:"tty"`
					} `json:"surfaces"`
				} `json:"panes"`
			} `json:"workspaces"`
		} `json:"windows"`
	}
	if err := json.Unmarshal([]byte(out), &tree); err != nil {
		return nil, errors.New("cmux's list of workspaces was not understood")
	}
	if len(tree.Windows) == 0 {
		return nil, errors.New("cmux listed no window")
	}
	seen := map[string]cmuxTab{}
	for _, w := range tree.Windows {
		for _, ws := range w.Workspaces {
			if ws.ID == "" {
				return nil, errors.New("cmux listed a workspace with no id")
			}
			tab := cmuxTab{Mark: ws.Description, Selected: ws.Selected || ws.Active || strings.EqualFold(ws.ID, w.Selected)}
			for _, p := range ws.Panes {
				for _, sf := range p.Surfaces {
					tab.Surfaces++
					if sf.Type == "terminal" {
						tab.TTY = sf.TTY
					}
				}
			}
			if tab.Surfaces != 1 {
				tab.TTY = ""
			}
			seen[strings.ToUpper(ws.ID)] = tab
		}
	}
	return seen, nil
}

// ttyRunning reads `ps -o stat=,comm=` of one terminal and names a program
// running there that is not the shell or what the shell's prompt keeps (the
// login that started it, zsh's own helpers, gitstatusd), "" when there is
// none. Anything it does not know counts as running: the workspace then stays.
func ttyRunning(ps string) string {
	for line := range strings.SplitSeq(ps, "\n") {
		stat, comm, _ := strings.Cut(strings.TrimSpace(line), " ")
		comm = strings.TrimSpace(comm)
		if stat == "" || strings.HasPrefix(stat, "Z") {
			continue
		}
		name := filepath.Base(strings.TrimPrefix(comm, "-"))
		if name == "login" || name == "zsh" || strings.HasPrefix(name, "gitstatusd") {
			continue
		}
		if len(name) > 40 {
			name = name[:40]
		}
		return name
	}
	return ""
}
