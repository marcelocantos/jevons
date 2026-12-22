// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import "testing"

// A topic the owner chose by hand stands until the owner clears it, chooses
// another, or the topic is retired (owner, 2026-12-22: "I can't think of any
// reason I would ever want that to disappear once I've manually chosen it").
// Each path that clears a selection without the owner is tried here.
func manualFeed(source topicFile, state topicState) *topicFeed {
	return &topicFeed{source: source, state: state}
}

func TestAgentClearNeverEndsAManualSelection(t *testing.T) {
	manual := pick{ID: "voice", Device: "fold", How: "tap", At: 100}
	f := manualFeed(topicFile{Topics: []record{{"id": "voice", "ask_hash": "h"}}, ClearAt: 500}, topicState{Selection: manual})
	if err := f.expire(); err != nil {
		t.Fatal(err)
	}
	if f.state.Selection != manual {
		t.Fatalf("the agent's clear ended a manual selection: %+v", f.state.Selection)
	}
	// A clear stamped at the same millisecond as the tap does not either.
	f.source.ClearAt = 100
	if err := f.expire(); err != nil {
		t.Fatal(err)
	}
	if f.state.Selection != manual {
		t.Fatalf("an equal-stamped clear ended a manual selection: %+v", f.state.Selection)
	}
}

func TestAgentClearOfAnEmptySelectionIsIgnored(t *testing.T) {
	empty := pick{ID: "", Device: "fold", How: "tap", At: 100, ClearedBy: "owner"}
	f := manualFeed(topicFile{Topics: []record{{"id": "voice", "ask_hash": "h"}}, ClearAt: 5000000000000}, topicState{Selection: empty})
	if err := f.expire(); err != nil {
		t.Fatal(err)
	}
	// A stamp from the file never blocks a pick made later than the owner's last choice.
	if f.state.Selection != empty {
		t.Fatalf("the file's clear stamp changed the selection: %+v", f.state.Selection)
	}
}

func TestRetiredTopicEndsItsSelection(t *testing.T) {
	f := manualFeed(topicFile{Topics: []record{{"id": "other", "ask_hash": "h"}}}, topicState{Selection: pick{ID: "voice", Device: "fold", How: "tap", At: 100}})
	if err := f.expire(); err != nil {
		t.Fatal(err)
	}
	if got := f.state.Selection; got.ID != "" || got.ClearedBy != "agent" || got.At != 101 {
		t.Fatalf("a retired topic stayed selected, or its clear is not one place after the selection: %+v", got)
	}
}

func TestContextTopicOutlivesEverythingButItsOwnEnd(t *testing.T) {
	manual := pick{ID: "context:send/x", Device: "fold", How: "tap", At: 100}
	state := topicState{Selection: manual, Context: map[string]contextTopic{"context:send/x": {Hash: "h"}}}
	f := manualFeed(topicFile{ClearAt: 500}, state)
	// Another topic arriving or changing leaves the selection alone.
	if err := f.replaceContext("context:send/y", false, map[string]contextTopic{"context:send/y": {}}); err != nil {
		t.Fatal(err)
	}
	if err := f.expire(); err != nil {
		t.Fatal(err)
	}
	if f.state.Selection != manual {
		t.Fatalf("a manual context selection was disturbed: %+v", f.state.Selection)
	}
	// Its own retirement ends it.
	if err := f.replaceContext("context:send/x", false, map[string]contextTopic{}); err != nil {
		t.Fatal(err)
	}
	if got := f.state.Selection; got.ID != "" || got.At != 101 {
		t.Fatalf("a retired context topic stayed selected, or its clear is not one place after the selection: %+v", got)
	}
}

func TestManualMeansAnOwnersTopic(t *testing.T) {
	for _, row := range []struct {
		p    pick
		want bool
	}{
		{pick{ID: "voice", How: "tap"}, true},
		{pick{ID: "", How: "tap", ClearedBy: "owner"}, false},
		{pick{ID: "", ClearedBy: "agent"}, false},
		{pick{}, false},
	} {
		if got := row.p.manual(); got != row.want {
			t.Errorf("%+v manual = %v, want %v", row.p, got, row.want)
		}
	}
}
