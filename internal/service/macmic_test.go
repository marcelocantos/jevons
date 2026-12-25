package service

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The fact is raised the moment another app records and cleared only after
// the microphone has stayed free for macMicQuiet: a key let go and pressed
// again does not hand the pad the microphone for an instant.
func TestMacDictationRaisesAtOnceAndClearsAfterTheQuiet(t *testing.T) {
	var m macMicState
	at := time.Unix(1_000_000, 0)
	if m.observe(MacMicReading{}, at) {
		t.Fatal("nothing recording changed the fact")
	}
	if !m.observe(MacMicReading{Active: true, App: "Wispr Flow"}, at) {
		t.Fatal("a recording did not raise the fact")
	}
	if got := m.record(); got["available"] != false || got["reason"] != macDictationReason || got["app"] != "Wispr Flow" {
		t.Fatalf("raised: %v", got)
	}
	if m.observe(MacMicReading{Active: true, App: "Wispr Flow"}, at.Add(time.Second)) {
		t.Fatal("the same recording changed the fact again")
	}
	// Let go, then pressed again inside the quiet: it never cleared.
	if m.observe(MacMicReading{}, at.Add(2*time.Second)) {
		t.Fatal("cleared at the first free reading")
	}
	m.observe(MacMicReading{Active: true}, at.Add(3*time.Second))
	// (A reading that cannot name the app keeps the one it had.)
	if got := m.record(); got["available"] != false || got["app"] != "Wispr Flow" {
		t.Fatalf("after the gap: %v", got)
	}
	// Free for the quiet: cleared.
	free := at.Add(4 * time.Second)
	m.observe(MacMicReading{}, free)
	if m.observe(MacMicReading{}, free.Add(macMicQuiet-time.Millisecond)) {
		t.Fatal("cleared before the quiet ended")
	}
	if !m.observe(MacMicReading{}, free.Add(macMicQuiet)) {
		t.Fatal("not cleared after the quiet")
	}
	if got := m.record(); got["available"] != true || len(got) != 1 {
		t.Fatalf("cleared: %v", got)
	}
}

// The pad reads one capability row: it follows the probe, for a pad that
// connects while the Mac is dictating as for one already connected.
func TestMacDictationIsACapabilityRowOnEveryPad(t *testing.T) {
	s := recognitionServer(t)
	c, _, _ := pairedClient(t, s)
	chat := clientLink(t, chatDDL, false)
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT available || ':' || reason FROM capability WHERE name='listening'"); got != "1:" {
		t.Fatalf("listening before any dictation: %q", got)
	}
	var mu sync.Mutex
	reading := MacMicReading{Active: true, App: "Wispr Flow"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.UseMacMic(ctx, func() (MacMicReading, error) {
		mu.Lock()
		defer mu.Unlock()
		return reading, nil
	})
	waitUntil(t, "the row says the Mac is dictating", func() bool {
		c.sync("chat", chat)
		return chat.scalar(t, "SELECT available || ':' || reason || ':' || json_extract(value,'$.app') FROM capability WHERE name='listening'") == "0:Mac dictation:Wispr Flow"
	})
	// A pad that opens now finds the fact, not an empty row.
	c2, _, _ := pairedClient(t, s)
	chat2 := clientLink(t, chatDDL, false)
	c2.sync("chat", chat2)
	if got := chat2.scalar(t, "SELECT available FROM capability WHERE name='listening'"); got != "0" {
		t.Fatalf("a pad that came during the dictation: %q", got)
	}
	mu.Lock()
	reading = MacMicReading{}
	mu.Unlock()
	waitUntil(t, "the row says the Mac stopped", func() bool {
		c.sync("chat", chat)
		return chat.scalar(t, "SELECT available FROM capability WHERE name='listening'") == "1"
	})
}
