// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The window's shell is told one fixed line, which names a file and never
// holds the owner's words: zsh reads that file, which the service wrote
// (terminalHook), and it puts the words into its line editor's buffer with
// print -z (they appear at the prompt, as if typed; a block of several lines
// is one buffer, run only as a whole) and removes both files. A command to
// run is then accepted by the shell's own line editor at that first prompt,
// the same as the owner's Return, but only if the buffer still holds exactly
// the words; a command that is only to be typed waits for the owner's Return.
// The words never pass through a shell parser, AppleScript string or keystroke
// on the way, and Return is never sent. A line that does not start with zsh
// says so and removes the files.
//
// cmux (the owner's choice) is asked through its CLI, which speaks to its
// socket: it makes a workspace, in the topic's repo when the topic file names
// one, focuses it, and types that one fixed line and Return into its
// terminal. The line is the only thing sent. A cmux that is not running is
// started first (cmuxReach). When cmux cannot be used (not installed, not up
// in time, or its socket closed to this process) the same line
// goes to Terminal through AppleScript's do script, always without a window
// to run in, so the line gets a window of its own: a restored window may hold
// an ssh session, an editor or a password prompt, which would be typed into.
// The first time, macOS asks the owner on the Mac whether Jevons may control
// Terminal. Refused, the pad is told where to allow it. No keystroke is
// injected into a window the owner has, so no Accessibility permission is
// involved. The pad is always told which of the two it was, and why not cmux.
const terminalScript = `on run argv
	set shellLine to item 1 of argv
	tell application "Terminal"
		do script shellLine
		activate
		return id of front window
	end tell
end run`

// cmuxCLI is cmux's own command line tool, which talks to its socket. The
// service's environment may name another socket or password in CMUX_*
// variables; only the password is passed on (cmux's password mode).
const cmuxCLI = "/Applications/cmux.app/Contents/Resources/bin/cmux"

// cmuxBundle brings the app to the front after its workspace is made.
const cmuxBundle = "com.cmuxterm.app"

// errCmuxSilent is cmux's failure to answer in time. Unlike an error it
// answers with, it leaves open whether it did what it was asked.
var errCmuxSilent = errors.New("cmux didn't answer in time")

// cmuxStep bounds each call to cmux: a hung socket must not hold the tap.
const cmuxStep = 10 * time.Second

// cmuxBusyWait is how long a cmux that is there but has not answered is
// asked again before Terminal is used. A heavily loaded Mac (a gate running)
// has made a healthy cmux miss one step (owner, 2026-12-24).
const cmuxBusyWait = 25 * time.Second

// cmuxBudget bounds cmux's whole part, so the Terminal fallback keeps room
// inside terminalTimeout.
const cmuxBudget = 45 * time.Second

// cmuxLaunchWait is how long a cmux the service has just started has to
// open its socket. Measured on this Mac: the socket appears within the second
// that the app's process starts (the cmux process and its socket file carry
// the same timestamp, to the second), so this is several times what it takes.
// It must leave the Terminal fallback room inside terminalTimeout.
const cmuxLaunchWait = 8 * time.Second

// cmuxNewWait is how long a workspace cmux has just named is given to be one
// it can answer about.
const cmuxNewWait = 3 * time.Second

// cmuxLaunchPoll is how often the socket is tried while cmux starts.
const cmuxLaunchPoll = 200 * time.Millisecond

// cmuxPing asks cmux's socket whether it is there; cmuxLaunch starts the app
// without bringing it to the front (the owner's screen is not touched until
// the workspace exists). Tests replace both.
var (
	cmuxPing   = func(ctx context.Context) error { _, err := cmuxCall(ctx, "ping"); return err }
	cmuxLaunch = func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, cmuxStep)
		defer cancel()
		return exec.CommandContext(ctx, "/usr/bin/open", "-g", "-b", cmuxBundle).Run()
	}
)

// A typed line goes through the terminal's line discipline, which takes
// 1,024 bytes at most before the shell reads it; the path must also need
// no quoting beyond single quotes.
var terminalPath = regexp.MustCompile(`^[A-Za-z0-9/._-]+$`)

// terminalStale is how long a file the window never read stays. The claim and
// the note of a start stay as long as the note of an end: a claim that goes
// early would let a late second window take a request again.
const terminalStale = 10 * time.Minute

// terminalDoneStale is how long the note of a command's end stays unread.
const terminalDoneStale = 48 * time.Hour

// terminalFiles are the two files that carry one request into a window: the
// words, and the zsh that loads them and watches for the command to end.
type terminalFiles struct {
	words, script, line string
}

// terminalHook is the zsh that a window's shell sources, once. It is the
// service's own text: only the paths and a 1 or 0 are filled in, each path
// checked against terminalPath, and none of it comes from the owner's words
// or a device.
//
// It first claims the request (mkdir is atomic): a second window given the
// same request, if one ever is, finds the claim and does nothing, so one
// request starts at most one command whatever else goes wrong. When the topic
// names a folder (@DIR@, "" for none, which is the home folder) it goes there,
// and if it cannot, it stops: the words are neither typed nor run, and it says so ("nodir"); a
// command written for a repo never runs in the home folder by mistake,
// whichever terminal opened. It then puts the words at the prompt and removes
// both files.
//
// When @RUN@ is 1 the shell is made to read that one line as written
// (terminalLiteral: no history expansion, no alias, no spelling correction),
// from before the prompt is drawn, which is when zsh decides whether to expand
// history, until the command ends (or is found not to have run as shown): zsh
// parses a command substitution, a backtick and a process substitution as it
// runs them, so aliases have to stay off for the whole run, not just the
// line's own parse. A line-init hook runs once, at that first prompt: if the
// editor's buffer is exactly the words, it accepts the line with the editor's
// own accept-line (not a widget a plugin may have wrapped), and otherwise
// leaves them for the owner and says so ("held").
//
// Only preexec says a command ran, and only when the line the shell read is
// the words ("ran"): the line accepted above, or the owner's Return on a
// typed-only one. A line it accepted that reached preexec as anything else
// (a line-finish hook of the owner's rewrote it), or never reached preexec
// (the shell could not parse it), did not run as shown: it says so ("notrun")
// and takes itself out of the shell without an end, which would read as
// "ran". A command that ran writes "status start end" to the done file when it
// ends, whole or not at all, and takes itself out of the shell; one that exits
// the shell ends with the status it exits with. (zsh runs its exit hooks when
// a subshell exits too, as "(exit 3)" does: only the window's own shell, not a
// subshell, ends the command.) In cmux it also sets a status
// pill on the workspace, so the owner who turned away sees how it went. It
// never reads or keeps the command's output.
const terminalHook = `builtin zmodload zsh/datetime zsh/parameter
typeset -g _jv_want _jv_t0=0 _jv_armed=0 _jv_sent=0
typeset -ga _jv_opts
if ! command mkdir -- '@CLAIM@' 2>/dev/null; then
  command rm -f -- '@WORDS@' '@SCRIPT@'
  builtin print -r -- 'Jevons: this command was already started in another window.'
  return 0
fi
_jv_say() { builtin print -r -- "$1" >| '@STARTED@.tmp' && command mv -f -- '@STARTED@.tmp' '@STARTED@'; }
# No folder named: the home folder, not wherever the window happened to open.
_jv_dir='@DIR@'
if ! builtin cd -- "${_jv_dir:-$HOME}"; then
  command rm -f -- '@WORDS@' '@SCRIPT@'
  _jv_say nodir
  builtin print -r -- "Jevons: couldn't go to ${_jv_dir:-$HOME}, so the command was not typed or run."
  return 1
fi
_jv_want="$(<'@WORDS@')"
builtin print -rz -- "$_jv_want"
command rm -f -- '@WORDS@' '@SCRIPT@'
command clear
_jv_lit() { (( ${#_jv_opts} )) && { options+=($_jv_opts); _jv_opts=(); }; }
_jv_quit() {
  _jv_lit
  precmd_functions=(${precmd_functions:#_jv_post})
  preexec_functions=(${preexec_functions:#_jv_pre})
  zshexit_functions=(${zshexit_functions:#_jv_exit})
}
_jv_pill() { [[ -n $CMUX_WORKSPACE_ID && -x '@CMUX@' ]] && command '@CMUX@' set-status jevons "$@" >/dev/null 2>&1; }
_jv_end() {
  local rc=$1
  _jv_quit
  (( _jv_t0 )) || _jv_t0=$EPOCHREALTIME
  builtin print -r -- "$rc $_jv_t0 $EPOCHREALTIME" >| '@DONE@.tmp' && command mv -f -- '@DONE@.tmp' '@DONE@'
  if (( rc == 0 )); then _jv_pill 'ran, ok' --icon checkmark --color '#34C759'
  else _jv_pill "failed, exit $rc" --icon xmark --color '#FF3B30'; fi
}
_jv_notrun() {
  _jv_say notrun
  _jv_quit
  _jv_pill 'not run as shown' --icon xmark --color '#FF9500'
}
_jv_pre() {
  if [[ "$1" == "$_jv_want" ]]; then _jv_armed=1; _jv_t0=$EPOCHREALTIME; _jv_say ran
  elif (( _jv_sent )); then _jv_notrun
  else _jv_lit
  fi
  _jv_sent=0
}
_jv_post() {
  local rc=$?
  if (( _jv_armed )); then _jv_end $rc
  elif (( _jv_sent )); then _jv_notrun
  fi
}
_jv_exit() { local rc=$?; (( _jv_armed && ! ZSH_SUBSHELL )) && _jv_end $rc; }
_jv_go() {
  add-zle-hook-widget -d line-init _jv_go
  if [[ $BUFFER == "$_jv_want" ]]; then _jv_sent=1; zle .accept-line; else _jv_lit; _jv_say held; fi
}
preexec_functions=(_jv_pre $preexec_functions)
precmd_functions=(_jv_post $precmd_functions)
zshexit_functions+=(_jv_exit)
if (( @RUN@ )); then
  _jv_opts=(${(kv)options[(I)(@LITERAL@)]})
  builtin setopt @LITERALSET@
  builtin autoload -Uz add-zle-hook-widget
  zle -N _jv_go
  add-zle-hook-widget line-init _jv_go
fi
`

// terminalLiteral are the zsh options a command to run is read under, from
// the prompt the hook accepts it at until it is parsed, so the line that runs
// is the line the owner was shown: each, as the owner's shell may have it,
// changes the line after it is accepted (history expansion of ! and ^, which
// hist_verify would also leave altered at the prompt; aliases, global and
// suffix ones too; spelling correction and its prompt; a trailing quote
// dropped), or keeps the comparison with what was read from being exact
// (blanks reduced in history), or reads a comment the pad showed as a command.
// Each is put back as the owner had it when the command ends (_jv_end), is
// found not to have run as shown (_jv_notrun), or the line is held. Until then
// the owner's aliases are off for everything the command runs in this shell,
// $(...), backticks and <(...) included; the command's own child processes
// are other programs and read no aliases. The cost is that a block's own
// shell code cannot lean on the owner's aliases (the Overseer's record tool
// tells its authors so).
var terminalLiteral = map[string]bool{
	"banghist": false, "aliases": false, "correct": false, "correctall": false,
	"sunkeyboardhack": false, "histreduceblanks": false, "interactivecomments": true,
}

// terminalLiteralFields are the hook's @LITERAL@ (the options' names, as a
// pattern) and @LITERALSET@ (each as setopt takes it).
func terminalLiteralFields() (pattern, set string) {
	names := slices.Sorted(maps.Keys(terminalLiteral))
	var sets []string
	for _, n := range names {
		if terminalLiteral[n] {
			sets = append(sets, n)
		} else {
			sets = append(sets, "no"+n)
		}
	}
	return strings.Join(names, "|"), strings.Join(sets, " ")
}

func terminalLine(files terminalFiles) string {
	// A leading space keeps it out of a history that ignores such lines.
	// The hook clears the screen once the words are loaded, so the window
	// shows a prompt with the command and not this line (echoed twice: as
	// typed while the shell starts, and as read).
	return ` if [ -n "$ZSH_VERSION" ]; then builtin source '` + files.script + `'; else command rm -f -- '` + files.words + `' '` + files.script + `'; echo 'Jevons: Open on Mac needs zsh in the window.'; fi`
}

// prepareTerminal writes the words and the zsh that loads them into dir,
// and says what to type. The caller has checked these words; what is typed
// is checked again here, where it is written.
func prepareTerminal(dir string, job terminalJob) (terminalFiles, error) {
	if why := terminalProblem(job.Text); why != "" {
		return terminalFiles{}, errors.New(why)
	}
	failed := errors.New("Couldn't prepare the command on the Mac.")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return terminalFiles{}, failed
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return terminalFiles{}, failed
	}
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			stale := terminalStale
			if strings.HasPrefix(e.Name(), "done-") || strings.HasPrefix(e.Name(), "claim-") || strings.HasPrefix(e.Name(), "started-") {
				stale = terminalDoneStale
			}
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > stale {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	f, err := os.CreateTemp(dir, "open-*.txt") // mode 0600
	if err != nil {
		return terminalFiles{}, failed
	}
	files := terminalFiles{words: f.Name()}
	_, err = f.WriteString(job.Text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	files.script = strings.TrimSuffix(files.words, ".txt") + ".zsh"
	done := filepath.Join(dir, terminalDoneName(job.Token))
	started := filepath.Join(dir, terminalStartName(job.Token))
	claim := filepath.Join(dir, "claim-"+job.Token)
	run := "0"
	if job.Run {
		run = "1"
	}
	if err == nil && job.Token != "" {
		literal, literalSet := terminalLiteralFields()
		hook := strings.NewReplacer("@LITERAL@", literal, "@LITERALSET@", literalSet, "@WORDS@", files.words, "@SCRIPT@", files.script, "@DONE@", done, "@STARTED@", started, "@CLAIM@", claim, "@RUN@", run, "@CMUX@", cmuxCLI, "@DIR@", job.Dir).Replace(terminalHook)
		err = os.WriteFile(files.script, []byte(hook), 0o600)
	}
	files.line = terminalLine(files)
	if err != nil || job.Token == "" || !terminalPath.MatchString(files.words) || !terminalPath.MatchString(files.script) || !terminalPath.MatchString(done) || !terminalPath.MatchString(started) || !terminalPath.MatchString(claim) || (job.Dir != "" && !terminalPath.MatchString(job.Dir)) || len(files.line) >= 1000 {
		_ = os.Remove(files.words)
		_ = os.Remove(files.script)
		return terminalFiles{}, failed
	}
	return files, nil
}

// openOnMac runs the words in a new cmux workspace, or in a new Terminal
// window when cmux cannot be used (and says why), when job.Run; else it types
// them at the prompt without running them, and puts them on the clipboard.
// The clipboard is for the owner who reads a typed-only command; a command
// that runs has no need of it, and a clipboard is another place for its words.
func openOnMac(ctx context.Context, dir string, job terminalJob) (terminalOpened, error) {
	files, err := prepareTerminal(dir, job)
	if err != nil {
		return terminalOpened{}, err
	}
	copied := false
	if !job.Run {
		pb := exec.CommandContext(ctx, "/usr/bin/pbcopy")
		pb.Stdin = strings.NewReader(job.Text)
		pb.Env = append(os.Environ(), "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8")
		copied = pb.Run() == nil
		if !copied {
			// The window is what was asked for; the clipboard is a convenience.
			log.Print("terminal: the Mac's clipboard was not set")
		}
	}

	cmuxCtx, cancel := context.WithTimeout(ctx, cmuxBudget)
	defer cancel()
	window, why, unsure := openInCmux(cmuxCtx, files, job)
	if unsure {
		// The line may be in the shell by now, and running. Closing the
		// workspace would stop it part way and another window would try
		// again, so neither happens: the owner is told where to look. It
		// counts as opened: the command's start and end are watched for as
		// for any other, and the same block is not run again while it may
		// be going.
		return terminalOpened{Via: "cmux", Window: window, Note: fmt.Sprintf("%s, so Jevons did not try again. Look in the workspace %q on the Mac.", terminalUnconfirmed, job.Name)}, nil
	}
	if why == "" {
		return terminalOpened{Via: "cmux", Window: window}, nil
	}
	log.Printf("terminal: cmux not used: %s", why)
	window, err = openInTerminal(ctx, files)
	if err != nil {
		_ = os.Remove(files.words)
		_ = os.Remove(files.script)
		if copied {
			return terminalOpened{}, fmt.Errorf("%s %s The command is on the Mac's clipboard.", why, err)
		}
		return terminalOpened{}, fmt.Errorf("%s %s", why, err)
	}
	return terminalOpened{Via: "Terminal", Note: "Not in cmux: " + why, Window: window}, nil
}

// cmuxCall runs cmux's command line and returns what it printed. Its failure
// carries the first line of what it said.
func cmuxCall(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cmuxStep)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmuxCLI, args...)
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "CMUX_QUIET=1"}
	if password := os.Getenv("CMUX_SOCKET_PASSWORD"); password != "" {
		// For a cmux whose socket is in password mode; never logged.
		cmd.Env = append(cmd.Env, "CMUX_SOCKET_PASSWORD="+password)
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errCmuxSilent
		}
		first, _, _ := strings.Cut(strings.TrimSpace(stderr.String()+out.String()), "\n")
		if len(first) > 160 {
			first = first[:160]
		}
		return "", errors.New(first)
	}
	return strings.TrimSpace(out.String()), nil
}

// cmuxRefusal is the owner's words for cmux's failure to be reached.
func cmuxRefusal(msg string) string {
	switch {
	case strings.Contains(msg, "No live cmux socket"):
		return "cmux isn't running."
	case strings.Contains(strings.ToLower(msg), "access denied"), strings.Contains(strings.ToLower(msg), "not allowed"), strings.Contains(strings.ToLower(msg), "password"), strings.Contains(strings.ToLower(msg), "unauthorized"):
		return "cmux isn't letting Jevons control it. Set its automation socket mode to allow other programs (cmux Settings › Automation)."
	case msg == "":
		return "cmux didn't answer."
	case msg == errCmuxSilent.Error():
		return "cmux didn't answer in time."
	}
	return "cmux didn't answer: " + msg
}

// openInCmux makes a new cmux workspace, focused, with the topic's repo as its
// directory when the topic file names one, and types the one fixed line and
// Return into it. That Return runs the fixed line only; the owner's words are
// run, when they are to be, by the shell (terminalHook). It returns the
// workspace UUID or why cmux could not be used. unsure is true when the
// line might have reached the shell before the send timed out.
func openInCmux(ctx context.Context, files terminalFiles, job terminalJob) (window, why string, unsure bool) {
	if _, err := os.Stat(cmuxCLI); err != nil {
		return "", "cmux isn't installed.", false
	}
	if why := cmuxReach(ctx, cmuxPing, cmuxLaunch, cmuxLaunchWait, cmuxBusyWait); why != "" {
		return "", why, false
	}
	// Store only the UUID returned by create. A description or short ref
	// cannot establish ownership across a cmux restart.
	args := []string{"--json", "--id-format", "uuids", "workspace", "create", "--name", job.Name, "--description", cmuxMark(job.Token), "--focus", "true"}
	if job.Dir != "" {
		args = append(args, "--cwd", job.Dir)
	}
	made, err := cmuxCall(ctx, args...)
	if err != nil {
		return "", cmuxRefusal(err.Error()), false
	}
	var created struct {
		Workspace string `json:"workspace_id"`
		Surface   string `json:"surface_id"`
	}
	if err := json.Unmarshal([]byte(made), &created); err != nil || !cmuxUUID.MatchString(created.Workspace) {
		return "", "cmux did not return a workspace UUID.", false
	}
	workspace := created.Workspace
	if job.recordWorkspace != nil {
		if err := job.recordWorkspace(workspace); err != nil {
			log.Printf("terminal: could not record cmux workspace %s: %v", workspace, err)
			return "", "Jevons could not save the new cmux workspace ID.", false
		}
	}
	listed, err := cmuxListed(ctx, func(ctx context.Context) (string, error) {
		return cmuxCall(ctx, "--json", "--id-format", "uuids", "list-pane-surfaces", "--workspace", workspace)
	}, cmuxNewWait)
	if err != nil {
		return "", cmuxRefusal(err.Error()), false
	}
	var panes struct {
		Surfaces []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"surfaces"`
	}
	if err := json.Unmarshal([]byte(listed), &panes); err != nil || len(panes.Surfaces) != 1 || panes.Surfaces[0].Type != "terminal" || !cmuxUUID.MatchString(created.Surface) || panes.Surfaces[0].ID != created.Surface {
		return "", "The new cmux workspace has no terminal.", false
	}
	// A send that is never started is not one cmux may have received.
	if ctx.Err() != nil {
		return "", cmuxRefusal(errCmuxSilent.Error()), false
	}
	// The fixed line, then Return: send reads "\n" as Return. The line has
	// no backslash, and "--" keeps it from being read as a flag.
	if _, err := cmuxCall(ctx, "send", "--workspace", workspace, "--surface", created.Surface, "--", files.line+`\n`); err != nil {
		if errors.Is(err, errCmuxSilent) {
			return workspace, "", true
		}
		return "", cmuxRefusal(err.Error()), false
	}
	_ = exec.CommandContext(ctx, "/usr/bin/open", "-b", cmuxBundle).Run()
	return workspace, "", false
}

// cmuxListed asks for a new workspace's panes. cmux can name a workspace it
// made before it can answer about it ("Workspace ref not found"), so that one
// answer is asked again for wait; any other is taken as it is.
func cmuxListed(ctx context.Context, list func(context.Context) (string, error), wait time.Duration) (string, error) {
	deadline := time.Now().Add(wait)
	for {
		listed, err := list(ctx)
		if err == nil || !strings.Contains(err.Error(), "Workspace ref not found") || time.Now().After(deadline) {
			return listed, err
		}
		select {
		case <-ctx.Done():
			return "", errCmuxSilent
		case <-time.After(cmuxLaunchPoll):
		}
	}
}

// cmuxDown is whether a failed ping says cmux is not running (as opposed to
// running and refusing this process, or running and not answering).
func cmuxDown(msg string) bool {
	msg = strings.ToLower(msg)
	for _, down := range []string{"no live cmux socket", "socket not found", "connection refused", "failed to connect"} {
		if strings.Contains(msg, down) {
			return true
		}
	}
	return false
}

// cmuxReach makes sure cmux's socket answers, starting cmux first when it is
// not running, and returns why not (in the owner's words) when it cannot. A
// cmux that is running but refuses this process is not asked again, and one
// that is only slow to answer is asked again for busy, not started: only a
// socket that is not there is. After starting it, the socket is tried until
// wait is up; a refusal at any point ends the wait.
func cmuxReach(ctx context.Context, ping, launch func(context.Context) error, wait, busy time.Duration) string {
	err := ping(ctx)
	if err == nil {
		return ""
	}
	late := "cmux didn't answer in time."
	switch {
	case errors.Is(err, errCmuxSilent):
		log.Print("terminal: cmux is slow to answer; asking again")
		wait = busy
	case !cmuxDown(err.Error()):
		return cmuxRefusal(err.Error())
	default:
		log.Print("terminal: cmux is not running; starting it")
		if err := launch(ctx); err != nil {
			return "cmux isn't running and could not be started."
		}
		late = "cmux was started but its socket did not open in time."
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		err := ping(ctx)
		switch {
		case err == nil:
			return ""
		case ctx.Err() != nil:
			return late
		case !cmuxDown(err.Error()) && !errors.Is(err, errCmuxSilent):
			return cmuxRefusal(err.Error())
		}
		select {
		case <-ctx.Done():
			return late
		case <-time.After(cmuxLaunchPoll):
		}
	}
}

var cmuxUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// cmuxTTY is a terminal's name as cmux gives it and ps takes it.
var cmuxTTY = regexp.MustCompile(`^ttys[0-9]{1,5}$`)

// cmuxTabs asks the cmux on this Mac (terminal_close.go). It never starts
// cmux: one that is not running has no workspace to close.
func cmuxTabs() *terminalTabs {
	return &terminalTabs{
		look: func(ctx context.Context) (map[string]cmuxTab, error) {
			out, err := cmuxCall(ctx, "--json", "--id-format", "uuids", "tree", "--all")
			if err != nil {
				return nil, err
			}
			return parseCmuxTree(out)
		},
		busy: func(ctx context.Context, tty string) (string, error) {
			if !cmuxTTY.MatchString(tty) {
				return "", errors.New("cmux named no terminal")
			}
			ctx, cancel := context.WithTimeout(ctx, cmuxStep)
			defer cancel()
			out, err := exec.CommandContext(ctx, "/bin/ps", "-t", tty, "-o", "stat=,comm=").Output()
			if err != nil || strings.TrimSpace(string(out)) == "" {
				return "", errors.New("ps listed nothing on " + tty)
			}
			return ttyRunning(string(out)), nil
		},
		close: func(ctx context.Context, workspace string) error {
			if !cmuxUUID.MatchString(workspace) {
				return errors.New("not a workspace UUID")
			}
			_, err := cmuxCall(ctx, "close-workspace", "--workspace", workspace)
			return err
		},
	}
}

// openInTerminal opens a new Terminal window and types the fixed line into
// it. It returns the window's id.
func openInTerminal(ctx context.Context, files terminalFiles) (string, error) {
	var out, stderr bytes.Buffer
	osa := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", terminalScript, files.line)
	osa.Stdout, osa.Stderr = &out, &stderr
	if err := osa.Run(); err != nil {
		return "", errors.New(terminalRefusal(stderr.String(), ctx.Err()))
	}
	return strings.TrimSpace(out.String()), nil
}

// terminalRefusal is the owner's words for osascript's failure.
func terminalRefusal(stderr string, ctxErr error) string {
	switch {
	case ctxErr != nil:
		return "Terminal didn't answer in time."
	case strings.Contains(stderr, "-1743"):
		return "The Mac hasn't let Jevons control Terminal. Allow it in System Settings › Privacy & Security › Automation."
	case strings.Contains(stderr, "-600"), strings.Contains(stderr, "-10810"):
		return "Terminal couldn't be started."
	}
	first, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	if len(first) > 160 {
		first = first[:160]
	}
	if first == "" {
		return "Terminal didn't open the window."
	}
	return "Terminal didn't open the window: " + first
}
