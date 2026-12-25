// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"strings"
	"testing"
)

// The owner dictated in the car with the speaker off, forgot, and missed the
// reply. The agent has to see, on every pad message, that this device's
// speaker was off when it was written: a 🔇 straight after the 📐 / 📐🎙
// glyphs, in the header only. The machine line stays the last line. The state
// is a fact of the message's own row (owner_message.speaker: 0 off, 1 on,
// NULL not known), as it stood when the owner wrote it.
func TestSpeakerOffIsMarkedInTheHeader(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	logged := captureLog(t)
	write := func(key, text string, spoken int, speaker any, about, name string) {
		a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,about,about_name,speaker) VALUES(?,'scratch',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER),?,?,?)",
			key, text, spoken, about, name, speaker)
		a.sync("device", a.dev)
	}
	for _, c := range []struct {
		name    string
		spoken  int
		speaker any
		about   string
		badge   string
		want    string
	}{
		{"dictated, speaker off, about a card", 1, 0, "dimmer", "Mac dimmer", "📐🎙🔇 Fold › Mac dimmer: turn it down\n[topic dimmer]"},
		{"typed, speaker off, about a card", 0, 0, "dimmer", "Mac dimmer", "📐🔇 Fold › Mac dimmer: turn it down\n[topic dimmer]"},
		{"dictated, speaker off, no card", 1, 0, "", "", "📐🎙🔇 Fold: turn it down"},
		{"typed, speaker off, no card", 0, 0, "", "", "📐🔇 Fold: turn it down"},
		{"dictated, speaker on, about a card", 1, 1, "dimmer", "Mac dimmer", "📐🎙 Fold › Mac dimmer: turn it down\n[topic dimmer]"},
		{"typed, speaker on, no card", 0, 1, "", "", "📐 Fold: turn it down"},
		{"dictated, speaker not known", 1, nil, "", "", "📐🎙 Fold: turn it down"},
	} {
		key := strings.ReplaceAll(c.name, " ", "-")
		write(key, "turn it down", c.spoken, c.speaker, c.about, c.badge)
		got := nextAnswer(t, f)
		if got != c.want {
			t.Fatalf("%s: sent %q, want %q", c.name, got, c.want)
		}
		// The marker is in the header only: a card's machine line is still last.
		if c.about != "" && !strings.HasSuffix(got, "\n[topic "+c.about+"]") {
			t.Fatalf("%s: the machine line is not last in %q", c.name, got)
		}
		for _, line := range strings.Split(got, "\n")[1:] {
			if strings.Contains(line, "🔇") {
				t.Fatalf("%s: the marker leaked out of the header: %q", c.name, got)
			}
		}
	}
	// A message with no speaker fact says in the log that it was not known.
	if n := strings.Count(logged.String(), "speaker state not known"); n != 1 {
		t.Fatalf("an unknown speaker was logged %d times, want once (one message had none):\n%s", n, logged.String())
	}
}

// A tap on a card's option is a pad message too, and carries the marker.
func TestAnswerCarriesTheSpeakerMarker(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	writeTopics(t, f.server, []record{{"id": "dimmer", "badge": "Mac dimmer", "title": "Dim the Mac screen", "state": "waiting_on_owner", "ask": "Dim it by hand", "options": []record{{"label": "Done", "send": "Done"}}}})
	projectTopics(t, f.server)
	a.sync("chat", a.chat)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='dimmer'")
	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option,speaker) VALUES('t1','scratch','Done',CAST(unixepoch('subsec')*1000 AS INTEGER),'dimmer',?,'Done',0)", hash)
	a.sync("device", a.dev)
	if got, want := nextAnswer(t, f), "📐🔇 Fold › Mac dimmer: Done\n[topic dimmer]"; got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

// An edit note says it too, after the pencil: `📐✏️🔇 <device>:`. The edit
// request names the state as the owner's pad had it when they edited.
func TestEditNoteCarriesTheSpeakerMarker(t *testing.T) {
	off, on := false, true
	was, now := "Please move the red square to the left side of the screen now", "Please move the blue square to the left side of the screen now"
	for _, c := range []struct {
		speaker *bool
		want    string
	}{
		{&off, "📐✏️🔇 Fold: «Please move the red square to…» Please move the [red→blue] square to the …\n[message m1]"},
		{&on, "📐✏️ Fold: «Please move the red square to…» Please move the [red→blue] square to the …\n[message m1]"},
		{nil, "📐✏️ Fold: «Please move the red square to…» Please move the [red→blue] square to the …\n[message m1]"},
	} {
		got := withMachineLine(markEdit(editNote("Fold", was, now, "1", nil), c.speaker), "message", "m1")
		if got != c.want {
			t.Fatalf("speaker %v: got %q, want %q", c.speaker, got, c.want)
		}
	}
}

// A picture goes in the same header, whichever path sends it.
func TestPictureSendCarriesTheSpeakerMarker(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+strings.Replace(picturedMessageDDL, "pictures TEXT NOT NULL DEFAULT ''", "pictures TEXT NOT NULL DEFAULT '',\n  speaker INTEGER", 1), true)
	f.c.sync("chat", chat)
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,1)", body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatalf("picture was not kept: %s", chat.scalar(t, "SELECT result FROM ack WHERE id='img'"))
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures,speaker) VALUES('m1','scratch','hello',1,CAST(unixepoch('subsec')*1000 AS INTEGER),?,0)", stored.Handle)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	f.thread.Lock()
	defer f.thread.Unlock()
	if len(f.thread.items) != 1 || stripRef(textOf(f.thread.items[0]["text"])) != "📐🎙🔇 Lab: hello" {
		t.Fatalf("the agent received %v", f.thread.items)
	}
}
