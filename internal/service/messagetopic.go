// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// What each of the owner's pad messages is about (docs/sqlpipe-model.md,
// `message_topic`). Two facts, by the message's T3 id: the card the pad sent
// it about (read back from the machine line the agent saw, padTopic), and the
// agent's correction, if it made one, from the topic file's message_topics
// (record.cjs). The transcript draws a faint divider wherever the effective
// topic changes (chat.luau); nothing about dividers is stored.

// sentTopic is what a pad message said of its topic as it was sent: the
// card's id and name ("" for none) and the message's ref (messageRef).
type sentTopic struct {
	Topic, Name, Ref string
}

// messageTopicRow is one row of message_topic. Agent is nil when the agent
// made no correction, and "" when it said the message is about no topic.
type messageTopicRow struct {
	Sent, SentName string
	Agent          *string
	AgentName      string
}

// writeMessageTopics makes message_topic say, for each pad message on the
// page as last read, what it was sent about and what the agent says it is
// about: a row changed only where it differs, and no row for a message not on
// the page. It waits for this run's first page: the topic file alone says
// nothing of which messages there are. The caller holds l.mu.
func (l *session) writeMessageTopics() error {
	if l.sentTopics == nil || l.chat == nil {
		return nil
	}
	if l.wroteTopics == nil {
		// What an earlier run left: rows not compared yet.
		l.wroteTopics = map[string]string{}
		for r := range l.chat.db.Rows("SELECT message_id FROM message_topic") {
			if err := r.Err(); err != nil {
				return err
			}
			l.wroteTopics[r.Text(0)] = ""
		}
	}
	want := map[string]messageTopicRow{}
	for id, s := range l.sentTopics {
		row := messageTopicRow{Sent: s.Topic, SentName: s.Name}
		fix, ok := l.topicFixes[s.Ref]
		if !ok || s.Ref == "" {
			fix, ok = l.topicFixes[id]
		}
		if ok {
			agent := ""
			if fix != nil && validID(*fix) {
				agent = *fix
			}
			if fix == nil || agent != "" {
				row.Agent = &agent
				row.AgentName = l.topicNames[agent]
				if agent != "" && row.AgentName == "" {
					row.AgentName = agent
				}
			}
		}
		want[id] = row
	}
	type change struct {
		id, enc string
		row     messageTopicRow
	}
	var changes []change
	for id, row := range want {
		enc := encoded(row)
		if had, ok := l.wroteTopics[id]; ok && had == enc {
			continue
		}
		changes = append(changes, change{id, enc, row})
	}
	var gone []string
	for id := range l.wroteTopics {
		if _, ok := want[id]; !ok {
			gone = append(gone, id)
		}
	}
	if err := l.followCorrection(want); err != nil {
		return err
	}
	if len(changes) == 0 && len(gone) == 0 {
		return nil
	}
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		for _, c := range changes {
			var agent any
			if c.row.Agent != nil {
				agent = *c.row.Agent
			}
			if err := tx.Exec(`INSERT INTO message_topic (message_id, sent, sent_name, agent, agent_name) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(message_id) DO UPDATE SET sent = excluded.sent, sent_name = excluded.sent_name, agent = excluded.agent, agent_name = excluded.agent_name
				WHERE message_topic.sent IS NOT excluded.sent OR message_topic.sent_name IS NOT excluded.sent_name
					OR message_topic.agent IS NOT excluded.agent OR message_topic.agent_name IS NOT excluded.agent_name`,
				c.id, c.row.Sent, c.row.SentName, agent, c.row.AgentName); err != nil {
				return err
			}
		}
		for _, id := range gone {
			if err := tx.Exec("DELETE FROM message_topic WHERE message_id = ?", id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		l.wroteTopics = nil
		return err
	}
	for _, c := range changes {
		l.wroteTopics[c.id] = c.enc
	}
	for _, id := range gone {
		delete(l.wroteTopics, id)
	}
	return nil
}

// followCorrection makes the open topic follow the agent's correction of the
// topic of the owner's newest message (the owner, 2026-12-23: "typically if
// I'm switching topics, I'm going to start talking about that more"), so the
// next message carries on under the corrected topic until the owner chooses
// another. It is a change of topic only: the pick's how is "message", which
// a pad takes as the selection alone, with its card left shut. The change is
// the system's, so the agent is not told of it as a pick of the owner's.
//
// It moves once per correction (topicState.Followed), never for an older
// message, and never over a choice the owner made after the message: the
// selection's stamp is the message's own time, so any later tap or close
// stands. The first message seen after the service learns of this is only
// noted. Nothing here for a message typed in T3: it has no correction.
func (l *session) followCorrection(want map[string]messageTopicRow) error {
	f := l.feed
	row, ok := want[l.ownerNewest]
	if f == nil || l.ownerNewest == "" || !ok {
		return nil
	}
	corrected := ""
	if row.Agent != nil {
		corrected = *row.Agent
	}
	key := l.ownerNewest + "|" + corrected
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	if next.Followed == key {
		return nil
	}
	was := next.Followed
	next.Followed = key
	old := next.Selection
	if was != "" && corrected != "" && corrected != old.ID && old.At < l.ownerNewestAt && l.followable(next, corrected) {
		next.Selection = pick{ID: corrected, At: l.ownerNewestAt, How: "message"}
		next.Change = selectionChange{}
	}
	return f.commit(next)
}

// followable is whether the selection can move to a card now: it is listed
// and not snoozed. The caller holds the feed's lock.
func (l *session) followable(state topicState, id string) bool {
	if w := state.Snoozes[id]; w.Dismissed {
		return false
	}
	topic, exists := l.feed.boardTopic(id)
	if !exists {
		return false
	}
	return !l.feed.asleep(topic, l.known[id], time.Now().UnixMilli())
}
