package service

import (
	"strings"
	"testing"
	"time"
)

// What the Mac can do for a pad's voice is a fact it keeps in the pad's chat
// replica: the pad reads recognition, speech and the voices from rows, and
// asks nothing. When the month's speech budget is spent the speech row says
// so, with when it comes back, without the pad asking again.
func TestVoiceCapabilityIsAFactTheMacKeeps(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	c, _, _ := pairedClient(t, s)
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	names := strings.Join(chat.column(t, "SELECT name FROM capability ORDER BY name"), ",")
	if names != "listening,recognition,replies,speech,voices" {
		t.Fatalf("capability rows: %q", names)
	}
	if got := chat.scalar(t, "SELECT available || ':' || json_extract(value,'$.available') FROM capability WHERE name='speech'"); got != "1:1" {
		t.Fatalf("speech before the budget is spent: %s", got)
	}
	if got := chat.scalar(t, "SELECT json_array_length(value,'$.voices') > 0 FROM capability WHERE name='voices'"); got != "1" {
		t.Fatal("no voices offered")
	}
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 334_000 })
	s.budgetChanged()
	waitUntil(t, "the speech row says the budget is spent", func() bool {
		c.sync("chat", chat)
		return chat.scalar(t, "SELECT available || ':' || reason || ':' || (back_at > 0) FROM capability WHERE name='speech'") ==
			"0:This month's US$10 Google speech budget is spent.:1"
	})
}

// A voice choice is the pad's own setting row. The service adopts it into
// voice_settings, which every pad of the owner reads; an older row does not
// undo a newer choice, and a value no pad offers is left out.
func TestAVoiceSettingRowIsAdopted(t *testing.T) {
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	set := func(p topicPad, name, value string, at int64) {
		p.dev.write(t, "INSERT INTO setting(name,value,at) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at", name, value, at)
		p.both()
	}
	now := time.Now().UnixMilli()
	set(a, "jevonsVoiceRecognition", `"hosted"`, now)
	b.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "hosted")
	// Written earlier on another pad, synced later: the newer choice stands.
	set(b, "jevonsVoiceRecognition", `"device"`, now-60_000)
	a.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "hosted")
	set(b, "jevonsHandsFreeQuiet", "7", now+1)
	a.check("SELECT coalesce(json_extract(value,'$.quiet_limit'),'unset') FROM voice_settings", "unset")
	set(a, "jevonsVoiceCue", "false", now+2)
	b.check("SELECT json_extract(value,'$.cue') FROM voice_settings", "off")
}

// A pad that wants a reply in its own voice writes a wish; the service
// answers it with the words to speak, or why not, keyed by the reply. A
// wish asked again is answered again; a wish withdrawn takes its outcome.
func TestASpeechWishIsAnswered(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": blue})
	chat := clientLink(t, chatDDL, false)
	thread := r.s.config.Thread
	wish := func(message, thread string, at int64) {
		r.dev.write(t, "INSERT INTO speech_wish(message,thread_id,at) VALUES(?,?,?) ON CONFLICT(message) DO UPDATE SET thread_id=excluded.thread_id, at=excluded.at", message, thread, at)
		r.c.sync("device", r.dev)
		r.c.sync("chat", chat)
	}
	now := time.Now().UnixMilli()
	wish("m1", thread, now)
	if got := chat.scalar(t, "SELECT text || '|' || refused || '|' || (asked_at = "+itoa(now)+") FROM speech_outcome WHERE message='m1'"); got != blue+"||1" {
		t.Fatalf("the wish for m1: %q", got)
	}
	wish("m9", thread, now)
	if got := chat.scalar(t, "SELECT refused FROM speech_outcome WHERE message='m9'"); got != "No spoken paragraph." {
		t.Fatalf("a wish for no reply: %q", got)
	}
	wish("m1", "another", now)
	if got := chat.scalar(t, "SELECT refused || '|' || thread_id || '|' || (asked_at = "+itoa(now)+") FROM speech_outcome WHERE message='m1'"); got != "The conversation changed.|another|1" {
		t.Fatalf("a wish asked again in another conversation: %q", got)
	}
	r.dev.write(t, "DELETE FROM speech_wish WHERE message='m9'")
	r.c.sync("device", r.dev)
	r.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT count(*) FROM speech_outcome WHERE message='m9'"); got != "0" {
		t.Fatal("a withdrawn wish kept its outcome")
	}
}

// setSpeechKey changes the hosted speech key of a running server, under the
// lock its budget projection reads it by (speechConfigured), and has the
// server say again what its voice can do: a projection that ran before the
// key was set has already said speech is not configured, and nothing else
// would correct it.
func setSpeechKey(s *Server, key string) {
	s.voice.mu.Lock()
	s.config.Speech = key
	s.voice.mu.Unlock()
	s.noteVoiceCaps()
}

// A server that has already said what its voice can do says it again when a
// test changes the speech key under it. Opening a server starts a budget
// projection of its own, which makes the capabilities whenever it gets to
// run: before the key is set as readily as after.
func TestASpeechKeySetOnARunningServerIsSeen(t *testing.T) {
	s := recognitionServer(t)
	if s.currentVoiceCaps().speech["available"] != false {
		t.Fatal("speech offered with no key")
	}
	setSpeechKey(s, serviceGoogle)
	if got := s.currentVoiceCaps().speech; got["available"] != true {
		t.Fatalf("speech after the key is set: %v", got)
	}
}
