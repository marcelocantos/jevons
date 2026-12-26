# Open on Mac

The owner reads topics on the Fold or Pippa. Some topics hold a command
to run in a terminal on the Mac: a go-live script, a `sudo` install. Typing
it from the phone's screen into the Mac's keyboard is error-prone. The
owner asked for a longer-term solution on 2026-12-22.

A block fenced as a shell (`sh`, `bash`, `zsh`, `shell`) in a topic's detail
has a **Run on Mac** button under it
on an allowed pad. Tapping it opens a new **cmux** workspace on the Mac,
focused, in the topic's repo when the topic file names one, and **runs the
command there**: the shell takes the words as if they had been typed at the
prompt and Return pressed, so the owner sees them, and their output, in the
workspace. (Until 2026-12-22 a tap only typed the command in and the owner
pressed Return; the owner asked for it to run: "It only pastes them in; it
doesn't run them.") The pad then shows the Mac's answer under the button:
"Running in cmux on the Mac…", and when it has ended "Ran in cmux on the
Mac. It succeeded, in 12 s." or "It failed with exit status 2, after 3 min
5 s." (red); or "Not opened." followed by the reason.

**Type-only blocks.** Some commands should never run on a tap (a `sudo`
install the owner wants to read first, anything destructive). The Overseer
marks such a block by writing the word `type-only` after the fence's
language:

````
```sh type-only
sudo make install
```
````

The button then reads **Open on Mac**, and a tap does what taps did before:
the command is typed in at the prompt and put on the Mac's clipboard, and
the owner reads it and presses Return. The pad says "Opened in cmux on the
Mac, not run. Press Return there to run it." The marker is the fence's
second word, so it does not change block numbering or the pad's parser, and
the words themselves are unchanged. Only a fence that names a shell runs:
`sh`, `bash`, `zsh` or `shell`, with nothing after the language or with the
explicit marker `run` (```` ```sh run ````), which says the author chose to.
**A bare fence never runs** (```` ``` ````: a log, a file tree, a quoted
message), nor does `console`, `terminal` or `command`: those are only ever
typed, whatever follows them. **Anything else after the language also keeps a
block from running** (`typeonly`, `type_only`, `{.x}`), so a misspelt marker
fails towards not running. The Overseer's record tool refuses an unmarked
shell block holding a destructive pattern (`--force`, `rm -rf`, `sudo`,
`reset --hard`, ...) until the author marks it `run` or `type-only`
(`scripts/record.cjs` in the Overseer's repo), and **the service does the
same**: an unmarked shell block holding one of those patterns is typed, never
run, however the topic file was written (`terminal_destructive.go`, cases in
`testdata/terminal-destructive.json`). **The table is a lint, not a security
boundary**: it catches a destructive command its author wrote plainly and
forgot to mark, and a block can hide one from it. The marker is part of what the pad is shown: the
digest covers it (below), so removing the marker after the pad drew "Open on
Mac" cannot turn that tap into a run.

A cmux that is installed but not running is started first (`open -g -b
com.cmuxterm.app`, behind whatever is on screen) and its socket tried every
200 ms for up to 30 s (`cmuxLaunchWait`).

**cmux is the only place a command goes.** No other app is ever opened in its
place (the owner, 2026-12-25: "why does it do it ever, for that matter?";
until then a cmux that did not answer sent the command to a Terminal window).
A tap cmux cannot take is refused and the card says why, in red: "Not opened.
cmux didn't respond; tap to try again." The button is still there, and the
service's log names the call that failed. Out of the box cmux's socket accepts
only processes started inside cmux (`cmuxOnly`), so the service, a
LaunchAgent, is refused until the owner sets `automation.socketControlMode` to
`automation` in `~/.config/cmux/cmux.json` (or Settings › Automation); the
card says this. Jevons does not change cmux's settings. If the owner prefers
cmux's `password` mode, the service passes its own `CMUX_SOCKET_PASSWORD`
environment variable on to cmux's command line.

### A slow cmux

A loaded Mac is normal here, and a slow answer is not a failure.

Measured 2026-12-25 at load average 75-115, screen locked, `ping`, `workspace
list` and `tree --all` every few seconds: medians 30-300 ms, with answers of
4.3, 6.4, 7.6 and 8.9 s; in the preceding day, at higher load, the 10 s then
given to a call was passed often enough to send 3 taps in 22 to Terminal and
to log "cmux could not be asked" dozens of times. From a shell on an idle cmux
the same calls take 10-40 ms, so the command line's own start is not the cost.
The cmux app was running at priority 4, the background band macOS gives a
hidden app (App Nap), against 31 for the service and for cmux's shells, so
under load it gets little processor. Activating it while the screen is locked
did not raise it.

So (`terminal_darwin.go`):

- One call to cmux is given 30 s (`cmuxStep`); its command line is told to wait
  longer than that, or it gives up first with "Command timed out".
- A call that changes nothing (`ping`, `list-pane-surfaces`, `tree`) that is
  not answered is made once more.
- A `workspace create` that is not answered may have made the workspace: it is
  looked for by the request's mark (the description) and taken if there;
  otherwise it is asked once more.
- A `send` is never repeated: the first may be running, and the second would
  be typed into it (below).
- A workspace cmux names and then does not know ("Workspace ref not found") is
  asked about for 10 s (`cmuxNewWait`), then dropped for a new one, once.
- The whole tap is bounded by `terminalTimeout` (150 s); the card reads
  "Opening on the Mac…" meanwhile.

## What is offered

- **Two sources of words, both the service's to read.** The Overseer's
  topics, from `topics.json` as the service reads it (`topicFeed.source`),
  and a tool's notices (`notice:`), from the commands its producer named
  with `--run` (below). Pad topics and every other service card (`context:`),
  messages, applets and every table a pad writes are never a source. The
  service looks up a topic's text in the file when the request arrives,
  reading the file again for that request (not the watcher's last copy), and
  refusing when it cannot be read; a notice's text is the service's own
  record, which a broken topic file does not stop.
- **A notice's commands** (`jevons notify raise --run`, notices.md). Each is
  one `sh` block under the card, at most four. Title and body are never read
  for commands. A command that no block could hold is left out and the card
  says why; the notice is raised all the same. `--type-only` fences them
  `type-only`, and **a command matching the destructive table is typed, never
  run, whatever its fence says** (`noticeHeld`): the fence on a notice is a
  producer's word, not the Overseer's reading of that command. A raise that
  changes the commands is a new occurrence (age, snooze and digest), and the
  fingerprint detail names the card under the command.
- **The topic's `detail` and each question's own `detail`** (`part` is
  `""` or the question's id). A follow-up's detail is not offered.
- **Closed fenced blocks whose language is empty or a shell** (`sh`, `bash`,
  `zsh`, `shell`, `console`, `terminal`, `command`). A `json` or `go` block
  has no button. Of these, only `sh`, `bash`, `zsh` and `shell` may run on a
  tap; the rest are typed only.
- **Topics as this pad is shown them.** The lookup is among the topics the
  pad is shown, as it is shown them (`projectTopics`): a dismissed topic, a
  trial not yet shown, or a question already answered offers no block, and a
  request for one (from a digest the pad kept) is refused like a retired one.
- **A topic file only the owner can have written.** `readShared` refuses a
  topics file, or its folder, not owned by the user or writable by group or
  others: what it says is run.
- **Words that pass the filter** (below).
- **Allowed devices only.** `terminal_devices` in `jevons.json` lists
  pairing IDs, the same IDs as `location_device`. Unset means the feature
  is off. A device not on the list is offered no block, and a request it
  writes anyway is refused.

Blocks are numbered from one in the order they are written. The pad's
Markdown parser (`markdown.luau`) and the service (`fencedBlocks`,
`terminal.go`) use the same rule to number them: three or more backticks
open a block, and a line of at least as many backticks and nothing else
closes it, so a block of four can show an example of three.

## Facts (sqlpipe)

| Table | Database, writer | Key | Meaning |
|---|---|---|---|
| `terminal_block` | chat, service | rowid; (`topic_id`, `part`, `n`) UNIQUE | A block this device may offer: its `text`, `run` (1: a tap runs it; 0: marked `type-only`) and `hash` (SHA-256, hex, of the words and of `run`). Written with the topic rows, only into an allowed device's chat database. |
| `terminal_request` | device, pad | rowid; `id` UNIQUE | The owner tapped Open on Mac under block `n` of `topic_id`/`part`, shown with `hash`, at `at`; `run` is 1 when the button said it runs the command (Run on Mac), 0 when it said "not run". Holds no words. The pad keeps its newest 20. The service runs a command only when both the file (`terminal_block.run`) and the request say so: a bundle that predates `run` has no such column (or the host adds it as 0), drew every button "not run", and its taps only type. |
| `terminal_open` | chat, service | rowid; `request` UNIQUE | The service's answer: `opening`, `opened` or `refused` with `problem`. |
| `terminal_run` | chat, service | rowid; `request` UNIQUE | Where an opened request's command went (`via`: `cmux`; rows from before 2026-12-25 may say `Terminal`), what the owner should know about it (`note`, the owner's words, usually empty), `mode` (`starting`: asked to run, and the window's shell has not yet reported; `unheard`: nothing heard for 30 s, so whether it ran is not known; `run`: the shell said the Mac started it; `type`: only typed in, the owner presses Return; `held`: it was to run and the shell left it typed; `nodir`: the window could not go to the topic's folder, and neither typed nor ran it; `notrun`: the shell accepted the words but did not run them as shown: a hook of the owner's rewrote the line, or it could not parse it) and how it ended: `ended` (ms, 0 until it has), `code` (exit status), `took` (ms). Never the output. |
| `terminal_workspace` | chat, service | rowid; `workspace_id` UNIQUE, `request` UNIQUE | A cmux workspace Jevons made, by the UUID cmux returned, for `request` (and its `topic_id`, `part`, `n`, `hash`): `created`, `started`, `ended` and `code` (NULL until the shell reports), then `closed` (ms, NULL while it is open) and `closed_how` (`closed`: Jevons closed it; `gone`: it was already gone from cmux). Kept apart from the pad's rolling list of requests, and the only ground on which a workspace is ever closed. |

A run is a fact about one request, written with its `opened` answer and
completed once. The service finds how it is going from files in
`<JEVONS_HOME>/terminal/` named by a token derived from the device and the
request id (`terminalToken`), never stored: `started-<token>` ("ran" when
the command began, "held" when the shell would not run it, "nodir" when it
could not go to the topic's folder, "notrun" when the line it accepted was not
what it ran) and `done-<token>` (its end). The start
note stays until the end is read, so a service that restarts between the
window and the command's end still knows the command started: when a
session opens (not at the pad's next write) it re-reads the unfinished
`terminal_run` rows and watches again, and settles any answer left
`opening`, and a running command stays "Running…". It watches for 24 hours. A command asked to run that
says nothing for 30 s is marked `held` and the pad says "Typed in cmux on
the Mac, but it didn't start. Press Return there to run it." (If it starts
after all, the mode goes back to `run`.) A command that was only typed, and
that the owner never runs, runs edited, or runs in another shell, has no
end, and the pad keeps saying "not run".

The pad draws the button only when `terminal_block` holds that block with
exactly the words the pad drew. What the Mac runs is therefore what the
owner was shown, even if the two parsers ever disagree. Tapping writes one
`terminal_request`. Nothing else is stored on the device.

**Run on Mac needs the owner's fingerprint** (2026-12-23,
docs/design/step-up.md). The tap signs a challenge over the block's digest
with the device's biometric-bound key, and the service runs the command
only when that signature verifies. A tap without one only types. Open on
Mac, which runs nothing, is unchanged.

The service reads requests that have no answer. For each one it:

0. Looks at no more than 20 new requests a sync, newest first; the rest
   wait for the next (a pad keeps 20, and the owner taps one at a time).
1. Refuses it when the device is not allowed or the request is malformed.
2. Refuses it when its time is more than a minute from the Mac's (the pad
   was offline or the service was down). This is before the ledger: such a
   request can never be acted on, so it costs the ledger nothing.
3. **Enters the request's token in its own ledger** (below) and refuses it
   as "already handled" if the token was there. Everything after this is
   decided once per request id, for good.
4. Reads the topic file again and looks up block `n` of the topic. It
   refuses when the file cannot be read, the topic is gone, the block cannot
   be opened, or the SHA-256 of the file's words and mode is not the `hash`
   the pad was shown ("The command has changed since it was shown.").
5. Runs the block only if the request's `run` says the owner was shown
   "Run on Mac"; otherwise only types it. Refuses a block to run whose own
   previous run, opened less than two minutes ago, has not ended ("That
   command is still running on the Mac."), and applies the rate limit; the
   check and the reservation are one step, so two pads tapping at once
   cannot both pass.
6. Writes `opening` to its own database **before** it acts, then opens the
   window and writes `opened` or `refused` with the reason. A process that
   finds `opening` for a request it did not start (the service restarted
   mid-way) writes `refused`. It never acts on that request again.

Answers to requests the pad no longer holds are deleted. A sync with
nothing new writes nothing.

### The ledger: a request is single-use

Each request id is acted on, or refused, once, whatever happens to the pad's
rows or the chat database. The service writes a line (`milliseconds token`,
the token being the one derived from the device and request id) to
`<JEVONS_HOME>/terminal-requests`, `0600`, and syncs it **before** it decides
anything about the request. The file lives outside the swept `terminal/`
directory and is kept for 30 days (the freshness check is one minute).
A line that cannot be read is an error and turns Open on Mac off ("can't
keep its record of taps"), never an empty ledger; an unfinished last line is
ignored, because a request's line is written before the service acts on it.

A request dated ahead of the Mac's clock is entered with its own date, so it
cannot be taken up when that time comes, and refused. Only up to five minutes
ahead (`terminalAhead`): one dated further out is refused with no line, so a
wrong clock or a made-up date cannot leave a line the ledger keeps for a month
past that date. Its refusal stands while the pad keeps the row; the residue is
a row the pad drops and later brings back, dated far enough ahead that its
time then comes, which would be fresh and unrecorded. The pad writes its own
rows and dates them from its clock, so this takes a pad that is wrong or
hostile, not a tap.

Why a ledger: before it, the only record of an answered request was the
`terminal_open` row in the chat database, which the service deletes when the
pad drops the request. A request row that was dropped (the pad keeps its
newest 20) and came back from a sync (an older replica catching up) within
the minute was answered afresh. It typed the command a second time (probe
test, 2026-12-22, against `de2434a59`). A request that was refused for a
passing reason (the rate limit, a stale time) could likewise be taken up
later. Now the second sight is "That tap was already handled."

## On the Mac

`openOnMac` (`terminal_darwin.go`):

- Writes the words to a fresh `0600` file in `<JEVONS_HOME>/terminal/`
  (`0700`), and beside it a zsh file (`terminalHook`) that is the
  service's own text with only checked paths and a 1 or 0 filled in. Files
  older than ten minutes are swept (a claim, a start or an end note, 48
  hours).
- When the block is type-only, puts the words on the clipboard with
  `pbcopy`. A command that runs is not put on the clipboard: the owner has
  no use for it there, and a clipboard is one more place for its words.
- Tries cmux through its command line (`/Applications/cmux.app/…/cmux`,
  which talks to its socket): `ping`; `workspace create --name … --focus
  true [--cwd <repo>]`; `list-pane-surfaces` for the new terminal; and
  `send` of one fixed line and Return to it. Then it brings cmux forward.
  The name is "Jevons · " and the topic's title cut to 40 printable
  characters. The directory is the topic's `repo` (`github.com/org/name`
  or `org/name`, both `~/work/github.com/org/name`; `host.tld/org/name` for
  another host; or an absolute path; the forms are one table,
  `internal/service/testdata/terminal-repo-forms.json`, which the
  Overseer's record tool checks its own reading against; a repo that is not
  text, or not one of these, refuses the tap and says what to write; the repo
  is part of the block's digest, so a changed repo refuses an old button)
  only when it is an existing
  directory under the owner's home, symlinks followed, and its name needs
  no quoting. A topic whose `repo` names no such folder refuses the tap: a
  command written for a repo never runs in the home folder instead. A topic
  with no `repo`, and every notice, runs in the home folder. The window's own
  shell goes there (`cd`) before it loads the words, so a workspace that
  opened somewhere else is in the same folder;
  if it cannot go there, it stops, types and runs nothing, and the pad says
  so in red (`nodir`). The service saves the UUID returned by cmux in
  `terminal_workspace` before sending the command. The fact links the workspace
  to its request and fence and records the shell’s timestamps and exit code
  when it finishes. A workspace is closed later, on those facts ("Closing its
  workspaces" below), never as part of opening, except the empty one cmux
  does not know ("A slow cmux"). If `send` does not
  answer in time, the line may be in the shell and running, so it neither
  closes the workspace nor sends again. It counts as opened, with
  the note "cmux didn't confirm it got the command, so Jevons did not try
  again. Look in the workspace …": its start and end are watched for like
  any other, and the same block is not run again while it may be going.

### Closing its workspaces

Run on Mac makes a workspace per tap, so they pile up unless something closes
them (`terminal_close.go`). Jevons closes only a workspace it has a
`terminal_workspace` row for, by the UUID cmux returned at create, and decides
on the facts in that row alone, so a restart of the service changes nothing:

| How the command went | Closed |
|---|---|
| Exited 0 | 2 minutes after the exit |
| Failed | 24 hours after the exit, so the owner can read it |
| No end ever reported (typed and never run, held, the window could not be set up) | 24 hours after it was made |

When a workspace comes due, cmux is asked what it holds now (`cmux tree
--all`, one call for every due workspace) and the workspace is closed only if
all of these hold at that moment; otherwise it stays, and is asked about again
15 seconds later, then less often, down to once a minute:

- its description is still the mark Jevons gave it for that request;
- it is not the selected workspace of any cmux window (the one the owner is
  looking at, or last looked at);
- it holds exactly the one terminal it was made with (the owner has not split
  it or added a tab);
- nothing runs in that terminal but the shell and what its prompt keeps
  (`login`, `zsh`, `gitstatusd`), read from `ps` for the terminal's tty. Any
  other program, in the foreground or the background, keeps it open.

A workspace that is no longer in cmux (the owner closed it) is recorded as
`gone`. A cmux that does not answer, or is not running, decides nothing and is
never started for this. Each workspace that stays open says why in the
service log once, not every pass. A workspace with no row (one the owner
made, or one Jevons made before it recorded UUIDs) is never closed, whatever
its name or description. Rows are forgotten 30 days after the close.

The passes run against the chat databases of the sessions that are open, so
after a restart of the service a device's workspaces are taken up again when
that device next syncs.

The result outlives the workspace: `terminal_run` keeps the exit status and
the time taken, and the card shows them. The output does not (see "Threats
considered": Jevons never reads it), so a command whose point is what it
prints should be read before the owner looks away for two minutes.

The fixed line, typed into the new window's shell:

  ```
   if [ -n "$ZSH_VERSION" ]; then builtin source 'SCRIPT'; else command rm -f -- 'FILE' 'SCRIPT'; echo 'Jevons: Open on Mac needs zsh in the window.'; fi
  ```

The script (`terminalHook`):

1. **Claims the request**: `mkdir <dir>/claim-<token>` (atomic). If that
   fails, another shell already took this request: it prints "this command
   was already started in another window", removes its files and does
   nothing. One request starts at most one command, whatever else goes
   wrong (a retry, a second window).
2. `print -z`s the words into zsh's line-editor buffer, removes both files
   and clears the screen. The window shows a prompt with the command in it.
3. **Run mode only**: has zsh read that one line as written, from before the
   prompt is drawn (when zsh decides whether to expand history) until it is
   parsed, whole: no history expansion (`!`, `^`, which `hist_verify` would
   also leave altered at the prompt), no aliases (global and suffix too), no
   spelling correction, no dropped trailing quote, no blank reduction in
   history, and `#` read as a comment, as the pad showed it
   (`terminalLiteral`). Each option is put back as the owner had it when the
   command ends (or is found not to have run as shown), or as soon as the
   line is held. They stay off for the whole run, not only the line's own
   parse, because zsh parses `$(...)`, backticks and `<(...)` as it runs them:
   a block's shell code cannot use the owner's aliases (the Overseer's
   record tool tells its authors so). It adds a
   one-shot `line-init` hook widget. At the first
   prompt it checks that the editor's buffer is *exactly* the words and
   calls the editor's own `.accept-line` (not a widget a plugin wrapped),
   which is what Return does. If the buffer is anything
   else (a prompt theme or plugin touched it) it does not accept it, writes
   "held" to `started-<token>` and leaves the words at the prompt for the
   owner. Return is never sent as a keystroke, so no line break of the
   owner's words can run anything.
4. Adds a `preexec` and `precmd` hook that wait for the first command line
   equal to those words (the accept-line above, or the owner pressing Return
   on them unedited in type-only mode), write "ran" to `started-<token>`
   (only preexec says "ran": a line it accepted that reaches preexec as other
   words, or never reaches it because it does not parse, writes "notrun", no
   end, and the hooks come out),
   and when it ends write `status start end` to the done file, whole or not
   at all, and take the hooks out. In cmux it also sets a `jevons` status
   pill on the workspace (`ran, ok` or `failed, exit N`). The command's
   output is never read, kept or sent: it can hold secrets, and the pads
   sync.

The owner's words never pass through AppleScript string quoting, a shell
parser or a keystroke. The typed line contains only a path that the
service chose and checked against `^[A-Za-z0-9/._-]+$`. No Accessibility
keystroke injection is used.

## Multi-line blocks

Multi-line blocks are allowed. In zsh's editor buffer a block of several
lines is one buffer. Nothing in it runs until the line is accepted, and
accepting it runs all of it, as one line. A `cd` followed by a script, the
commonest shape, works as written. There is no "first line runs on paste"
hazard, because nothing is pasted into the window.

The clipboard copy of a type-only block is for the owner to paste somewhere
by hand. zsh in Terminal uses bracketed paste, so a pasted block does not run
either. The filter also refuses everything that could end a bracketed paste
or send a carriage return.

## The filter (`terminalProblem`)

Refused:

- Every control character except line feed and tab: CR, ESC (so no
  `ESC[201~` bracketed-paste end and no terminal sequence), NUL, BS, VT,
  FF and DEL.
- C1 controls (U+0080–U+009F, including the 8-bit CSI).
- Format characters (Cf: bidirectional overrides and isolates, zero-width
  characters, BOM).
- Line and paragraph separators.
- Every space that is not U+0020.
- Invalid UTF-8.
- An empty block, more than 4 KiB, or more than 40 lines.

## Rate and audit

No two windows open within 2 s. At most six windows open in any five
minutes. A block to run is refused while its last run, opened less than two
minutes ago, has not ended (a second tap on the same button while the
first is going; after two minutes the owner's second tap is theirs to
make). Every request is logged once with the device, topic, part,
block number and the first 12 hex digits of the hash, never the words,
and then logged again with the outcome (`terminal: device … opened
(window N)` / `refused: …`); a block to run is logged as `running`.

## Shutdown

The Mac's part of a tap (cmux, osascript) and the watch for a command's end
run on goroutines the book owns (`terminalBook.life`, a `background`, shared
with Play). They write into a session's databases when they finish, so they
may not outlive them: `Server.Close` stops the books, and waits for them,
before it closes any session; a lab session stops its own first. Stopping
cancels an open in flight, and a stopped book writes nothing more to the
session, so the answer stays "opening" and the next process refuses it as
interrupted, as after any restart. A book that has been stopped takes no new
request. (A test that closed the databases while a launch's goroutine was
still waking the session was a data race in Play's and Open on Mac's tests,
under `-race`; the fix is this lifecycle, not a wait in the tests.)

## A web address

The owner, 2026-12-24, from the Fold: "anywhere a URL appears a long press
could offer a context menu, and for now the only item there would be 'open on
server'". The pad's word for the server is "Mac".

**On the pad** (`linkmenu.luau`). Holding an address puts up a menu with Open
on Mac and Copy; items are a list (`ITEMS`), so more can be added. Open on Mac
is offered only while the service says this device may (`open_on_mac`); Copy
always is. The host is shown whole on its own lines, the rest of the address
below it, cut in the middle if long. What can be held:

| What | How it says it was held |
|---|---|
| A link in text: replies, messages, quotes, tables, topic detail and card words | `app.on_link` with `hold` (Android's `LinkSpan`; iOS lays the words out again to find the link under the finger, `LinkHit.swift`) |
| A topic's link button, a secret card's or notice's link | `on_long_press`, bound to the address as drawn (`linkmenu.bind`) |
| The owner's own message with an address, while it is a button | its hold; **Edit moves to the tap** for such a message |

An address inside code (backticks or a fence) is shown as typed and is not
held. A hold on a link used to copy the address; Copy in the menu does.

**Facts.** The pad writes `link_menu` (the menu that is up) and
`browse_request` (`id`, `url`, `at`). The service answers each request once in
`browse_open` (`opening` before the Mac acts, then `opened` or `refused` with
words). The pad says "Opened on Mac" or the reason; "Opening on Mac…" after 2 s
and "The Mac hasn't answered" after 65 s, past the minute a request lives, so it
can't open late. While one address is on its way a second tap asks nothing.

**On the Mac** (`browse.go`). The address comes from the pad, so it is checked
here: `browseProblem` allows only `http://` and `https://` with a host, no user
name or password, no space, control, invisible character or backslash, a port
of 1 to 65535, a host of letters (any script), digits, `.` and `-` or a
bracketed IPv6 address, at most 2,048 bytes: what a browser would not load is
refused, not reported as opened. `browseOnMac` runs `/usr/bin/open -u` with the
address as its one argument, never through a shell. It shares Open on Mac's allowed devices
(`terminal_devices`), ledger (a request is used once, across restarts) and
one-minute freshness; at most 10 pages in 5 minutes, a second apart. There is
no fingerprint: opening a web page does no more than the owner asked. A request
left `opening` by a stopped service is refused, never retried. Logs name the
host, never the address.

What an allowed pad that was stolen or compromised could do: open any web
address, including one on the Mac itself (`http://localhost…`) with the
browser's own sign-ins, at that rate, visibly. It cannot read what the page
shows.

## Threats considered

| Threat | Answer |
|---|---|
| A pad, a compromised bundle or a forged row supplies the command | The request carries no words. Text comes only from the topic file or the service's own notice record, by (topic, part, n). |
| Text from a pad-writable source (pad topics, messages, applets) | Only `topicFeed.source.Topics` and a `notice:` card's own blocks are read; every other `context:` id is refused, and no pad table can write a `notice:` card (`replaceContext` scopes a pad's topics to `context:pad/`). |
| **Who may author a notice's command** | Any process of the owner's account, through `notices.sock` (0600, in the service's 0700 home), where both ends check the peer's user id. The service also raises `notice:` cards itself, under the sources loadmon, car, commentary, jevons, lab, signal and voice (machine.go, teslacar.go, commentary.go, memory.go, submission.go, lab.go, outbound.go, voicebudget.go); one of them carries a command, the constant `outboundInstallSelf` on the notice that the owner's own Signal key changed, which holds sudo and so is only typed, and the socket refuses those names, so a card under one is the service's. No pad, device, T3 or network listener reaches it. That is the trust a process already has over the account; what it gains is a button on the owner's pad, which still needs the owner's fingerprint, shows the command whole and the card's title, never runs a destructive match, and obeys the rate limits. |
| **A spoofed source** (a process raises a notice as `spyder` or `backup`) | Source names identify, and grant nothing: nothing runs without the owner's tap and fingerprint on words shown whole. The title and prompt say what the producer chose, so the owner approves the command, not the name over it. Not recorded: which program asked (the socket's peer is the `jevons` CLI itself, and its parent is a shell for a script producer, so neither would tell a real producer from a forged one). |
| **Replace by key** (a second raise under an existing key swaps the command under a card the owner already read) | The digest covers the words, so an approval of the old command is refused; a changed command is a new occurrence (its age and token change, and a dismissal or snooze of the old one ends); the card's title is in the signed detail. |
| A notice's command destroys something on one tap | `noticeHeld`: a match in the destructive table is typed for the owner, never run. The table is a pattern list, so it narrows the risk and does not remove it: the owner reading the command at the fingerprint prompt is the review. |
| The topic changes between view and tap ("bait and switch") | The SHA-256 the pad was shown, of the words **and of whether a tap runs them**, must equal the file's now, or the request is refused. Taking `type-only` off a block after the pad drew "Open on Mac" changes the digest; so does adding it to one drawn "Run on Mac". |
| **Stale topic**: a topic the Overseer has retired or rewritten, or a topic file that is unreadable, still runs from the service's cached copy | The topic file is read again for each request, not taken from the watcher's last copy (`terminalText` polls, and refuses on a read problem). A retired topic is "gone"; rewritten words fail the digest; a half-written or malformed file vouches for nothing, where the watcher would keep serving its last good copy. Tests: retired, rewritten, malformed, missing, then restored. |
| **Replay** of a tap: the pad's row dropped and brought back by a sync, a duplicate delivery, a refused request retried | The service's own ledger (`terminal-requests`, outside the swept directory, synced before it decides) holds each request id's token for 30 days; a second sight is "That tap was already handled" whatever the pad's rows or the chat database say. The old code kept only the answer row in the chat database, which it deleted when the pad dropped the request, and a dropped-and-returned row ran the command again. A ledger that cannot be read turns the feature off. |
| The same button tapped twice while its command runs (a new request id each time) | A block to run is refused while its last run, opened less than two minutes ago, has not ended; the 2 s gap and the rate limit also apply. Two taps are two runs only after the first has ended, or once two minutes have passed. |
| A second window handed the same request (a cmux retry) runs the command twice | The window's hook claims `claim-<token>` with `mkdir` (atomic) before it loads anything; a second finds it and prints that the command was already started. If cmux does not answer `send` in time, the line may already be running, so the service neither closes the workspace (which would stop it part way) nor sends it again, and says where to look. |
| A misspelt or unknown marker runs a command the Overseer meant to hold | Run is the case only when nothing follows the fence's language. `typeonly`, `type_only`, `{.x}` and any other word keep the block from running. |
| The shell's editor buffer is not the words when the hook accepts the line (a prompt theme, a plugin, an earlier line) | The hook accepts the line only if the buffer is exactly the words, else it leaves them typed and writes "held"; the pad says "Typed in cmux on the Mac, but it didn't start". Silence for 30 s says the same. |
| The pad's parser and the service's disagree on block numbering | The button is drawn only when the service's words for that number equal the words drawn. |
| Execution beyond the words: a trailing newline, CR, a bracketed-paste end, `do script` with the command | The words are not typed or pasted at all: `print -z` loads the editor buffer and the shell's own line editor accepts exactly that buffer, once. Only the fixed wrapper line is typed (with its Return). CR, ESC and C0/C1 controls are refused, so no part of the words can end the line early or start another. |
| Visual deception (bidi, zero-width characters, look-alike spaces, backspaces) | Refused. With a tap that runs, nobody reviews the words in the window first, so the filter, and the pad drawing exactly the words that are run, are the review. Commands that need the owner's eyes at the prompt are marked `type-only`. |
| An unpaired or other paired device | The request needs a paired session (token). It is refused unless the pairing ID is in `terminal_devices`, and such a device is never offered a block. |
| Delay (old rows on re-sync, a service restart) | Requests more than 60 s from the Mac's clock are refused. An interrupted `opening` is refused and never re-run. (Replay proper: the ledger, above.) |
| Typing into a window the owner already has (a restored ssh session, an editor, a password prompt) | The line is sent only to the surface of a workspace made for that request (or found by its mark). |
| Two blocks whose topic and question ids run together (`proj`/`q#2` and `proj#q`/`2`) | The pad names a block, for its button and for what the tap writes, with each part's length first, so the names differ. A test taps both and reads back the requests. |
| Window flooding | 2 s gap and 6 per 5 minutes, shared by all devices. |
| A long id written by a device filling the log | Topic and question ids are cut at 64 characters in log lines. |
| Execution through cmux: `send` types keystrokes | What is sent is the fixed line (a service-chosen path in single quotes, checked against `^[A-Za-z0-9/._-]+$`) and Return. The owner's words reach the shell only through `print -z`, never as keystrokes, so none of their line breaks can run anything. |
| **A forged tap runs a command** (a compromised or stolen allowed pad, a bundle that taps by itself) | Run on tap raises what a forged request is worth, so what it can do is bounded and stated: it can only name a block that is in the Overseer's topic file or an open notice **now**, fenced as a shell (`sh`, `bash`, `zsh`, `shell`) with the exact digest, not marked `type-only`, with a request that says `run`; it cannot supply or edit text, cannot reuse an id, cannot run a block faster than the rate limit (6 windows in 5 minutes, 2 s apart) or twice at once, and works only from a device named in `terminal_devices`. It leaves a window on the Mac's screen, a log line and a fact in the pad. What it cannot be stopped from is running any current shell block of the Overseer's or of an open notice that the pad could have run: the fingerprint on each tap is what holds that. |
| cmux's socket open to other programs | A cmux setting the owner makes, which Jevons never makes for them. Any program of the owner's account can then drive cmux, as any of them can already run commands of its own. `password` mode is supported through `CMUX_SOCKET_PASSWORD`. |
| A device steers the directory or the name | Neither comes from the request. The directory is the topic file's `repo`, checked as an existing directory under the owner's home after following symlinks; the name is the topic's title, printable characters only. Both go to cmux as arguments, never through a shell; the directory also goes into the hook, only when its name is letters, digits and `/._-`. |
| **Mixed versions** (security review, 2026-12-22): a pad on an older bundle draws "Open on Mac, not run" and echoes the digest it was given, which for a block that runs is the run digest | The request carries the pad's own word (`terminal_request.run`); a request without it (an older bundle) or with 0 only types. A tap runs only when the file and the pad both say so. Test: an old bundle's tap on a running block types it. |
| **Unlabelled text runs** (security review): a bare fence (a log, a quoted message) or a console transcript runs on a tap | Only `sh`, `bash`, `zsh` and `shell` fences run; everything else is typed only. The Overseer's record tool refuses an unmarked shell fence with a destructive pattern until it is marked `run` or `type-only`. Tests: bare, `console`, `run` as a language, four-backtick blocks. |
| **Wrong folder** (security review): a fallback window ignored the repo, and a missing repo ran in the home folder | The hook `cd`s to the repo (the home folder when there is none) or stops (`nodir`); a repo that is not there, or leads out of the home folder through a symlink, refuses the tap. Tests: the hook in zsh with a folder, without one and with a missing one. |
| **The command run is not the command shown** (re-review, 2026-12-23): zsh expands `!` after accept-line; with `hist_verify` the altered line was left at the prompt while the pad said "Ran… It succeeded", and the next Return ran it. Aliases, global aliases, spelling correction and a plugin's wrapped accept-line change the line the same way | The hook has zsh read the accepted line literally (`terminalLiteral`) and accepts it with `.accept-line`; only preexec seeing exactly the words says "ran", and anything else says `notrun`, with no end. The options stay off until the command ends, so aliases do not expand inside `$(...)`, backticks or `<(...)` either (found in the final review, 2026-12-23), and are back as the owner had them afterwards. Tests: a real interactive zsh on a pty, per option (`!!` with and without `hist_verify`, `^a^b`, aliases, aliases inside substitutions and the options back at the next prompt, correction, comments, several lines, a line-finish rewrite, a wrapped accept-line, a parse error). |
| A restart while a command runs turns it into "didn't start", inviting a second run | The start note stays until the end is read; the watch resumes when a session opens. Test: a restart mid-run stays "Running…" past the 30 s start limit and reports the end. |
| A device forges a command's end | `terminal_run` is written only by the service, from a file in its own `0700` directory, named by a token derived from the device and request. The request id from the device never makes a path. |
| Secrets in commands reaching logs, the clipboard | The words are never logged. The temp file is `0600` in a `0700` directory, removed by the window's shell or swept after 10 minutes. A command that runs is not put on the clipboard; only a type-only block is. |
| Shell injection via the file path | The path is service-chosen, checked against a safe charset and single-quoted. The words are read with `$(<file)`, which does not re-parse them. |
| A non-zsh shell | The wrapper prints a notice and removes the file. Nothing is loaded. |

Residue: the words of a type-only block are visible on the Mac's clipboard
until the owner copies something else. Anyone at the unlocked Mac sees the
window, which is the point. Topic-file integrity is the Overseer's
(`topics.json` is in the Overseer's checkout, readable by the owner's
account only); because a tap now runs what that file says, **the Overseer is
the one who decides which of its topics' blocks may run** (a notice's
producer decides for its own, within the rules above): mark anything destructive, or
anything that needs a read at the prompt, `type-only`, and retire a topic
when its commands should no longer be offered (`scripts/record.md` in the
Overseer's checkout). The service does not know whether the owner can see a
topic's card (a snoozed topic stays tappable if a pad sends the request), and
does not run blocks of a topic only while it is selected. A command asked to
run that the owner stops with Ctrl-C reports its exit status like any other.
A terminal that is not zsh, or a zsh whose first prompt is held by something
else, shows the words typed and says so after 30 s.

## What the card may say

Every status under the button is a row the Mac wrote from something that
happened, or says it is still waiting. No `terminal_run` row: "Starting on the
Mac…", never a guessed app. Asked to run: "Starting" until the window's
shell reports; silence is "not heard", not "held". While a new tap waits for the
fingerprint, the last tap's answer is hidden, and every answer says when its tap
was ("Tapped 00:11."), so an earlier one cannot pass for this one.
