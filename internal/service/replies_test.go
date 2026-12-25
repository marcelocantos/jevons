// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import "testing"

// One pad's dictation holds the other's replies, not its microphone: the
// `replies` row says so and `listening` stays. A pad in silent hands-free
// (no words) holds nobody, and the pad dictating is not held by itself.
func TestOnePadDictatingHoldsTheOtherPadsReplies(t *testing.T) {
	s := recognitionServer(t)
	open := func() (func(), func(string) string, *link) {
		c, _, _ := pairedClient(t, s)
		chat := clientLink(t, chatDDL, false)
		dev := clientLink(t, deviceDDL, true)
		sync := func() {
			c.sync("device", dev)
			c.sync("chat", chat)
		}
		row := func(name string) string {
			sync()
			return chat.scalar(t, "SELECT available FROM capability WHERE name='"+name+"'")
		}
		return sync, row, dev
	}
	_, fold, foldDev := open()
	_, ipad, _ := open()
	if got := ipad("replies"); got != "1" {
		t.Fatalf("before any dictation: %q", got)
	}
	foldDev.write(t, `INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','dictating','{"active":true,"words":false}',1)`)
	fold("replies")
	if got := ipad("replies"); got != "1" {
		t.Fatalf("silent hands-free held the other pad: %q", got)
	}
	foldDev.write(t, `UPDATE pad_state SET value='{"active":true,"words":true}' WHERE key='dictating'`)
	fold("replies")
	waitUntil(t, "the other pad's replies are held", func() bool { return ipad("replies") == "0" })
	if got := ipad("listening"); got != "1" {
		t.Fatalf("the other pad's microphone was held: %q", got)
	}
	if got := fold("replies"); got != "1" {
		t.Fatalf("the pad dictating was held by itself: %q", got)
	}
	foldDev.write(t, "DELETE FROM pad_state WHERE key='dictating'")
	fold("replies")
	waitUntil(t, "the replies are free again", func() bool { return ipad("replies") == "1" })
}
