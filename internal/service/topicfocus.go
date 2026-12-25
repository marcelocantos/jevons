// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
)

// The agent marks the topic under discussion with "focus": true on the topic
// object, which is what the clerk's record call writes. Only one topic has it;
// the pads get its id in topic_source.focus. A focus written anywhere else is
// not read, and every one is named as a problem, so it is never silently
// ignored.

// topicFocus is the marked topic's id, "" for none, and what was wrong with
// the marks. top is a "focus" at the top of the file.
func topicFocus(topics []record, top json.RawMessage) (string, []string) {
	var id string
	var problems []string
	if len(top) > 0 && string(top) != "null" {
		problems = append(problems, `a "focus" at the top of the topics file is not read: put "focus": true on the topic`)
	}
	for _, topic := range topics {
		name, _ := topic["id"].(string)
		for _, q := range askList(topic["asks"]) {
			if _, found := q["focus"]; found {
				problems = append(problems, name+`: a "focus" on a question is not read: put it on the topic`)
			}
		}
		raw, found := topic["focus"]
		if !found || raw == nil {
			continue
		}
		on, ok := raw.(bool)
		switch {
		case !ok:
			problems = append(problems, name+`: "focus" must be true or false`)
		case on && id != "":
			problems = append(problems, fmt.Sprintf(`%s: "focus" is already on %s; only one topic has it`, name, id))
		case on:
			id = name
		}
	}
	return id, problems
}
