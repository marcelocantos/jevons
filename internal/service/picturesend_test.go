// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// owner_message as the pad declares it once a send can name its pictures.
const picturedMessageDDL = `CREATE TABLE owner_message (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL DEFAULT 0,
  written_at INTEGER NOT NULL,
  pictures TEXT NOT NULL DEFAULT ''
);`

// A picture is sent with the words, once. T3's attachment send has no retry
// key, so a second attempt reads the thread and does not send again, and a
// hash with no file is refused in words instead of being dropped.
func TestPictureIsSentOnce(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)

	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatalf("picture was not kept: %s", chat.scalar(t, "SELECT result FROM ack WHERE id='img'"))
	}

	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('m1','scratch','hello',0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", stored.Handle)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if n := f.images.Load(); n != 1 {
		t.Fatalf("attachment sends %d, want 1 (landing %s)", n, chat.scalar(t, "SELECT owner_message || ':' || t3_message_id || ':' || refused FROM landing"))
	}
	if got := chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='m1'"); !strings.Contains(got, "message:image:") {
		t.Fatalf("m1 landed as %q", got)
	}
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if n := f.images.Load(); n != 1 {
		t.Fatalf("a second sync sent the picture again (%d)", n)
	}

	// The first call landed and the process kept the intent, but the landing
	// was not written. The next attempt must read the thread, not send.
	if err := f.server.words.keep(onlySession(t, f.server).user.dev, []ownerWord{{id: "m2", thread: "scratch", text: "again", pictures: stored.Handle, writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	f.server.beginPictureSend("m2", "📐 Lab: again", []string{stored.Handle})
	f.server.notePictureUploads("m2", []string{"att-seed"})
	f.thread.Lock()
	f.thread.items = append(f.thread.items, record{
		"position": len(f.thread.items) + 1, "type": "user_message",
		"messageId": "message:already", "text": "📐 Lab: again",
		"attachments": []any{map[string]any{"type": "image", "id": "att-seed"}},
		"updatedAt":   time.Now().UTC(),
	})
	f.thread.Unlock()
	before := f.images.Load()
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('m2','scratch','again',0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", stored.Handle)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if n := f.images.Load(); n != before {
		t.Fatalf("a picture already in the thread was sent again (%d)", n)
	}
	if got := chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='m2'"); got != "message:already" {
		t.Fatalf("m2 settled as %q, want the message already in the thread", got)
	}

	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('m3','scratch','gone',0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", strings.Repeat("ab", 32))
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if n := f.images.Load(); n != before {
		t.Fatalf("a missing picture was sent (%d)", n)
	}
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='m3'"); !strings.Contains(got, "no longer here") {
		t.Fatalf("a missing picture was refused as %q", got)
	}
	f.server.history.RLock()
	id := chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='m1'")
	_, remembered := f.server.byID[id]
	f.server.history.RUnlock()
	if !remembered {
		t.Fatal("the sent picture is not in the transcript")
	}
}

func TestPictureStaysInItsConversation(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"other-thread"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT CAST(status AS TEXT) FROM ack WHERE id='img'"); got != "422" {
		t.Fatalf("a picture for another conversation was accepted: %s", got)
	}
	dev.write(t, "DELETE FROM pad_state")
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img2',?,CAST(unixepoch('subsec')*1000 AS INTEGER))",
		`{"method":"POST","path":"/v1/thread/attachment","body":{"data":"`+tinyPNG+`","thread":""}}`)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img2'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatalf("an unscoped upload was not stamped: %s", chat.scalar(t, "SELECT result FROM ack WHERE id='img2'"))
	}
	req, err := http.NewRequest(http.MethodGet, f.c.url+"/v1/thread/attachment?handle="+stored.Handle, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(tokenHeader, f.c.token)
	req.Header.Set(clientHeader, "test")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("serve status %d type %q nosniff %q", res.StatusCode, res.Header.Get("Content-Type"), res.Header.Get("X-Content-Type-Options"))
	}
	l := onlySession(t, f.server)
	l.mu.Lock()
	if _, ok := l.pictureRecord(stored.Handle); !ok {
		l.mu.Unlock()
		t.Fatal("the stamped picture is not this conversation's")
	}
	if err := l.chat.db.Exec("UPDATE picture SET thread_id = '' WHERE hash = ?", stored.Handle); err != nil {
		l.mu.Unlock()
		t.Fatal(err)
	}
	_, owned := l.pictureRecord(stored.Handle)
	l.mu.Unlock()
	if owned {
		t.Fatal("an empty owner counted as this conversation")
	}
}

func TestPictureSendIsOneAtATime(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("ab", 32)
	s := &Server{registry: Registry{Root: root}, config: Config{Thread: "scratch"}}
	first, err := s.lockPicture("k", "📐 Lab: hello", []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	unlock := sync.OnceFunc(first.send.Unlock)
	defer unlock()
	atLock := make(chan *sync.Mutex, 1)
	s.beforePictureLock = func(mu *sync.Mutex) { atLock <- mu }
	second := make(chan error, 1)
	go func() {
		slot, err := s.lockPicture("k", "📐 Lab: hello", []string{hash})
		if err == nil {
			slot.send.Unlock()
		}
		second <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	select {
	case mu := <-atLock:
		if mu != &first.send {
			t.Fatal("the retry used a different send lock")
		}
		if mu.TryLock() {
			mu.Unlock()
			t.Fatal("the first send did not hold the lock")
		}
	case <-ctx.Done():
		t.Fatal("the second send did not reach the lock")
	}
	unlock()
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second send: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the second send did not finish after the first released its lock")
	}
	s.beforePictureLock = nil
	if _, err := s.lockPicture("k", "📐 Lab: other", []string{hash}); !errors.Is(err, errPictureChanged) {
		t.Fatalf("a changed retry returned %v", err)
	}
}

func TestPictureReadFailsClosed(t *testing.T) {
	textOnly := conversation.Item{Type: "user_message", MessageID: "message:text", Text: "📐 Lab: hello"}
	intent := pictureIntent{Text: "📐 Lab: hello", Uploads: []string{"att-1"}, At: time.Now()}
	if pictureLanded(textOnly, intent) {
		t.Fatal("a text-only message matched a picture send")
	}
	withID := textOnly
	withID.Attachments = []conversation.Attachment{{Type: "image", ID: "att-1"}}
	if !pictureLanded(withID, intent) {
		t.Fatal("the upload id did not match")
	}
}

func TestPictureJournalRejectsABadHistory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("cd", 32)
	s := &Server{registry: Registry{Root: root}, config: Config{Thread: "scratch"}, byID: map[string]receipt{}}
	j := journal{s.pictureSendsPath()}
	intent := pictureIntent{ID: "m1", Text: "hi", Hashes: []string{hash}, T3: "msg-1", At: time.Now().UTC()}
	if err := j.append(intent); err != nil {
		t.Fatal(err)
	}
	intent.T3 = ""
	if err := j.append(intent); err != nil {
		t.Fatal(err)
	}
	if err := s.loadPictureSends(); err == nil {
		t.Fatal("a settled picture send regressed")
	}
	root = t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	s = &Server{registry: Registry{Root: root}, config: Config{Thread: "scratch"}, byID: map[string]receipt{}}
	j = journal{s.pictureSendsPath()}
	intent.T3 = "msg-1"
	if err := j.append(intent); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	intent.ID = "m2"
	if err := j.append(intent); err != nil {
		t.Fatal(err)
	}
	if err := s.loadPictureSends(); err == nil {
		t.Fatal("a corrupt picture send was skipped")
	}
}

func TestStagedPicturesAreBounded(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL, true)
	f.c.sync("chat", chat)
	f.c.sync("device", dev)
	l := onlySession(t, f.server)
	raw, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range maxStagedPictures {
		body := append(append([]byte{}, raw...), byte(i))
		status, _, err := l.keepImage(base64.StdEncoding.EncodeToString(body), "")
		if err != nil || status != 200 {
			t.Fatalf("picture %d: %d %v", i, status, err)
		}
	}
	body := append(append([]byte{}, raw...), byte(maxStagedPictures+1))
	status, _, err := l.keepImage(base64.StdEncoding.EncodeToString(body), "")
	if err != nil || status != 413 {
		t.Fatalf("the picture past the quota: %d %v", status, err)
	}
}

func TestUnsentPictureExpires(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("ef", 32)
	if err := os.WriteFile(filepath.Join(root, hash), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := openPictureBook(filepath.Join(root, "pictures-"+digest("scratch")+".jsonl"), "scratch")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.stage(root, pictureFact{Hash: hash, Mime: "image/png", Thread: "scratch", Bytes: 3, At: time.Now().Add(-25 * time.Hour)}, []byte("png")); err != nil {
		t.Fatal(err)
	}
	b.expire(root, time.Now())
	if _, err := os.Stat(filepath.Join(root, hash)); !os.IsNotExist(err) {
		t.Fatal("an unsent picture older than a day is still on disk")
	}
}

func TestEditWithAPictureIsRefused(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, topicDeviceDDL(t), true)
	f.c.sync("chat", chat)
	hash := strings.Repeat("ab", 32)
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,revises,was,pictures) VALUES('e1','scratch','hello',?,'m1','hi',?)", time.Now().UnixMilli(), hash)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='e1'"); got == "" {
		t.Fatal("an edit with a picture was not refused")
	}
	if f.images.Load() != 0 {
		t.Fatal("the edit was sent as a picture")
	}
}

func onlySession(t *testing.T, s *Server) *session {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.sessions {
		return l
	}
	t.Fatal("no session")
	return nil
}

func TestConfirm_BugA_CrashAfterUploadWedgesQueueForever(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	hash := stagePicture(t, f, dev, chat, "first")
	if err := f.server.words.keep(onlySession(t, f.server).user.dev, []ownerWord{{id: "m-stuck", thread: "scratch", text: "photo", pictures: hash, writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.beginPictureSend("m-stuck", "📐 Lab: photo", []string{hash}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.notePictureUploads("m-stuck", []string{"att-real-1"}); err != nil {
		t.Fatal(err)
	}
	f.thread.Lock()
	f.thread.items = append(f.thread.items, record{"position": 1, "type": "user_message",
		"messageId": "maybe", "text": "📐 Lab: photo", "updatedAt": time.Now().UTC()})
	f.thread.Unlock()
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('m-stuck','scratch','photo',CAST(unixepoch('subsec')*1000 AS INTEGER),?),('m-next','scratch','next',CAST(unixepoch('subsec')*1000 AS INTEGER),'')", hash)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='m-stuck'"); got != "Couldn't confirm this picture arrived. Check the conversation before sending again." {
		t.Errorf("unconfirmed send refusal = %q", got)
	}
	if f.images.Load() != 0 || f.landed.Load() != 1 || !strings.HasSuffix(chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='m-next'"), "-m-next") {
		t.Fatalf("picture sent %d more times, later texts landed %d", f.images.Load(), f.landed.Load())
	}
}

func stagePicture(t *testing.T, f fakeT3, dev, chat *link, id string) string {
	t.Helper()
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER))", "request/"+id, body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack ORDER BY rowid DESC LIMIT 1")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatal("picture was not kept")
	}
	return stored.Handle
}

func TestAcceptedPictureSurvivesWithdrawalAndRestart(t *testing.T) {
	t.Parallel()
	f := isolatedT3(t)
	p := pairPad(t, &f, "Fold")
	f.c = *p.client
	hash := stagePicture(t, f, p.dev, p.chat, "stage")
	const body = "This reached T3."
	p.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('photo','scratch',?,?,?)", body, time.Now().UnixMilli(), hash)
	release := parkedExchange(t, f, "park image", p.both)
	if err := f.server.words.withdraw("photo"); err != nil {
		t.Fatal(err)
	}
	release()
	m, err := f.server.words.read("photo")
	if err != nil || !m.withdrawn || m.what.T3 != "" || m.lateT3 == "" {
		t.Fatalf("withdrawn picture receipt = %+v, error = %v", m, err)
	}
	s := serveAgain(t, &f, &p)
	s.pictures.expire(s.pictureDir(), time.Now().Add(2*stagedPictureTTL))
	if _, err := os.Stat(filepath.Join(s.pictureDir(), hash)); err != nil {
		t.Fatalf("the picture T3 accepted is missing after restart: %v", err)
	}
	fresh := pairPad(t, &f, "Fresh pad")
	assertSubmissionInTranscript(fresh, m.lateT3, "owner", body)
	fresh.check("SELECT pictures FROM message WHERE sender='owner'", hash)
}

func TestReattachSentPicture(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	var hash string
	for _, id := range []string{"m1", "m2"} {
		h := stagePicture(t, f, dev, chat, id)
		if hash != "" && hash != h {
			t.Fatal("the same bytes got another hash")
		}
		hash = h
		if got := chat.scalar(t, "SELECT count(*) FROM picture WHERE message_id = ''"); got != "1" {
			t.Errorf("%s: shared staged rows = %s", id, got)
		}
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES(?,'scratch',?,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", id, id, hash)
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
		if got := chat.scalar(t, "SELECT message_id FROM picture"); got != id {
			t.Fatalf("last claim = %q, want %q", got, id)
		}
	}
	if f.images.Load() != 2 || chat.scalar(t, "SELECT count(DISTINCT t3_message_id) FROM landing WHERE refused = ''") != "2" {
		t.Fatal("the two messages did not both land")
	}
	// Startup must replay message uses before expiring staged bytes.
	recovered, err := openPictureBook(f.server.picturesPath(), "scratch")
	if err != nil {
		t.Fatal(err)
	}
	restart := &Server{registry: f.server.registry, config: f.server.config, pictures: recovered, byID: map[string]receipt{}, words: f.server.words, ownerDB: f.server.ownerDB}
	if err := restart.loadPictureSends(); err != nil {
		t.Fatal(err)
	}
	if err := restart.restoreSubmissions(); err != nil {
		t.Fatal(err)
	}
	recovered.expire(restart.pictureDir(), time.Now().Add(2*stagedPictureTTL))
	if _, ok := recovered.get(hash); !ok {
		t.Fatal("expiry lost a sent picture after restart")
	}
	stagePicture(t, f, dev, chat, "third")
	l := onlySession(t, f.server)
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, _, err := l.dropImage(hash); err != nil {
		t.Fatal(err)
	}
	book, err := openPictureBook(f.server.picturesPath(), "scratch")
	if err != nil {
		t.Fatal(err)
	}
	book.expire(l.pictureDir, time.Now().Add(2*stagedPictureTTL))
	if _, ok := book.get(hash); !ok {
		t.Fatal("discard or expiry lost a sent picture")
	}
	if _, _, err := l.pictureBytes(hash); err != nil {
		t.Fatal(err)
	}
}

func TestPictureMatchBesideTruncatedText(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	f.thread.Lock()
	f.thread.items = []record{
		{"position": 1, "type": "assistant_message", "text": strings.Repeat("x", 16384), "textTruncated": true},
		{"position": 2, "type": "user_message", "messageId": "match", "attachments": []record{{"id": "att-1"}}},
	}
	f.thread.Unlock()
	id, err := findPictureMessage(t.Context(), f.server.newT3Client(), "scratch", pictureIntent{Uploads: []string{"att-1"}})
	if err != nil || id != "match" {
		t.Fatalf("match %q, error %v", id, err)
	}
}

func TestConcurrentPictureSendKeepsSessionReadable(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL, true)
	f.c.sync("chat", chat)
	hash := stagePicture(t, f, dev, chat, "image")
	first := onlySession(t, f.server)
	second, err := f.server.sessionFor(Device{ID: "second", Name: "Lab"}, false)
	if err != nil {
		t.Fatal(err)
	}

	var a action
	a.Body.Key, a.Body.Text, a.Body.Attachments = "same", "words", []string{hash}
	a.Body.Thread = "scratch"
	a.Method = "POST"
	a.Path = "/v1/thread/send"
	if err := f.server.words.keep(first.user.dev, []ownerWord{{id: "same", thread: "scratch", text: "words", pictures: hash, writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan string, 2)
	send := func(l *session) {
		l.deviceMu.Lock()
		defer l.deviceMu.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		started <- struct{}{}
		status, result, _, err := l.send(a, time.Now().UnixMilli(), 0)
		if status != 200 || err != nil {
			t.Errorf("send: %d %v", status, err)
			done <- ""
			return
		}
		done <- result.(record)["message_id"].(string)
	}
	f.mode.Store("park image")
	go send(first)
	<-started
	select {
	case <-f.blocked:
	case <-time.After(patience):
		close(f.release)
		t.Fatal("first send never reached T3")
	}
	go send(second)
	<-started
	read := make(chan struct{})
	go func() {
		second.mu.Lock()
		second.mu.Unlock()
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(patience):
		t.Error("waiting for the picture lock held the session lock")
	}
	close(f.release)
	id, other := <-done, <-done
	if id == "" || other != id || f.images.Load() != 1 {
		t.Fatalf("messages %q, %q, sends %d", id, other, f.images.Load())
	}
	serveAgain(t, &f)
	if got := f.server.byID[id].Body; got != "words" {
		t.Fatalf("recovered body = %q", got)
	}
}

func TestPictureStorageFailureDoesNotBreakSync(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	// A directory cannot be opened as the picture journal.
	f.server.pictures.path = f.server.registry.Root
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", body)
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('next','scratch','words',CAST(unixepoch('subsec')*1000 AS INTEGER))")
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if chat.scalar(t, "SELECT status FROM ack WHERE id = 'img'") != "422" || f.landed.Load() != 1 {
		t.Fatal("a failed picture write must be visible and leave other messages alone")
	}
}

func TestDiscardInAnotherConversationPreservesSentBytes(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	hash := stagePicture(t, f, dev, chat, "first")
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('original','scratch','words',CAST(unixepoch('subsec')*1000 AS INTEGER),?)", hash)
	f.c.sync("device", dev)
	first := onlySession(t, f.server)
	first.mu.Lock()
	dir := first.pictureDir
	first.mu.Unlock()
	root := f.server.registry.Root
	cfg := f.server.config
	f.server.Close()
	cfg.Thread = "another"
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	other, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	l, err := other.sessionFor(Device{ID: "other", Name: "Lab"}, false)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if status, _, err := l.keepImage(tinyPNG, "another"); err != nil || status != 200 {
		t.Fatalf("stage in other conversation: %d %v", status, err)
	}
	if _, _, err := l.dropImage(hash); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readPicture(dir, hash); err != nil {
		t.Fatalf("the second conversation destroyed the first picture: %v", err)
	}
}

func TestPictureFailuresLetTextThrough(t *testing.T) {
	for _, cause := range []string{"cannot prepare image", "lost image reply", "missing file"} {
		t.Run(cause, func(t *testing.T) {
			f := newFakeT3(t)
			chat := clientLink(t, chatDDL, false)
			dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
			f.c.sync("chat", chat)
			hash := stagePicture(t, f, dev, chat, "photo")
			f.mode.Store(cause)
			want, sends := unconfirmedPicture, int32(0)
			switch cause {
			case "lost image reply":
				sends = 1
			case "missing file":
				want = pictureGone
				if err := os.Remove(filepath.Join(f.server.pictureDir(), hash)); err != nil {
					t.Fatal(err)
				}
			}
			dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('photo','scratch','photo',CAST(unixepoch('subsec')*1000 AS INTEGER),?),('next','scratch','next',CAST(unixepoch('subsec')*1000 AS INTEGER),'')", hash)
			f.c.sync("device", dev)
			if cause == "cannot prepare image" {
				l := onlySession(t, f.server)
				l.deviceMu.Lock()
				l.mu.Lock()
				err := l.forwardOwnerMessages(time.Now().Add(forwardLimit))
				l.mu.Unlock()
				l.deviceMu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			// The outcome is decided by the forwarder, after the test's own
			// sync has returned, so look until it is there. It takes 0.6 s on
			// a quiet machine and took 35 s under the race detector at machine
			// load 300 (cv 7582), so the wait is long, and costs nothing when
			// the state arrives; it stays under forwardLimit, after which the
			// forwarder would refuse the picture for another reason.
			//
			// A lost reply has two right answers, and which one the test sees
			// is a race with the service's own reader. The forwarder cannot
			// confirm the picture arrived and refuses it. Once, and at most a
			// second later (watchThread's tick), the reader finds the picture on
			// the thread by its upload id and the same message lands on that
			// proof (observeSubmissions). On a quiet machine the test looks
			// within the second and sees the refusal; at load 100 or more it
			// looks later and sees the landing (🎯T1486: refused "", picture
			// sends 1, texts landed 1, in 27 of 40 processes at once). What
			// must hold either way is that the picture was sent exactly once,
			// the text behind it went through, and the picture's own message
			// is decided, never left waiting and never sent twice.
			landedAs := "message:image:photo"
			decided := func(state string) bool {
				// The landed message carries its ref line (`[id …]`, padmessage.go)
				// after the text, so the T3 id read here has it too.
				return state == want || cause == "lost image reply" && landedPhoto(state)
			}
			got := ""
			for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(20 * time.Millisecond) { // patience is forwardLimit: too long here
				f.c.sync("chat", chat)
				if got = chat.scalar(t, "SELECT refused || t3_message_id FROM landing WHERE owner_message='photo'"); decided(got) || time.Now().After(deadline) {
					break
				}
			}
			if !decided(got) || f.images.Load() != sends || f.landed.Load() != 1 {
				t.Fatalf("the picture's message is %q (refusal and T3 id, run together), want %q or, for a lost reply, %q; picture sends %d (want %d), texts landed %d (want 1)", got, want, landedAs, f.images.Load(), sends, f.landed.Load())
			}
		})
	}
}

// landedRE is the T3 id of the picture's message once it has landed: the id
// itself, then the ref line padmessage.go appends, `[id ` and messageRef's ten
// hex digits.
var landedRE = regexp.MustCompile(`^message:image:photo(\n\[id [0-9a-f]{10}\])?$`)

func landedPhoto(state string) bool { return landedRE.MatchString(state) }

func TestLandedPhotoWantsTheWholeRefLine(t *testing.T) {
	ref := messageRef("fold", "k")
	for state, want := range map[string]bool{
		"message:image:photo":                       true,
		"message:image:photo\n[id " + ref + "]":     true,
		"message:image:photo\n[id ":                 false,
		"message:image:photo\n[id zzzzzzzzzz]":      false,
		"message:image:photo\n[id " + ref[:9] + "]": false,
		"message:image:photo\n[id " + ref + "] x":   false,
		"message:image:photo2":                      false,
		"":                                          false,
	} {
		if landedPhoto(state) != want {
			t.Errorf("landedPhoto(%q) = %v, want %v", state, !want, want)
		}
	}
}

// The owner, 2026-12-18: "Did the image send? I can't see it on the
// message." The thread's copy of a message sent with pictures names them,
// so every device shows them on the message once it has landed.
func TestSentPictureShowsOnItsMessage(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatal("picture was not kept")
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('m1','scratch','look',0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", stored.Handle)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	landed := chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='m1'")
	if landed == "" {
		t.Fatal("the picture message did not land")
	}
	var shown []any
	waitUntil(t, "the thread's copy names its picture", func() bool {
		f.c.sync("chat", chat)
		page := struct{ Messages []record }{chatMessages(t, chat)}
		for _, m := range page.Messages {
			if m["message_id"] == landed {
				shown, _ = m["pictures"].([]any)
				return m["from"] == "owner" && len(shown) == 1 && shown[0] == stored.Handle
			}
		}
		return false
	})
}

// The Overseer verifies a pad message by its T3 id (…:thread-send:
// jevons-pad-<device>-<key>). A message with pictures arrived as
// mcp:7e0f08f1-… (2026-12-18), which no check could match. Text and picture
// sends now give T3 the same request name, so with T3's keyed attachment
// send they land with the same id form.
func TestTextAndPictureSendsHaveOneIDForm(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	// The fake is the T3 Jevons is built for: the keyed build only once
	// the switch says it is installed.
	f.thread.Lock()
	f.thread.attachKeys = conversation.KeyedAttachmentSend
	f.thread.Unlock()
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	body := `{"method":"POST","path":"/v1/thread/attachment","body":{"data":"` + tinyPNG + `","thread":"scratch"}}`
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", body)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || len(stored.Handle) != 64 {
		t.Fatal("picture was not kept")
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('words','scratch','just words',0,CAST(unixepoch('subsec')*1000 AS INTEGER),'')")
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at,pictures) VALUES('shot','scratch','with a picture',0,CAST(unixepoch('subsec')*1000 AS INTEGER),?)", stored.Handle)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	devices, err := f.server.registry.Devices()
	if err != nil || len(devices) != 1 {
		t.Fatalf("devices %v %v", devices, err)
	}
	device := devices[0].ID
	keyed := []string{"words"}
	if conversation.KeyedAttachmentSend {
		keyed = append(keyed, "shot")
	} else if got := chat.scalar(t, "SELECT t3_message_id || '|' || refused FROM landing WHERE owner_message='shot'"); strings.HasSuffix(got, "|") == false || got == "|" {
		t.Errorf("the picture message did not land on the installed T3: %q", got)
	}
	for _, key := range keyed {
		want := "message:mcp:client%3Alab:thread-send:jevons-pad-" + device + "-" + key
		if got := chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='"+key+"'"); got != want {
			t.Errorf("%s landed as %q, want %q", key, got, want)
		}
	}
}
