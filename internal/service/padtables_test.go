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
	"setting_removal":      {kept: "remembered", write: "INSERT INTO setting_removal(source,key,at) VALUES('location_person','Lee',?1)", back: "SELECT json_extract(value,'$.removed') FROM remembered WHERE source='location_person' AND key='Lee'", want: "1"},
	"practice_observation": {kept: "practice_fact", write: "INSERT INTO practice_observation(kind,name,epoch,at,value) VALUES('place','Test',0,?1,'{\"north\":0,\"east\":0,\"radius\":200}')", back: "SELECT name FROM practice_fact WHERE kind='place'", want: "Test"},
	"pad_topic":            {gone: "A current device condition, recomputed by its host. Shared choices belong to the service."},
	"owner_message": {kept: "owner_words, before T3 is asked to take it; T3 once it has",
		write:          "INSERT INTO owner_message (id, thread_id, text, written_at, pictures, about, about_name, speaker) VALUES ('w-1', 'scratch', 'Kept words', ?1, '', 'lunch', 'Lunch', 0)",
		back:           "SELECT text || ':' || about || ':' || about_name FROM owner_words WHERE id = 'w-1'",
		want:           "Kept words:lunch:Lunch",
		columnsNotKept: "pk draft_no draft_rev voice_reply voice_cancelled voice_run voice_position"},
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
	"inverter_module": {kept: "remembered", write: "INSERT INTO inverter_module (mac, name, home_ssid, sent_at) VALUES ('aa', 'Shed', 'Home', ?1)",
		back: "SELECT json_extract(value, '$.name') || ':' || json_extract(value, '$.home_ssid') FROM remembered WHERE source = 'inverter_module'", want: "Shed:Home", columnsNotKept: "pk"},
	"reaction": {kept: "reactions.json", write: "INSERT INTO reaction (message_id, emoji, at) VALUES ('m1', '👍', ?1)",
		back: "SELECT emoji FROM message_reaction WHERE message_id = 'm1'", want: "👍"},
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

	"pad_state":             {gone: "Requests on their way and gauges. A new wording asked for here is in owner_words before T3 is asked."},
	"pad_log":               {gone: "Diagnostics. What the service has read of it is in its own log."},
	"thread_draft":          {gone: "Words the owner has not sent. They are the device's until Send."},
	"draft":                 {gone: "An earlier bundle's draft, read once."},
	"dictation":             {gone: "Timing of one dictation, for the service's log."},
	"reply_voice":           {gone: notTheOwners + "which replies it said aloud."},
	"voice_thread":          {gone: notTheOwners + "from where it reads replies aloud."},
	"car_mark":              {gone: "An earlier bundle's car choices, moved to car_flag."},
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
		if d.kept != "" && d.write == "" && name != "learned_term_removal" {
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
// there. The words were sent once.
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
			now := time.Now().UnixMilli()
			for name, d := range padTables {
				if d.write == "" {
					continue
				}
				if err := pad.dev.db.Exec(strings.ReplaceAll(d.write, "?1", fmt.Sprint(now))); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			// The voice settings go by a request, and are the service's already.
			pad.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/v',?,1)",
				`{"method":"POST","path":"/v1/voice/settings","body":{"setting":"quiet_limit","value":7}}`)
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
			if got := again.chat.scalar(t, "SELECT json_extract(value, '$.quiet_limit') FROM voice_settings"); got != "7" {
				t.Errorf("the pad comes back with a quiet limit of %s", got)
			}
			f.mode.Store("up")
			waitUntil(t, "a decision is needed", func() bool {
				again.sync("chat", again.chat)
				return len(again.chat.column(t, "SELECT id FROM owner_words WHERE refused!=''")) == 1
			})
			for len(f.messages) > 0 {
				if strings.Contains(<-f.messages, "Kept words") {
					t.Fatal("sent while the pad was absent")
				}
			}
			again.dev.write(t, "INSERT INTO owner_message (id,thread_id,text,written_at,resends,about,about_name,speaker) VALUES ('w-2','scratch','Kept words',?,'w-1','lunch','Lunch',0)", time.Now().UnixMilli())
			again.both()
			again.check("SELECT count(*) FROM owner_words WHERE t3_message_id!=''", "1")
			var sent []string
			for len(f.messages) > 0 {
				if m := <-f.messages; strings.Contains(m, "Kept words") {
					sent = append(sent, m)
				}
			}
			if len(sent) != 1 || !strings.Contains(sent[0], "Lunch") || !strings.Contains(sent[0], "🔇") {
				t.Fatalf("after the tap: %q", sent)
			}
		})
	}
}
