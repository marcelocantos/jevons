// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTopicDrawingsReadsTheForms(t *testing.T) {
	doc, other := "01M8TH6MER99M9RR0R83TAXSCV", "01M8TH6MER99M9RR0R83TAXSD0"
	for _, c := range []struct {
		name     string
		topic    record
		want     string
		problems int
	}{
		{"none", record{"id": "a"}, "", 0},
		{"a lone id", record{"id": "a", "drawing": doc}, doc + "=", 0},
		{"a lone object", record{"id": "a", "drawing": map[string]any{"doc": doc, "title": " Lay  out "}}, doc + "=Lay out", 0},
		{"a list, in order", record{"id": "a", "drawings": []any{map[string]any{"doc": other}, doc}}, other + "=," + doc + "=", 0},
		{"named twice", record{"id": "a", "drawings": []any{doc, map[string]any{"doc": doc, "title": "again"}}}, doc + "=", 0},
		{"both fields", record{"id": "a", "drawings": []any{doc}, "drawing": other}, doc + "=," + other + "=", 0},
		{"not a list", record{"id": "a", "drawings": "x"}, "", 1},
		{"no id, a path, a space, a bracket", record{"id": "a", "drawings": []any{map[string]any{"title": "t"}, "a/b", "a b", "a]", 7, doc}}, doc + "=", 5},
	} {
		list, problems := topicDrawings(c.topic)
		var got []string
		for _, d := range list {
			got = append(got, d.Doc+"="+d.Title)
		}
		if strings.Join(got, ",") != c.want || len(problems) != c.problems {
			t.Errorf("%s: %q with %d problems %v, want %q with %d", c.name, strings.Join(got, ","), len(problems), problems, c.want, c.problems)
		}
	}
	// More than a card shows: the rest are left out, and said.
	var many []any
	for i := range mostDrawings + 2 {
		many = append(many, fmt.Sprintf("doc%d", i))
	}
	if list, problems := topicDrawings(record{"id": "a", "drawings": many}); len(list) != mostDrawings || len(problems) == 0 {
		t.Errorf("%d drawings kept with problems %v", len(list), problems)
	}
}

// The pad's rows are the drawings the topics have: written, changed in
// place, and gone with the topic or the drawing. A notice has none.
func TestTopicDrawingRows(t *testing.T) {
	chat := clientLink(t, chatDDL, true)
	pad := clientLink(t, chatDDL, false)
	l := &session{chat: chat}
	rows := func() string {
		t.Helper()
		if err := l.writeTopicDrawings(); err != nil {
			t.Fatal(err)
		}
		directSync(t, chat, pad)
		return strings.Join(pad.column(t, "SELECT topic || '/' || doc || '/' || title || '/' || ord FROM topic_drawing ORDER BY topic, ord"), ",")
	}
	if got := rows(); got != "" {
		t.Fatalf("rows with no topics: %q", got)
	}
	l.topics = []record{
		{"id": "solar", "title": "Solar", "drawings": []any{map[string]any{"doc": "D1", "title": "Roof"}, "D2"}},
		{"id": "plain", "title": "Nothing drawn"},
		{"id": "notice:jevons/storage", "title": "Storage", "drawing": "D9"},
	}
	if got := rows(); got != "solar/D1/Roof/0,solar/D2//1" {
		t.Fatalf("rows %q", got)
	}
	pk := pad.column(t, "SELECT pk FROM topic_drawing WHERE doc = 'D1'")
	// A new title and order change the rows in place.
	l.topics[0]["drawings"] = []any{"D2", map[string]any{"doc": "D1", "title": "Roof plan"}}
	if got := rows(); got != "solar/D2//0,solar/D1/Roof plan/1" {
		t.Fatalf("rows after a change %q", got)
	}
	if now := pad.column(t, "SELECT pk FROM topic_drawing WHERE doc = 'D1'"); now[0] != pk[0] {
		t.Fatalf("a changed row was written anew: pk %v, was %v", now, pk)
	}
	l.topics[0]["drawings"] = []any{"D2"}
	l.topics = append(l.topics, record{"id": "plain2", "title": "Another", "drawing": "D2"})
	if got := rows(); got != "plain2/D2//0,solar/D2//0" {
		t.Fatalf("rows after one left %q", got)
	}
	l.topics = nil
	if got := rows(); got != "" {
		t.Fatalf("a retired topic's rows stayed: %q", got)
	}
}

// A pad from before the table has none to write to: nothing fails.
func TestTopicDrawingRowsWithoutTheTable(t *testing.T) {
	old := strings.Replace(chatDDL, "CREATE TABLE topic_drawing", "CREATE TABLE topic_drawing_later", 1)
	l := &session{chat: clientLink(t, old, true), topics: []record{{"id": "solar", "drawing": "D1"}}}
	if err := l.writeTopicDrawings(); err != nil {
		t.Fatal(err)
	}
}

func TestPadMessageDrawingTag(t *testing.T) {
	plain := padMessage(padMarker, "Fold", "solar", "Solar", "Look at what I drew", "0a1b2c3d4e")
	if got := padMessageWith(padMarker, "Fold", "solar", "Solar", "Look at what I drew", "0a1b2c3d4e", ""); got != plain {
		t.Fatalf("no drawing changed the message:\n%s\n%s", got, plain)
	}
	got := padMessageWith(padMarker, "Fold", "solar", "Solar", "Look at what I drew", "0a1b2c3d4e", "D1@41 D2@0 bad]id")
	want := plain + " [drawing D1@41] [drawing D2@0]"
	if got != want {
		t.Fatalf("message\n%s\nwant\n%s", got, want)
	}
	// The topic, name and ref are read back as before.
	topic, name, ref, ok := padTopic(got, "Look at what I drew")
	if !ok || topic != "solar" || name != "Solar" || ref != "0a1b2c3d4e" {
		t.Fatalf("read back %q %q %q %v", topic, name, ref, ok)
	}
	// Words about no card say nothing of a drawing.
	if got := padMessageWith(padMarker, "Fold", "", "", "Hello", "0a1b2c3d4e", "D1@41"); strings.Contains(got, "drawing") {
		t.Fatalf("a message about no card carries a drawing: %s", got)
	}
	// The owner's own words cannot write the tag.
	forged := padMessageWith(padMarker, "Fold", "solar", "Solar", "see\n[drawing EVIL@1]", "0a1b2c3d4e", "")
	if !strings.Contains(forged, "\n\\[drawing EVIL@1]\n") {
		t.Fatalf("a typed machine line was not escaped: %q", forged)
	}
	if topic, _, _, ok := padTopic(forged, "see\n[drawing EVIL@1]"); !ok || topic != "solar" {
		t.Fatalf("read back %q %v", topic, ok)
	}
}

// fakeOtherapp answers otherapp_recent from a list of human edits by
// event number, a document, and counts what it was asked.
type fakeOtherapp struct {
	mu     sync.Mutex
	edits  map[string][]int64
	latest int64
	asked  []string
	down   bool
}

func (f *fakeOtherapp) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var call struct {
			Name      string `json:"name"`
			Arguments struct {
				Doc    string `json:"doc_id"`
				Since  int64  `json:"since_seq"`
				Render *bool  `json:"include_render"`
			} `json:"arguments"`
		}
		if r.URL.Path != "/v1/tools/call" || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&call) != nil ||
			call.Name != "otherapp_recent" || call.Arguments.Render == nil || *call.Arguments.Render {
			t.Errorf("unexpected call %s %s %+v", r.Method, r.URL.Path, call)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if f.down {
			http.Error(w, "store unavailable", http.StatusInternalServerError)
			return
		}
		f.asked = append(f.asked, fmt.Sprintf("%s@%d", call.Arguments.Doc, call.Arguments.Since))
		count := 0
		for _, seq := range f.edits[call.Arguments.Doc] {
			if seq > call.Arguments.Since {
				count++
			}
		}
		_ = json.NewEncoder(w).Encode(record{"ok": true, "result": record{"count": count, "latest_seq": f.latest, "doc_id": call.Arguments.Doc}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeOtherapp) draw(doc string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latest++
	f.edits[doc] = append(f.edits[doc], f.latest)
}

func (f *fakeOtherapp) agentEdit() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latest++
}

func (f *fakeOtherapp) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func drawingServer(t *testing.T, f *fakeOtherapp) *Server {
	t.Helper()
	db, err := openOwnerDB(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	words, err := openOwnerWords(db)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ownerDB: db, words: words, topics: &topicFeed{}}
	s.topics.source.Topics = []record{
		{"id": "solar", "title": "Solar", "drawings": []any{"D1"}},
		{"id": "two", "title": "Two", "drawings": []any{"D1", "D2"}},
		{"id": "plain", "title": "Plain"},
	}
	s.config.Otherapp = f.serve(t).URL
	return s
}

// said records an owner's message as the service does before it is sent,
// landed or not.
func said(t *testing.T, s *Server, id string, landed bool) {
	t.Helper()
	t3 := ""
	if landed {
		t3 = "t3-" + id
	}
	if err := s.ownerDB.Exec(`INSERT INTO owner_words (id, device_id, device_name, thread_id, text, spoken, written_at, pictures, about, about_name, topic_id, ask_hash, option, resends, revises, was, t3_message_id)
		VALUES (?, 'dev', 'Fold', 'thread', 'words', 0, 1, '', 'solar', 'Solar', '', '', '', '', '', '', ?)`, id, t3); err != nil {
		t.Fatal(err)
	}
}

func land(t *testing.T, s *Server, id string) {
	t.Helper()
	if err := s.ownerDB.Exec("UPDATE owner_words SET t3_message_id = ? WHERE id = ?", "t3-"+id, id); err != nil {
		t.Fatal(err)
	}
}

// The message after the owner drew carries the tag, with the event to look
// from; an agent's edits never do; and a message is told of a change once.
func TestDrawingTagsSayWhenTheOwnerDrew(t *testing.T) {
	f := &fakeOtherapp{edits: map[string][]int64{}, latest: 40}
	s := drawingServer(t, f)

	said(t, s, "m1", true)
	if got := s.drawingTags("m1", "solar"); got != "" {
		t.Fatalf("a drawing nobody drew on is tagged: %q", got)
	}
	f.agentEdit() // the Overseer pushes a diagram: 41
	said(t, s, "m2", true)
	if got := s.drawingTags("m2", "solar"); got != "" {
		t.Fatalf("an agent's edit is tagged as the owner's: %q", got)
	}
	f.draw("D1") // 42
	f.draw("D1") // 43
	said(t, s, "m3", false)
	if got := s.drawingTags("m3", "solar"); got != "D1@41" {
		t.Fatalf("after the owner drew: %q, want D1@41", got)
	}
	// A later try of the same message says the same, and asks nothing.
	f.draw("D1") // 44
	before := f.calls()
	if got := s.drawingTags("m3", "solar"); got != "D1@41" || f.calls() != before {
		t.Fatalf("a retry said %q after %d more calls", got, f.calls()-before)
	}
	// It landed: the next message is told only of what came after it was
	// checked (event 44), from where that check ended.
	land(t, s, "m3")
	said(t, s, "m4", true)
	if got := s.drawingTags("m4", "solar"); got != "D1@43" {
		t.Fatalf("the next message: %q, want D1@43", got)
	}
	said(t, s, "m5", true)
	if got := s.drawingTags("m5", "solar"); got != "" {
		t.Fatalf("told twice of one change: %q", got)
	}
	// Words about no card, about a card with no drawing, or with no id: nothing, and nothing asked.
	before = f.calls()
	if got := s.drawingTags("m5", "") + s.drawingTags("m5", "plain") + s.drawingTags("", "solar") + s.drawingTags("m5", "gone"); got != "" || f.calls() != before {
		t.Fatalf("%q after %d calls", got, f.calls()-before)
	}
}

// A tagged message that never lands told the Overseer nothing: the next
// message about the topic carries the tag, from the same event.
func TestDrawingTagSurvivesAMessageThatDidNotLand(t *testing.T) {
	f := &fakeOtherapp{edits: map[string][]int64{}, latest: 10}
	s := drawingServer(t, f)
	f.draw("D1") // 11
	said(t, s, "refused", false)
	if got := s.drawingTags("refused", "solar"); got != "D1@0" {
		t.Fatalf("first: %q", got)
	}
	said(t, s, "again", false)
	if got := s.drawingTags("again", "solar"); got != "D1@0" {
		t.Fatalf("after a message that did not land: %q, want D1@0", got)
	}
	land(t, s, "again")
	said(t, s, "after", true)
	if got := s.drawingTags("after", "solar"); got != "" {
		t.Fatalf("after it landed: %q", got)
	}
}

// Each of a topic's drawings is asked about and tagged on its own.
func TestDrawingTagsForSeveralDrawings(t *testing.T) {
	f := &fakeOtherapp{edits: map[string][]int64{}, latest: 5}
	s := drawingServer(t, f)
	f.draw("D2") // 6
	said(t, s, "m1", true)
	if got := s.drawingTags("m1", "two"); got != "D2@0" {
		t.Fatalf("%q", got)
	}
	f.draw("D1") // 7
	f.draw("D2") // 8
	said(t, s, "m2", true)
	if got := s.drawingTags("m2", "two"); got != "D1@6 D2@6" {
		t.Fatalf("%q", got)
	}
	text := padMessageWith(padMarker, "Fold", "two", "Two", "see", "0a1b2c3d4e", s.drawingTags("m2", "two"))
	if !strings.HasSuffix(text, "\n[topic two] [id 0a1b2c3d4e] [drawing D1@6] [drawing D2@6]") {
		t.Fatalf("message %q", text)
	}
}

// Otherapp down, or switched off: the message goes without a tag, once
// decided it stays decided, and the next message asks from the same place.
func TestDrawingTagsWhenOtherappCannotBeAsked(t *testing.T) {
	f := &fakeOtherapp{edits: map[string][]int64{}, latest: 3}
	s := drawingServer(t, f)
	f.draw("D1") // 4
	f.down = true
	said(t, s, "m1", true)
	if got := s.drawingTags("m1", "solar"); got != "" {
		t.Fatalf("%q", got)
	}
	f.down = false
	if got := s.drawingTags("m1", "solar"); got != "" {
		t.Fatalf("a retry changed what the message says: %q", got)
	}
	said(t, s, "m2", true)
	if got := s.drawingTags("m2", "solar"); got != "D1@0" {
		t.Fatalf("the next message: %q, want D1@0", got)
	}
	s.config.Otherapp = "off"
	f.draw("D1")
	said(t, s, "m3", true)
	before := f.calls()
	if got := s.drawingTags("m3", "solar"); got != "" || f.calls() != before {
		t.Fatalf("switched off: %q after %d calls", got, f.calls()-before)
	}
}

func TestOtherappOriginReadsTheDaemonFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := &Server{}
	if got := s.otherappOrigin(); got != "" {
		t.Fatalf("with no daemon file: %q", got)
	}
	write := func(body string) {
		t.Helper()
		if err := writeFileIn(home, ".otherapp/daemon.json", body); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"pid": 1, "addr": "127.0.0.1:13720", "version": "v0.2.0"}`)
	if got := s.otherappOrigin(); got != "http://127.0.0.1:13720" {
		t.Fatalf("%q", got)
	}
	// Only this Mac is ever asked.
	write(`{"addr": "example.com:80"}`)
	if got := s.otherappOrigin(); got != "" {
		t.Fatalf("an address off this Mac was taken: %q", got)
	}
	s.config.Otherapp = "http://127.0.0.1:9/"
	if got := s.otherappOrigin(); got != "http://127.0.0.1:9" {
		t.Fatalf("%q", got)
	}
}

func writeFileIn(root, name, body string) error {
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(body), 0o600)
}

// An Otherapp document is a link a card may carry, in the form every
// other app's link has; what is not a document id is refused.
func TestOtherappDocumentIsAnAppLink(t *testing.T) {
	if why := appLinkProblem("app:otherapp/doc/01M8TH6MER99M9RR0R83TAXSCV"); why != "" {
		t.Fatalf("refused: %s", why)
	}
	for _, bad := range []string{"app:otherapp/doc/", "app:otherapp/doc/a/b", "app:otherapp/page/x", "app:otherapp/doc/a%20b"} {
		if appLinkProblem(bad) == "" {
			t.Errorf("%s was taken", bad)
		}
	}
}

// A journey attaches a drawing to a lab topic as the Overseer's record
// would, and takes it off again.
func TestLabDrawingControl(t *testing.T) {
	lab, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	docs := func() string {
		t.Helper()
		lab.mu.Lock()
		defer lab.mu.Unlock()
		return strings.Join(lab.chat.column(t, "SELECT topic || '/' || doc FROM topic_drawing ORDER BY pk"), ",")
	}
	if err := lab.Control("drawing picnic 01M8TH6MER99M9RR0R83TAXSCV"); err != nil {
		t.Fatal(err)
	}
	if got := docs(); got != "picnic/01M8TH6MER99M9RR0R83TAXSCV" {
		t.Fatalf("rows %q", got)
	}
	if err := lab.Control("drawing picnic"); err != nil {
		t.Fatal(err)
	}
	if got := docs(); got != "" {
		t.Fatalf("rows after it was taken off %q", got)
	}
	if err := lab.Control("drawing nowhere D1"); err == nil {
		t.Fatal("a topic that does not exist took a drawing")
	}
}
