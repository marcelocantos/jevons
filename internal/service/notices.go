// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// NoticeChange is the complete assertion a local tool makes about one key.
// Only the service supplies times. An omitted optional field replaces its old value.
type NoticeChange struct {
	Op, Source, Key, Title, Body, Action, Severity string
	// Run holds the commands the owner is asked to run. Each becomes a
	// Run on Mac block under the card (terminal.go). Title and Body are
	// never read for commands, so text a producer quotes cannot become a
	// button.
	Run []string `json:",omitempty"`
	// TypeOnly offers every command in Run to be read and run at the Mac: a
	// tap types it and the owner presses Return.
	TypeOnly bool `json:",omitempty"`
	// Withheld are the card's lines for commands that were left out before
	// the request was sent (screenNotice). The service adds its own.
	Withheld []string `json:",omitempty"`
	// Kind says what the owner's Dismiss does (notices.md, "Events and
	// states"). An event is something that happened, with nothing more to
	// do: dismissed, it is gone for good. A state is a condition that holds:
	// dismissed, it is hidden until the condition changes or comes back. ""
	// is a state, which can never hide a condition for good.
	Kind string `json:",omitempty"`
	// Revision is which event this is, or which state the condition is in: a
	// level band, a failure's id, a session's. The same one raised again is
	// the same card; another is a new one, and shows. "" goes by the title.
	Revision string `json:",omitempty"`
	// Level is how bad a state is where that is a scale, for the service's
	// own notices: a rise is a changed state, a fall is not.
	Level int `json:"-"`
	// Anew says this is a new occurrence even under a key that stands, so the
	// owner's snooze or dismissal of the last one does not hide it. Only the
	// service's own notices say so.
	Anew bool `json:"-"`
}

// The kinds of a notice (NoticeChange.Kind).
const (
	noticeEvent = "event"
	noticeState = "state"
)

// given says a local request carries any notice field at all.
func (n NoticeChange) given() bool {
	return n.Op+n.Source+n.Key+n.Title+n.Body+n.Action+n.Severity+n.Kind+n.Revision != "" || n.Run != nil || n.TypeOnly || n.Withheld != nil
}

// maxNoticeRun is the most commands one notice may offer.
const maxNoticeRun = 4

// noticeRunProblem says why command cannot be offered as a block, or "". It
// is what no block could ever do: the words cannot be typed, cannot be shown
// whole at the fingerprint prompt, or do not stay one block.
func noticeRunProblem(command string) string {
	if p := terminalProblem(command); p != "" {
		return p
	}
	if !stepUpBlock(command) {
		return "The command holds a character that cannot be shown at the fingerprint prompt."
	}
	blocks := fencedBlocks(noticeDetail([]string{command}, false, nil))
	if len(blocks) != 1 || !blocks[0].Closed || blocks[0].Text != command {
		return "The command holds a code fence."
	}
	return ""
}

// noticeHeld is a block as a tap treats it. A tool's notice never runs a
// destructive command on a tap, whatever its fence says: the fence on a
// notice is a producer's word, not the owner's or the Overseer's reading of
// that command. It is typed for the owner to read and run.
func noticeHeld(topic string, b fencedBlock) fencedBlock {
	if strings.HasPrefix(topic, "notice:") && terminalDestroys(b.Text) != "" {
		b.Extra = terminalTypeOnly
	}
	return b
}

// noticeShownOnly drops the characters that do not show, or that change how
// their neighbours read (stepUpHidden): a title or body is what the owner
// reads before approving.
func noticeShownOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if stepUpHidden(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(strings.ReplaceAll(s, "\r\n", "\n"), ""))
}

// screenNotice is a raise as a card can show it. What cannot be shown or
// offered is left out, never the whole notice: a fault in a command must not
// hide the condition it is about. The card says why a command has no button
// (Withheld), and warnings tells the producer. Screening twice changes
// nothing, so the CLI screens before it sends and the service again.
func screenNotice(n NoticeChange) (NoticeChange, []string) {
	if n.Op != "raise" {
		return n, nil
	}
	var warnings []string
	screen := func(what, s string) string {
		out := noticeShownOnly(s)
		if out != strings.ReplaceAll(s, "\r\n", "\n") {
			warnings = append(warnings, "the "+what+" held characters that do not show; they were left out")
		}
		return out
	}
	n.Title = strings.TrimSpace(screen("title", n.Title))
	if n.Title == "" {
		n.Title = "(the title does not show)"
	}
	n.Body = screen("body", n.Body)
	if n.Action != "" && noticeShownOnly(n.Action) != n.Action {
		warnings = append(warnings, "the action link held characters that do not show; it was left out")
		n.Action = ""
	}
	var withheld []string
	for _, line := range n.Withheld {
		// The request's own lines are one plain line each, and never many.
		if len(withheld) <= maxNoticeRun && stepUpValue(line, 256) && !strings.HasPrefix(line, "`") {
			withheld = append(withheld, line)
		}
	}
	commands := n.Run
	if len(commands) > maxNoticeRun {
		commands = commands[:maxNoticeRun]
		line := fmt.Sprintf("Only the first %d commands have buttons.", maxNoticeRun)
		withheld = append(withheld, line)
		warnings = append(warnings, line)
	}
	n.Run = nil
	for i, c := range commands {
		if p := noticeRunProblem(c); p != "" {
			line := fmt.Sprintf("Command %d has no button. %s", i+1, p)
			withheld = append(withheld, line)
			warnings = append(warnings, line)
			continue
		}
		if held := terminalDestroys(c); held != "" && !n.TypeOnly {
			warnings = append(warnings, fmt.Sprintf("command %d holds %s, so a tap only types it on the Mac", i+1, held))
		}
		n.Run = append(n.Run, c)
	}
	n.Withheld = withheld
	return n, warnings
}

// noticeDetail is the card's detail: why any command has no button, then one
// block per command, marked run (the producer's explicit word that a tap runs
// it) or type-only.
func noticeDetail(commands []string, typeOnly bool, withheld []string) string {
	marker := terminalRunMarker
	if typeOnly {
		marker = terminalTypeOnly
	}
	parts := append([]string(nil), withheld...)
	for _, c := range commands {
		parts = append(parts, "```sh "+marker+"\n"+c+"\n```")
	}
	return strings.Join(parts, "\n\n")
}

// A command in prose: "run" (or execute, or type) followed by backquoted
// words, a known command name, a path or a command with an option.
var proseCommand = regexp.MustCompile("(?i)\\b(run|execute|type)\\s+(the\\s+command\\s+)?(`|(sudo|launchctl|rclone|git|make|brew|adb|gcloud|gh|ssh|svc|cv|npm|uv|python3?|go|cargo|spyder|jevons)\\s|(\\./|~/|/)\\S|[a-z][a-z0-9._-]*-[a-z0-9._-]+(\\s+-{1,2}[a-z]))")

// AsksForCommand says whether a notice's words tell the owner to run a
// command while it offers no block to tap. It is a heuristic for a warning
// to the producer, not a refusal: a refused notice would hide the condition.
func (n NoticeChange) AsksForCommand() bool {
	return n.Op == "raise" && len(n.Run) == 0 && proseCommand.MatchString(n.Title+"\n"+n.Body)
}

var sourceSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

func (n NoticeChange) validate() error {
	if !sourceSlug.MatchString(n.Source) || n.Source == "loadmon" {
		return errors.New("expected a lowercase source slug (loadmon is reserved)")
	}
	if !utf8.ValidString(n.Key) || n.Key == "" || len(n.Key) > 256 || strings.TrimSpace(n.Key) != n.Key || strings.IndexFunc(n.Key, unicode.IsControl) >= 0 {
		return errors.New("expected a stable key of 1 to 256 bytes")
	}
	// The id is the card's one name, on the pad's divider and in the agent's
	// [topic <id>] line (validID), so a key that could not stand there is
	// refused here, where the producer sees it, not when the owner first
	// writes about the card.
	if !validID("notice:" + n.Source + "/" + n.Key) {
		return errors.New("a key has no spaces, brackets or other control characters")
	}
	if n.Op == "clear" && n.Title+n.Body+n.Severity+n.Action+n.Kind+n.Revision == "" && len(n.Run) == 0 && !n.TypeOnly && n.Withheld == nil {
		return nil
	}
	if n.Op != "raise" {
		return errors.New("use raise, or clear with only source and key")
	}
	if !utf8.ValidString(n.Title) || strings.TrimSpace(n.Title) == "" || len(n.Title) > 256 || strings.IndexFunc(n.Title, unicode.IsControl) >= 0 {
		return errors.New("expected a one-line title of 1 to 256 bytes")
	}
	if !utf8.ValidString(n.Body) || len(n.Body) > 4096 || strings.ContainsRune(n.Body, 0) {
		return errors.New("body must fit in 4096 bytes without NUL")
	}
	// A fault in Run is not refused here: screenNotice leaves the command out
	// and says so, so the condition still reaches the owner.
	switch n.Severity {
	case "info", "warning", "critical":
	default:
		return errors.New("severity must be info, warning or critical")
	}
	if n.Kind != "" && n.Kind != noticeEvent && n.Kind != noticeState {
		return errors.New("kind must be event or state")
	}
	if !utf8.ValidString(n.Revision) || len(n.Revision) > 256 || strings.IndexFunc(n.Revision, unicode.IsControl) >= 0 {
		return errors.New("revision must be one line of at most 256 bytes")
	}
	if n.Action != "" {
		u, err := url.Parse(n.Action)
		if err != nil || !utf8.ValidString(n.Action) || !strings.HasPrefix(n.Action, "https://") || u.Hostname() == "" || u.User != nil || len(n.Action) > 2048 || strings.ContainsAny(n.Action, " \\") {
			return errors.New("action must be an HTTPS link without user information (2048 bytes maximum)")
		}
	}
	return nil
}

// ownNoticeSources are the names the service raises its own notices under,
// beside loadmon (validate). A local producer may not raise or clear under one:
// it would stand in for the service's card, or take it away.
var ownNoticeSources = []string{"car", "commentary", "jevons", "lab", "review", "signal", "voice"}

// noticeCommandRefused starts the refusal of a raise that asked for a command.
// A producer raises again without --run only when it reads these words (or an
// older CLI's "flag provided but not defined: -run"), never after a timeout or
// any other failure (notices.md).
const noticeCommandRefused = "refused the command: "

// fromProducer is validate for an assertion that came from outside the service.
func (n NoticeChange) fromProducer() error {
	if slices.Contains(ownNoticeSources, n.Source) {
		err := fmt.Errorf("source %q is the service's own", n.Source)
		if len(n.Run) > 0 {
			return fmt.Errorf(noticeCommandRefused+"%w", err)
		}
		return err
	}
	return n.validate()
}

// Producers still use the same local socket. A source owns one stable key.
func (s *Server) changeNotice(n NoticeChange) error {
	if err := n.validate(); err != nil {
		return err
	}
	id := "notice:" + n.Source + "/" + n.Key
	var items map[string]contextTopic
	if n.Op == "raise" {
		items = map[string]contextTopic{id: toolTopic(n, time.Now().UnixMilli())}
	}
	if err := s.topics.replaceContext(id, false, items); err != nil {
		return err
	}
	s.shareTopics()
	return nil
}

// standingNotice is the service's own notice that is up under a key, to raise
// again as it was, or nil when there is none or the owner dismissed it.
func (s *Server) standingNotice(source, key string) *NoticeChange {
	id := "notice:" + source + "/" + key
	f := s.topics
	f.mu.Lock()
	defer f.mu.Unlock()
	c, up := f.state.Context[id]
	if w := f.state.Snoozes[id]; !up || w.Dismissed && w.Hash == c.Hash {
		return nil
	}
	return &NoticeChange{Op: "raise", Source: source, Key: key, Title: c.Badge, Body: c.Summary, Action: c.Action, Severity: c.Severity, Kind: c.Kind, Revision: c.Revision}
}

func toolTopic(n NoticeChange, at int64) contextTopic {
	n, _ = screenNotice(n)
	purpose := "warning"
	if n.Severity == "info" {
		purpose = "result"
	}
	return contextTopic{Title: n.Source + " · " + n.Title, Badge: n.Title, Summary: n.Body, Detail: noticeDetail(n.Run, n.TypeOnly, n.Withheld), Action: n.Action, Severity: n.Severity, Purpose: purpose, Raised: at,
		Kind: n.Kind, Revision: n.Revision, Level: n.Level, Anew: n.Anew}
}

// Import once, even when there was no previous writer. Never resurrect
// a cleared topic from an old database on the next start.
func (s *Server) importTopics(root string) error {
	f := s.topics
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state.Imported {
		return nil
	}
	path := filepath.Join(root, "notices.db")
	next := f.state
	if _, err := os.Stat(path); err == nil {
		db, err := openServiceDB(path, noticeDDL)
		if err != nil {
			return err
		}
		defer db.Close()
		next.Context = cloneContext(next.Context)
		for r := range db.Rows("SELECT source, notice_key, title, body, action, severity, raised_at FROM notice WHERE cleared_at IS NULL") {
			if err := r.Err(); err != nil {
				return err
			}
			n := NoticeChange{Op: "raise", Source: r.Text(0), Key: r.Text(1), Title: r.Text(2), Body: r.Text(3), Action: r.Text(4), Severity: r.Text(5)}
			if err := n.validate(); err != nil {
				return err
			}
			id := "notice:" + n.Source + "/" + n.Key
			item := toolTopic(n, r.Int64(6))
			item.Hash = digest(id)
			next.Context[id] = item
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	next.Imported = true
	return f.commit(next)
}
