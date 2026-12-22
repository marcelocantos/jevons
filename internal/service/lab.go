// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/marcelocantos/jevons/internal/padmod"
	"github.com/marcelocantos/jevons/internal/voice"
)

//go:embed silence.mp3
var silence []byte

// The journey kills the process in the middle of a download. Preserve only
// the synthetic pairing and publication so the new process serves the same facts.
type bundleCheckpoint struct {
	Token  string
	At     int64
	Bundle padmod.Bundle
}

func (l *session) BundleJourney(home string, resume bool) error {
	if l.user != nil || privateRoot(home) != nil {
		return errors.New("bundle journey needs a private lab directory")
	}
	l.labCheckpoint = filepath.Join(home, "bundle-lab.json")
	if !resume {
		return nil
	}
	var c bundleCheckpoint
	if err := readPrivate(l.labCheckpoint, &c); err != nil {
		return err
	}
	b, err := padmod.Seal(c.Bundle.Modules)
	if err != nil || b.Hash != c.Bundle.Hash || c.Token == "" {
		return errors.New("invalid lab checkpoint")
	}
	l.token, l.code, l.bundle = c.Token, "", b
	return l.publishServedBundle(b.Hash, c.At)
}

type action struct {
	writtenAt    int64
	requestID    string
	Method, Path string
	Body         struct {
		Text, Thread, Of, Was, Key, ID, Message, Setting, Voice, Option, Ask string
		Data, Handle, Crop                                                   string
		Spoken                                                               bool
		Attachments                                                          []string
		AskHash                                                              string `json:"ask_hash"`
		Value                                                                any
		At                                                                   int64
		Adopt                                                                bool
		Speaker                                                              *bool `json:"speaker"` // the speaker was on as the words were written; nil when not known
		// About is the card selected when the words were written (a message
		// that is not an answer), by id and by the name it had.
		About struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"about"`
		Topic struct {
			ID      string `json:"id"`
			Child   string `json:"child"`
			Option  string `json:"option"`
			Title   string `json:"title"`
			AskHash string `json:"ask_hash"`
		} `json:"topic"`
	}
}

// labAt is a message's time as the service gives it (a Go time, RFC 3339), so the lab's
// transcript has times to show, a day ago for what the lab starts with.
func labAt(ago time.Duration) string {
	return time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)
}

func encoded(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func (l *session) seed() error {
	l.messages = []record{
		{"from": "owner", "id": "i0", "message_id": "q0", "text": "Which walks can we do before lunch?", "position": 0, "at": labAt(26 * time.Hour)},
		{"from": "agent", "id": "i1", "message_id": "a1", "text": "Both routes finish by the river. The shaded path is shorter.\n\n## Riverside loop\nAllow 40 minutes and stop at the boathouse.\n\n## Ridge walk\nAllow 90 minutes for the full circuit.", "position": 1, "at": labAt(26 * time.Hour)},
	}
	// A long conversation for journeys that scroll (JEVONS_LAB_HISTORY=N: N
	// earlier exchanges, each reply several paragraphs, before the seed's own).
	if n, err := strconv.Atoi(os.Getenv("JEVONS_LAB_HISTORY")); err == nil && n > 0 {
		var history []record
		for k := 0; k < n; k++ {
			ago := time.Duration(30+2*(n-k)) * time.Hour
			history = append(history,
				record{"from": "owner", "id": fmt.Sprint("h", 2*k), "message_id": fmt.Sprint("hq", k), "text": fmt.Sprintf("Earlier question %d?", k), "position": 2 * k, "at": labAt(ago)},
				record{"from": "agent", "id": fmt.Sprint("h", 2*k+1), "message_id": fmt.Sprint("ha", k), "text": fmt.Sprintf("Earlier answer %d, first paragraph.\n\nA second paragraph that wraps over a few lines so that the conversation runs to several screens.\n\nA third paragraph to close earlier answer %d.", k, k), "position": 2*k + 1, "at": labAt(ago - time.Minute)})
		}
		for _, m := range l.messages {
			m["position"] = m["position"].(int) + 2*n
			history = append(history, m)
		}
		l.messages = history
	}
	l.topics = []record{
		{"id": "walk", "badge": "Sunday", "title": "Sunday walk", "state": "waiting_on_owner", "ask_hash": "walk-1", "ask": "Where shall we start?", "options": []record{
			{"label": "Start with the riverside loop and meet beside the boathouse before lunch", "send": "Meet by the river."},
			{"label": "Start with the riverside loop and meet under the bridge after lunch", "send": "Meet under the bridge."},
		}},
		{"id": "picnic", "title": "Lunch", "state": "in_progress", "ask_hash": "picnic-1", "summary": "Looking for a table near the river."},
	}
	l.voice = record{"rev": 0}
	l.feed.source.Topics = l.topics
	l.feed.revision++
	if err := l.projectTopics(); err != nil {
		return err
	}
	// The early-tap journey holds the conversation itself: until "release",
	// the row is absent, so the pad stays on Connecting… for that reason.
	if os.Getenv("JEVONS_LAB_HOLD_CONVERSATION") == "1" {
		return nil
	}
	return l.writeChat()
}

// Control is a line from the lab process's stdin, so a journey can write the
// shared topics as another session would. The pad sees it only by syncing.
//
//	answer <id>
//	snooze <id>
//	ask <id> <title> | <body>
//	release
//	hold
//	thread <id>
//	hold-reply
//	finish-reply
//	say <file>
//	detail <id> <file>
//	badges <label>|<label>|... (a leading * marks a theme)
//	warning [detail] (no detail clears it)
//	secret <item> <label> | <reason> | [*]name:label,...
//	secret-cancel <item>
//	secret-answered <item>
//
// hold takes the conversation's row away, as before the service first read
// it, until release. say puts a file's words in the agent's reply after the
// seed's: again with more of them, as a reply being written grows. detail
// makes a file's words a topic's detail. thread makes another conversation the one shown; each
// keeps its own messages.
func (l *session) Control(line string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.user != nil {
		return errors.New("lab control is only for the synthetic session")
	}
	cmd, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	rest = strings.TrimSpace(rest)
	switch cmd {
	case "refuse-chat":
		l.labRefusals = 3
		l.chat.watch.interrupt()
		return nil
	case "badges":
		var list []record
		for i, word := range strings.Split(rest, "|") {
			label, theme := strings.CutPrefix(word, "*")
			item := record{"id": fmt.Sprintf("label-%d", i), "badge": label, "title": label, "state": "in_progress"}
			if theme {
				item["kind"] = "theme"
			}
			list = append(list, item)
		}
		l.feed.source.Topics = list
	case "warning":
		const id = "notice:lab/disk"
		items := map[string]contextTopic{}
		if rest != "" {
			items[id] = toolTopic(NoticeChange{Source: "lab", Key: "disk", Title: "Storage", Body: rest, Severity: "warning", Action: "machine"}, time.Now().UnixMilli())
		}
		if err := l.feed.replaceContext(id, false, items); err != nil {
			return err
		}
	case "secret", "secret-cancel", "secret-answered":
		return l.labSecretControl(cmd, rest)
	case "practice":
		return l.labPracticeCommand(rest)
	case "applet":
		return l.labAppletControl(rest)
	case "answer":
		t := l.labTopic(rest)
		if t == nil {
			return fmt.Errorf("no topic %s", rest)
		}
		delete(t, "snoozed_until")
		t["answered"] = true
	case "snooze":
		t := l.labTopic(rest)
		if t == nil {
			return fmt.Errorf("no topic %s", rest)
		}
		// Far ahead of any device clock, in wall-clock milliseconds.
		t["snoozed_until"] = int64(9_000_000_000_000)
	case "ask":
		id, rest, ok := strings.Cut(rest, " ")
		title, body, ok2 := strings.Cut(strings.TrimSpace(rest), " | ")
		if !ok || !ok2 || id == "" || strings.TrimSpace(title) == "" || body == "" {
			return errors.New("ask <id> <title> | <body>")
		}
		topic := record{
			"id": id, "title": strings.TrimSpace(title), "badge": strings.TrimSpace(title),
			"state": "waiting_on_owner", "ask": body,
		}
		topic["ask_hash"] = questionHash(topic)
		if previous := l.labTopic(id); previous != nil {
			clear(previous)
			maps.Copy(previous, topic)
		} else {
			l.feed.source.Topics = append(l.feed.source.Topics, topic)
		}
	case "release":
		if l.labPause != nil {
			close(l.labPause)
			l.labPause = nil
		}
		l.labCorrupt = ""
		return l.writeChat()
	case "publish", "publish-slow", "publish-label", "publish-manifest", "publish-identity", "publish-oversize", "publish-deep":
		// A new bundle, served at once: the hash row changes, and the next
		// download is those bytes. A pad syncing chat sees the hash.
		next, err := republish(l.bundle)
		if err != nil {
			return err
		}
		l.bundle = next
		l.labCorrupt = strings.TrimPrefix(cmd, "publish-")
		if cmd == "publish-slow" {
			l.labPause = make(chan struct{})
		}
		at := time.Now().UnixMilli()
		if cmd == "publish-slow" && l.labCheckpoint != "" {
			if err := save(l.labCheckpoint, bundleCheckpoint{l.token, at, next}); err != nil {
				return err
			}
		}
		return l.publishServedBundle(next.Hash, at)
	case "publish-device_exec", "publish-device_query", "publish-chat_query", "publish-check-swap", "publish-transient", "publish-timeout":
		if l.labCheckpoint == "" {
			return errors.New("requires bundle journey")
		}
		b, err := padmod.Load()
		if err != nil {
			return err
		}
		check := strings.ReplaceAll(bundleChecks, "PRIMITIVE", strings.TrimPrefix(cmd, "publish-"))
		switch cmd {
		case "publish-check-swap":
			check = bundleSwapCheck
		case "publish-transient":
			check = bundleOneFailure
		case "publish-timeout":
			check = "function app.restore() while true do end end"
		}
		b.Modules["jevons"] = strings.Replace(b.Modules["jevons"], "return app", check+"\nreturn app", 1)
		next, err := padmod.Seal(b.Modules)
		if err != nil {
			return err
		}
		l.bundle = next
		return l.publishServedBundle(next.Hash, time.Now().UnixMilli())
	case "publish-file":
		// A journey's own bundle: a JSON object of module sources.
		source, err := readPrivateFile(rest, 0)
		if err != nil {
			return err
		}
		modules := map[string]string{}
		if err := json.Unmarshal(source, &modules); err != nil {
			return err
		}
		next, err := padmod.Seal(modules)
		if err != nil {
			return err
		}
		l.bundle = next
		return l.publishServedBundle(next.Hash, time.Now().UnixMilli())
	case "publish-bad":
		next, err := republishBroken(l.bundle)
		if err != nil {
			return err
		}
		l.bundle = next
		return l.publishServedBundle(next.Hash, time.Now().UnixMilli())
	case "hold":
		// (As before the service first read the thread: no page, no thread row.)
		l.wroteFacts = ""
		if err := l.chat.db.Exec("DELETE FROM thread"); err != nil {
			return err
		}
		return l.chat.db.Exec("DELETE FROM conversation")
	case "hold-reply":
		l.labHeldReply = l.conversation()
		return nil
	case "finish-reply":
		thread := l.labHeldReply
		if thread == "" {
			return errors.New("no held reply")
		}
		l.labHeldReply = ""
		if thread == l.conversation() {
			l.messages = finishHeld(l.messages)
			return l.writeChat()
		}
		l.labOthers[thread] = finishHeld(l.labOthers[thread])
		return nil
	case "say":
		words, err := os.ReadFile(rest)
		if err != nil {
			return err
		}
		for _, m := range l.messages {
			if m["message_id"] == "said" {
				m["text"] = string(words)
				return l.writeChat()
			}
		}
		l.messages = append(l.messages, record{"from": "agent", "id": "isaid", "message_id": "said", "text": string(words), "position": len(l.messages), "at": labAt(0)})
		return l.writeChat()
	case "detail":
		id, file, _ := strings.Cut(rest, " ")
		t := l.labTopic(id)
		if t == nil {
			return fmt.Errorf("no topic %s", id)
		}
		words, err := os.ReadFile(strings.TrimSpace(file))
		if err != nil {
			return err
		}
		t["detail"] = string(words)
	case "thread":
		if rest == "" {
			return errors.New("thread <id>")
		}
		if l.labOthers == nil {
			l.labOthers = map[string][]record{}
		}
		l.labOthers[l.conversation()] = l.messages
		l.labShown, l.messages = rest, l.labOthers[rest]
		return l.writeChat()
	default:
		return fmt.Errorf("unknown lab control %q", cmd)
	}
	l.invalidateTopics()
	return l.projectTopics()
}

func (l *session) labTopic(id string) record {
	for _, t := range l.feed.source.Topics {
		if t["id"] == id {
			return t
		}
	}
	return nil
}

// conversation is the lab conversation shown now.
func (l *session) conversation() string {
	if l.labShown != "" {
		return l.labShown
	}
	return labThread
}

func (l *session) writeChat() error {
	messages := l.messages
	if messages == nil {
		messages = []record{}
	}
	page := record{"configured": true, "edits": true, "thread_id": l.conversation(), "title": "Jevons", "messages": messages, "next": len(messages) - 1, "running": l.labHeldReply == l.conversation(), "voice": l.voice}
	if err := l.chat.db.Exec("INSERT INTO conversation(pk,value) VALUES(1,?) ON CONFLICT(pk) DO UPDATE SET value=excluded.value", encoded(page)); err != nil {
		return err
	}
	if err := l.writeVoiceSettings(); err != nil {
		return err
	}
	return l.writeFacts(threadFacts{ID: l.conversation(), Title: "Jevons", Running: l.labHeldReply == l.conversation(), Editable: true}, messages)
}

func (l *session) consume() (problem error) {
	if l.user != nil && l.user.service.words != nil {
		if !l.user.service.words.present() {
			l.user.service.storageProblem()
			return l.projectTopics()
		}
		defer func() {
			// Whatever this exchange left undecided, however it ended, holds
			// later words only until the pad is next silent.
			l.holdWhenAway()
			if problem != nil {
				l.user.service.storageProblem()
			}
		}()
	}
	if l.user != nil {
		l.observeDeviceSchema()
		l.observeNewDatabase()
		// First, whatever else this exchange brought: the owner's words are
		// the service's own before anything can fail or be told of them.
		said, err := l.ownerMessages()
		if err != nil {
			return err
		}
		if err := l.keepOwnerWords(said); err != nil {
			return err
		}
		l.observeBundle()
		if err := l.keepPower(); err != nil {
			log.Printf("power sample: %v", err)
		}
		// Learning is optional. A failed read must not delay a message.
		learned, err := l.takeCorrections()
		if err != nil {
			log.Print("could not update dictation corrections")
		}
		removed, err := l.takeRemovals()
		if err != nil {
			log.Print("could not read the learned words the owner removed")
		}
		if err := l.writeLearnedTerms(); err != nil {
			log.Printf("learned terms: %v", err)
		}
		if learned || removed {
			// The other devices' databases, outside this session's lock.
			go l.user.service.shareLearnedTerms()
		}
		if err := l.observeView(); err != nil {
			return err
		}
	}
	var ids []string
	acks := map[string]bool{}
	for r := range l.chat.db.Rows("SELECT id FROM ack") {
		if err := r.Err(); err != nil {
			return err
		}
		acks[r.Text(0)] = true
	}
	requests := map[string]string{}
	written := map[string]int64{}
	for r := range l.device.db.Rows("SELECT key,value,at FROM pad_state WHERE key LIKE 'request/%' ORDER BY pk") {
		if err := r.Err(); err != nil {
			return err
		}
		id := strings.TrimPrefix(r.Text(0), "request/")
		requests[id] = r.Text(1)
		written[id] = r.Int64(2)
		ids = append(ids, id)
	}
	edits := map[string]action{}
	var order []action
	for _, id := range ids {
		var a action
		if !acks[id] && json.Unmarshal([]byte(requests[id]), &a) == nil && (a.Path == "/v1/thread/edit" || a.Path == "/v1/thread/send") && a.Body.Key != "" {
			a.writtenAt = written[id]
			edits[a.Body.Key] = a
			order = append(order, a)
		}
	}
	if err := l.keepEdits(order); err != nil {
		return err
	}
	for id := range acks {
		if _, present := requests[id]; !present {
			if err := l.chat.db.Exec("DELETE FROM ack WHERE id=?", id); err != nil {
				return err
			}
		}
	}
	for _, id := range ids {
		if acks[id] {
			continue
		}
		var a action
		status, result := 400, any("Invalid request.")
		if json.Unmarshal([]byte(requests[id]), &a) == nil {
			var err error
			if _, edit := edits[a.Body.Key]; edit && l.user != nil && (a.Path == "/v1/thread/edit" || a.Path == "/v1/thread/send") {
				status, result, _, err = l.send(a, time.Now().UnixMilli(), 0)
			} else {
				status, result, err = l.execute(a)
			}
			if err != nil {
				path, _, _ := strings.Cut(a.Path, "?")
				if path != "/v1/thread/attachment" && !strings.HasPrefix(path, "/v1/thread/attachment/") {
					return err
				}
				// A local image failure belongs to that request. Let
				// the rest of the pad's facts converge as usual.
				log.Printf("updating picture: %v", err)
				status, result = 422, "Couldn't update this picture. Try again."
			}
		}
		if status == statusNotYet {
			// Older bundles send and edit through request rows. They
			// have no landing to carry the forwarding deadline.
			key := digest(l.deviceID() + "\x00" + a.Body.Key)
			if wait := l.sendRetry[key]; !wait.since.IsZero() && time.Since(wait.since) < forwardLimit {
				continue
			}
			delete(l.sendRetry, key)
			status, result = 422, unconfirmedMessage
		}
		if err := l.chat.db.Exec("INSERT INTO ack(id,status,result) VALUES(?,?,?)", id, status, encoded(result)); err != nil {
			return err
		}
	}
	// The device's facts that just arrived. Each writes its consequence
	// now, so nothing waits for some pad to sync.
	if changed, err := l.takeTopicChoices(); err != nil {
		return err
	} else if changed && l.orderChanged != nil {
		l.orderChanged()
	}
	if changed, err := l.takeReactions(); err != nil {
		return err
	} else if changed && l.reactionsChanged != nil {
		l.reactionsChanged()
	}
	if changed, err := l.takeCarMarks(); err != nil {
		return err
	} else if changed && l.carsChanged != nil {
		l.carsChanged()
	}
	if err := l.takePractice(); err != nil {
		return err
	}
	if changed, err := l.takeRemembered(); err != nil {
		return err
	} else if changed {
		if err := l.writeRemembered(); err != nil {
			return err
		}
		go l.user.service.shareRemembered()
	}
	if changed, err := l.takeLocation(time.Now()); err != nil {
		return err
	} else if changed && l.locationChanged != nil {
		l.locationChanged()
	}
	if err := l.takeTopicFacts(); err != nil {
		return err
	}
	if err := l.forwardOwnerMessages(time.Now()); err != nil {
		return err
	}
	if err := l.logDictationTimes(); err != nil {
		return err
	}
	return l.relayPadVoice(time.Now())
}

func (l *session) execute(a action) (int, any, error) {
	if err := l.answerMetadata(&a); err != nil {
		return 500, nil, err
	}
	if l.user != nil {
		return l.perform(a)
	}
	b := a.Body
	path, _, _ := strings.Cut(a.Path, "?")
	switch a.Method + " " + path {
	case "GET /v1/recognition/status":
		if l.live != nil {
			return 200, l.live.withRecognitionLists(l.live.recognitionStatus()), nil
		}
		return 200, builtinRecognition.withRecognitionLists(record{"available": true, "provider": "soniox", "name": "Soniox"}), nil
	case "GET /v1/speech/status":
		if l.live != nil && l.hearing == nil {
			google := voice.Google{}
			return 200, record{"available": true, "name": google.VoiceLabel(google.DefaultVoice()), "provider": google.Name(), "voice": google.DefaultVoice()}, nil
		}
		return 200, record{"available": true, "provider": "Lab", "voice": "silent"}, nil
	case "GET /v1/speech/voices":
		if l.live != nil && l.hearing == nil {
			var voices []record
			for _, v := range (voice.Google{}).Voices() {
				voices = append(voices, record{"id": v, "name": voice.Google{}.VoiceLabel(v)})
			}
			return 200, record{"voices": voices}, nil
		}
		return 200, record{"voices": []record{{"id": "silent", "name": "Silent"}}}, nil
	case "POST /v1/speech/words":
		return 200, record{"text": "Both routes finish by the river."}, nil
	case "POST /v1/speech", "POST /v1/speech/sample":
		if l.live != nil && l.hearing == nil {
			return l.liveSpeech(path == "/v1/speech/sample", b.Thread, b.Message, b.Voice)
		}
		return 200, record{"data": base64.StdEncoding.EncodeToString(silence), "mime": "audio/mpeg"}, nil
	case "POST /v1/voice/settings":
		if b.Setting == "" || b.Setting == "rev" {
			return 400, "Unknown setting.", nil
		}
		if _, ok := l.voice[b.Setting]; !ok || !b.Adopt {
			l.voice[b.Setting] = b.Value
			l.voice["rev"] = l.voice["rev"].(int) + 1
		}
		return 200, record{"voice": l.voice}, l.writeChat()
	case "GET /v1/topics":
		return 200, record{"configured": true, "version": fmt.Sprint(l.version), "topics": l.topics}, nil
	case "POST /v1/topics/answer":
		for _, t := range l.feed.source.Topics {
			if t["id"] == b.ID {
				t["answered"] = true
				l.invalidateTopics()
				return 200, record{}, l.projectTopics()
			}
		}
		return 404, "Topic is no longer available.", nil
	case "POST /v1/topics/select", "POST /v1/topics/deselect", "POST /v1/topics/snooze", "POST /v1/topics/wake":
		return l.legacyTopic(a)
	case "POST /v1/thread/send", "POST /v1/thread/edit":
		if len(b.Attachments) > 0 && (path != "/v1/thread/send" || b.Topic.ID != "") {
			return 422, "An image cannot be sent with this.", nil
		}
		if b.Thread != l.conversation() || b.Key == "" || (b.Text == "" && len(b.Attachments) == 0) {
			return 409, "Check the current conversation.", nil
		}
		dir, err := l.pictureFolder()
		if err != nil {
			return 500, nil, err
		}
		for _, name := range b.Attachments {
			// The lab has no agent. What one would be sent is left beside the
			// pictures, for a journey to look at.
			ref, err := parsePictureRef(name)
			if err != nil {
				return 422, pictureGone, nil
			}
			data, file, _, err := agentPicture(dir, ref)
			if errors.Is(err, errBadCrop) {
				return 422, badCrop, nil
			} else if err != nil {
				return 422, pictureGone, nil
			}
			if err := os.WriteFile(filepath.Join(dir, "agent-"+file), data, 0o600); err != nil {
				return 500, nil, err
			}
		}
		if prev, ok := l.seen[b.Key]; ok {
			return 200, prev, nil
		}
		id := "mcp:lab:thread-send:jevons-pad-lab-" + b.Key
		result := record{"message_id": id, "delivery": "steered"}
		// As in perform, an answer settles its question without adding a
		// chat message or eliciting the lab's canned reply.
		if path == "/v1/thread/send" && b.Topic.ID != "" {
			card := l.labTopic(b.Topic.ID)
			if card == nil || b.Topic.AskHash == "" || card["ask_hash"] != b.Topic.AskHash {
				return 422, "The question changed. Check the current choices.", nil
			}
			card["answered"] = true
			l.invalidateTopics()
			if err := l.projectTopics(); err != nil {
				return 500, nil, err
			}
			l.seen[b.Key] = result
			return 200, result, nil
		}
		if strings.Contains(b.Text, "Please keep both routes") && !l.refused {
			l.refused = true
			return 503, "Try again.", nil
		}
		n := len(l.messages)
		m := record{"from": "owner", "text": b.Text, "id": fmt.Sprint("i", n), "position": n, "message_id": id, "at": labAt(0)}
		if len(b.Attachments) > 0 {
			var pictures []any
			for _, name := range b.Attachments {
				pictures = append(pictures, name)
			}
			m["pictures"] = pictures
		}
		if path == "/v1/thread/edit" {
			if b.Of == "" {
				return 400, "Missing original message.", nil
			}
			m["from"] = "edit"
			m["edits"] = b.Of
			m["original"] = b.Was
		}
		if path == "/v1/thread/send" && l.labHeldReply == l.conversation() {
			m["run"] = id
		}
		l.messages = append(l.messages, m)
		if path == "/v1/thread/send" && strings.Contains(b.Text, labReplyBurst) {
			var after time.Duration
			if strings.Contains(b.Text, labReplyLater) {
				after = labLaterBy
			}
			l.answerInBurst(n+1, after)
		} else if path == "/v1/thread/send" && l.labHeldReply != l.conversation() {
			l.messages = append(l.messages, labReply(n+1))
		}
		if err := l.writeChat(); err != nil {
			return 500, nil, err
		}
		l.seen[b.Key] = result
		return 200, result, nil
	case "POST /v1/thread/attachment":
		return l.keepImage(b.Data, b.Thread)
	case "POST /v1/thread/attachment/crop":
		return l.cropImage(b.Handle, b.Crop)
	case "POST /v1/thread/attachment/discard":
		return l.dropImage(b.Handle)
	}
	return 404, "Unavailable in the lab.", nil
}

// InterruptFirstSync tests transport recovery without altering either
// database. Only synthetic lab sessions use this handler.
func InterruptFirstSync(lab *session) http.Handler {
	var device, chat atomic.Bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && (r.URL.Path == "/v1/pipe/chat" || r.URL.Path == "/v1/pipe/device") {
			lab.mu.Lock()
			allowed := lab.allow(w, r)
			lab.mu.Unlock()
			if !allowed {
				return
			}
			first := &device
			if r.URL.Path == "/v1/pipe/chat" {
				first = &chat
			}
			if !first.Swap(true) {
				http.Error(w, "Sync interrupted", 503)
				return
			}
		}
		lab.ServeHTTP(w, r)
	})
}

// UseTranscript replaces the lab's seeded conversation with the messages in
// a JSON file (an array of message records), so a long thread can be
// measured on a device (🎯T1460). With stream, the last message is an agent
// reply still being written: a paragraph is added to it every second, as
// a reply arrives in a real conversation.
func (l *session) UseTranscript(path string, stream bool) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var messages []record
	if err := json.Unmarshal(b, &messages); err != nil {
		return fmt.Errorf("transcript %s: %w", path, err)
	}
	l.mu.Lock()
	l.messages = messages
	err = l.writeChat()
	l.mu.Unlock()
	if err != nil || !stream {
		return err
	}
	go func() {
		n := len(messages)
		live := record{"from": "agent", "id": fmt.Sprint("i", n), "message_id": fmt.Sprint("a", n), "position": n, "live": true, "text": "Working on it.", "at": labAt(0)}
		for i := 1; ; i++ {
			time.Sleep(time.Second)
			live["text"] = live["text"].(string) + fmt.Sprintf("\n\n## Step %d\nStill writing: step %d of the reply, with `code` and a [link](https://example.invalid/%d).", i, i, i)
			l.mu.Lock()
			l.messages = append(messages[:n:n], live)
			err := l.writeChat()
			l.mu.Unlock()
			if err != nil {
				return // closed
			}
		}
	}()
	return nil
}

// UseLiveVoice gives the lab the service's real voice providers, with the
// keys from the login keychain and small allowances counted in root, so a
// device can dictate to Soniox and hear Google's voice, relayed or direct,
// against the lab's own conversation. Nothing reaches T3.
func (l *session) UseLiveVoice(root string) error {
	soniox, err := loadSecret(sonioxService, sonioxAccount)
	if err != nil {
		return err
	}
	speech, err := loadSecret(speechService, speechAccount)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.live = &Server{registry: Registry{Root: root}, config: Config{Thread: labThread, Soniox: soniox, Speech: speech, DailySeconds: 600, MonthlyCharacters: 20000}}
	l.storeBrief()
	return nil
}

// RelayVoiceOnly makes the lab refuse every direct voice credential, so a
// device falls back to the relayed path and shows why: the fallback's
// journey, and the relayed side of a latency comparison.
func (l *session) RelayVoiceOnly() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.relayOnly = true
}

// A message holding labReplyBurst has the lab answer it labBurstReplies
// times, labBurstGap apart, each answer the finished last message of a run
// of its own: replies that arrive while a pad is still saying the one before
// (voice.luau, reply_voice; scripts/android_reply_queue_journey.py).
const (
	labReplyBurst = "Answer three times"
	// "Answer three times later": the burst starts labLaterBy after the
	// send, time for a journey to put the app behind first.
	labReplyLater   = "Answer three times later"
	labLaterBy      = 5 * time.Second
	labBurstReplies = 3
	labBurstGap     = 300 * time.Millisecond
)

// answerInBurst adds the burst's replies from position from on. The caller
// holds l.mu; the replies after the first come later, from a goroutine, as a
// conversation's replies do.
func (l *session) answerInBurst(from int, after time.Duration) {
	reply := func(k int) record {
		return record{"from": "agent", "id": fmt.Sprint("i", from+k), "message_id": fmt.Sprint("a", from+k), "position": from + k,
			"run": fmt.Sprint("lab-run-", from+k), "at": labAt(0), "text": fmt.Sprintf("Reply %d of %d. Each of these is said in its turn, after the one before it.", k+1, labBurstReplies)}
	}
	first := 0
	if after == 0 {
		l.messages = append(l.messages, reply(0))
		first = 1
	}
	go func() {
		time.Sleep(after)
		for k := first; k < labBurstReplies; k++ {
			if k > 0 {
				time.Sleep(labBurstGap)
			}
			l.mu.Lock()
			l.messages = append(l.messages, reply(k))
			err := l.writeChat()
			l.mu.Unlock()
			if err != nil {
				return // closed
			}
		}
	}()
}

// During hold-reply each send starts a separate synthetic run. Finish
// them together so a pad returning to this thread sees every answer.
func finishHeld(messages []record) []record {
	first := len(messages)
	for first > 0 && messages[first-1]["from"] == "owner" && messages[first-1]["run"] != nil {
		first--
	}
	for _, owner := range messages[first:] {
		reply := labReply(len(messages))
		reply["run"] = owner["run"]
		messages = append(messages, reply)
	}
	return messages
}

func labReply(position int) record {
	return record{"from": "agent", "id": fmt.Sprint("i", position), "message_id": fmt.Sprint("a", position),
		"position": position, "text": "I’ll keep that in the notes.", "at": labAt(0)}
}

// labThread is the lab conversation's thread id.
const labThread = "mac-lab"

// liveSpeech is the relayed hosted voice, in the lab with live providers.
func (l *session) liveSpeech(sample bool, thread, message, chosen string) (int, any, error) {
	req := &credentialRequest{Kind: "speech", Thread: thread, Message: message, Sample: sample, Voice: chosen}
	words, voiceID := l.speechRequest(req, labThread)
	if words == "" || !(voice.Google{}).VoiceValid(voiceID) ||
		!(l.live.grants.counted("lab", voiceID, words) || l.live.reserve(0, utf8.RuneCountInString(words))) {
		return 422, "No spoken paragraph.", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var clip bytes.Buffer
	if err := (voice.Google{}).Synthesize(ctx, &voice.Request{Key: l.live.config.Speech, Voice: voiceID, Text: words}, &clip); err != nil {
		return 503, "Hosted speech is unavailable.", nil
	}
	return 200, record{"data": base64.StdEncoding.EncodeToString(clip.Bytes()), "mime": "audio/mpeg"}, nil
}

// dictation is a host's report on a recognition grant (credential.go), in
// the lab: counted against the live providers' allowance when it has them.
func (l *session) dictation(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	ok := l.allow(w, r)
	live := l.live
	l.mu.Unlock()
	if !ok {
		return
	}
	var report dictationReport
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&report) != nil || !validReport(&report) {
		w.WriteHeader(400)
		return
	}
	if live != nil {
		if err := live.reportDictation("lab", &report); err != nil {
			w.WriteHeader(503)
			return
		}
	}
	w.WriteHeader(204)
}

// dictationContext is the fresh start message (credential.go) in the lab,
// told the lab's live terms and its selected topic.
func (l *session) dictationContext(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	ok := l.allow(w, r)
	live := l.live
	l.mu.Unlock()
	if !ok {
		return
	}
	if live == nil {
		sendProblem(w, 503, "The lab has no live voice providers.")
		return
	}
	if !live.grants.take("lab", "context") {
		sendProblem(w, 429, "The dictation context was asked for too quickly.")
		return
	}
	sendStart(w, live.briefFor(l))
}

// credential is the direct voice link's credential (credential.go) in the
// lab: from the live providers when it has them, else refused, so a device
// shows how it falls back to the relayed path.
func (l *session) credential(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	ok := l.allow(w, r)
	live, relayOnly, refuse, slow := l.live, l.relayOnly, l.refuseVoice, l.slowVoice
	l.mu.Unlock()
	if !ok {
		return
	}
	var req credentialRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	if live == nil || relayOnly {
		sendProblem(w, 503, "The lab has no live voice providers.")
		return
	}
	if refuse != "" && req.Kind == "recognition" {
		// Only a grant for the dictation, which holds its seconds at once,
		// for the lab's provider, which refuses it: the hold must be given
		// back before the relay takes over.
		if req.Session == "" {
			// Dictation likely: no key is kept warm, so each tap's key is
			// made for it, by the lab's refusing provider.
			w.WriteHeader(204)
			return
		}
	}
	if slow > 0 && req.Kind == "recognition" && req.Session != "" {
		select {
		case <-time.After(slow):
		case <-r.Context().Done():
			return
		}
	}
	l.mu.Lock()
	words, chosen := l.speechRequest(&req, labThread)
	l.mu.Unlock()
	status, result := live.grant(r.Context(), "lab", &req, words, chosen, l)
	sendGrant(w, "lab", req.Kind, status, result)
}

// RefuseVoice makes the lab's dictation credentials, for the live providers,
// name a provider of the lab's own that refuses the socket ("socket") or the
// stream's start ("start"), and keeps none warm ahead of a tap: the hold for the
// dictation, the report that gives it back, and the relay that takes over
// with the audio so far, against a real device host.
//
// origin is the lab's own address as the device reaches it (ws://host:port),
// fixed once here before the lab serves: the provider's address is never
// taken from a request's Host header, and never written while one is served.
func (l *session) RefuseVoice(mode, origin string) error {
	if mode != "socket" && mode != "start" {
		return errors.New("refuse-voice is socket or start")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.live == nil {
		return errors.New("refuse-voice needs --live-voice")
	}
	l.refuseVoice = mode
	l.live.granter = labGranter{url: origin + "/lab/provider/" + mode}
	return nil
}

// SlowVoice makes the lab answer each dictation's own recognition credential
// after d, as a slow service would, and its provider (RefuseVoice "start")
// hear the audio for d before it refuses: the audio a device keeps for the
// relay meanwhile is far more than the relay's old 50-frame queue held, and
// must reach the relay whole. d stays under a host's wait for a credential.
func (l *session) SlowVoice(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.slowVoice = d
}

// labGranter issues grants for the lab's own provider, with no real key.
type labGranter struct{ url string }

func (g labGranter) Grant(_ context.Context, _ string, args *voice.GrantArgs) (voice.Grant, error) {
	start, err := voice.SonioxStart(args.Brief)
	if err != nil {
		return voice.Grant{}, err
	}
	return voice.Grant{Provider: "soniox", URL: g.url, Header: map[string]string{"Authorization": "Bearer lab-refused"},
		Body: start, Expires: time.Now().Add(voice.GrantOpenWindow), MaxSeconds: args.MaxSeconds}, nil
}

// labProvider refuses as Soniox would: the socket with 403, or the start
// message, once read, with Soniox's error for a request it cannot take.
func (l *session) labProvider(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	hearing := l.hearing
	l.mu.Unlock()
	if r.PathValue("mode") == "record" && hearing != nil {
		hearing.serve(w, r)
		return
	}
	if r.PathValue("mode") != "start" {
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	_, first, err := conn.Read(ctx)
	if err != nil {
		return
	}
	l.countStart(string(first))
	l.mu.Lock()
	slow := l.slowVoice
	l.mu.Unlock()
	if slow > 0 {
		// Hear the audio a while first, as a provider slow to refuse would;
		// a read that ends on a deadline would close the socket, so the
		// reading has its own goroutine.
		go func() {
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					return
				}
			}
		}()
		select {
		case <-time.After(slow):
		case <-ctx.Done():
			return
		}
	}
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"error_code":400,"error_type":"invalid_request","error_message":"the lab refuses this start"}`))
	conn.Close(websocket.StatusNormalClosure, "")
}

// countStart records, in lab-provider.json in the live providers' root,
// how many starts a device host sent the lab's provider and how many were
// the service's own brief as it is now: the journeys read it to see that a
// host sends the brief as the service made it, nothing more or less.
func (l *session) countStart(first string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.live == nil {
		return
	}
	want, err := voice.SonioxStart(l.live.briefFor(l))
	if err != nil {
		return
	}
	path := filepath.Join(l.live.registry.Root, "lab-provider.json")
	var counts struct{ Starts, Brief int }
	_ = readPrivate(path, &counts)
	counts.Starts++
	if first == want {
		counts.Brief++
	}
	if err := save(path, counts); err != nil {
		log.Printf("lab provider: %v", err)
	}
}

// Exercise every host boundary on the journey's disposable replicas.
// Only the isolated synthetic service can publish these checks.
const bundleChecks = `
local primitive = "PRIMITIVE"
local allowed = {}
local function denied(name, fn, ...)
    local ok, result = pcall(fn, ...)
    if ok and result ~= false then table.insert(allowed,name) end
end
for _, key in {"running_bundle","bundle_gap","bundle_gap/test","app","push","fault","bundle","served_bundle"} do
    if primitive=="chat_query" then denied("pad_state/"..key,host.pad_state,key,{}) end
    denied(primitive.."/"..key,host[primitive],"UPDATE pad_state SET value=value WHERE key=? AND 0",{key})
end
for _, sql in {"PRAGMA database_list", "PRAGMA table_info(pad_state)", "DELETE FROM pad_log WHERE 0",
                      "UPDATE served_bundle SET hash=hash WHERE 0", "ATTACH ':memory:' AS other",
                      "DETACH other", "CREATE TABLE prohibited(value TEXT)"} do
    denied(primitive.."/"..sql,host[primitive],sql,{})
end
if primitive=="chat_query" then
    for _, tableName in {"pad_state","pad_log","served_bundle"} do
        denied("schema/"..tableName,host.device_schema,{"CREATE TABLE "..tableName.." (pk INTEGER PRIMARY KEY)"})
    end
end
assert(#allowed == 0, "host allowed "..table.concat(allowed,","))
assert(#host.chat_query("SELECT value FROM json_each('[1]')",{}) == 1,"JSON chat read failed")
if primitive~="chat_query" then return app end
local save = app.save
function app.save()
    local state = save()
    host.device_exec("INSERT OR IGNORE INTO owner_message (id,thread_id,text,spoken,written_at) VALUES ('pending-lab','scratch','pending text',0,1)",{})
    return state
end
`
const bundleSwapCheck = `
local restore = app.restore
function app.restore(saved)
    restore(saved)
    local rows = host.device_query("SELECT text FROM owner_message WHERE id='pending-lab'",{})
    assert(#rows==1 and rows[1].text=="pending text","pending send lost on swap")
end
`

// The pending row came from the previous check on this pair of replicas.
// Fail exactly once so a single failure remembered as a refusal is observable.
const bundleOneFailure = `
local restore = app.restore
function app.restore(saved)
    local changed = host.device_exec("UPDATE owner_message SET draft_no=1 WHERE id='pending-lab' AND draft_no IS NULL",{})
    if changed>0 then error("database busy") end
    restore(saved)
end
`
