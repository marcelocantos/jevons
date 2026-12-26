// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// A change is the only way the baseline gains a line. A line is written here
// as the baseline has it, tabs included, without its occurrence number.
//
// With from set it is a rename: a refactor moved or reworded a site, and the
// entry uses up exactly one line lost in the same step. With from empty it
// admits a new site. Each entry works once, so a site that later goes cannot
// come back under it. When the site goes, delete its entry too. A site that
// comes back, say by reverting the commit that removed it, keeps the old entry
// and needs one more, which the failing check prints.
type change struct{ from, to, reason string }

const (
	callHost  = "T1642\tbridge\tinternal/padmod/bundle/owner_call.luau\t-\thost . owner_call"
	callTimer = "T1642\teffect\tinternal/padmod/bundle/owner_call.luau\t-\thost . after"
)

// changes holds the refactors and admissions made since the census. A failing
// check prints the entry to paste here; the reason is yours to write, and is
// what a reviewer judges: a rename says what moved, an admission says why the
// site cannot go through sqlpipe.
var changes = []change{
	{"", "T1590\tmessaging\tinternal/service/camerawatch.go\t(*session).LabCameraLook\tnet.ListenUnix(\"unix\")",
		"The lab's own notice socket (jevons lab --camera-look), so a journey looks through the real camera_look tool. Lab only, as LabStepUp is; the read behind it is of sqlpipe rows"},
	{"", "T1590\tfile\tinternal/service/camerawatch.go\t(*session).LabCameraLook\tos.Chmod(path)",
		"Makes the lab's notice socket the owner's alone, as LabStepUp does"},
	{"", "T1590\tbridge\tinternal/padmod/bundle/watch.luau\t-\thost . camera_frame",
		"Read the local camera for a brightness grid or a picture and its words. The comparison samples are transient and a kept picture is written in camera_watch"},
	{"", "T1590\teffect\tinternal/padmod/bundle/watch.luau\t-\thost . after",
		"Sample the local camera, or retry a failed local withdrawal. The watch and the last committed picture are in camera_watch"},
	{"", "T1590\teffect\tinternal/padmod/bundle/watch.luau\t-\thost . after",
		"Refresh the Start button after the disclosure has been visible on this pad for a second. The delay is local to the rendered sheet"},
	{"", "T1590\teffect\tinternal/padmod/bundle/watch.luau\t-\thost . cancel",
		"Ends the comparison timer when the watch stops"},
	{"", "T1590\tmessaging\tinternal/service/camerawatch.go\tControlCameraLook\tlocalRequest",
		"The camera_look tool's read of the pad's camera_watch row over the owner-only socket, as pad_view reads screen_shown: a read of sqlpipe rows, not a second channel to the pad"},
	{"", "T1590\tstate-field\tandroid/app/src/main/java/com/canticode/jevons/CameraNode.java\t-\tMap < String , Object >",
		"The options of one frame being taken, held from the ask to its answer a moment later. An ask ends with the camera"},
	{"", "T1600\tstate-field\tinternal/cmd/jevons/mcp.go\t-\tmcpPicture struct {  Image []byte }",
		"One tool answer's picture on its way out of the MCP server, read from the pad's camera_watch row for that call and dropped with it"},
	{"", "T1590\tbridge\tinternal/padmod/bundle/exchange.luau\t-\thost . pad_state",
		"New Android hosts take a committed-result callback for the same sqlpipe request row. The original call remains for older hosts and iOS"},
	{"", "T1594\tstate-field\tinternal/padmod/bundle/compose.luau\t-\tlocal retrying",
		"Deduplicates taps while the local writer commits a replacement request. The durable failed picture and its eventual replacement are in attaching"},
	{"", "T1594\tstate-field\tinternal/padmod/bundle/compose.luau\t-\tlocal writing",
		"Reserves room and holds Send while a native commit callback is outstanding. A picture is accepted only after both of its sqlpipe rows are written"},
	{"", "T1596\tbridge\tinternal/padmod/bundle/chat.luau\t-\thost . file_release",
		"Release the native file handle on an app too old to read the shared image. The file handle exists only on that device"},
	{"", "T1596\tstate-field\tinternal/padmod/bundle/chat.luau\t-\tlocal letting_go",
		"Tracks which gone attaching rows the local writer is processing so two reads do not start duplicate discards"},
	{"", "T1596\tstate-field\tinternal/padmod/bundle/chat.luau\t-\tlocal removing",
		"Holds Send while a ready picture's discard request is being written. The committed removal is then an attaching row"},
	{"", callHost, "Read this device's Telecom and notification settings from Android"},
	{"", callHost, "Render a ringing call from the replicated facts through Android Telecom"},
	{"", callHost, "Project a missed call to Android and record the displayed notification in the device replica"},
	{"", callHost, "Hang up the active local Telecom connection"},
	{"", callHost, "Select the local Telecom endpoint the owner tapped"},
	{"", callHost, "Open the Android settings or ringtone picker the owner tapped"},
	{"", callTimer, "Allow the local Telecom start to become visible to the bundle"},
	{"", callTimer, "Re-evaluate the replicated schedule when its next time falls due"},
	{"", callTimer, "Give the owner three seconds to lock the device before a test ring"},
	{"", callTimer, "Refresh the in-call screen when voice has taken too long to connect"},
	{"", callTimer, "Read the call's row again after a failed read, which changes no row and so tells no watch. The microphone stays closed until it is read; the only thing held is that a read is due"},
	{"", "T1642\tmessaging\tinternal/service/owner_call.go\tControlOwnerCall\tlocalRequest",
		"The installed Mac MCP process uses its same-account control socket to write to or read from the Fold's replicated facts"},
	{"", "T1642\tstate-field\tinternal/padmod/bundle/owner_call.luau\t-\tlocal pending",
		"Tracks the local Telecom start only until the native host exposes the active call. The durable ringing state is already recorded in sqlpipe"},
	{"", "T1642\tstate-field\tinternal/padmod/bundle/owner_call.luau\t-\tlocal posting",
		"Coalesces native notification callbacks within one bundle instance. The device records successful posting in sqlpipe"},
	{"", "T1595\tstate-field\tinternal/service/wake.go\t-\twakeSnapshot struct {  Missed map[string]int `json:\",omitempty\"` }",
		"Counts the wakes spent on a missed call a device has not recorded showing, beside the wake budget's own attempts in the wake state file. Nothing else reads it: whether the call was shown is the device's missed_shown row"},
	{"", "T1595\tstate-field\tios/Jevons/Device/HostSurface.swift\t-\tvar presses : [ ObjectIdentifier :",
		"PointerWatch holds each in-flight UIKit touch callback until the touch ends or is cancelled, then releases the row after native tap dispatch. Touch identities and callbacks have no meaning after restart"},
	{"T1596\tstate-field\tinternal/padmod/bundle/chat.luau\t-\tlocal unsent", "T1594\tstate-field\tinternal/padmod/bundle/compose.luau\t-\tlocal bytes",
		"A copy of an accepted picture's bytes that only Retry reads, and only in the bundle that accepted it: after a restart Retry says to attach the image again. A picture is accepted only once its attaching row and the synced request row with its bytes are written, and one that cannot be kept is refused before that, so nothing accepted exists only here"},
	{"", "T1596\tstate-field\tinternal/padmod/bundle/chat.luau\t-\tlocal look_from",
		"Which conversation and draft a picture being looked at full screen was opened from, so Attach again and the hold menu land there or say the conversation changed. The viewer is a gesture under way, held in memory and gone with the app, as the viewer itself is; that it does not come back after a bundle replacement is in T1594's open list"},
	{"", "T1594\tbridge\tinternal/padmod/bundle/compose.luau\t-\texchange . awaits",
		"Tells the exchange which synced requests an attaching row still waits on, read from that row, so an answer is not cleared before the row has it. It holds nothing"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/MediaRequests.java\t-\tresolver . openOutputStream ( row",
		"Save on a held picture writes it to Android's own gallery, which only the device can do"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/HostFiles.java\t-\tresolver . query ( uri",
		"The scanner now lists ContentResolver calls; the site is not new. Reads this device's own Android content provider, which only the device can do"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/MediaRequests.java\t-\tresolver . delete ( row",
		"The scanner now lists ContentResolver calls; the site is not new. Save on a held picture writes its row to Android's own gallery, which only the device can do"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/MediaRequests.java\t-\tresolver . insert ( MediaStore . Images . Media . getContentUri ( MediaStore . VOLUME_EXTERNAL_PRIMARY )",
		"The scanner now lists ContentResolver calls; the site is not new. Save on a held picture writes its row to Android's own gallery, which only the device can do"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/MediaRequests.java\t-\tresolver . query ( uri",
		"The scanner now lists ContentResolver calls; the site is not new. Reads this device's own Android content provider, which only the device can do"},
	{"", "T1590\tfile\tandroid/app/src/main/java/com/canticode/jevons/MediaRequests.java\t-\tresolver . update ( row",
		"The scanner now lists ContentResolver calls; the site is not new. Save on a held picture writes its row to Android's own gallery, which only the device can do"},
	{"", "T1593\tfile\tandroid/app/src/main/java/com/canticode/jevons/LiveLocation.java\t-\tgetContentResolver ( ) . query ( ContactsContract . Contacts . CONTENT_URI",
		"The scanner now lists ContentResolver calls; the site is not new. Reads this device's own Android content provider, which only the device can do"},
	{"", "T1600\tfile\tandroid/app/src/main/java/com/canticode/jevons/Screenshots.java\t-\tgetContentResolver ( ) . query ( images ( )",
		"The scanner now lists ContentResolver calls; the site is not new. Reads this device's own Android content provider, which only the device can do"},
	{"", "T1600\tfile\tandroid/app/src/main/java/com/canticode/jevons/Screenshots.java\t-\tgetContentResolver ( ) . query ( uri",
		"The scanner now lists ContentResolver calls; the site is not new. Reads this device's own Android content provider, which only the device can do"},
	{"", "T1598\tstate-field\tinternal/service/outbound.go\t-\toutboundBook struct {  out, looking map[string]bool }",
		"Which calls to the Signal sender this process is waiting on. A call ends with the process, so a row would name calls nobody is making; the draft's own row says the outcome is unknown"},
	{"", "T1598\tstate-field\tinternal/service/outbound.go\t-\toutboundBook struct {  settling map[string]*outboundSettling }",
		"Which calls to the Signal sender this process is waiting on. A call ends with the process, so a row would name calls nobody is making; the draft's own row says the outcome is unknown"},
	{"", "T1598\tstate-field\tinternal/service/outbound.go\t-\toutboundView struct {  refused []trustRefusal }",
		"Refusals already read from trust.db, held only while one session's rows are written, so that a failed read of them leaves the pad's rows as they are"},
	{"", "T1598\tstate-field\tinternal/service/stepup.go\t-\tstepUpView struct {  refused []trustRefusal }",
		"Refusals already read from trust.db, held only while one session's rows are written, so that a failed read of them leaves the pad's rows as they are"},
	{"", "T1592\tbridge\tinternal/padmod/bundle/voice.luau\t-\thost . stop_listening",
		"End an ask's own listen after its pause, to have the recogniser's final words. A native microphone action"},
	{"", "T1592\tbridge\tinternal/padmod/bundle/voice.luau\t-\thost . stop_listening",
		"Shut an ask's listen at once when the owner mutes or the call ends, so nothing heard afterwards is taken"},
	{"", "T1592\teffect\tinternal/padmod/bundle/voice.luau\t-\thost . after",
		"The pause that ends an ask's answer"},
	{"", "T1592\teffect\tinternal/padmod/bundle/voice.luau\t-\thost . after",
		"An ask that hears nothing stops listening"},
	{"", "T1592\teffect\tinternal/padmod/bundle/voice.luau\t-\thost . after",
		"A recogniser that never gives its final words: what was heard stands"},
	{"", "T1592\tstate-field\tinternal/padmod/bundle/voice.luau\t-\tlocal CALL",
		"The ask listen's two timings and its two steps. Constants and functions, no state"},
	{"", "T1642\teffect\tinternal/padmod/bundle/owner_call.luau\t-\thost . after",
		"An alert that has been said hangs itself up a second later"},
	{"", "T1642\tstate-field\tinternal/padmod/bundle/owner_call.luau\t-\tlocal TESTS",
		"The owner's three test calls. A constant table"},
	{"", "T1642\tstate-field\tinternal/padmod/bundle/owner_call.luau\t-\tlocal asking",
		"How often a live ask has been put and what waits for its yes. It ends with the call, and what the ask came to is written on the call's row; a new bundle puts the question again"},
	{"", "T1642\tstate-field\tinternal/service/owner_call.go\t-\tOwnerCallCommand struct {  Answers []string `json:\",omitempty\"` }",
		"The expected answers of one call_owner request on its way over the owner-only socket, written to the call's row"},
	{"", "T1642\teffect\tinternal/padmod/bundle/owner_call.luau\t-\thost . after",
		"An ask that has its outcome hangs up after 15 seconds even if its closing words never finish: a timer on this pad's own call"},
	{"", "T1592\teffect\tinternal/padmod/bundle/voice.luau\t-\thost . after",
		"The 20-second ceiling on an ask's listen: a timer on this pad's own microphone"},
}

func lineKey(entry string) string {
	return entry[:strings.LastIndexByte(entry, '\t')]
}

func countLines(data []byte) (map[string]int, error) {
	entries, err := baseline(data)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for entry := range entries {
		counts[lineKey(entry)]++
	}
	return counts, nil
}

// One recorded state of the baseline, and where it was recorded.
type revision struct {
	name string
	data []byte
}

// returns counts, for each line, the sites that went in one recorded state and
// came back in a later one. Each leaves a used entry behind, so allows one more.
func returns(revisions []revision) (map[string]int, error) {
	returned, gone := map[string]int{}, map[string]int{}
	var last map[string]int
	for i, rev := range revisions {
		counts, err := countLines(rev.data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rev.name, err)
		}
		if i > 0 {
			for line, n := range last {
				gone[line] += max(0, n-counts[line])
			}
			for line, n := range counts {
				back := min(max(0, n-last[line]), gone[line])
				gone[line] -= back
				returned[line] += back
			}
		}
		last = counts
	}
	return returned, nil
}

// validateChanges holds each admission to the sites that are still present
// or have been renamed. The last revision is this checkout.
func validateChanges(revisions []revision, census, changes, recensus []change) error {
	current, err := countLines(revisions[len(revisions)-1].data)
	if err != nil {
		return err
	}
	returned, err := returns(revisions)
	if err != nil {
		return err
	}
	from, to := map[string]int{}, map[string]int{}
	files := map[string][]string{}
	for _, source := range []struct {
		file    string
		entries []change
	}{
		{"census.go", census},
		{"changes.go", changes},
		{"ownership_changes.go", recensus},
	} {
		for _, c := range source.entries {
			if strings.TrimSpace(c.reason) == "" || c.from == c.to {
				return fmt.Errorf("%s: this entry needs a reason and a real change: %q", source.file, c.to)
			}
			for _, line := range []string{c.from, c.to} {
				if line != "" && strings.Count(line, "\t") != 4 || c.to == "" {
					return fmt.Errorf("%s: not a baseline line without its occurrence: %q", source.file, line)
				}
			}
			from[c.from]++
			to[c.to]++
			if !slices.Contains(files[c.to], source.file) {
				files[c.to] = append(files[c.to], source.file)
			}
		}
	}
	var stale []string
	for line, n := range to {
		// A site renamed twice needs both entries.
		allowed := current[line] + from[line]
		if allowed > 0 {
			allowed += returned[line]
		}
		if n > allowed {
			stale = append(stale, fmt.Sprintf("%s: delete the entry for a site that is gone: %q", strings.Join(files[line], " or "), line))
		}
	}
	slices.Sort(stale)
	if len(stale) != 0 {
		return fmt.Errorf("%s", strings.Join(stale, "\n"))
	}
	return nil
}

// What the replay could not explain about one line.
type growth struct {
	missing int    // occurrences no entry allows
	in      string // the first state that had too many
	from    string // the lost line it most resembles
	spare   int    // how many of those were lost
}

// replay runs the baseline from the census. A line's allowance only falls,
// unless a change entry raises it, so an increase is found however many
// revisions have been recorded since, and a site that went stays gone.
func replay(revisions []revision, changes []change) (map[string]growth, error) {
	allowance, err := countLines(revisions[0].data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", revisions[0].name, err)
	}
	used := make([]bool, len(changes))
	first := map[string]growth{}
	var counts map[string]int
	for _, rev := range revisions[1:] {
		if counts, err = countLines(rev.data); err != nil {
			return nil, fmt.Errorf("%s: %w", rev.name, err)
		}
		lost := map[string]int{}
		for line, n := range allowance {
			if counts[line] < n {
				lost[line] = n - counts[line]
				allowance[line] = counts[line]
			}
		}
		// A branch may rename a site twice; live sees only the ends.
		var explain func(line string) bool
		explain = func(line string) bool {
			for i, c := range changes {
				if used[i] || c.to != line {
					continue
				}
				used[i] = true
				if c.from == "" {
					return true
				}
				if lost[c.from] > 0 {
					lost[c.from]--
					return true
				}
				if explain(c.from) {
					return true
				}
				used[i] = false
			}
			return false
		}
		for line, n := range counts {
			for allowance[line] < n && explain(line) {
				allowance[line]++
			}
		}
		for line, n := range counts {
			if _, seen := first[line]; n > allowance[line] && !seen {
				from := renamedFrom(line, lost)
				first[line] = growth{in: rev.name, from: from, spare: lost[from]}
			}
		}
	}
	short := map[string]growth{}
	for line, n := range counts {
		if n > allowance[line] {
			g := first[line]
			g.missing = n - allowance[line]
			short[line] = g
		}
	}
	return short, nil
}

// checkGrowth fails on any line the replay cannot explain, and offers every
// entry that would explain it.
func checkGrowth(revisions []revision, changes []change) error {
	short, err := replay(revisions, changes)
	if err != nil || len(short) == 0 {
		return err
	}
	// A new entry may be used up by an earlier state, leaving a later one
	// short, so try the entries until none is.
	trial, needed := slices.Clone(changes), map[string]int{}
	for left := short; len(left) != 0; {
		for line, g := range left {
			needed[line] += g.missing
			for range g.missing {
				trial = append(trial, change{to: line})
			}
		}
		if left, err = replay(revisions, trial); err != nil {
			return err
		}
	}
	var grew []string
	for line, g := range short {
		var entries strings.Builder
		for i := range needed[line] {
			from := ""
			if i < g.spare {
				from = g.from
			}
			fmt.Fprintf(&entries, "\n    {%q,\n        %q,\n        \"\"},", from, line)
		}
		grew = append(grew, fmt.Sprintf("%s: baseline grew in %s: %s%s",
			baselinePath, g.in, strings.ReplaceAll(line, "\t", " "), entries.String()))
	}
	slices.Sort(grew)
	return fmt.Errorf("%s\n%s", strings.Join(grew, "\n"), howToChange)
}

const howToChange = `Send new data through sqlpipe. A renamed or moved site, or one that cannot go through sqlpipe, needs
its line in ` + baselinePath + ` (sqlpipecheck --inventory prints them all) and an entry
in scripts/sqlpipecheck/changes.go that says why.`

// The lost line a new one most resembles: the same kind of site, sharing most
// of its other fields. Only a suggestion for the message.
func renamedFrom(line string, lost map[string]int) string {
	best, most := "", 1
	fields := strings.Split(line, "\t")
	for _, other := range slices.Sorted(maps.Keys(lost)) {
		theirs := strings.Split(other, "\t")
		if lost[other] == 0 || theirs[1] != fields[1] {
			continue
		}
		same := 0
		for _, i := range []int{2, 3, 4} {
			if theirs[i] == fields[i] {
				same++
			}
		}
		if same >= most && (best == "" || same > most) {
			best, most = other, same
		}
	}
	return best
}
