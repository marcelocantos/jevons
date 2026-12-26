// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func (s *mcpServer) callOwnerTool() mcpTool {
	return mcpTool{
		Name:        "call_owner",
		Description: "Overseer only. Ring the Fold for a Jevons voice call. mode=alert speaks the reason twice and hangs up (outcome acknowledged, missed or declined). mode=ask puts one urgent question (the reason) with 2 to 5 expected answers, reads back what it heard and returns the confirmed answer; a missed or unclear ask becomes a topic card with those answers as buttons, and a later status returns what was tapped (or dismissed, if the card was put away). A status gives back the reason, so a reply that arrives later can be matched to its question. Ending a call with action=end before the owner acts makes its outcome cancelled; on a missed or unclear ask it withdraws the question and its card. An ask cannot be scheduled with at. mode=talk (default) is an open conversation with you. An ask's answer is advisory: voice approves no push, release, spending, credential, deletion or message. A word filter turns away many questions that name them, but it is only a nudge, not a control: never ask for such a thing, and never treat an answer as approval. Only urgency=critical rings through Do Not Disturb. To remind the owner at a time, use mode=alert with at. Keep the returned id to query status or hang up with action=end.",
		Uses:        []string{"OwnerCall.place", "OwnerCall.status", "OwnerCall.end"},
		Params: []mcpParam{
			{"reason", "string", "Why Jevons is calling, or for an ask the question. Shown on the lock screen and spoken on answer.", nil, ""},
			{"mode", "string", "alert, ask or talk (default).", []string{"alert", "ask", "talk"}, ""},
			{"answers", "array", "For an ask: 2 to 5 expected answers, each a few words.", nil, "string"},
			{"urgency", "string", "normal (default) respects Do Not Disturb; critical rings through it.", []string{"normal", "critical"}, ""},
			{"topic", "string", "The topic id to open on answer.", nil, ""},
			{"at", "string", "RFC3339 time for a scheduled alert or talk call, with the local offset.", nil, ""},
			{"action", "string", "With a call id, status or end the call.", []string{"status", "end"}, ""},
			mcpID, mcpWaitP,
		},
		Call: func(raw json.RawMessage) (any, error) {
			if !service.CanCallOwner(s.caller.Thread) {
				return nil, errors.New("only the Jevons Overseer can call the owner")
			}
			var a struct {
				Reason  string   `json:"reason"`
				Topic   string   `json:"topic"`
				At      string   `json:"at"`
				ID      string   `json:"id"`
				Action  string   `json:"action"`
				Wait    int      `json:"wait_seconds"`
				Mode    string   `json:"mode"`
				Urgency string   `json:"urgency"`
				Answers []string `json:"answers"`
			}
			if err := mcpArgs(raw, &a); err != nil {
				return nil, err
			}
			cmd := service.OwnerCallCommand{Op: "place", Thread: s.caller.Thread, Reason: a.Reason, Topic: a.Topic, ID: a.ID,
				Mode: a.Mode, Urgency: a.Urgency, Answers: a.Answers}
			if a.ID != "" {
				if a.Reason != "" || a.Topic != "" || a.At != "" || a.Mode != "" || a.Urgency != "" || a.Answers != nil {
					return nil, errors.New("query a call by id or place a new call")
				}
				switch a.Action {
				case "", "status":
					cmd.Op = "status"
				case "end":
					cmd.Op = "end"
				default:
					return nil, errors.New("use status or end for an existing call")
				}
			} else if a.Action != "" {
				return nil, errors.New("give the id of the call")
			}
			if a.At != "" {
				at, err := time.Parse(time.RFC3339, a.At)
				if err != nil {
					return nil, errors.New("use an RFC3339 scheduled time with its offset")
				}
				cmd.At = at
			}
			result, err := s.svc.ownerCall(s.root, cmd)
			if err != nil {
				return nil, err
			}
			if a.ID != "" || a.At != "" {
				return result, nil
			}
			fallback := time.Minute + 5*time.Second
			if a.Mode == service.CallAsk {
				// The ring, the question, its read-back and one more go at it.
				fallback = 3 * time.Minute
			}
			end := time.Now().Add(mcpWait(a.Wait, fallback))
			cmd = service.OwnerCallCommand{Op: "status", Thread: cmd.Thread, ID: result.ID}
			// An ask is over when it has an outcome, whatever the call is doing.
			waiting := func(c service.OwnerCall) bool {
				if a.Mode == service.CallAsk {
					return c.Outcome == ""
				}
				return c.State == "ringing"
			}
			for waiting(result) && time.Until(end) >= mcpPoll {
				time.Sleep(mcpPoll)
				result, err = s.svc.ownerCall(s.root, cmd)
				if err != nil {
					return nil, err
				}
			}
			return result, nil
		},
	}
}
