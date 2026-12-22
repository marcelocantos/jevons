// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// A fake T3 is never looser than the real one. A fake that took an
// argument the installed T3 refuses let a send through the tests that
// failed for the owner (2026-12-18: every picture send). Every fake in
// these tests answers tools/call through t3Refusal first.

var t3Arguments = sync.OnceValues(func() (map[string][]string, error) {
	raw, err := os.ReadFile("testdata/t3_tool_arguments.json")
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for tool, args := range all {
		if strings.HasPrefix(tool, "_") {
			continue
		}
		var names []string
		if err := json.Unmarshal(args, &names); err != nil {
			return nil, err
		}
		out[tool] = names
	}
	return out, nil
})

// keyedAttachmentArguments is the keyed T3 build's attachment send, for a
// test that models it explicitly.
var keyedAttachmentArguments = []string{"threadId", "message", "attachments", "clientRequestId"}

// t3Refusal is what the installed T3 says to a call it refuses for its
// arguments, or "" if it takes them. accepted overrides the installed list.
func t3Refusal(t *testing.T, tool string, args record, accepted []string) string {
	t.Helper()
	all, err := t3Arguments()
	if err != nil {
		t.Fatalf("T3 argument contract: %v", err)
	}
	if accepted == nil {
		var ok bool
		if accepted, ok = all[tool]; !ok {
			return fmt.Sprintf("Tool %q is not in the T3 contract (testdata/t3_tool_arguments.json)", tool)
		}
	}
	var unknown []string
	for key := range args {
		if !slices.Contains(accepted, key) {
			unknown = append(unknown, fmt.Sprintf("%q", key))
		}
	}
	if len(unknown) == 0 {
		return ""
	}
	slices.Sort(unknown)
	plural := ""
	if len(unknown) > 1 {
		plural = "s"
	}
	return fmt.Sprintf("Invalid parameters for tool '%s': Unknown argument%s %s. Accepted arguments: %s.", tool, plural, strings.Join(unknown, ", "), strings.Join(accepted, ", "))
}

// refuseT3Arguments answers a refused call as T3 does, and says whether it did.
func refuseT3Arguments(t *testing.T, w http.ResponseWriter, tool string, args record, accepted []string) bool {
	why := t3Refusal(t, tool, args, accepted)
	if why == "" {
		return false
	}
	sendJSON(w, record{"result": record{"isError": true, "content": []record{{"type": "text", "text": why}}}})
	return true
}

// The contract refuses what cv 5678 saw the installed T3 refuse.
func TestT3ContractRefusesTheKeyedAttachmentSend(t *testing.T) {
	why := t3Refusal(t, "t3_thread_send_attachments", record{"threadId": "x", "attachments": []any{}, "clientRequestId": "k"}, nil)
	want := `Unknown argument "clientRequestId". Accepted arguments: threadId, message, attachments.`
	if !strings.HasSuffix(why, want) {
		t.Fatalf("refusal %q, want it to end %q", why, want)
	}
	if t3Refusal(t, "t3_thread_send", record{"threadId": "x", "message": "m", "mode": "auto", "clientRequestId": "k"}, nil) != "" {
		t.Fatal("a text send is refused")
	}
}
