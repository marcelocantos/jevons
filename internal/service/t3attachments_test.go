// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// The owner's case (2026-12-24): an image pasted into T3 Code with no words.
// T3's read gives the placeholder and no attachments; the pad must get no
// words, the image's row, and the picture to draw it from.
func TestAnImagePastedInT3IsDrawnWithoutThePlaceholder(t *testing.T) {
	data := t.TempDir()
	was, wasRoots := t3Data, replyImageRoots
	t.Cleanup(func() { t3Data, replyImageRoots = was, wasRoots })
	t3Data = func() string { return data }
	attachments := filepath.Join(data, "attachments")
	replyImageRoots = func() []string { return []string{attachments} }
	if err := os.MkdirAll(attachments, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "mcp-thread-00000000-0000-4000-8000-000000000001"
	file, err := os.Create(filepath.Join(attachments, id+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	t3Database(t, data, `INSERT INTO orchestration_v2_projection_messages VALUES ('pasted', 'scratch', '{"attachments":[{"type":"image","id":"`+id+`","name":"image.png","mimeType":"image/png"}],"context":{"records":[{"contextId":"image_1","attachmentId":"`+id+`","kind":"image"}]}}');
INSERT INTO orchestration_v2_projection_messages VALUES ('pdf', 'scratch', '{"attachments":[{"type":"file","id":"x-1","name":"plan.pdf","mimeType":"application/pdf"}]}');
INSERT INTO orchestration_v2_projection_messages VALUES ('plain', 'scratch', '{"attachments":[]}');`)

	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	const prompt = "[User attached one or more files without additional text. Respond using the conversation context and the attached files.]"
	page := threadView{Whole: true, Items: []conversation.Item{
		{Position: 0, ItemID: "a", MessageID: "pasted", Type: "user_message", CreatedBy: "user", Text: prompt},
		{Position: 1, ItemID: "b", MessageID: "pdf", Type: "user_message", CreatedBy: "user", Text: prompt},
		{Position: 2, ItemID: "c", MessageID: "plain", Type: "user_message", CreatedBy: "user", Text: "Hi"},
		{Position: 3, ItemID: "d", MessageID: "gone", Type: "user_message", CreatedBy: "user", Text: prompt},
		{Position: 4, ItemID: "e", MessageID: "note", Type: "user_message", CreatedBy: "user", Text: "📐 note: remember the milk"},
		{Position: 5, ItemID: "f", MessageID: "header", Type: "user_message", CreatedBy: "user", Text: "📐 note: "},
	}}
	page.Thread.ThreadID = "scratch"
	var book attachmentBook
	book.fill(context.Background(), "scratch", page.Items)

	l.mu.Lock()
	defer l.mu.Unlock()
	// A book of this test's own, which says when the picture is made.
	made := make(chan struct{})
	l.replyImages = newReplyImageBook()
	l.replyImages.changed = func() { close(made) }
	if err := l.writePage(&page); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for r := range l.chat.db.Rows("SELECT item_id, text, images FROM message") {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		got[r.Text(0)] = [2]string{r.Text(1), r.Text(2)}
	}
	path := filepath.Join(attachments, id+".png")
	for item, want := range map[string][2]string{
		"a": {"", path},
		"b": {"📎 plan.pdf", ""},
		"c": {"Hi", ""},
		"d": {"📎 Attachment", ""},
		"e": {"📐 note: remember the milk", ""},
		"f": {"📐 note: ", ""},
	} {
		if got[item] != want {
			t.Errorf("row %s: got %q, want %q", item, got[item], want)
		}
	}
	// The picture itself reaches this pad's replica.
	l.mu.Unlock()
	<-made
	l.mu.Lock()
	if err := l.writeReplyImages(); err != nil {
		t.Fatal(err)
	}
	var width int64
	for r := range l.chat.db.Rows("SELECT width FROM reply_image WHERE src = ? AND data <> ''", path) {
		width = r.Int64(0)
	}
	if width != 40 {
		t.Fatalf("no picture row for the attachment: width %d", width)
	}
}

// t3Database makes a T3 database in data holding what inserts writes.
func t3Database(t *testing.T, data, inserts string) {
	t.Helper()
	sql := `CREATE TABLE IF NOT EXISTS orchestration_v2_projection_messages (message_id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, payload_json TEXT NOT NULL);` + inserts
	if out, err := exec.Command("/usr/bin/sqlite3", "-init", "/dev/null", filepath.Join(data, "statev2.sqlite"), sql).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func insertAttachment(message, thread string) string {
	return `INSERT INTO orchestration_v2_projection_messages VALUES ('` + message + `', '` + thread + `', '{"attachments":[{"type":"image","id":"a-1","name":"image.png","mimeType":"image/png"}],"context":{"records":[{"contextId":"image_1","attachmentId":"a-1"}]}}');`
}

func TestAttachmentsAreAskedForAgainOnlyWhileTheyMayStillCome(t *testing.T) {
	data := t.TempDir()
	was := t3Data
	t.Cleanup(func() { t3Data = was })
	t3Data = func() string { return data }
	t3Database(t, data, "")
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	now := start
	book := attachmentBook{now: func() time.Time { return now }}
	// A held view's items are new on each read of the thread.
	read := func(id, kind, status string, at time.Time) []conversation.Attachment {
		items := []conversation.Item{{MessageID: id, Type: kind, Status: status, UpdatedAt: at}}
		book.fill(context.Background(), "mine", items)
		return items[0].Attachments
	}
	old := start.Add(-time.Hour)
	for _, id := range []string{"late", "never", "old"} {
		at := start
		if id == "old" {
			at = old
		}
		if got := read(id, "user_message", "completed", at); len(got) != 0 {
			t.Fatal(id, got)
		}
	}
	if got := read("said", "assistant_message", "interrupted", start); len(got) != 0 {
		t.Fatal(got)
	}
	t3Database(t, data, insertAttachment("late", "mine")+insertAttachment("old", "mine")+insertAttachment("said", "mine"))
	if got := read("late", "user_message", "completed", start); len(got) != 0 {
		t.Fatal("asked again at once", got)
	}
	now = start.Add(attachmentAgain)
	if got := read("late", "user_message", "completed", start); len(got) != 1 || got[0].ContextID != "image_1" {
		t.Fatal("a late row did not show", got)
	}
	// An old message, and one of the agent's that has not changed, are not
	// asked about again; a change is.
	now = start.Add(time.Hour)
	if got := read("old", "user_message", "completed", old); len(got) != 0 {
		t.Fatal("an old message was asked about again", got)
	}
	if got := read("said", "assistant_message", "interrupted", start); len(got) != 0 {
		t.Fatal("an unchanged reply was asked about again", got)
	}
	if got := read("said", "assistant_message", "completed", now); len(got) != 1 {
		t.Fatal("a changed reply was not asked about", got)
	}
	// A recent message with nothing is looked at attachmentLooks times.
	now = start
	for range attachmentLooks {
		now = now.Add(time.Minute / 4)
		read("never", "user_message", "completed", start)
	}
	if seen := book.of["never"]; seen.looks != attachmentLooks || !seen.again.IsZero() {
		t.Fatalf("still looking: %+v", seen)
	}
}

func TestAttachmentsAreReadForTheirOwnThreadOnly(t *testing.T) {
	data := t.TempDir()
	was := t3Data
	t.Cleanup(func() { t3Data = was })
	t3Data = func() string { return data }
	t3Database(t, data, insertAttachment("elsewhere", "theirs")+insertAttachment("copied", "parent"))
	items := []conversation.Item{
		{MessageID: "elsewhere", Type: "user_message"},
		{MessageID: "copied", Type: "user_message", SourceThreadID: "parent"},
	}
	var book attachmentBook
	book.fill(context.Background(), "mine", items)
	if len(items[0].Attachments) != 0 || len(items[1].Attachments) != 1 {
		t.Fatalf("got %+v and %+v", items[0].Attachments, items[1].Attachments)
	}
}

// Past the sixteen pictures a pad is sent, a message's image says why it is
// not drawn, so none waits for ever; and a picture many messages back, but
// among the newest sixteen, is still drawn.
func TestAPictureNotDrawnSaysSo(t *testing.T) {
	data := t.TempDir()
	was, wasRoots := t3Data, replyImageRoots
	t.Cleanup(func() { t3Data, replyImageRoots = was, wasRoots })
	t3Data = func() string { return data }
	attachments := filepath.Join(data, "attachments")
	replyImageRoots = func() []string { return []string{attachments} }
	if err := os.MkdirAll(attachments, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	page := threadView{Whole: true}
	page.Thread.ThreadID = "scratch"
	add := func(item conversation.Item) {
		item.Position, item.ItemID, item.Type, item.CreatedBy = len(page.Items), fmt.Sprint("i", len(page.Items)), "user_message", "user"
		item.MessageID = item.ItemID
		page.Items = append(page.Items, item)
	}
	var paths []string
	for n := range replyImagesMost + 1 {
		id := fmt.Sprint("p-", n)
		path := filepath.Join(attachments, id+".png")
		if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		add(conversation.Item{
			Text:        "see ![a.png](t3-context://v1/image/image_" + id + ")",
			Attachments: []conversation.Attachment{{Type: "image", ID: id, Name: "a.png", MimeType: "image/png", ContextID: "image_" + id}},
		})
	}
	for range 80 {
		add(conversation.Item{Text: "more words"})
	}

	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.replyImages = newReplyImageBook()
	made := make(chan struct{}, len(paths))
	l.replyImages.changed = func() { made <- struct{}{} }
	if err := l.writePage(&page); err != nil {
		t.Fatal(err)
	}
	l.mu.Unlock()
	for range replyImagesMost {
		<-made
	}
	l.mu.Lock()
	if err := l.writeReplyImages(); err != nil {
		t.Fatal(err)
	}
	for r := range l.chat.db.Rows("SELECT text FROM message WHERE item_id = 'i0'") {
		if got := r.Text(0); got != "see" {
			t.Fatalf("the oldest message reads %q", got)
		}
	}
	got := map[string][2]string{}
	for r := range l.chat.db.Rows("SELECT src, problem, data <> '' FROM reply_image") {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		got[r.Text(0)] = [2]string{r.Text(1), fmt.Sprint(r.Int64(2))}
	}
	for n, path := range paths {
		want := [2]string{"", "1"}
		if n == 0 {
			want = [2]string{replyImageOver, "0"}
		}
		if got[path] != want {
			t.Errorf("picture %d: got %q, want %q", n, got[path], want)
		}
	}
}

func TestAPictureInAFormatThePadCannotDrawSaysThat(t *testing.T) {
	dir := t.TempDir()
	was := replyImageRoots
	t.Cleanup(func() { replyImageRoots = was })
	replyImageRoots = func() []string { return []string{dir} }
	const format = "a picture format the pad can't show"
	for name, c := range map[string]struct{ data, want string }{
		"a.heic": {"\x00\x00\x00\x18ftypheic\x00\x00\x00\x00", format},
		"a.avif": {"\x00\x00\x00\x1cftypavif\x00\x00\x00\x00", format},
		"a.bmp":  {"BM\x00\x00\x00\x00\x00\x00", format},
		"a.tiff": {"II*\x00\x08\x00\x00\x00", format},
		"b.tiff": {"MM\x00*\x00\x00\x00\x08", format},
		"a.svg":  {`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`, format},
		"a.pdf":  {"%PDF-1.7", "not an image"},
		"a.txt":  {"words", "not an image"},
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(c.data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := renderReplyImage(path, nil).Problem; got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// No test reads what was attached from the owner's own T3 database.
func init() { t3Data = func() string { return "" } }
