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
	"strconv"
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
// started first (cmuxReach). cmux is the only place a command goes: a cmux
// that does not answer is asked once more, and then the tap is refused, saying
// so, for the owner to tap again. Another app is never opened in its place
// (owner, 2026-12-25). No keystroke is injected into a window the owner has,
// so no Accessibility permission is involved.

// cmuxCLI is cmux's own command line tool, which talks to its socket. The
// service's environment may name another socket or password in CMUX_*
// variables; only the password is passed on (cmux's password mode).
// (A variable so tests can put a fake in its place.)
var cmuxCLI = "/Applications/cmux.app/Contents/Resources/bin/cmux"

// cmuxBundle brings the app to the front after its workspace is made.
const cmuxBundle = "com.cmuxterm.app"

// errCmuxSilent is cmux's failure to answer in time. Unlike an error it
// answers with, it leaves open whether it did what it was asked.
var errCmuxSilent = errors.New("cmux didn't answer in time")

// The deadlines are for a Mac under load, which is when they matter. cmux is
// an app: with the screen locked or its windows hidden macOS runs it at
// background priority, and at load 75-115 its own command line then took from
// 20 ms to 9 s to be answered (measured 2026-12-25, docs/design/open-on-mac.md,
// "A slow cmux"), at loads of 150 and more longer than the 10 s once given. A
// call that waits costs nothing; one given up on costs the owner the tap. The
// whole of a tap is bounded by terminalTimeout. (Variables for tests.)
var (
	// cmuxStep bounds one call to cmux. A call that changes nothing is made
	// once more when it is not answered.
	cmuxStep = 30 * time.Second
	// cmuxLaunchWait is how long a cmux the service has just started has to
	// open its socket: within a second on an idle Mac, much longer on a busy
	// one.
	cmuxLaunchWait = 30 * time.Second
	// cmuxNewWait is how long a workspace cmux has just named is given to be
	// one it can answer about, before it is dropped for a new one.
	cmuxNewWait = 10 * time.Second
)

// cmuxLaunchPoll is how often the socket is tried while cmux starts.
const cmuxLaunchPoll = 200 * time.Millisecond

// cmuxPing asks cmux's socket whether it is there; cmuxLaunch starts the app
// without bringing it to the front (the owner's screen is not touched until
// the workspace exists). Tests replace both.
var (
	cmuxPing  = func(ctx context.Context) error { _, err := cmuxCall(ctx, "ping"); return err }
	cmuxFront = func(ctx context.Context) {
		_ = exec.CommandContext(ctx, "/usr/bin/open", "-b", cmuxBundle).Run()
	}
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

// openOnMac runs the words in a new cmux workspace when job.Run; else it types
// them at the prompt without running them, and puts them on the clipboard.
// The clipboard is for the owner who reads a typed-only command; a command
// that runs has no need of it, and a clipboard is another place for its words.
// When cmux cannot be used the tap is refused with why, and nothing else is
// opened.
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

	window, why, unsure := openInCmux(ctx, files, job)
	if unsure {
		// The line may be in the shell by now, and running. Closing the
		// workspace would stop it part way and sending it again would type
		// into what runs, so neither happens: the owner is told where to
		// look. It counts as opened: the command's start and end are watched
		// for as for any other, and the same block is not run again while it
		// may be going.
		return terminalOpened{Via: "cmux", Window: window, Note: fmt.Sprintf("%s, so Jevons did not try again. Look in the workspace %q on the Mac.", terminalUnconfirmed, job.Name)}, nil
	}
	if why == "" {
		return terminalOpened{Via: "cmux", Window: window}, nil
	}
	_ = os.Remove(files.words)
	_ = os.Remove(files.script)
	if copied {
		why += " The command is on the Mac's clipboard."
	}
	return terminalOpened{}, errors.New(why)
}

// cmuxCall runs cmux's command line and returns what it printed. Its failure
// carries the first line of what it said.
func cmuxCall(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cmuxStep)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmuxCLI, args...)
	// The command line gives up by itself after a time of its own, reported as
	// an error: it is told to outlast this deadline, so that one rule holds.
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "CMUX_QUIET=1", "CMUXTERM_CLI_RESPONSE_TIMEOUT_SEC=" + strconv.Itoa(int(cmuxStep/time.Second)+5)}
	// A call that is given up on must not wait on a child that holds its pipes.
	cmd.WaitDelay = time.Second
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
		if strings.Contains(first, "Command timed out") {
			return "", errCmuxSilent
		}
		if len(first) > 160 {
			first = first[:160]
		}
		return "", errors.New(first)
	}
	return strings.TrimSpace(out.String()), nil
}

// cmuxAsk is cmuxCall for a call that changes nothing: one that is not
// answered is made once more.
func cmuxAsk(ctx context.Context, args ...string) (string, error) {
	out, err := cmuxCall(ctx, args...)
	if errors.Is(err, errCmuxSilent) && ctx.Err() == nil {
		log.Printf("terminal: cmux did not answer %s; asking once more", cmuxVerb(args))
		return cmuxCall(ctx, args...)
	}
	return out, err
}

// cmuxVerb is the command among args, for the log.
func cmuxVerb(args []string) string {
	for i, a := range args {
		if a == "--json" || a == "--id-format" || (i > 0 && args[i-1] == "--id-format") {
			continue
		}
		if a == "workspace" && i+1 < len(args) {
			return "workspace " + args[i+1]
		}
		return a
	}
	return "a call"
}

// cmuxRefusal is the owner's words, on the card, for cmux's failure.
func cmuxRefusal(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "access denied"), strings.Contains(lower, "not allowed"), strings.Contains(lower, "password"), strings.Contains(lower, "unauthorized"):
		return "cmux isn't letting Jevons control it. Set its automation socket mode to allow other programs (cmux Settings › Automation)."
	case msg == "", msg == errCmuxSilent.Error():
		return "cmux didn't respond; tap to try again."
	}
	return "cmux didn't respond; tap to try again. (" + msg + ")"
}

// cmuxGone is cmux saying it knows nothing of the workspace or surface named.
func cmuxGone(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "ref not found") || strings.Contains(err.Error(), "Workspace not found") || strings.Contains(err.Error(), "Surface not found"))
}

// openInCmux makes a new cmux workspace, focused, with the topic's repo as its
// directory when the topic file names one, and types the one fixed line and
// Return into it. That Return runs the fixed line only; the owner's words are
// run, when they are to be, by the shell (terminalHook). It returns the
// workspace UUID or why cmux could not be used. unsure is true when the
// line might have reached the shell before the send timed out.
//
// A workspace cmux named and then does not know is dropped for a new one,
// once: nothing has been sent to it.
func openInCmux(ctx context.Context, files terminalFiles, job terminalJob) (window, why string, unsure bool) {
	if _, err := os.Stat(cmuxCLI); err != nil {
		return "", "cmux isn't installed.", false
	}
	if why := cmuxReach(ctx, cmuxPing, cmuxLaunch, cmuxLaunchWait, cmuxStep); why != "" {
		log.Printf("terminal: cmux could not be reached: %s", why)
		return "", why, false
	}
	failed := func(step string, err error) (string, string, bool) {
		log.Printf("terminal: cmux %s failed: %v", step, err)
		return "", cmuxRefusal(err.Error()), false
	}
	for again := false; ; again = true {
		workspace, made, err := cmuxCreate(ctx, job)
		if err != nil {
			return failed("workspace create", err)
		}
		if job.recordWorkspace != nil {
			if err := job.recordWorkspace(workspace); err != nil {
				log.Printf("terminal: could not record cmux workspace %s: %v", workspace, err)
				return "", "Jevons could not save the new cmux workspace ID.", false
			}
		}
		// drop gives up the workspace just made, which nothing was sent to.
		drop := func(err error) {
			log.Printf("terminal: cmux does not know the workspace %s it just made (%v); making a new one", workspace, err)
			if _, err := cmuxCall(ctx, "close-workspace", "--workspace", workspace); err != nil && !cmuxGone(err) {
				log.Printf("terminal: cmux workspace %s was not closed: %v", workspace, err)
			}
		}
		listed, err := cmuxListed(ctx, func(ctx context.Context) (string, error) {
			return cmuxAsk(ctx, "--json", "--id-format", "uuids", "list-pane-surfaces", "--workspace", workspace)
		}, cmuxNewWait)
		if cmuxGone(err) && !again {
			drop(err)
			continue
		}
		if err != nil {
			return failed("list-pane-surfaces", err)
		}
		var panes struct {
			Surfaces []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"surfaces"`
		}
		if err := json.Unmarshal([]byte(listed), &panes); err != nil || len(panes.Surfaces) != 1 || panes.Surfaces[0].Type != "terminal" || !cmuxUUID.MatchString(panes.Surfaces[0].ID) || (made != "" && panes.Surfaces[0].ID != made) {
			return "", "The new cmux workspace has no terminal.", false
		}
		surface := panes.Surfaces[0].ID
		// A send that is never started is not one cmux may have received.
		if ctx.Err() != nil {
			return failed("send", errCmuxSilent)
		}
		// The fixed line, then Return: send reads "\n" as Return. The line has
		// no backslash, and "--" keeps it from being read as a flag. It is
		// never sent twice: the first may be running, and would be typed into.
		if _, err := cmuxCall(ctx, "send", "--workspace", workspace, "--surface", surface, "--", files.line+`\n`); err != nil {
			if errors.Is(err, errCmuxSilent) {
				log.Printf("terminal: cmux did not confirm the send to workspace %s", workspace)
				return workspace, "", true
			}
			if cmuxGone(err) && !again {
				drop(err)
				continue
			}
			return failed("send", err)
		}
		cmuxFront(ctx)
		return workspace, "", false
	}
}

// cmuxCreate makes the request's workspace and returns its UUID and, when cmux
// said it, its terminal's. A create cmux does not answer may still have made
// it, so before asking again the workspace carrying this request's mark is
// looked for, and taken when it is there.
func cmuxCreate(ctx context.Context, job terminalJob) (workspace, surface string, err error) {
	// Store only the UUID returned by create, or found by the mark no other
	// request has. A name or short ref cannot establish ownership across a
	// cmux restart.
	mark := cmuxMark(job.Token)
	args := []string{"--json", "--id-format", "uuids", "workspace", "create", "--name", job.Name, "--description", mark, "--focus", "true"}
	if job.Dir != "" {
		args = append(args, "--cwd", job.Dir)
	}
	for try := 1; ; try++ {
		made, err := cmuxCall(ctx, args...)
		if err == nil {
			var created struct {
				Workspace string `json:"workspace_id"`
				Surface   string `json:"surface_id"`
			}
			if err := json.Unmarshal([]byte(made), &created); err != nil || !cmuxUUID.MatchString(created.Workspace) {
				return "", "", errors.New("cmux did not return a workspace UUID")
			}
			return created.Workspace, created.Surface, nil
		}
		if !errors.Is(err, errCmuxSilent) || ctx.Err() != nil {
			return "", "", err
		}
		log.Print("terminal: cmux did not answer workspace create; looking for the workspace before asking again")
		out, lookErr := cmuxAsk(ctx, "--json", "--id-format", "uuids", "tree", "--all")
		if lookErr != nil {
			return "", "", err
		}
		seen, lookErr := parseCmuxTree(out)
		if lookErr != nil {
			return "", "", err
		}
		for id, tab := range seen {
			if tab.Mark == mark && cmuxUUID.MatchString(id) {
				log.Printf("terminal: cmux had made workspace %s", id)
				return id, "", nil
			}
		}
		if try == 2 {
			return "", "", err
		}
	}
}

// cmuxListed asks for a new workspace's panes. cmux can name a workspace it
// made before it can answer about it ("Workspace ref not found"), so that one
// answer is asked again for wait; any other is taken as it is.
func cmuxListed(ctx context.Context, list func(context.Context) (string, error), wait time.Duration) (string, error) {
	deadline := time.Now().Add(wait)
	for {
		listed, err := list(ctx)
		if err == nil || !cmuxGone(err) || time.Now().After(deadline) {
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
	late := cmuxRefusal(errCmuxSilent.Error())
	switch {
	case errors.Is(err, errCmuxSilent):
		log.Print("terminal: cmux is slow to answer; asking again")
		wait = busy
	case !cmuxDown(err.Error()):
		return cmuxRefusal(err.Error())
	default:
		log.Print("terminal: cmux is not running; starting it")
		if err := launch(ctx); err != nil {
			log.Printf("terminal: cmux could not be started: %v", err)
			return "cmux isn't running and could not be started; tap to try again."
		}
		late = "cmux was started but didn't respond; tap to try again."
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
			out, err := cmuxAsk(ctx, "--json", "--id-format", "uuids", "tree", "--all")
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
