// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The tools of `jevons mcp`. Each says what it does and what it touches
// (Uses: the socket operations it sends, service.LocalOps). Every socket
// operation is a tool's, or is in mcpNoTool with why an agent has none;
// mcp_test.go fails when one is neither.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// mcpParam is one argument of a tool.
type mcpParam struct {
	Name, Type, Description string
	Enum                    []string
	// Items is the type of an array's items.
	Items string
}

type mcpTool struct {
	Name, Description string
	Params            []mcpParam
	Required          []string
	// Uses are the socket operations the tool sends, as "Kind.op" (op ""
	// for a kind with none).
	Uses []string
	Call func(json.RawMessage) (any, error)
}

func (t mcpTool) schema() map[string]any {
	props := map[string]any{}
	for _, p := range t.Params {
		prop := map[string]any{"type": p.Type, "description": p.Description}
		if len(p.Enum) > 0 {
			prop["enum"] = p.Enum
		}
		if p.Items != "" {
			prop["items"] = map[string]any{"type": p.Items}
		}
		props[p.Name] = prop
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(t.Required) > 0 {
		s["required"] = t.Required
	}
	return s
}

// mcpNoTool is every socket operation no tool sends, and why.
var mcpNoTool = map[string]string{
	"Heard":                     "It gives back words the owner said in the car, for one agreed diagnosis, and reading them starts their deletion. That is for whoever was asked to read them (jevons pad heard), not for every agent.",
	"Open.open":                 "It opens the page with no tap, which is for a page the owner asked for (jevons open). An agent's own link goes on a card the owner taps (open_url, Open.ask).",
	"Practice":                  "Practice runs are the owner's rehearsal of the places they keep private (docs/design/near-home.md); nothing an agent asks for.",
	"StepUp.keys":               "The enrolled fingerprint keys are the owner's diagnostic at a terminal (jevons stepup keys); an agent acts on none of it, and approval says when no device can approve.",
	"StepUp.forget":             "Forgetting a key changes who may approve. That is the owner's to do (jevons stepup forget): with another approver it takes a fingerprint, and with none it is warned of on every pad. Having no tool is a speed bump, not prevention: an agent with a shell can run the command.",
	"StepUp.trust":              "Giving a device chat on the Mac's word is the owner's, at a terminal (jevons pad trust). The service refuses it from a process with no terminal, which is a speed bump, not prevention: a process can make itself one. Every pad is warned of it.",
	"Outbound.approvers":        "The Signal sender's approver list is installed by the owner under sudo (jevons outbound install-approvers).",
	"Outbound.approvers-signed": "The Signal sender's approver list is installed by the owner under sudo (jevons outbound install-approvers).",
	"Outbound.approvers-asked":  "The Signal sender's approver list is installed by the owner under sudo (jevons outbound install-approvers).",
}

const (
	// mcpLongestWait is the most one call waits, below the tool timeouts the
	// clients are registered with.
	mcpLongestWait = 5 * time.Minute
	// mcpLogBytes is how much of the service's log the log tool reads.
	mcpLogBytes = 16 << 20
	// mcpLogLines is the most lines the log tool gives.
	mcpLogLines = 400
)

var mcpPoll = time.Second

// mcpWait is a call's wait_seconds as a duration, bounded.
func mcpWait(seconds int, fallback time.Duration) time.Duration {
	if seconds < 0 {
		return 0
	}
	if seconds == 0 {
		return fallback
	}
	return min(time.Duration(seconds)*time.Second, mcpLongestWait)
}

var (
	mcpDevice = mcpParam{"device", "string", "A pad by its name (a part of it will do, such as fold), pairing id or tailnet node. Empty: the pad the owner used most recently.", nil, ""}
	mcpWaitP  = mcpParam{"wait_seconds", "integer", "How long to wait for an answer, at most 300. 0 means the tool's own default; -1 does not wait.", nil, ""}
	mcpID     = mcpParam{"id", "string", "The request's id, as an earlier call gave it.", nil, ""}
)

func (s *mcpServer) tools() []mcpTool {
	return []mcpTool{
		s.callOwnerTool(),
		{
			Name:        "commentary_routes",
			Description: "Overseer only. List commentary sources and their T3 bindings, or bind/unbind an app and build flavour. A source without a usable binding goes to the Overseer. Changes apply to subsequent batches, including in an active session.",
			Params: []mcpParam{
				{"op", "string", "List all sources, bind one to a thread, or unbind one.", []string{"list", "bind", "unbind"}, ""},
				{"app_id", "string", "Base app id for bind/unbind, without the .dev suffix.", nil, ""},
				{"flavour", "string", "Build flavour for bind/unbind.", []string{"dev", "release"}, ""},
				{"thread_id", "string", "T3 thread id for bind.", nil, ""},
			},
			Required: []string{"op"},
			Call: func(raw json.RawMessage) (any, error) {
				if !service.CanCallOwner(s.caller.Thread) {
					return nil, errors.New("only the Jevons Overseer can manage commentary routes")
				}
				var a struct {
					Op       string `json:"op"`
					AppID    string `json:"app_id"`
					Flavour  string `json:"flavour"`
					ThreadID string `json:"thread_id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.svc.commentaryRoutes(s.root, service.CommentaryRouteCommand{
					Op: a.Op, AppID: a.AppID, Flavour: a.Flavour, ThreadID: a.ThreadID, Caller: s.caller.Thread,
				})
			},
		},
		{
			Name:        "devices",
			Description: "The paired pads: each one's id, name, tailnet node, whether it has chat (and, where a fingerprint must approve chat, how that stands), the last message position it has, when it last synced and the bundle it runs. Also any open pairing windows and whether a pairing code is live (never the code).",
			Uses:        []string{"StepUp.pairings"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				list, err := padDevicesNow(s.root, s.svc.stepUp)
				if err != nil {
					return nil, err
				}
				return list, nil
			},
		},
		{
			Name:        "pad_view",
			Description: "What a pad shows now, in words: the sheet in front, its bar, its sections, the texts, buttons, toggles and fields not covered, the topic chosen and a summary of the conversation, with how old the pad's report is (it writes one at most every 5 seconds). Coordinates and contact details are left out.",
			Params:      []mcpParam{mcpDevice},
			Uses:        []string{"PadView"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Device string `json:"device"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				v, err := s.svc.padView(s.root, service.PadViewCommand{Device: a.Device})
				if err != nil {
					return nil, err
				}
				text, err := padViewText(v, time.Now())
				if text == "" && err != nil {
					return nil, err
				}
				return text, nil
			},
		},
		{
			Name:        "pad_settings",
			Description: "What a pad's Settings holds, as the service last received it (the pad need not be awake): every setting with its scope, section, title, value and default, the pad's other configuration tables and facts (whether a fingerprint key is enrolled, never the key). With global, the settings every pad shares instead. People a location can be shared with and the home Wi-Fi of inverter modules are left out.",
			Params: []mcpParam{
				{"device", "string", "A pad by name, pairing id or node. Required unless global.", nil, ""},
				{"global", "boolean", "The owner's shared settings instead of one pad's.", nil, ""},
			},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Device string `json:"device"`
					Global bool   `json:"global"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if a.Global == (a.Device != "") {
					return nil, errors.New("give a device, or global true")
				}
				if a.Global {
					return service.GlobalSettingsOf(s.root)
				}
				pad, err := service.PadSettingsOf(s.root, a.Device)
				if err != nil {
					return nil, err
				}
				return mcpPadSettings(pad), nil
			},
		},
		{
			Name: "notice_raise",
			Description: "Raises a notice, or replaces the one with the same key: a topic on the owner's pads with a title, a body and a severity, and optionally an HTTPS link to open. " +
				"Say its kind: the owner's Dismiss is for good on an event, and lasts until the revision changes on a state. " +
				"Its source is this agent's repo (\"agent-<repo>\"), which the server sets: an agent raises and clears its own repo's notices and no other's. Answers the topic's id.",
			Params: []mcpParam{
				{"key", "string", "A stable key for this notice, 1 to 256 bytes, no spaces or brackets (the same key replaces it).", nil, ""},
				{"title", "string", "One line, at most 256 bytes.", nil, ""},
				{"body", "string", "At most 4096 bytes.", nil, ""},
				{"severity", "string", "How it stands.", []string{"info", "warning", "critical"}, ""},
				{"action", "string", "An HTTPS link the notice opens.", nil, ""},
				{"kind", "string", "event: something happened and the owner only needs to know. state (the default): a condition holds.", []string{"event", "state"}, ""},
				{"revision", "string", "Which event this is (a build's id), or which state the condition is in: a level band (\"80%\"), a failure's id. Never a value that moves all the time: each new one brings a dismissed notice back. The title when not given.", nil, ""},
			},
			Required: []string{"key", "title", "severity"},
			Uses:     []string{"NoticeChange.raise"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Key      string `json:"key"`
					Title    string `json:"title"`
					Body     string `json:"body"`
					Severity string `json:"severity"`
					Action   string `json:"action"`
					Kind     string `json:"kind"`
					Revision string `json:"revision"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				n := service.NoticeChange{Op: "raise", Source: s.caller.source(), Key: a.Key, Title: a.Title, Body: a.Body, Severity: a.Severity, Action: a.Action, Kind: a.Kind, Revision: a.Revision}
				if err := s.svc.notify(s.root, n); err != nil {
					return nil, err
				}
				return map[string]string{"topic": "notice:" + n.Source + "/" + n.Key, "source": n.Source}, nil
			},
		},
		{
			Name:        "notice_clear",
			Description: "Clears a notice this agent's repo raised, by its key. Clearing one that is not there is not an error.",
			Params:      []mcpParam{{"key", "string", "The notice's key.", nil, ""}},
			Required:    []string{"key"},
			Uses:        []string{"NoticeChange.clear"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Key string `json:"key"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				n := service.NoticeChange{Op: "clear", Source: s.caller.source(), Key: a.Key}
				if err := s.svc.notify(s.root, n); err != nil {
					return nil, err
				}
				return map[string]string{"cleared": "notice:" + n.Source + "/" + n.Key}, nil
			},
		},
		{
			Name: "message_propose",
			Description: "Asks the owner to approve a Signal message from them to one person, or to themselves (to is self, me or Note to Self; number and address are then not used). Nothing is sent without the owner's fingerprint on a pad. " +
				"The person is named as the owner's Signal contacts have them; Signal is asked who that is, and a request whose answer is not that person is refused and withdrawn. " +
				"The name may be what the owner calls them (nicknames). When it could be several people nothing is proposed and the error lists them, most messaged first: ask the owner which, then propose to that full name with spoken as the name they used, which their approval teaches: the prompt tells the owner when that name has meant someone else. " +
				"When a name alone does not say who, give their number or Signal account id. The card shows the owner this agent, thread and repo, labelled as unchecked. " +
				"Answers the request's id and state: pending, approved (fingerprinted, on its way), delivered, sent (Note to Self only, final: no delivery receipt is expected there), failed (not final: the owner may send it again; message_withdraw if it should not go) or refused (final, with why). " +
				"The same proposal again answers the one already waiting. A message to Note to Self starts with a line saying an agent wrote it and which, added for you.",
			Params: []mcpParam{
				{"to", "string", "The person's name, or self for the owner's own Note to Self.", nil, ""},
				{"spoken", "string", "The shorter name the owner used, only when they said that by it they mean the person in to.", nil, ""},
				{"number", "string", "Their number, +61..., when the name alone does not say who.", nil, ""},
				{"address", "string", "Their Signal account id (a lowercase UUID), when the name and number do not say who.", nil, ""},
				{"text", "string", "What it says, at most 2,000 bytes (less the first line, to Note to Self).", nil, ""},
				{"file", "string", "An absolute path of a file to send with it.", nil, ""},
				{"note", "string", "Words for the owner on the card, not sent.", nil, ""},
				{"wait_seconds", "integer", "How long to wait, after Signal has said who the person is, for the owner's answer and delivery. At most 300; 0 does not wait.", nil, ""},
			},
			Required: []string{"to"},
			Uses:     []string{"Outbound.propose", "Outbound.status", "Outbound.withdraw"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					To      string `json:"to"`
					Spoken  string `json:"spoken"`
					Number  string `json:"number"`
					Address string `json:"address"`
					Text    string `json:"text"`
					File    string `json:"file"`
					Note    string `json:"note"`
					Wait    int    `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if a.File != "" && !filepath.IsAbs(a.File) {
					return nil, errors.New("file is an absolute path")
				}
				r, err := signalSend(s.root, signalProposal{To: a.To, Spoken: a.Spoken, Number: a.Number, Address: a.Address, Text: a.Text, File: a.File, Note: a.Note, From: s.caller.from()}, s.svc.outbound)
				if err != nil {
					return nil, err
				}
				if r.ID != "" && !r.Final && a.Wait > 0 {
					return signalStatus(s.root, r.ID, mcpWait(a.Wait, 0), s.svc.outbound)
				}
				return r, nil
			},
		},
		{
			Name:        "message_status",
			Description: "How a message request stands (the states of message_propose), waiting up to wait_seconds for it to be delivered, refused, failed or sent back for changes. A request refused for its person is withdrawn here.",
			Params:      []mcpParam{mcpID, {"wait_seconds", "integer", "How long to wait, at most 300; 0 does not wait.", nil, ""}},
			Required:    []string{"id"},
			Uses:        []string{"Outbound.status", "Outbound.withdraw"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					ID   string `json:"id"`
					Wait int    `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return signalStatus(s.root, a.ID, mcpWait(a.Wait, 0), s.svc.outbound)
			},
		},
		{
			Name:        "message_revise",
			Description: "Replaces a waiting request's text (and file or note) with a new revision, as when the owner asked for changes. The owner approves the new revision; the old one cannot be sent.",
			Params: []mcpParam{mcpID,
				{"text", "string", "What it says now.", nil, ""},
				{"file", "string", "An absolute path of a file to send with it.", nil, ""},
				{"note", "string", "Words for the owner, not sent.", nil, ""},
			},
			Required: []string{"id"},
			Uses:     []string{"Outbound.revise"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					ID   string `json:"id"`
					Text string `json:"text"`
					File string `json:"file"`
					Note string `json:"note"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if a.File != "" && !filepath.IsAbs(a.File) {
					return nil, errors.New("file is an absolute path")
				}
				if a.ID == "" || (a.Text == "" && a.File == "") {
					return nil, errors.New("say which request, and what it says now")
				}
				reply, err := s.svc.outbound(s.root, service.OutboundCommand{Op: "revise", ID: a.ID, Body: a.Text, File: a.File, Note: a.Note, From: s.caller.from()})
				if err != nil {
					return nil, err
				}
				if reply.Draft == nil {
					return nil, errors.New("the Jevons service gave no request back")
				}
				return signalOf(reply.Draft), nil
			},
		},
		{
			Name:        "message_withdraw",
			Description: "Withdraws a message request that has not been sent; the owner's card goes away. A message already sent cannot be withdrawn.",
			Params:      []mcpParam{mcpID},
			Required:    []string{"id"},
			Uses:        []string{"Outbound.withdraw"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					ID string `json:"id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return signalCancel(s.root, a.ID, s.svc.outbound)
			},
		},
		{
			Name:        "nicknames",
			Description: "What the owner calls people in messages: each name with who it means (empty when it could be several), whether the owner said so outright, and how often each person was messaged by it. message_propose looks a name up here itself.",
			Uses:        []string{"Outbound.nicknames"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				reply, err := s.svc.outbound(s.root, service.OutboundCommand{Op: "nicknames"})
				return map[string]any{"nicknames": reply.Nicknames}, err
			},
		},
		{
			Name: "nickname_set",
			Description: "Says who the owner means by a name, for every device and agent, and moves it from whoever it meant before. Only on the owner's own word (\"I call them ...\", \"not that one, the other one\"), never a guess: names they use are learned from the messages they approve. The owner gets a notice of each change that says this agent made it. " +
				"It sends and approves nothing; a message still shows the person's own Signal name, picture and number. With remove, the name means nobody until it is entered or used again; whom the owner approved messages to by it is still said on the next prompt.",
			Params: []mcpParam{
				{"nickname", "string", "The name the owner uses.", nil, ""},
				{"name", "string", "The person's full name in the owner's Signal contacts. Not with remove.", nil, ""},
				{"remove", "boolean", "Stop this name meaning anyone.", nil, ""},
			},
			Required: []string{"nickname"},
			Uses:     []string{"Outbound.nickname", "Outbound.nickname-remove"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Nickname string `json:"nickname"`
					Name     string `json:"name"`
					Remove   bool   `json:"remove"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if a.Nickname == "" || a.Remove == (a.Name != "") {
					return nil, errors.New("give the nickname, and either the person's name or remove")
				}
				c := service.OutboundCommand{Op: "nickname", Spoken: a.Nickname, ToName: a.Name, From: s.caller.from()}
				if a.Remove {
					c.Op = "nickname-remove"
				}
				reply, err := s.svc.outbound(s.root, c)
				return map[string]any{"nicknames": reply.Nicknames}, err
			},
		},
		{
			Name:        "message_list",
			Description: "Every message request the service holds, newest last, each with its id, person and state.",
			Uses:        []string{"Outbound.list"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				reply, err := s.svc.outbound(s.root, service.OutboundCommand{Op: "list"})
				if err != nil {
					return nil, err
				}
				out := []signalResult{}
				for i := range reply.Drafts {
					out = append(out, signalOf(&reply.Drafts[i]))
				}
				return out, nil
			},
		},
		{
			Name: "log",
			Description: "Lines of the Jevons service's log, newest last: those of the last since_minutes (default 30), optionally only those that contain match, name a device, or are faults a pad reported. " +
				"Tokens, keys, addresses, phone numbers, coordinates, map links, tailnet names and link queries are replaced with what they are, and match looks at the lines as they are shown.",
			Params: []mcpParam{
				{"since_minutes", "integer", "How far back, in minutes (default 30, at most a week).", nil, ""},
				{"match", "string", "Only lines that contain this text (any case).", nil, ""},
				{"device", "string", "Only lines that name this pairing id.", nil, ""},
				{"faults_only", "boolean", "Only faults pads reported (\"reports at pad\").", nil, ""},
				{"limit", "integer", "At most this many lines, the newest (default and most 400).", nil, ""},
			},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Since  int    `json:"since_minutes"`
					Match  string `json:"match"`
					Device string `json:"device"`
					Faults bool   `json:"faults_only"`
					Limit  int    `json:"limit"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.logLines(a.Since, a.Match, a.Device, a.Faults, a.Limit, time.Now())
			},
		},
		{
			Name: "publish",
			Description: "Builds and installs what the owner's pads run, from the clean jevons/live checkout and nowhere else: service (the Mac's service, which carries the pads' Luau bundle; bundle is the same), android (an APK for one pad) or ios (an app for one pad). " +
				"It is refused unless jevons/live is checked out, clean and at its own head: merge to jevons/live first. What it builds is a fresh checkout of that commit, not the folder, and it stops if jevons/live moves on before it installs. It starts a cv job and answers its id; publish_status says how it went.",
			Params: []mcpParam{
				{"component", "string", "What to publish.", []string{"service", "bundle", "android", "ios"}, ""},
				{"hardware_id", "string", "For android and ios: the pad's ro.serialno or UDID.", nil, ""},
			},
			Required: []string{"component"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Component string `json:"component"`
					Hardware  string `json:"hardware_id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.publish(a.Component, a.Hardware)
			},
		},
		{
			Name:        "publish_status",
			Description: "How a publish job stands (running, done, failed, cancelled), waiting up to wait_seconds for it to end, with the end of its output and, for the service, the bundle each pad runs.",
			Params:      []mcpParam{{"job", "string", "The job id publish gave.", nil, ""}, mcpWaitP},
			Required:    []string{"job"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Job  string `json:"job"`
					Wait int    `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.publishStatus(a.Job, mcpWait(a.Wait, 0))
			},
		},
		{
			Name: "state",
			Description: "A view of a pad's replica as the service holds it: messages (the conversation, newest last), topics (the topics and notices it shows; private, location, approval and message-request topics are left out), devices (the paired devices) or bundles (the bundles and APKs served). " +
				"No view shows where anyone is, or how to reach them: places, map and live location links, phone numbers and email addresses are replaced.",
			Params: []mcpParam{
				{"view", "string", "Which view.", []string{"messages", "topics", "devices", "bundles"}, ""},
				mcpDevice,
				{"limit", "integer", "At most this many rows.", nil, ""},
			},
			Required: []string{"view"},
			Uses:     []string{"State.messages", "State.topics", "State.devices", "State.bundles"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					View   string `json:"view"`
					Device string `json:"device"`
					Limit  int    `json:"limit"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.svc.state(s.root, service.StateCommand{Op: a.View, Device: a.Device, Limit: a.Limit})
			},
		},
		{
			Name:        "location_share",
			Description: "Asks the owner's phone to share its live location to the owner's own Signal Note to Self for a while (5 to 1440 minutes). The phone starts it, within two minutes, or not at all. A share with anyone else starts only from the owner's words at the phone. Answers how the request stands, never where anyone is.",
			Params:      []mcpParam{{"minutes", "integer", "How long the share lasts, 5 to 1440.", nil, ""}},
			Required:    []string{"minutes"},
			Uses:        []string{"Location.share"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Minutes int `json:"minutes"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.svc.location(s.root, service.LocationCommand{Op: "share", To: "self", Duration: time.Duration(a.Minutes) * time.Minute})
			},
		},
		{
			Name:        "location_status",
			Description: "How the last location share request stands (requested, active, stopped, lapsed, refused), never where anyone is.",
			Uses:        []string{"Location.status"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return s.svc.location(s.root, service.LocationCommand{Op: "status"})
			},
		},
		{
			Name:        "location_stop",
			Description: "Stops a location share, or the request for one.",
			Uses:        []string{"Location.stop"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return s.svc.location(s.root, service.LocationCommand{Op: "stop"})
			},
		},
		s.appletTool("applet_put", "Saves an applet (a small Luau program the pads run, docs/design/applets.md) under a name, or replaces its source. Every run of it takes the new source; none is stopped.",
			[]mcpParam{{"name", "string", "The applet's name.", nil, ""}, {"title", "string", "What the owner sees it called.", nil, ""}, {"about", "string", "What it is for.", nil, ""}, {"source", "string", "Its Luau source.", nil, ""}},
			[]string{"name", "title", "source"}, "put"),
		s.appletTool("applet_start", "Starts an applet on the pads (or one pad), with state to start from. NAME/RUN starts another run of NAME beside the others.",
			[]mcpParam{{"name", "string", "The applet's name, or NAME/RUN.", nil, ""}, mcpDevice, {"state", "object", "Keys and JSON values it starts with.", nil, ""}, {"show", "boolean", "Pop up its sheet too.", nil, ""}},
			[]string{"name"}, "start"),
		s.appletTool("applet_set", "Changes a running applet's state: each key to its JSON value (null removes it), and each key in poke to the service's time now, in milliseconds (\"do it now\").",
			[]mcpParam{{"name", "string", "The applet's name, or NAME/RUN.", nil, ""}, {"state", "object", "Keys and JSON values.", nil, ""}, {"poke", "array", "Keys to set to the time now.", nil, "string"}},
			[]string{"name"}, "set", "poke"),
		s.appletTool("applet_show", "Pops up an applet's sheet on the pads (or one pad); with show false, puts it away.",
			[]mcpParam{{"name", "string", "The applet's name.", nil, ""}, mcpDevice, {"show", "boolean", "false puts the sheet away (default true).", nil, ""}},
			[]string{"name"}, "show", "hide"),
		s.appletTool("applet_stop", "Stops an applet (and puts its sheet away). A stopped NAME/RUN leaves nothing behind.",
			[]mcpParam{{"name", "string", "The applet's name, or NAME/RUN.", nil, ""}}, []string{"name"}, "stop"),
		s.appletTool("applet_remove", "Removes an applet from the library, with its runs.",
			[]mcpParam{{"name", "string", "The applet's name.", nil, ""}}, []string{"name"}, "remove"),
		s.appletTool("applet_list", "The applet library, with what each connected pad reports of each.", nil, nil, "list"),
		s.appletTool("applet_get", "One applet, with its source and each pad's report.",
			[]mcpParam{{"name", "string", "The applet's name.", nil, ""}}, []string{"name"}, "get"),
		{
			Name: "approval",
			Description: "Asks the owner to approve one action with a fingerprint on a pad, waits for the answer and spends the approval, all in this one call. Answers approved (the owner approved; it is spent, and this request cannot approve anything again), refused, lapsed (no answer in time, or withdrawn), unavailable (no pad can approve) or pending with an id: call again with that id to keep waiting. Only this server can wait on it or withdraw it. " +
				"action is a lowercase slug of what is asked for (publish is the one agents use); the service refuses the kinds of action it asks for itself. The same refused request is refused for half an hour without asking again.",
			Params: []mcpParam{
				{"action", "string", "What kind of action, a lowercase slug such as publish.", nil, ""},
				{"subject", "string", "What it acts on, in a few words.", nil, ""},
				{"summary", "string", "What will happen, in one sentence the owner reads on the card.", nil, ""},
				{"detail", "array", "Up to 15 lines for the card, each {\"label\", \"text\"}. The card also says who asks, which you cannot set.", nil, "object"},
				{"ttl_seconds", "integer", "How long the request waits for the owner, at most 900 (default 600).", nil, ""},
				{"wait_seconds", "integer", "How long this call waits, at most 300 (default 120).", nil, ""},
				{"id", "string", "Keep waiting for a request an earlier call answered pending; give nothing else with it.", nil, ""},
			},
			Uses: []string{"StepUp.request", "StepUp.status", "StepUp.redeem"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Action  string               `json:"action"`
					Subject string               `json:"subject"`
					Summary string               `json:"summary"`
					ID      string               `json:"id"`
					Detail  []service.StepUpLine `json:"detail"`
					TTL     int                  `json:"ttl_seconds"`
					Wait    int                  `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.approval(a.ID, service.StepUpCommand{Op: "request", Action: a.Action, Subject: a.Subject, Summary: a.Summary, Detail: a.Detail, TTL: a.TTL, From: s.caller.from()}, mcpWait(a.Wait, 2*time.Minute))
			},
		},
		{
			Name:        "approval_withdraw",
			Description: "Withdraws an approval request that is still waiting; its card goes away.",
			Params:      []mcpParam{mcpID},
			Required:    []string{"id"},
			Uses:        []string{"StepUp.cancel"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					ID string `json:"id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				secret, err := s.secretOf(a.ID)
				if err != nil {
					return nil, err
				}
				reply, err := s.svc.stepUp(s.root, service.StepUpCommand{Op: "cancel", ID: a.ID, Secret: secret, Claimant: s.caller.from()})
				if err != nil {
					return nil, err
				}
				return map[string]string{"id": a.ID, "state": reply.Status}, nil
			},
		},
		{
			Name: "open_url",
			Description: "Asks the owner whether a pad may open an HTTPS link in its browser. The pad shows a card with the whole address, and the page opens only when the owner taps Open on it; otherwise nothing opens and the request lapses in ten minutes. " +
				"Answers the request's id, the link's host and how it stands (asked, opened, refused, lapsed), waiting up to wait_seconds (default 60) for the owner. Still asked: call again with request_id alone to keep waiting. One link waits on a pad at a time.",
			Params: []mcpParam{{"url", "string", "The HTTPS link, in plain characters.", nil, ""}, mcpDevice, mcpWaitP,
				{"request_id", "string", "Keep waiting for a link an earlier call answered asked; give no url with it.", nil, ""}},
			Uses: []string{"Open.ask", "Open.status"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					URL    string `json:"url"`
					Device string `json:"device"`
					Wait   int    `json:"wait_seconds"`
					ID     string `json:"request_id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if (a.URL == "") == (a.ID == "") || a.ID != "" && a.Device != "" {
					return nil, errors.New("give url (and device) to ask, or request_id alone to keep waiting")
				}
				ask := service.OpenCommand{Op: "ask", URL: a.URL, Device: a.Device}
				if a.ID != "" {
					ask = service.OpenCommand{Op: "status", ID: a.ID}
				}
				st, err := s.svc.open(s.root, ask)
				if err != nil {
					return nil, err
				}
				deadline := time.Now().Add(mcpWait(a.Wait, time.Minute))
				for !st.Done() && time.Now().Before(deadline) {
					time.Sleep(mcpPoll)
					next, err := s.svc.open(s.root, service.OpenCommand{Op: "status", ID: st.ID})
					if err != nil {
						return nil, fmt.Errorf("waiting for open_url request %s: %w", st.ID, err)
					}
					st = next
				}
				return st, nil
			},
		},
		{
			Name: "pad_open",
			Description: "Shows a place in the Jevons app on a pad, or throws one of its two switches, with no tap from the owner. The address is the one a reply's link names (docs/design/deep-links.md): topic/<id or the chip's words> (a topic's card), topics, snoozed, usage, usage/limits, usage/trend, usage/trend/dollars|tokens|code, mac (the Mac's status and graphs), settings, settings/<page>, settings/<page>/<part> (voice, hands-free, words, layout, connections, about; a part is scrolled to and marked), devices, car/on, car/off, speaker/on, speaker/off, play (the installed games list), play/<id> (a game row), play/<id>/details, watch (the camera watch sheet; it does not start the camera, which only the owner's tap does) and watch/off (stops a watch). " +
				"Launches installed games with game/<id> (the preferred build) or play/<id>/dev, play/<id>/store, play/<id>/release, play/<id>/old, play/<id>/open (the named kind). The pad reports which build the system opened or why it refused. " +
				"The pad acts once, while Jevons is in front and the owner is not dictating. It shows a toast for navigation and records switches and game launches in the conversation. Nothing here sends, approves, runs a command or opens the microphone. " +
				"Answers the request's id and how it stands: show (not taken yet), opened (reason: anything the pad said of it), refused (reason: nothing there by that name, or a sheet the owner is in) or lapsed (no pad took it in two minutes), waiting up to wait_seconds (default 20). Still show: call again with request_id alone. " +
				"When the owner can simply tap, write the link in the reply instead ([[Battery expert]], [[settings/voice]]): use this when they asked you to do it, or cannot tap.",
			Params: []mcpParam{{"address", "string", "The place, switch or game, as a link names it; with or without jevons: before it.", nil, ""}, mcpDevice, mcpWaitP,
				{"request_id", "string", "Keep waiting for a request an earlier call answered show; give no address with it.", nil, ""}},
			Uses: []string{"Open.show", "Open.status"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Address string `json:"address"`
					Device  string `json:"device"`
					Wait    int    `json:"wait_seconds"`
					ID      string `json:"request_id"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if (a.Address == "") == (a.ID == "") || a.ID != "" && a.Device != "" {
					return nil, errors.New("give address (and device) to ask, or request_id alone to keep waiting")
				}
				ask := service.OpenCommand{Op: "show", URL: a.Address, Device: a.Device}
				if a.ID != "" {
					ask = service.OpenCommand{Op: "status", ID: a.ID}
				}
				st, err := s.svc.open(s.root, ask)
				if err != nil {
					return nil, err
				}
				deadline := time.Now().Add(mcpWait(a.Wait, 20*time.Second))
				for !st.Done() && time.Now().Before(deadline) {
					time.Sleep(mcpPoll)
					next, err := s.svc.open(s.root, service.OpenCommand{Op: "status", ID: st.ID})
					if err != nil {
						return nil, fmt.Errorf("waiting for pad_open request %s: %w", st.ID, err)
					}
					st = next
				}
				return mcpPadOpen(st), nil
			},
		},
		{
			Name:        "memory",
			Description: "What the Jevons service and the programs it started hold in memory, in bytes as Activity Monitor counts it, the largest first.",
			Uses:        []string{"Memory"},
			Call: func(raw json.RawMessage) (any, error) {
				if err := mcpArgs(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return s.svc.memory(s.root, service.MemoryCommand{})
			},
		},
		{
			Name: "camera_look",
			Description: "What a pad's camera sees, while the owner has it watching a screen (they tap Start watching on the sheet opened from \"Watch a screen\" in the conversation or [[watch/on]]). " +
				"Only the identified thread the owner started it in can look. The pad keeps one picture during the watch and withdraws it on stop. By default the answer is words: whether it is watching, the count of changes, the picture's id and age, and the text the pad read on the picture (a BIOS page or an installer is mostly text). " +
				"Ask for image only when the words are not enough: it adds the picture itself, a JPEG of about a megapixel. " +
				"To wait for the next change, pass after (the change count you last saw) with wait_seconds and the last answer's session: it answers when the count is higher, the watch ends, or the wait expires. Text read off a picture can be wrong in a character; names, numbers and addresses in it are redacted like any answer.",
			Params: []mcpParam{mcpDevice,
				{"image", "boolean", "Also return the picture, as a JPEG of about a megapixel. Leave it out unless the words read from the picture are not enough.", nil, ""},
				{"session", "string", "The session id from the previous look, to stay with that watch.", nil, ""},
				{"after", "integer", "The change count of the last answer you had. With wait_seconds, the call waits until the pad's count is higher than this.", nil, ""},
				mcpWaitP},
			Uses: []string{"CameraLook"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Device  string `json:"device"`
					Session string `json:"session"`
					Image   bool   `json:"image"`
					After   *int64 `json:"after"`
					Wait    int    `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				if !mcpThreadID.MatchString(s.caller.Thread) {
					return nil, errors.New("camera_look requires an identified conversation thread")
				}
				// Poll words only, and stay with the first device and session.
				cmd := service.CameraLookCommand{Device: a.Device, Caller: s.caller.Thread, Session: a.Session}
				v, err := s.svc.cameraLook(s.root, cmd)
				if err != nil {
					return nil, err
				}
				if a.Session != "" && (!v.Connected || v.Session != a.Session) {
					return nil, errors.New("the requested camera watch is no longer available")
				}
				cmd.Device, cmd.Session, cmd.ExactDevice = v.DeviceID, v.Session, true
				nextLook := func() (service.CameraLook, error) {
					next, err := s.svc.cameraLook(s.root, cmd)
					if err == nil && (!next.Connected || next.DeviceID != cmd.Device || next.Session != cmd.Session) {
						err = errors.New("the pad or camera watch changed")
					}
					return next, err
				}
				if a.After != nil {
					deadline := time.Now().Add(mcpWait(a.Wait, time.Minute))
					for v.Changes <= *a.After && v.Watching && time.Now().Before(deadline) {
						time.Sleep(min(mcpPoll, time.Until(deadline)))
						v, err = nextLook()
						if err != nil {
							return nil, fmt.Errorf("camera watch wait interrupted: %w", err)
						}
					}
					if v.Changes <= *a.After && v.Watching {
						return fmt.Sprintf("%s: still watching, and nothing has changed since change %d.", v.Name, v.Changes), nil
					}
				}
				if a.Image && v.Watching && v.Frame != nil {
					cmd.Image = true
					if v, err = nextLook(); err != nil {
						return nil, fmt.Errorf("camera picture read interrupted: %w", err)
					}
				}
				text := cameraLookText(v, time.Now())
				if a.Image && v.Watching && v.Frame != nil && len(v.Frame.Image) > 0 {
					return mcpPicture{Text: text, Image: v.Frame.Image, Mime: "image/jpeg"}, nil
				}
				if a.Image && v.Watching && v.Frame != nil {
					text += "\nThe picture itself could not be read from the pad's row."
				}
				return text, nil
			},
		},
		{
			Name: "presence",
			Description: "Whether the owner is at this Mac now: present, away or unknown, since when (ms) and by what signal (input, idle, locked, display_off). It comes from the Mac's own keyboard and pointer alone, and says nothing of where else the owner is. " +
				"With wait_seconds it waits for them to be present, so that a step which needs the owner watching (never one that needs their consent, a credential, sudo, spending or a send) can start as they sit down. A topic that needs them here takes \"needs_presence\": \"mac\" in the topic file instead, and is snoozed while they are away.",
			Params: []mcpParam{mcpWaitP},
			Uses:   []string{"Presence"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Wait int `json:"wait_seconds"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				r, err := s.svc.presence(s.root, service.PresenceCommand{})
				if err != nil {
					return nil, err
				}
				deadline := time.Now().Add(mcpWait(a.Wait, 0))
				for r.State != "present" && time.Now().Before(deadline) {
					time.Sleep(mcpPoll)
					next, err := s.svc.presence(s.root, service.PresenceCommand{})
					if err != nil {
						return nil, fmt.Errorf("waiting for presence: %w", err)
					}
					r = next
				}
				return r, nil
			},
		},
		{
			Name: "why",
			Description: "Why a card is asleep, or is not: what it asked to wait for (its wake_when requests, from needs_presence and snooze_until_resolved in the topic file and from the owner's own snooze), what holds it now and in what words, why it came back, and for each kind of condition the standing question and the facts that answer it. " +
				"Ask it when a card did not wake, or did not sleep, as expected. topic is the card's id, or its badge or title. text is the same for a person.",
			Params:   []mcpParam{{Name: "topic", Type: "string", Description: "the card's id, or its badge or title"}},
			Required: []string{"topic"},
			Uses:     []string{"Why"},
			Call: func(raw json.RawMessage) (any, error) {
				var a struct {
					Topic string `json:"topic"`
				}
				if err := mcpArgs(raw, &a); err != nil {
					return nil, err
				}
				return s.svc.why(s.root, service.WhyCommand{Topic: a.Topic})
			},
		},
	}
}

// appletTool is one applet operation as a tool; ops are the operations it
// may send (applet_set pokes, applet_show hides).
// mcpPadOpen is a show request as pad_open answers it: the address under
// its own name (an open's "host" is a web page's).
func mcpPadOpen(st service.OpenStatus) map[string]any {
	out := map[string]any{"request_id": st.ID, "address": st.Host, "state": st.State, "device": st.Name}
	if st.Reason != "" {
		out["reason"] = st.Reason
	}
	return out
}

func (s *mcpServer) appletTool(name, about string, params []mcpParam, required []string, ops ...string) mcpTool {
	uses := make([]string, len(ops))
	for i, op := range ops {
		uses[i] = "Applet." + op
	}
	return mcpTool{Name: name, Description: about, Params: params, Required: required, Uses: uses,
		Call: func(raw json.RawMessage) (any, error) {
			var a struct {
				Name   string                     `json:"name"`
				Title  string                     `json:"title"`
				About  string                     `json:"about"`
				Source string                     `json:"source"`
				Device *string                    `json:"device"`
				State  map[string]json.RawMessage `json:"state"`
				Show   *bool                      `json:"show"`
				Poke   []string                   `json:"poke"`
			}
			if err := mcpArgs(raw, &a); err != nil {
				return nil, err
			}
			allowed := map[string]bool{}
			for _, p := range params {
				allowed[p.Name] = true
			}
			given := map[string]bool{"title": a.Title != "", "about": a.About != "", "source": a.Source != "", "device": a.Device != nil, "state": a.State != nil, "show": a.Show != nil, "poke": a.Poke != nil, "name": a.Name != ""}
			for k, v := range given {
				if v && !allowed[k] {
					return nil, fmt.Errorf("%s takes no %s", name, k)
				}
			}
			c := service.AppletCommand{Op: ops[0], Name: a.Name, Title: a.Title, About: a.About, Source: a.Source, State: a.State, Device: a.Device}
			switch ops[0] {
			case "start":
				c.Show = a.Show != nil && *a.Show
			case "show":
				if a.Show != nil && !*a.Show {
					c.Op, c.Device = "hide", nil
				}
			}
			var out []json.RawMessage
			if c.Op != "set" || len(a.State) > 0 || len(a.Poke) == 0 {
				got, err := s.svc.applet(s.root, c)
				if err != nil {
					return nil, err
				}
				out = append(out, got)
			}
			if len(a.Poke) > 0 {
				got, err := s.svc.applet(s.root, service.AppletCommand{Op: "poke", Name: a.Name, Keys: a.Poke})
				if err != nil {
					return nil, err
				}
				out = append(out, got)
			}
			for _, got := range slices.Backward(out) {
				if len(got) > 0 && string(got) != "null" {
					return got, nil
				}
			}
			return "done", nil
		}}
}

// mcpPadSettings is a pad's settings without its tables about people and
// places.
func mcpPadSettings(p service.PadSettings) service.PadSettings {
	var other []service.PadConfigTable
	for _, t := range p.Other {
		switch t.Table {
		case "location_person", "inverter_module":
			continue
		}
		other = append(other, t)
	}
	p.Other = other
	return p
}

// logLines reads the end of the service's log.
func (s *mcpServer) logLines(sinceMinutes int, match, device string, faults bool, limit int, now time.Time) (string, error) {
	if sinceMinutes <= 0 {
		sinceMinutes = 30
	}
	sinceMinutes = min(sinceMinutes, 7*24*60)
	if limit <= 0 || limit > mcpLogLines {
		limit = mcpLogLines
	}
	path := s.logPath
	if path == "" {
		path = filepath.Join(s.home, ".local/var/log/jevons-standalone.log")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("the service's log cannot be read: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	from := max(0, info.Size()-mcpLogBytes)
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, mcpLogBytes))
	if err != nil {
		return "", err
	}
	text := string(raw)
	if from > 0 {
		if _, rest, ok := strings.Cut(text, "\n"); ok {
			text = rest
		}
	}
	since := now.Add(-time.Duration(sinceMinutes) * time.Minute)
	match = strings.ToLower(match)
	var kept []string
	var at time.Time // the time of the last line that had one
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if len(line) >= 19 {
			if t, err := time.ParseInLocation("2006/01/02 15:04:05", line[:19], time.Local); err == nil {
				at = t
			}
		}
		if at.Before(since) {
			continue
		}
		if faults && !strings.Contains(line, " reports at pad ") {
			continue
		}
		if device != "" && !strings.Contains(line, device) {
			continue
		}
		if match != "" && !strings.Contains(strings.ToLower(line), match) {
			continue
		}
		kept = append(kept, line)
	}
	// A line is matched as it will be shown: matched as it is written, match
	// would tell what was hidden, a digit at a time.
	var shown []string
	for _, line := range slices.Backward(kept) {
		line = service.Redact(line)
		if match != "" && !strings.Contains(strings.ToLower(line), match) {
			continue
		}
		if shown = append(shown, line); len(shown) == limit {
			break
		}
	}
	slices.Reverse(shown)
	kept = shown
	if len(kept) == 0 {
		return "No lines in the last " + strconv.Itoa(sinceMinutes) + " minutes match.", nil
	}
	return strings.Join(kept, "\n"), nil
}

// secretOf is the secret of an approval this server asked for.
func (s *mcpServer) secretOf(id string) (string, error) {
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	secret, ok := s.secrets[id]
	if !ok {
		return "", errors.New("this server asked for no approval with that id, and only the one that asked can wait on it or withdraw it; if it was asked before a restart, ask again in the same words and the new request takes its place")
	}
	return secret, nil
}

// approval asks for, waits on and spends one fingerprint approval. With id,
// it keeps waiting on a request an earlier call made.
func (s *mcpServer) approval(id string, ask service.StepUpCommand, wait time.Duration) (any, error) {
	type answer struct {
		ID      string `json:"id,omitempty"`
		State   string `json:"state"`
		Detail  string `json:"detail,omitempty"`
		Expires int64  `json:"expires,omitempty"`
	}
	var reply service.StepUpReply
	var secret string
	var err error
	if id != "" {
		if ask.Action+ask.Subject+ask.Summary != "" || ask.Detail != nil || ask.TTL != 0 {
			return nil, errors.New("give id alone to keep waiting, or the request alone to ask")
		}
		if secret, err = s.secretOf(id); err != nil {
			return nil, err
		}
		reply, err = s.svc.stepUp(s.root, service.StepUpCommand{Op: "status", ID: id, Secret: secret, Claimant: s.caller.from()})
	} else {
		if ask.Action == "" || ask.Subject == "" || ask.Summary == "" {
			return nil, errors.New("say the action, its subject and a summary")
		}
		ask.Claimant = s.caller.from()
		reply, err = s.svc.stepUp(s.root, ask)
		if id, secret = reply.ID, reply.Secret; id != "" {
			s.secretsMu.Lock()
			if s.secrets == nil {
				s.secrets = map[string]string{}
			}
			s.secrets[id] = secret
			s.secretsMu.Unlock()
		}
	}
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for reply.Status == "pending" && time.Now().Before(deadline) {
		time.Sleep(mcpPoll)
		if reply, err = s.svc.stepUp(s.root, service.StepUpCommand{Op: "status", ID: id, Secret: secret, Claimant: s.caller.from()}); err != nil {
			return answer{ID: id, State: "pending", Detail: "The service stopped answering; call again with this id."}, nil
		}
	}
	switch reply.Status {
	case "pending":
		return answer{ID: id, State: "pending", Expires: reply.Expires, Detail: "Waiting for the owner's fingerprint on " + reply.Approvers + ". Call approval again with this id to keep waiting."}, nil
	case "approved":
		spent, err := s.svc.stepUp(s.root, service.StepUpCommand{Op: "redeem", ID: id, Secret: secret, Claimant: s.caller.from()})
		if err != nil {
			return nil, err
		}
		if !spent.Redeemed {
			return answer{ID: id, State: "refused", Detail: "The approval could not be spent (" + spent.Status + ")."}, nil
		}
		return answer{ID: id, State: "approved", Detail: "The owner approved, and the approval is spent."}, nil
	case "spent":
		return answer{ID: id, State: "refused", Detail: "That approval was already spent; ask again for another."}, nil
	case "refused":
		return answer{ID: id, State: "refused", Detail: "The owner refused. The same request is refused for the next half hour without asking again."}, nil
	case "unavailable":
		return answer{State: "unavailable", Detail: "No pad is enrolled to approve with a fingerprint."}, nil
	case "expired", "cancelled":
		return answer{ID: id, State: "lapsed", Detail: "The request " + reply.Status + " before the owner answered."}, nil
	case "unknown":
		return answer{ID: id, State: "lapsed", Detail: "The service holds no such request."}, nil
	}
	if reply.Problem != "" {
		return nil, errors.New(reply.Problem)
	}
	return nil, fmt.Errorf("the request ended as %q", reply.Status)
}
