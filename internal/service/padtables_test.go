// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"

	"os"

	"slices"
	"strings"
	"testing"
	"time"
)

// Whatever a pad says is ephemeral: it can be wiped at any moment (the
// owner, 2026-12-21; docs/sqlpipe-model.md, "What a device says is
// ephemeral"). So every table a pad writes is here once, as one of two
// kinds:
//
//	gone: nothing in it needs to outlast the pad's data, and why not.
//	kept: where the service durably keeps it, with one row as the pad
//	      writes it (write) and what a wiped pad paired again must then be
//	      told (back, a query of its chat database, and want).
//
// TestEveryPadTableIsDeclared fails for a table that is not here.
// TestAWipedPadComesBack writes every kept row, wipes the pad, and asks.
type padTable struct {
	gone           string
	kept           string
	write          string
	back, want     string
	columnsNotKept string // of a table kept column by column
}

const notTheOwners = "This device's own working state; "

var padTables = map[string]padTable{
	"mic":                  {gone: "A live recognition stream ends with the microphone."},
	"setting_known":        {gone: "The settings this device's bundle has, whose each is and its default: the bundle writes the list again at every start, so a wiped pad has it back before it has synced."},
	"setting_removal":      {kept: "remembered", write: "INSERT INTO setting_removal(source,key,at) VALUES('location_person','Lee',?1)", back: "SELECT json_extract(value,'$.removed') FROM remembered WHERE source='location_person' AND key='Lee'", want: "1"},
	"practice_observation": {kept: "practice_fact", write: "INSERT INTO practice_observation(kind,name,epoch,at,value) VALUES('place','Test',0,?1,'{\"north\":0,\"east\":0,\"radius\":200}')", back: "SELECT name FROM practice_fact WHERE kind='place'", want: "Test"},
	"pad_topic":            {gone: "A current device condition, recomputed by its host. Shared choices belong to the service."},
	"speech_wish":          {gone: "A wish to hear a reply in this device's own voice, answered at once in the service's speech_outcome; a new pad wishes again for what it still wants read."},
	"play_request":         {gone: "A tap that asks the Mac to start a game on this device now, acted on once at once or refused as too old; its answer is the service's own (play_launch)."},
	"installed_game":       {gone: notTheOwners + "which of the owner's games are on it, read from the system again at every start."},
	"revoke_request":       {gone: "A tap that asks the Mac to end another device's pairing now, acted on once at once or refused as too old; its answer is the service's own (revoke_answer), and the pairing it ended is in devices.json."},
	"step_up_answer":       {gone: "The owner's decision on a step-up, taken by the service when it arrives (step-up.json); a challenge lapses in minutes, and a lost approval is asked for again."},
	"view_state":           {gone: notTheOwners + "where the owner is in the app (Settings and its page, a sheet, the cursor), put back after an update; a wiped pad starts on the conversation."},
	"camera_watch":         {gone: notTheOwners + "whether its camera is watching a screen, for which conversation and at what zoom; a watch ends with the app, and a wiped pad starts with none."},
	"camera_frame":         {gone: notTheOwners + "the latest picture its camera kept while watching, for an agent to look at (camera_look); the next change writes it again."},
	"screen_shown":         {gone: notTheOwners + "what it shows, in words, for agents to read (jevons pad view); written again as soon as it draws."},
	"owner_call_state":     {gone: "The Fold’s state for a call. The service retains the converged result in owner_call."},
	"open_outcome":         {gone: "This device's account of one request to open a web page, settled once when it ends; the service copies the end onto its own row (open_request), and a request nothing decided in two minutes lapses there."},
	"outbound_answer":      {gone: "The owner's decision on a message an agent proposed or a person to verify, taken by the service when it arrives (outbound.json); a fingerprint approval lapses in minutes, and one that was lost is given again from the card, which still waits."},
	"link_menu":            {gone: notTheOwners + "the menu that is up for a held web address; a wiped pad has none."},
	"browse_request":       {gone: "A tap that asks the Mac to open a web page now, acted on once at once or refused as too old; its answer is the service's own (browse_open)."},
	"terminal_request":     {gone: "A tap that asks the Mac to open a command now, acted on once at once or refused as too old; its answer is the service's own (terminal_open)."},
	"owner_message": {kept: "owner_words, before T3 is asked to take it; T3 once it has",
		write:          "INSERT INTO owner_message (id, thread_id, text, written_at, pictures, about, about_name, speaker) VALUES ('w-1', 'scratch', 'Kept words', ?1, '', 'lunch', 'Lunch', 0)",
		back:           "SELECT text || ':' || about || ':' || about_name FROM owner_words WHERE id = 'w-1'",
		want:           "Kept words:lunch:Lunch",
		columnsNotKept: "pk draft_no draft_rev voice_reply voice_cancelled voice_run voice_position began_over began_run"},
	"setting": {kept: "remembered", write: "INSERT INTO setting (name, value, at) VALUES ('left_handed', 'true', ?1)",
		back: "SELECT key || '=' || json_extract(value, '$.value') FROM remembered WHERE source = 'setting'", want: "left_handed=true"},
	"ears": {kept: "remembered", write: "INSERT INTO ears (pk, listening, at) VALUES (1, 0, ?1)",
		back: "SELECT json_extract(value, '$.listening') FROM remembered WHERE source = 'ears'", want: "0"},
	"output_mute": {kept: "remembered", write: "INSERT INTO output_mute (pk, muted, at) VALUES (1, 1, ?1)",
		back: "SELECT json_extract(value, '$.muted') FROM remembered WHERE source = 'output_mute'", want: "1"},
	"voice_check": {kept: "remembered", write: "INSERT INTO voice_check (phrase, weights, bias, enabled, at) VALUES ('hey jevons', 'AAAA', 0.25, 1, ?1)",
		back:           "SELECT key || json_extract(value, '$.weights') || json_extract(value, '$.bias') || json_extract(value, '$.enabled') FROM remembered WHERE source = 'voice_check'",
		want:           "hey jevonsAAAA0.251",
		columnsNotKept: "pk collecting kept kept_ms"},
	"location_person": {kept: "remembered", write: "INSERT INTO location_person (name, spoken, at) VALUES ('Sam', 'sam', ?1)",
		back: "SELECT key || ':' || json_extract(value, '$.channel') FROM remembered WHERE source = 'location_person' AND key='Sam'", want: "Sam:signal", columnsNotKept: "pk"},
	"expert_voice": {kept: "remembered", write: "INSERT INTO expert_voice (thread_id, voice, at) VALUES ('scratch-expert', 'en-AU-Chirp3-HD-Leda', ?1)",
		back: "SELECT json_extract(value, '$.voice') FROM remembered WHERE source = 'expert_voice' AND key = 'scratch-expert'", want: "en-AU-Chirp3-HD-Leda"},
	"owner_pitch": {kept: "remembered", write: "INSERT INTO owner_pitch (slot, hz, seconds, at) VALUES (7, 118.5, 3.2, ?1)",
		back: "SELECT key || ':' || json_extract(value, '$.hz') FROM remembered WHERE source = 'owner_pitch'", want: "7:118.5", columnsNotKept: "pk"},
	"inverter_module": {kept: "remembered", write: "INSERT INTO inverter_module (mac, name, home_ssid, sent_at) VALUES ('aa', 'Shed', 'Home', ?1)",
		back: "SELECT json_extract(value, '$.name') || ':' || json_extract(value, '$.home_ssid') FROM remembered WHERE source = 'inverter_module'", want: "Shed:Home", columnsNotKept: "pk"},
	"reaction": {kept: "reactions.json", write: "INSERT INTO reaction (message_id, emoji, at) VALUES ('m1', '👍', ?1)",
		back: "SELECT emoji FROM message_reaction WHERE message_id = 'm1'", want: "👍"},
	"command_note": {kept: "command-notes.json", write: "INSERT INTO command_note (id, thread_id, said, reply, at, position, updated) VALUES ('c1', 'scratch', 'This is home', 'Saved home.', ?1, 12.0001, ?1)",
		back: "SELECT said || '/' || reply FROM command_note_shared WHERE id = 'c1'", want: "This is home/Saved home.", columnsNotKept: "pk"},
	"parked_draft": {kept: "parked-drafts.json", write: "INSERT INTO parked_draft (id, thread_id, text, about, about_name, parked_at, gone, updated) VALUES ('p1', 'scratch', 'Half a thought', 'lunch', 'Lunch', ?1, 0, ?1)",
		back: "SELECT text || ':' || about || ':' || about_name || ':' || gone FROM parked_draft_shared WHERE id = 'p1'", want: "Half a thought:lunch:Lunch:0", columnsNotKept: "pk"},
	"emoji_use": {kept: "reactions.json", write: "INSERT INTO emoji_use (emoji, used_at) VALUES ('👍', ?1)",
		back: "SELECT emoji FROM emoji_choice", want: "👍"},
	"topic_selection": {kept: "topic-order.json", write: "INSERT INTO topic_selection (topic_id, selected_at) VALUES ('lunch', ?1)",
		back: "SELECT topic_id FROM topic_choice", want: "lunch"},
	"topic_pick": {kept: "topic-state-*.json", write: "INSERT INTO topic_pick (topic_id, at, how) VALUES ('lunch', ?1, 'tap')",
		back: "SELECT topic_id FROM topic_selected ORDER BY at DESC LIMIT 1", want: "lunch"},
	"snooze_wish": {kept: "topic-state-*.json", write: "INSERT INTO snooze_wish (topic_id, choice, at) VALUES ('later', '1h', ?1)",
		back: "SELECT snoozed_until > unixepoch() * 1000 FROM topic WHERE id = 'later'", want: "1"},
	"car_flag": {kept: "cars.json", write: "INSERT INTO car_flag (id, name, counts, at) VALUES (printf('%064d', 7), 'Car kit', 1, ?1)",
		back: "SELECT name || '=' || counts FROM car_shared", want: "Car kit=1"},
	// (A word is learnt from two messages.)
	"dictation_correction": {kept: "recognition.db", write: `INSERT INTO dictation_correction (id, heard, written, corrected_at, said)
			VALUES ('c1', 'Please ask Solo Mun today.', 'Please ask Solomon today.', ?1, 'Please ask Solo Mun today.'),
			('c2', 'Please ask Solo Mun today.', 'Please ask Solomon today.', ?1, 'Please ask Solo Mun today.')`,
		back: "SELECT term FROM learned_term", want: "Solomon"},
	"learned_term_removal": {kept: "recognition.db"}, // TestLearnedWordsAreTheSameOnBothDevices
	"voice_budget_raise": {kept: "owner.db voice_month and the voice usage file",
		write: "INSERT INTO voice_budget_raise (provider, month, at) VALUES ('google', strftime('%Y-%m', ?1 / 1000, 'unixepoch', 'localtime'), ?1)",
		back:  "SELECT raised || ':' || limit_cents FROM voice_budget WHERE provider = 'google'", want: "1:2000"},

	"message_check":         {gone: "A Check status tap, answered at once by the service (message_checked); the message and what became of it are the service's."},
	"pad_state":             {gone: "Requests on their way and gauges. A new wording asked for here is in owner_words before T3 is asked."},
	"pad_log":               {gone: "Diagnostics. What the service has read of it is in its own log."},
	"attaching":             {gone: "A picture on its way to the service, part of an unsent draft; its bytes are in the device's own request row, and once the service has it the draft names it."},
	"thread_draft":          {gone: "Words the owner has not sent. They are the device's until Send."},
	"draft":                 {gone: "An earlier bundle's draft, read once."},
	"dictation":             {gone: "Timing of one dictation, for the service's log. Its words, once a message names it, are copied to owner.db (dictation_message)."},
	"dictation_message":     {kept: "owner.db dictation_evidence"}, // TestDictationEvidenceOutlastsThePad: nothing of it is told back to a pad
	"reply_voice":           {gone: notTheOwners + "which replies it said aloud."},
	"voice_thread":          {gone: notTheOwners + "from where it reads replies aloud."},
	"wake_drive":            {gone: notTheOwners + "that one drive's hearing of the wake phrase was recorded, for a diagnosis; it lapses by itself."},
	"wake_stretch":          {gone: "What was heard in that one drive, kept a week at most and read once on the Mac; it is meant to go."},
	"wake_route":            {gone: "How the sound was routed in that one drive; it goes with what was heard in it."},
	"car_mark":              {gone: "An earlier bundle's car choices, moved to car_flag."},
	"car_plan_try":          {gone: "A tap asking to see what the charge planner says now, answered at once by the service; nothing of it lasts."},
	"car_sample":            {gone: "A tap asking to see the sample low-charge card, answered at once by the service; nothing of it lasts."},
	"car_override":          {gone: notTheOwners + "leaving or entering car mode ends with the car's Bluetooth connection or after eight hours, and a wiped pad is not in the car it was made in."},
	"car_arrival":           {gone: notTheOwners + "the owner's latest getting into a car with this phone and what became of its chime, which matters only while that stay lasts."},
	"presence_report":       {gone: notTheOwners + "whether one of the owner's cars is connected now. The phone renews its present claim while connected, and the service expires it if the phone falls silent."},
	"car_listed":            {gone: notTheOwners + "the cars the owner's Mac named, as this device's own hashed ids of their addresses; the Mac names them again when it pairs the pad again."},
	"alert_raised":          {gone: notTheOwners + "which alerts it has already raised, so a restart does not raise them again. A wiped pad alerts once more for what is still open."},
	"conversation_seen":     {gone: notTheOwners + "which Overseer replies it has already shown. A wiped pad starts without a watermark."},
	"specialist_choice":     {gone: "A choice about a binding or a run. Once received, hand-backs and stopped runs are both kept in the owner database."},
	"device_view":           {gone: notTheOwners + "what is on its screen."},
	"inverter_setup":        {gone: notTheOwners + "a set-up in progress ends with the app that runs it."},
	"voice_take":            {gone: "The numbers of the recordings the voice check was fitted to (1 to 2 MB). The fitted check is kept; fitting again asks for new recordings."},
	"location_share":        {gone: "A share ends with the app that sends the position; location-shares.json has what others are shown."},
	"location_attempt":      {gone: notTheOwners + "which request it has acted on."},
	"location_reader":       {gone: "Only this process holds the corresponding private key."},
	"location_interruption": {gone: "Why this device stopped an existing share."},
	"location_grant":        {gone: "Only the publishing phone can wrap the current read key."},
	"location_signal":       {gone: "A sealed link, only good while its share runs."},
	"location_stop":         {gone: "Ends a share, which ends without it when the device is gone."},
	"applet_status":         {gone: notTheOwners + "how each applet stands on it."},
	"near_home_watch":       {gone: "A watch ends with the app that watches; near-home.json has what was armed and what became of it."},
	"near_home_end":         {gone: "Ends a watch, which ends without it when the device is gone; near-home.json has the outcome."},
}

func createdTables(t *testing.T, ddl string) []string {
	t.Helper()
	db, err := openServiceDB(":memory:", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	return (&link{db: db}).column(t, "SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'")
}

// undeclared is what is wrong with the declarations for the tables in ddl.
func undeclared(t *testing.T, ddl string, tables map[string]padTable) []string {
	var wrong []string
	made := createdTables(t, ddl)
	for _, name := range made {
		d, ok := tables[name]
		switch {
		case !ok:
			wrong = append(wrong, name+": a pad writes it and nobody says whether it must outlast the pad")
		case (d.gone == "") == (d.kept == ""):
			wrong = append(wrong, name+": it is either gone with the pad or kept by the service")
		}
	}
	for name := range tables {
		if !slices.Contains(made, name) {
			wrong = append(wrong, name+": no pad writes it now")
		}
	}
	slices.Sort(wrong)
	return wrong
}

func TestEveryPadTableIsDeclared(t *testing.T) {
	ddl := topicDeviceDDL(t)
	if actual := os.Getenv("JEVONS_TEST_DEVICE_DDL"); actual != "" {
		ddl = deviceDDL + "\n" + actual
	}
	ddl += "\n" + micDDL
	for _, w := range undeclared(t, ddl, padTables) {
		t.Errorf("%s (padTables in this file; docs/sqlpipe-model.md, \"What a device says is ephemeral\")", w)
	}
	// The check itself: a new table with no word about it is found.
	if got := undeclared(t, ddl+"CREATE TABLE parking_spot (pk INTEGER PRIMARY KEY);", padTables); len(got) != 1 || !strings.HasPrefix(got[0], "parking_spot:") {
		t.Fatalf("an undeclared table is reported as %q", got)
	}
	// TestAWipedPadComesBack exercises the store named by each declaration.
	for name, d := range padTables {
		if d.kept != "" && d.write == "" && name != "learned_term_removal" && name != "dictation_message" {
			t.Errorf("%s has no wipe case", name)
		}
	}
	pad, owner := clientLink(t, strings.TrimSuffix(ddl, micDDL), true), clientLink(t, ownerDDL, true)
	columns := func(l *link, table string) []string {
		return l.column(t, "SELECT name FROM pragma_table_info('"+table+"')")
	}
	kept := map[string][]string{"owner_message": columns(owner, "owner_words")}
	for table, spec := range rememberedTables {
		kept[table] = append([]string{"pk"}, spec.cols...)
	}
	for table, cols := range kept {
		for _, c := range columns(pad, table) {
			if !slices.Contains(cols, c) && !slices.Contains(strings.Fields(padTables[table].columnsNotKept), c) {
				t.Errorf("%s.%s is neither kept nor said not to be (columnsNotKept)", table, c)
			}
		}
	}
}

// A pad writes every kind of fact while T3 is away, and its data is wiped.
// It pairs again, before and after the service restarts, and each fact is
// there. The words are sent once.
func TestAWipedPadComesBack(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			f := newFakeT3(t)
			f.mode.Store("up")
			topics := []record{
				{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?"},
				{"id": "later", "title": "Later", "state": "waiting_on_owner", "ask": "When?"}}
			writeTopics(t, f.server, topics)
			projectTopics(t, f.server)
			pad := pairPad(t, &f, "Fold")
			f.mode.Store("down")
			// Google's month at its limit, where a raise is taken.
			setMonth(t, f.server, func(u *usage) { u.Characters = googleFreeChars + 334_000 })
			now := time.Now().UnixMilli()
			for name, d := range padTables {
				if d.write == "" {
					continue
				}
				if err := pad.dev.db.Exec(strings.ReplaceAll(d.write, "?1", fmt.Sprint(now))); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			// A voice setting row is adopted into voice_settings, the service's already.
			pad.dev.write(t, "INSERT INTO setting(name,value,at) VALUES('jevonsHandsFreeQuiet','120',?) ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at", now)
			pad.sync("device", pad.dev)
			// The pad's data goes at this moment: nothing more is heard of it.
			if restart {
				serveAgain(t, &f)
			}
			f.mode.Store("down")
			again := pairPadAs(t, &f, "Fold")
			if again.id == pad.id {
				t.Fatal("the pad did not pair afresh")
			}
			waitUntil(t, "the topics are shown", func() bool {
				again.sync("chat", again.chat)
				return len(again.chat.column(t, "SELECT id FROM topic WHERE id IN ('lunch', 'later')")) == 2
			})
			for name, d := range padTables {
				if d.write == "" {
					continue
				}
				if got := strings.Join(again.chat.column(t, d.back), ","); got != d.want {
					t.Errorf("%s: the pad comes back with %q, want %q", name, got, d.want)
				}
			}
			if got := again.chat.scalar(t, "SELECT json_extract(value, '$.quiet_limit') FROM voice_settings"); got != "120" {
				t.Errorf("the pad comes back with a quiet limit of %s", got)
			}
			// The words T3 had not taken go by themselves, once.
			f.mode.Store("up")
			waitUntil(t, "the kept words land", func() bool {
				f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
				again.sync("chat", again.chat)
				return len(again.chat.column(t, "SELECT id FROM owner_words WHERE id='w-1' AND t3_message_id!=''")) == 1
			})
			var sent []string
			for len(f.messages) > 0 {
				if m := <-f.messages; strings.Contains(m, "Kept words") {
					sent = append(sent, m)
				}
			}
			if len(sent) != 1 || !strings.Contains(sent[0], "Lunch") || !strings.Contains(sent[0], "🔇") {
				t.Fatalf("delivered: %q", sent)
			}
		})
	}
}
