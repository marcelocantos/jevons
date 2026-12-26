// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

// A try card may hold several independent checks: one piece of work with
// several things to try, each answered on its own (the owner, 2026-12-25:
// "The minimap worked but the voice didn't, and I couldn't answer that using
// the buttons"). record.cjs writes them as the card's `asks`, every one with
// its own `try` (record.md, "Several checks on one try card"), so each answer
// is the shared fact keyed by the card's id and the check's, told to every
// pad and to the Overseer as any answer is. A check's send words name it
// ("voice: Still wrong"). Unlike a question's, a check's answer can be
// changed until the card resolves, which is when every check has one.

func isCheck(q record) bool { v, _ := q["check"].(bool); return v }

// hasChecks is whether a topic is a try card whose every question is a check.
func hasChecks(topic record) bool {
	if topic["purpose"] != "try" {
		return false
	}
	asks := askList(topic["asks"])
	for _, q := range asks {
		if trial, _ := q["try"].(string); trial == "" {
			return false
		}
	}
	return len(asks) > 0
}

// checkFailed is whether the owner has said a check of this card is wrong.
func checkFailed(topic record) bool {
	for _, q := range askList(topic["asks"]) {
		if answer, _ := q["answer"].(string); isCheck(q) && answer == "Still wrong" {
			return true
		}
	}
	return false
}

// markChecks says on each check what the pad and the answers go by.
func markChecks(topic record) {
	if !hasChecks(topic) {
		return
	}
	asks := askList(topic["asks"])
	marked := make([]any, 0, len(asks))
	for _, q := range asks {
		q["check"] = true
		if detail, _ := q["detail"].(string); detail == "" {
			q["detail"] = q["try"]
		}
		// The build under trial is part of each question, as it is of a try
		// card's one: a new build asks every check afresh.
		q["purpose"] = "try"
		for _, key := range []string{"commit", "device", "component"} {
			if v, ok := topic[key]; ok {
				q[key] = v
			}
		}
		marked = append(marked, q)
	}
	topic["asks"] = marked
	delete(topic, "options")
}
