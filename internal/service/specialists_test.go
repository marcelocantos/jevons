// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

func specialistTopic(id string) record {
	return record{"id": "review", "title": "Review", "badge": "Review", "state": "in_progress",
		"thread": record{"id": id, "title": "Scratch reviewer", "model": "scratch-model", "provider": "scratch-provider", "revision": "first"}}
}

func specialistPad(t *testing.T, home string, c Config, topics []record) (*Server, topicPad) {
	t.Helper()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := save(filepath.Join(home, "jevons.json"), c); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	writeTopics(t, s, topics)
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	f := &fakeT3{server: s, c: client{url: h.URL}, mode: &atomic.Value{}}
	return s, pairPad(t, f, "Silent scratch pad")
}

func padSay(t *testing.T, p topicPad, id, thread, binding, text string, spoken bool) {
	t.Helper()
	p.dev.write(t, `INSERT INTO owner_message(id,thread_id,binding,text,written_at,spoken)
		VALUES (?,?,?,?,?,?)`, id, thread, binding, text, time.Now().UnixMilli(), spoken)
	p.sync("device", p.dev)
}

func TestSpecialistRoutingAndRevocation(t *testing.T) {
	home := t.TempDir()
	const main, specialist, outsider, movedMain = "scratch-main", "scratch-specialist", "scratch-unbound", "another-scratch-main"
	topic := specialistTopic(specialist)
	var revoke atomic.Bool
	sent := make(chan string, 10)
	stops := make(chan string, 10)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == conversation.DescriptorPath {
			sendJSON(w, record{"environmentId": "lab"})
			return
		}
		var req struct {
			Method string
			Params struct {
				Name      string
				Arguments record
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "lab")
			sendJSON(w, record{"result": record{}})
			return
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		}
		a := req.Params.Arguments
		thread := textOf(a["threadId"])
		if thread != main && thread != specialist && thread != movedMain {
			t.Errorf("unbound destination reached T3: %q", thread)
			w.WriteHeader(400)
			return
		}
		var out record
		switch req.Params.Name {
		case "t3_thread_read":
			if thread == specialist && a["view"] == "activity" && revoke.CompareAndSwap(true, false) {
				if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{}}); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
			}
			meta := record{"threadId": thread}
			if thread == specialist {
				meta["activeRunId"] = "scratch-run"
			}
			out = record{"thread": meta, "items": []record{{"type": "assistant_message", "status": "completed",
				"itemId": "reply-" + thread, "messageId": "message-" + thread, "text": "Reply from " + thread}}}
		case "t3_thread_send":
			sent <- thread + ":" + textOf(a["message"])
			out = record{"messageId": "result-" + thread}
		case "t3_thread_interrupt":
			stops <- thread + ":" + textOf(a["runId"])
			out = record{"status": "interrupt_requested"}
		default:
			t.Errorf("unexpected tool %q", req.Params.Name)
			w.WriteHeader(400)
			return
		}
		sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(out)}}}})
	}))
	t.Cleanup(backend.Close)
	cfg := Config{Thread: main, Connection: conversation.Credential{
		Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour),
	}}
	const bindingSQL = "SELECT specialist_binding FROM topic WHERE id='review'"
	const problemSQL = "SELECT specialist_problem FROM topic WHERE id='review'"
	var revokedBinding string
	const expertVoiceSQL = "SELECT json_extract(value, '$.voice') FROM remembered WHERE source='expert_voice' AND key='scratch-specialist'"
	const keeper = "en-AU-Chirp3-HD-Leda"
	t.Run("owner hands back the grant", func(t *testing.T) {
		s, pad := specialistPad(t, home, cfg, []record{topic})
		binding := pad.chat.scalar(t, bindingSQL)
		if binding == "" {
			t.Fatal("specialist binding missing from the pad replica")
		}
		auto := pad.chat.scalar(t, expertVoiceSQL)
		if google := (voice.Google{}); !google.VoiceValid(auto) || auto == google.DefaultVoice() {
			t.Fatalf("unexpected assigned voice %q", auto)
		}
		other := pairPadAs(t, &fakeT3{server: s, c: client{url: pad.url}}, "Second scratch pad")
		other.check(expertVoiceSQL, auto)
		const firstChoice = "en-AU-Chirp3-HD-Puck"
		at := time.Now().UnixMilli()
		other.dev.write(t, "INSERT INTO expert_voice (thread_id, voice, at) VALUES (?, ?, ?)", specialist, firstChoice, at)
		other.sync("device", other.dev)
		waitUntil(t, "the first pad sees the second pad’s choice", func() bool {
			pad.sync("chat", pad.chat)
			return pad.chat.scalar(t, expertVoiceSQL) == firstChoice
		})
		pad.dev.write(t, "INSERT INTO expert_voice (thread_id, voice, at) VALUES (?, ?, ?)", specialist, keeper, at+1)
		pad.sync("device", pad.dev)
		waitUntil(t, "the second pad sees the first pad’s choice", func() bool {
			other.sync("chat", other.chat)
			return other.chat.scalar(t, expertVoiceSQL) == keeper
		})
		waitUntil(t, "both transcripts are present", func() bool {
			pad.sync("chat", pad.chat)
			return pad.chat.scalar(t, "SELECT count(DISTINCT thread_id) FROM message") == "2"
		})
		func() {
			l := s.sessionOf(pad.id)
			l.mu.Lock()
			defer l.mu.Unlock()
			words, chosen := l.speechRequest(&credentialRequest{Thread: specialist, Message: "reply-" + specialist}, main)
			if words == "" || chosen != keeper {
				t.Fatalf("expert reply missing spoken form or chosen voice: voice=%q", chosen)
			}
			if got := l.replyVoice(main, main); got != (voice.Google{}).DefaultVoice() {
				t.Fatalf("Overseer voice changed to %q", got)
			}
			writeTopics(t, s, []record{})
			if words := l.spokenWords(specialist, "reply-"+specialist, main); words != "" {
				t.Fatal("a stale replica allowed speech after the grant ended")
			}
			writeTopics(t, s, []record{topic})
		}()
		projectTopics(t, s)
		selectTopic(t, pad.client, pad.dev, "review")
		pad.check(selectedSQL, "review")
		// Selection changes cannot rewrite a send already tagged by the composer.
		pad.dev.write(t, "UPDATE topic_pick SET topic_id='', at=at+1 WHERE pk=1")
		padSay(t, pad, "spoken", specialist, binding, "specialist check", true)
		padSay(t, pad, "main", main, "", "overseer check", false)
		padSay(t, pad, "unbound", outsider, binding, "must stay local", false)
		pad.check("SELECT refused != '' FROM owner_words WHERE id='unbound'", "1")
		for _, want := range []string{specialist, main} {
			select {
			case got := <-sent:
				if !strings.HasPrefix(got, want+":") {
					t.Fatalf("send reached %q, want %q", got, want)
				}
			default:
				t.Fatalf("no send to %s", want)
			}
		}
		pad.dev.write(t, "INSERT INTO specialist_choice(thread_id,binding,run_id) VALUES (?,?,?)", specialist, binding, "scratch-run")
		pad.sync("device", pad.dev)
		pad.sync("device", pad.dev)
		if len(stops) != 1 || <-stops != specialist+":scratch-run" {
			t.Fatal("stop must address the one run shown")
		}
		revoke.Store(true)
		padSay(t, pad, "revoked", specialist, binding, "must also stay local", false)
		pad.check("SELECT refused != '' FROM owner_words WHERE id='revoked'", "1")
		if revoke.Load() || len(sent) != 0 {
			t.Fatal("a send was issued after revocation during the activity check")
		}

		topic["thread"].(record)["revision"] = "second"
		writeTopics(t, s, []record{topic})
		projectTopics(t, s)
		pad.sync("chat", pad.chat)
		newBinding := pad.chat.scalar(t, bindingSQL)
		revokedBinding = newBinding
		if newBinding == "" || newBinding == binding {
			t.Fatal("new binding reused the old identity")
		}
		padSay(t, pad, "stale", specialist, binding, "old binding", false)
		pad.check("SELECT refused != '' FROM owner_words WHERE id='stale'", "1")
		pad.dev.write(t, "UPDATE topic_pick SET topic_id='review',at=at+1 WHERE pk=1")
		pad.dev.write(t, "INSERT INTO specialist_choice(thread_id,binding,run_id) VALUES (?,?,'')", specialist, newBinding)
		pad.sync("device", pad.dev)
		pad.check(bindingSQL, "")
		pad.check(selectedSQL, "")
		if s.padThreadAllowed(specialist, newBinding) || len(sent) != 0 {
			t.Fatal("handed-back conversation still receives sends")
		}
		pad.check(problemSQL, specialistHandedBack)
		view, err := s.controlState(StateCommand{Op: "topics", Device: pad.id}, time.Now())
		if err != nil || len(view.Rows) != 1 || view.Rows[0]["specialist_problem"] != specialistHandedBack {
			t.Fatalf("the Overseer cannot see the hand-back: %+v, %v", view, err)
		}
	})
	t.Run("missing topic state", func(t *testing.T) {
		path := filepath.Join(home, "topic-state-"+digest(main)+".json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		s, pad := specialistPad(t, home, cfg, []record{topic})
		pad.check(bindingSQL, "")
		pad.check(problemSQL, specialistHandedBack)
		padSay(t, pad, "still-revoked", specialist, revokedBinding, "must stay local across restart", false)
		pad.check("SELECT refused FROM owner_words WHERE id='still-revoked'", specialistUnavailable)
		if s.padThreadAllowed(specialist, revokedBinding) || len(sent) != 0 {
			t.Fatal("restarting without selection state revived the grant")
		}
	})
	t.Run("changed Overseer and explicit rebind", func(t *testing.T) {
		cfg.Thread = movedMain
		self := specialistTopic(movedMain)
		self["id"] = "self"
		s, pad := specialistPad(t, home, cfg, []record{topic, self})
		pad.check(bindingSQL, "")
		pad.check(problemSQL, specialistHandedBack)
		pad.check("SELECT specialist_problem FROM topic WHERE id='self'", specialistIsOverseer)
		pad.check("SELECT specialist_binding FROM topic WHERE id='self'", "")
		topic["thread"].(record)["revision"] = "third"
		writeTopics(t, s, []record{topic, self})
		projectTopics(t, s)
		pad.sync("chat", pad.chat)
		live := pad.chat.scalar(t, bindingSQL)
		if live == "" || live == revokedBinding {
			t.Fatal("explicit rebind did not produce a fresh grant")
		}
		pad.check(problemSQL, "")
		pad.check(expertVoiceSQL, keeper)
		// The owner's explicit Send again can use the new grant for the
		// same recipient after a definite refusal under the revoked one.
		pad.dev.write(t, `INSERT INTO owner_message(id,thread_id,binding,text,written_at,resends)
			VALUES (?,?,?,?,?,?)`, "resend", specialist, live, "must stay local across restart", time.Now().UnixMilli(), "still-revoked")
		pad.sync("device", pad.dev)
		pad.check("SELECT t3_message_id FROM owner_words WHERE id='resend'", "result-"+specialist)
		if len(sent) != 1 {
			t.Fatal("explicit resend must reach the same specialist once")
		}
		target, wire, _ := strings.Cut(<-sent, ":")
		if _, _, _, ok := padTopic(wire, "must stay local across restart"); target != specialist || !ok {
			t.Fatal("explicit resend changed the recipient or the owner's words")
		}
	})
}

// Run against two freshly launched scratch T3 threads. The configured
// connection is used read-only to obtain the service credential. All
// Jevons state and the paired pad live in the test's private directory.
func TestSpecialistScratchJourney(t *testing.T) {
	source, main, specialist := os.Getenv("JEVONS_SPECIALIST_CONFIG"), os.Getenv("JEVONS_SPECIALIST_MAIN"), os.Getenv("JEVONS_SPECIALIST_THREAD")
	if source == "" && main == "" && specialist == "" {
		t.Skip("requires a T3 connection and two scratch threads")
	}
	var configured Config
	if err := readPrivate(source, &configured); err != nil {
		t.Fatal("could not read the test connection")
	}
	if main == "" || specialist == "" || main == specialist || main == configured.Thread || specialist == configured.Thread {
		t.Fatal("two distinct scratch threads are required")
	}
	cred := configured.Connection
	if cred.AccessToken == "" {
		keychainTests(t)
		token, err := loadSecret(keychainService, cred.ClientID)
		if err != nil {
			t.Fatal("could not load the test connection")
		}
		cred.AccessToken = token
	}
	probe := conversation.NewClient(&conversation.ClientArgs{Credential: &cred})
	for thread, role := range map[string]string{main: "Overseer", specialist: "Specialist"} {
		page, err := probe.Read(t.Context(), thread)
		if err != nil || page.Thread.Title != "Jevons specialist routing scratch — "+role || len(page.Items) != 0 {
			t.Fatalf("refusing to send: %s must be a fresh scratch thread with the expected title", role)
		}
	}
	// Avoid unrelated background tools, including secret and speech paths.
	cred.Scopes = nil
	_, pad := specialistPad(t, t.TempDir(), Config{Thread: main, Connection: cred}, []record{specialistTopic(specialist)})
	binding := pad.chat.scalar(t, "SELECT specialist_binding FROM topic WHERE id='review'")
	if binding == "" {
		t.Fatal("missing specialist binding")
	}
	selectTopic(t, pad.client, pad.dev, "review")
	padSay(t, pad, "specialist", specialist, binding, "Reply with exactly SPECIALIST-SCRATCH-OK. Do not use tools.", true)
	pad.dev.write(t, "UPDATE topic_pick SET topic_id='',at=at+1 WHERE pk=1")
	padSay(t, pad, "overseer", main, "", "Reply with exactly OVERSEER-SCRATCH-OK. Do not use tools.", false)
	pad.check("SELECT count(*) FROM owner_words WHERE t3_message_id!=''", "2")
	waitUntil(t, "both live replies reach sqlpipe", func() bool {
		pad.sync("chat", pad.chat)
		for thread, marker := range map[string]string{main: "OVERSEER-SCRATCH-OK", specialist: "SPECIALIST-SCRATCH-OK"} {
			found := false
			for r := range pad.chat.db.Rows("SELECT text FROM message WHERE thread_id=? AND sender='agent' AND live=0", thread) {
				if r.Err() != nil {
					t.Fatal(r.Err())
				}
				found = found || strings.TrimSpace(r.Text(0)) == marker
			}
			if !found {
				return false
			}
		}
		return true
	})
}
