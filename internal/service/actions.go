// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

const maxMessageBytes = 64 << 10
const answerTooLong = "This answer is too long. Choose a shorter option or ask for a shorter card."

// statusNotYet is an action not done yet and not refused: no
// acknowledgement is written, and the request is done on a later sync.
const statusNotYet = -1

// sendRetry paces a send T3 has not taken: soon at first, then less often.
type sendRetry struct {
	at    time.Time
	wait  time.Duration
	tries int
	since time.Time
}

var firstSendRetry, lastSendRetry = 2 * time.Second, 30 * time.Second

// t3Refused says whether T3 answered a send and refused it, and why. Only
// a call T3 never answered (no reply, a timeout, its server failing or
// restarting) is worth trying again by itself; a refusal is the owner's
// to see, whatever T3 calls it (a thread above this caller's access is
// refused with a code T3 does not mark permanent).
func t3Refused(err error) (bool, string) {
	var e *conversation.Error
	if !errors.As(err, &e) {
		return false, ""
	}
	// A remote explanation can echo what the owner wrote. Only the error
	// class belongs in a notice, including one another pad will receive.
	switch {
	case e.Unauthorized:
		return true, "Sign in to T3 again."
	case e.Code == "capability_denied" || e.Status == 403:
		return true, "Check access to this conversation in T3."
	case e.Permanent || e.Code != "":
	case e.Status == 0, e.Status/100 == 5, e.Status == 404, e.Status == 408, e.Status == 429:
		return false, ""
	}
	return true, "T3 declined this message. Check the conversation before sending again."
}

// sendErrClass names how a call to T3 failed, for the log: the kind of
// no answer, or the HTTP status or T3 code. Never the message, which can
// echo what the owner wrote.
func sendErrClass(err error) string {
	var e *conversation.Error
	switch {
	case err == nil:
		return "none"
	case !errors.As(err, &e):
		return fmt.Sprintf("%T", err)
	case e.Status == 0 && e.Kind != "":
		return e.Kind
	case e.Code != "":
		return fmt.Sprintf("http %d code %s", e.Status, e.Code)
	}
	return fmt.Sprintf("http %d", e.Status)
}

// t3Health is whether T3 answers this service's sends, so the log says
// when it stopped and when it came back once each (log gap 10), not a
// line per try.
type t3Health struct {
	mu        sync.Mutex
	downSince time.Time
	class     string
}

// observe records one send's result: answered (refused or not) or not.
func (h *t3Health) observe(answered bool, class string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case !answered && h.downSince.IsZero():
		h.downSince, h.class = now, class
		log.Printf("t3: unreachable since %s: %s", now.Format(time.TimeOnly), class)
	case !answered && class != h.class:
		h.class = class
		log.Printf("t3: still unreachable (since %s): now %s", h.downSince.Format(time.TimeOnly), class)
	case answered && !h.downSince.IsZero():
		log.Printf("t3: reachable again after %s", now.Sub(h.downSince).Round(time.Second))
		h.downSince, h.class = time.Time{}, ""
	}
}

// loggedTry says whether a send's nth try is worth a log line: the first
// few and then each power of two, so a send stuck for hours leaves a dozen
// lines, not hundreds.
func loggedTry(n int) bool {
	return n <= 2 || n&(n-1) == 0
}

func (r sendRetry) after() sendRetry {
	if r.since.IsZero() {
		r.since = time.Now()
	}
	r.wait = min(max(r.wait*2, firstSendRetry), lastSendRetry)
	r.at = time.Now().Add(r.wait)
	r.tries++
	return r
}

// Keep this device's input ordered, but let both pads read and project
// shared state during a T3 call or a wait for the same question. The caller
// holds deviceMu and mu. Only use captured inputs inside the call.
func (l *session) withT3(call func(*conversation.Client)) {
	client := l.user.client
	l.mu.Unlock()
	defer l.mu.Lock()
	call(client)
}

func (l *session) perform(a action) (int, any, error) {
	p := l.user
	s := p.service
	cfg := s.config
	b := a.Body
	path, _, _ := strings.Cut(a.Path, "?")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	google := voice.Google{}
	chosen, _ := l.voice["voice"].(string)
	if chosen == "" {
		chosen = google.DefaultVoice()
	}
	switch a.Method + " " + path {
	case "GET /v1/recognition/status":
		return 200, s.withRecognitionLists(s.recognitionStatus()), nil
	case "GET /v1/speech/status", "POST /v1/speech/voice":
		if cfg.Speech == "" || cfg.MonthlyCharacters <= 0 {
			return 200, record{"available": false, "reason": "Hosted speech is not configured"}, nil
		}
		if a.Method == "POST" {
			if !google.VoiceValid(b.Voice) {
				return 400, "Choose a voice from the list.", nil
			}
			chosen = b.Voice
			if err := l.changeVoice("voice", chosen, false, b.At); err != nil {
				return 500, nil, err
			}

		}
		return 200, record{"available": true, "name": google.VoiceLabel(chosen), "provider": google.Name(), "voice": chosen}, nil
	case "GET /v1/speech/voices":
		var voices []record
		for _, v := range google.Voices() {
			voices = append(voices, record{"id": v, "name": google.VoiceLabel(v)})
		}
		return 200, record{"voices": voices}, nil
	case "POST /v1/speech/words", "POST /v1/speech", "POST /v1/speech/sample":
		var words string
		if path == "/v1/speech/sample" {
			words = voice.SampleText
			chosen = b.Voice
		} else {
			if b.Thread != cfg.Thread {
				return 409, "The conversation changed.", nil
			}
			words = l.spokenWords(b.Thread, b.Message, cfg.Thread)
		}
		if words == "" {
			return 422, "No spoken paragraph.", nil
		}
		if path == "/v1/speech/words" {
			return 200, record{"text": words}, nil
		}
		// Words a direct grant just counted (its fetch failed and the
		// device fell back here) are not counted again.
		// One answer to the pad for every cause; the cause is logged
		// (2026-12-18: which voice spoke, and why not the hosted one).
		switch {
		case cfg.Speech == "":
			log.Printf("speech: device %s refused: not configured", p.dev.ID)
			return 503, "Hosted speech is unavailable.", nil
		case !google.VoiceValid(chosen):
			log.Printf("speech: device %s invalid voice", p.dev.ID)
			return 503, "Hosted speech is unavailable.", nil
		case !(s.grants.counted(p.dev.ID, chosen, words) || s.reserve(0, utf8.RuneCountInString(words))):
			log.Printf("speech: device %s refused: the allowance is used up", p.dev.ID)
			return 503, "Hosted speech is unavailable.", nil
		}
		var clip bytes.Buffer
		if err := google.Synthesize(ctx, &voice.Request{Key: cfg.Speech, Voice: chosen, Text: words}, &clip); err != nil {
			log.Printf("speech: device %s relayed clip failed: %s", p.dev.ID, voice.ErrorKind(err))
			return 503, "Hosted speech is unavailable.", nil
		}
		return 200, record{"data": base64.StdEncoding.EncodeToString(clip.Bytes()), "mime": google.Mime()}, nil
	case "POST /v1/voice/settings":
		switch b.Setting {
		case "source", "recognition", "fallback", "cue", "pause", "quiet_limit":
		default:
			return 400, "Unknown setting.", nil
		}
		if err := l.changeVoice(b.Setting, b.Value, b.Adopt, b.At); err != nil {
			return 500, nil, err
		}
		return 200, record{"voice": l.voice}, nil
	case "GET /v1/topics":
		// The previous bundle reconciles this same value over either API.
		var selected string
		for row := range l.chat.db.Rows("SELECT topic_id FROM topic_selections WHERE pk=1") {
			if err := row.Err(); err != nil {
				return 500, nil, err
			}
			selected = row.Text(0)
		}
		return 200, record{"configured": true, "version": fmt.Sprint(l.version), "topics": l.topics, "device": p.dev.ID, "selected": selected}, nil
	case "POST /v1/topics/answer":
		if err := l.loadTopics(); err != nil {
			return 500, nil, err
		}
		return l.answer(a, true)
	case "POST /v1/topics/select", "POST /v1/topics/deselect", "POST /v1/topics/snooze", "POST /v1/topics/wake":
		return l.legacyTopic(a)
	case "POST /v1/thread/send", "POST /v1/thread/edit":
		if b.Topic.ID != "" && len(b.Text) > maxMessageBytes {
			return 422, answerTooLong, nil
		}
		if len(b.Attachments) > 0 && (path != "/v1/thread/send" || b.Topic.ID != "") {
			return 422, "An image cannot be sent with this.", nil
		}
		if b.Thread != cfg.Thread || b.Key == "" || len(b.Key) > 128 || len(b.Text) > maxMessageBytes ||
			(strings.TrimSpace(b.Text) == "" && len(b.Attachments) == 0) {
			return 409, "Check the message and conversation.", nil
		}
		if len(b.Attachments) > 0 {
			return l.sendPictures(a)
		}
		if path == "/v1/thread/send" && b.Topic.ID != "" {
			if err := l.loadTopics(); err != nil {
				return 422, "Cannot read the question. Reopen the card and try again.", nil
			}
			return l.answer(a, false)
		}
		key := digest(p.dev.ID + "\x00" + b.Key)
		s.history.RLock()
		r, ok := s.receipts[key]
		s.history.RUnlock()
		if ok {
			if r.Body != b.Text || r.EditOf != b.Of {
				return 409, "That message changed.", nil
			}
			return 200, record{"message_id": r.ID}, nil
		}
		marker := headerMarker(b.Spoken, b.Speaker)
		about, aboutName := b.About.ID, b.About.Name
		if about != "" && cardName(aboutName) == "" {
			aboutName = l.topicName(about)
		}
		if about != "" && !validID(about) {
			log.Printf("device %s invalid card id", p.dev.ID)
		}
		body := padMessage(marker, p.dev.Name, about, aboutName, b.Text)
		if path == "/v1/thread/edit" {
			found := false
			// The edit note names the earlier message by its T3 id as well
			// as by its opening words; a message T3 has not given an id yet
			// is named by the id the pad knows it by.
			edited := b.Of
			for _, m := range l.messages {
				if m["from"] == "owner" && b.Of != "" && (m["id"] == b.Of || m["message_id"] == b.Of) && m["text"] == b.Was {
					found = true
					if id, _ := m["message_id"].(string); id != "" {
						edited = id
					}
				}
			}
			if !found {
				return 409, "Check the original message before editing.", nil
			}
			others, position := recentOwnerWords(l.messages, b.Of)
			if !validID(edited) {
				return 422, "This message cannot be edited yet. Try again in a moment.", nil
			}
			body = withMachineLine(markEdit(editNote(cardName(p.dev.Name), b.Was, b.Text, position, others), b.Speaker), "message", edited)
		}
		if wait, ok := l.sendRetry[key]; ok && time.Now().Before(wait.at) {
			return statusNotYet, nil, nil
		}
		if b.Speaker == nil {
			// Said once a try, not once a message: the owner cannot see it, and
			// the agent is told nothing, so this is the only trace.
			log.Printf("send from device %s: speaker state not known; sent without the speaker marker", p.dev.ID)
		}
		requestID := a.requestID
		if requestID == "" {
			requestID = padRequestID(p.dev.ID, b.Key)
		} else if err := s.words.change(b.Key, "UPDATE owner_words SET attempted_at=? WHERE id=?", time.Now().UnixMilli(), b.Key); err != nil {
			return 500, nil, err
		}
		var result conversation.Receipt
		var err error
		// Timed, so a slow turn can be split into its stages from the log
		// (2026-12-18: the owner, driving, found replies slow to come and
		// nothing said how long the send itself took).
		sendStart := time.Now()
		l.withT3(func(client *conversation.Client) {
			result, err = client.Send(ctx, cfg.Thread, requestID, body)
		})
		elapsed := time.Since(sendStart).Milliseconds()
		prior := l.sendRetry[key]
		refused, why := t3Refused(err)
		s.t3.observe(err == nil || refused, sendErrClass(err), time.Now())
		if err != nil {
			if refused {
				log.Printf("device %s submission %s refused (%s) after %d tries elapsed=%dms", p.dev.ID, digest(b.Key), sendErrClass(err), prior.tries+1, elapsed)
				delete(l.sendRetry, key)
				return 422, why, nil
			}
			// No answer: T3 restarting, a slow turn, the network. The
			// message is the owner's and stays on its way; the same key
			// cannot land twice (T3's clientRequestId).
			next := prior.after()
			if l.sendRetry == nil {
				l.sendRetry = map[string]sendRetry{}
			}
			l.sendRetry[key] = next
			if loggedTry(next.tries) {
				log.Printf("device %s submission %s not taken yet: try %d since %s, %s elapsed=%dms",
					p.dev.ID, digest(b.Key), next.tries, next.since.Format(time.TimeOnly), sendErrClass(err), elapsed)
			}
			return statusNotYet, nil, nil
		}
		if prior.tries > 0 {
			log.Printf("device %s submission %s landed after %d tries in %s elapsed=%dms",
				p.dev.ID, digest(b.Key), prior.tries+1, time.Since(prior.since).Round(time.Second), elapsed)
		} else {
			log.Printf("device %s submission %s landed elapsed=%dms", p.dev.ID, digest(b.Key), elapsed)
		}
		delete(l.sendRetry, key)
		return 200, record{"message_id": result.MessageID, "delivery": result.Delivery}, nil
	case "POST /v1/thread/attachment":
		return l.keepImage(b.Data, b.Thread)
	case "POST /v1/thread/attachment/crop":
		return l.cropImage(b.Handle, b.Crop)
	case "POST /v1/thread/attachment/discard":
		return l.dropImage(b.Handle)
	}
	return 404, "This action is unavailable.", nil
}
