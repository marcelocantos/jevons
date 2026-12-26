// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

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
	what := e.Code
	switch {
	case e.Status == 413:
		return true, "T3 says this message is too long. Shorten it and send it again."
	case what == "" && e.Status/100 != 2 && e.Status != 0:
		what = fmt.Sprintf("HTTP %d", e.Status)
	}
	if what != "" {
		what = " (" + what + ")"
	}
	return true, "T3 declined this message" + what + ". Check the conversation before sending again."
}

// waitingWhy says, for the owner, why T3 has not taken a send that is
// worth trying again. Like sendErrClass it never carries what was sent.
func waitingWhy(err error) string {
	var e *conversation.Error
	switch {
	case err == nil:
		return ""
	case !errors.As(err, &e):
		return "T3 gave no receipt for it"
	case e.Status == 0 && e.Kind == "timeout":
		return "T3 didn't answer in time"
	case e.Status == 0:
		return "T3 can't be reached"
	case e.Status == 404:
		return "T3 couldn't find the conversation"
	case e.Status == 429:
		return "T3 is too busy"
	case e.Status/100 == 2:
		return "T3 answered in a way the Mac couldn't read"
	}
	return fmt.Sprintf("T3 failed on it (HTTP %d)", e.Status)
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

// requestable is whether a pad may still ask for this by a request row
// (exchange.luau): the relayed clips of hosted speech, which wait for sqlpipe
// to carry a value that large, and the picture upload, crop and discard,
// which wait for the same. Everything else a pad says is a row of its own:
// a message, an answer or an edit (owner_message), a voice choice
// (setting) and what it wants said (speech_wish).
func requestable(method, path string) bool {
	path, _, _ = strings.Cut(path, "?")
	switch method + " " + path {
	case "POST /v1/speech", "POST /v1/speech/sample",
		"POST /v1/thread/attachment", "POST /v1/thread/attachment/crop", "POST /v1/thread/attachment/discard":
		return true
	}
	return false
}

// speech is the relayed clip a pad asks for: the call that has Google make it,
// or, when nothing is to be asked, the answer. The caller holds l.mu, for the
// words are the conversation's; the call it is given reads nothing of the
// session and takes seconds, so it is made without the lock (speakRequest).
func (l *session) speech(a *action) (func() (int, any), int, any) {
	b := a.Body
	path, _, _ := strings.Cut(a.Path, "?")
	sample := path == "/v1/speech/sample"
	s, device, thread := l.live, "lab", labThread
	if l.user != nil {
		s, device, thread = l.user.service, l.user.dev.ID, l.user.service.config.Thread
	}
	words, chosen := l.speechRequest(&spokenAsk{Thread: b.Thread, Message: b.Message, Sample: sample, Voice: b.Voice}, thread)
	if words == "" {
		return nil, 422, "No spoken paragraph."
	}
	// A failure with no state for the owner to know of has one answer,
	// logged with its cause (2026-12-18: which voice spoke, and why not
	// the hosted one); a state the owner needs (Google's per-minute
	// limit, the month's budget) is answered as {reason}, the owner's
	// sentence, which the pad shows (voice.luau).
	switch {
	case !s.speechConfigured():
		log.Printf("speech: device %s refused: not configured", device)
		return nil, 503, "Hosted speech is unavailable."
	case !voice.Google{}.VoiceValid(chosen):
		log.Printf("speech: device %s invalid voice", device)
		return nil, 503, "Hosted speech is unavailable."
	}
	return func() (int, any) {
		ctx, cancel := context.WithTimeout(context.Background(), speechLimit)
		defer cancel()
		return s.relaySpeech(ctx, device, chosen, words, !sample)
	}, 0, nil
}

// speechLimit is the longest Google may take over one clip (at most a part
// of a reply, voice.Parts): what a pad's own fetch once allowed it, and
// inside the pad's wait for an answer (exchange.luau, 45 s).
const speechLimit = 20 * time.Second

// speakRequest answers pad request id, for a clip, when Google has made it:
// the pad's other facts, its conversation and its messages go on meanwhile.
// The request row stays unacknowledged until then, so a restart of the
// service asks again and nothing is lost; speaking keeps one asked for from
// being asked for twice. The caller holds l.mu. It answers false when there
// is nothing to ask, with the answer to write now.
func (l *session) speakRequest(id string, a *action) (asked bool, status int, result any) {
	if l.speaking[id] {
		return true, 0, nil
	}
	speak, status, result := l.speech(a)
	if speak == nil {
		return false, status, result
	}
	if l.speaking == nil {
		l.speaking = map[string]bool{}
	}
	l.speaking[id] = true
	go func() {
		status, result := speak()
		if !l.lockOpen(&l.mu) {
			return
		}
		defer l.mu.Unlock()
		delete(l.speaking, id)
		// It wakes the pad's held read of the conversation (chatWatch). A pad
		// that stopped waiting has withdrawn the request, and its next
		// exchange clears the answer.
		if err := l.chat.db.Exec("INSERT INTO ack(id,status,result) VALUES(?,?,?)", id, status, encoded(result)); err != nil {
			log.Printf("speech: device %s request %s not answered: %v", l.deviceID(), logText(id), err)
		}
	}()
	return true, 0, nil
}

func (l *session) perform(a action) (int, any, error) {
	p := l.user
	s := p.service
	thread := s.config.Thread
	b := a.Body
	path, _, _ := strings.Cut(a.Path, "?")
	ctx, cancel := context.WithTimeout(context.Background(), s.submissionTimeout())
	defer cancel()
	switch a.Method + " " + path {
	case "POST /v1/thread/send", "POST /v1/thread/edit":
		if !s.padThreadAllowed(b.Thread, a.binding) {
			log.Printf("device %s refused conversation %s: no live binding", p.dev.ID, digest(b.Thread))
			return 409, specialistUnavailable, nil
		}
		if b.Thread != thread && (b.Topic.ID != "" || path != "/v1/thread/send") {
			return 409, "This action belongs to the Overseer conversation.", nil
		}
		if b.Topic.ID != "" && len(b.Text) > maxMessageBytes {
			return 422, answerTooLong, nil
		}
		if len(b.Attachments) > 0 && (path != "/v1/thread/send" || b.Topic.ID != "") {
			return 422, "An image cannot be sent with this.", nil
		}
		if b.Key == "" || len(b.Key) > 128 || len(b.Text) > maxMessageBytes ||
			(strings.TrimSpace(b.Text) == "" && len(b.Attachments) == 0) {
			return 409, "Check the message and conversation.", nil
		}
		if len(b.Attachments) > 0 {
			if b.Thread != thread {
				return 422, "Send images to this specialist in T3 Code.", nil
			}
			return l.sendPictures(a)
		}
		if path == "/v1/thread/send" && b.Topic.ID != "" {
			if err := l.loadTopics(); err != nil {
				return 422, "Cannot read the question. Reopen the card and try again.", nil
			}
			return l.answer(a)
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
		if wait, ok := l.sendRetry[key]; ok && time.Now().Before(wait.at) {
			return statusNotYet, nil, nil
		}
		if path == "/v1/thread/edit" && b.Of != "" {
			var done bool
			var err error
			l.withT3(func(client *conversation.Client) {
				done, err = s.editQueued(ctx, client, b.Of, b.Was, b.Text)
			})
			if err != nil {
				if l.sendRetry == nil {
					l.sendRetry = map[string]sendRetry{}
				}
				l.sendRetry[key] = l.sendRetry[key].after()
				log.Printf("device %s edit %s not settled yet: %s", p.dev.ID, digest(b.Key), sendErrClass(err))
				return statusNotYet, nil, nil
			}
			if done {
				delete(l.sendRetry, key)
				log.Printf("device %s edit %s changed the queued message", p.dev.ID, digest(b.Key))
				return 200, record{"message_id": b.Of, "delivery": "edited"}, nil
			}
		}
		marker := headerMarker(b.Spoken, b.Speaker)
		about, aboutName := b.About.ID, b.About.Name
		if about != "" && cardName(aboutName) == "" {
			aboutName = l.topicName(about)
		}
		if about != "" && !validID(about) {
			log.Printf("device %s invalid card id", p.dev.ID)
		}
		body := padMessageWith(marker, p.dev.Name, about, aboutName, b.Text, messageRef(p.dev.ID, b.Key), s.drawingTags(b.Key, about))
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
				// Its turn has only just begun, or it is still queued: the
				// thread's page does not list it yet, the service's own
				// words do.
				refs, err := s.sentAs(b.Of)
				if err != nil {
					return 500, nil, err
				}
				found = len(refs) > 0
			}
			if !found {
				return 409, "Check the original message before editing.", nil
			}
			others, position := recentOwnerWords(l.messages, b.Of)
			if !validID(edited) {
				return 422, "This message cannot be edited yet. Try again in a moment.", nil
			}
			from, err := s.editedBy(p.dev.ID, p.dev.Name, b.Of)
			if err != nil {
				return 500, nil, err
			}
			body = withMachineLine(markEdit(editNote(from, b.Was, b.Text, position, others), b.Speaker), "message", edited)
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
			if b.Thread == thread {
				result, err = client.Send(ctx, thread, requestID, body)
				return
			}
			result, err = client.SendChecked(ctx, b.Thread, requestID, body, func() bool {
				return s.padThreadAllowed(b.Thread, a.binding)
			})
		})
		elapsed := time.Since(sendStart).Milliseconds()
		prior := l.sendRetry[key]
		if errors.Is(err, conversation.ErrThreadUnavailable) {
			log.Printf("device %s refused conversation %s: binding changed before send", p.dev.ID, digest(b.Thread))
			return 409, specialistUnavailable, nil
		}
		refused, why := t3Refused(err)
		s.t3.observe(err == nil || refused, sendErrClass(err), time.Now())
		if err != nil {
			if b.Thread != thread && !refused {
				log.Printf("device %s specialist submission %s unconfirmed (%s)", p.dev.ID, digest(b.Key), sendErrClass(err))
				return 422, unconfirmedMessage, nil
			}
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
			return statusNotYet, waitingWhy(err), nil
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
