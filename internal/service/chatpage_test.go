package service

import (
	"encoding/json"
	"strings"
	"testing"
)

// chatMessages is the thread's `message` rows as a pad's replica holds
// them, oldest position first, shaped like the page a service wrote as one
// JSON row before those tables (which nothing reads or writes now).
func chatMessages(t *testing.T, l *link) []record {
	t.Helper()
	var out []record
	for _, raw := range l.column(t, `SELECT json_object('id',item_id,'message_id',message_id,'position',position,'from',sender,
		'text',coalesce(text,''),'original',original,'edited',edited,'edits',revises,'pictures',pictures,'cards',nullif(cards,'')) FROM message ORDER BY position`) {
		var m record
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		m["edited"] = m["edited"] == float64(1)
		if p, _ := m["pictures"].(string); p == "" {
			delete(m, "pictures")
		} else {
			var list []any
			for _, hash := range strings.Split(p, "\n") {
				list = append(list, hash)
			}
			m["pictures"] = list
		}
		out = append(out, m)
	}
	return out
}

// chatPage is everything of the conversation a pad reads, as one string to
// look for words in: the messages and the voice settings.
func chatPage(t *testing.T, l *link) string {
	t.Helper()
	page := encoded(chatMessages(t, l))
	return page + strings.Join(l.column(t, "SELECT value FROM voice_settings"), "")
}
