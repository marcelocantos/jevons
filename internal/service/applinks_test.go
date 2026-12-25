// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A topic's link may name a thing in another app. One a pad can open is kept
// as written; one it cannot is dropped, and the reason says what to write
// instead (the owner's card linked Gmail's drafts folder, which no app but
// Google's own can open).
func TestTopicLinksTakeAppLinks(t *testing.T) {
	topic := record{"id": "clientapp", "links": []any{
		record{"label": "Open the draft", "url": "app:gmail/thread/1a2b3c4d5e6f7a8b"},
		record{"label": "Drafts", "url": "app:gmail/drafts"},
		record{"label": "A draft by its own id", "url": "app:gmail/draft/r9039029738826687743"},
		record{"label": "Not hex", "url": "app:gmail/thread/not-a-thread"},
		record{"label": "Too much", "url": "app:gmail/thread/1a2b3c4d5e6f7a8b/more"},
		record{"label": "Another app", "url": "app:maps/place/somewhere"},
		record{"label": "Opens by itself", "url": "app:gmail/thread/1a2b3c4d5e6f7a8b", "open": true},
		record{"label": "The page", "url": "https://example.com/report"},
	}}
	text := strings.Join(prepareTopicLinks(topic), "\n")
	for _, want := range []string{
		"clientapp: links[1] is not an app link a pad can open (Gmail's app lets no other app open a folder; link the draft's own thread, app:gmail/thread/<threadId>)",
		"clientapp: links[2] is not an app link a pad can open (Gmail's app opens a draft by the thread it is in; write app:gmail/thread/<threadId>)",
		"clientapp: links[3] is not an app link a pad can open (its id is not one that kind takes)",
		"clientapp: links[4] is not an app link a pad can open (its id is not one that kind takes)",
		"clientapp: links[5] is not an app link a pad can open (no such app; this service knows gmail, launch, otherapp)",
		"clientapp: links[6] cannot open on selection",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	// A reason never repeats the link.
	if strings.Contains(text, "r9039029738826687743") || strings.Contains(text, "somewhere") {
		t.Errorf("a refusal repeats a link:\n%s", text)
	}
	links, _ := topic["links"].([]record)
	if len(links) != 2 || links[0]["url"] != "app:gmail/thread/1a2b3c4d5e6f7a8b" || links[0]["label"] != "Open the draft" || links[1]["url"] != "https://example.com/report" {
		t.Fatalf("kept %+v", links)
	}
	// An app link is a link: a finished topic with only that one has its result.
	done := record{"id": "sent", "state": "result_ready", "links": []any{record{"label": "Open it", "url": "app:gmail/thread/1a2a"}}}
	if problems := prepareTopicLinks(done); len(problems) != 0 {
		t.Fatal(problems)
	}
	if err := CheckTopics([]record{done}); err != nil {
		t.Fatal(err)
	}
}

func TestAppAccountsFromTheConfiguration(t *testing.T) {
	apps, problems := appAccounts(map[string]string{
		"gmail":      " owner@example.com ",
		"carrier-pg": "owner@example.com",
	})
	if len(apps) != 1 || apps["gmail"].Account != "owner@example.com" {
		t.Fatalf("apps %+v", apps)
	}
	if len(problems) != 1 || problems[0] != "app_accounts names an app this service does not know: carrier-pg" {
		t.Fatalf("problems %q", problems)
	}
	for _, bad := range []string{"", "owner", "owner@host", "owner@example.com/x", "a b@example.com", "owner@example.com?x=1", "o%40x@example.com"} {
		apps, problems := appAccounts(map[string]string{"gmail": bad})
		if len(apps) != 0 || len(problems) != 1 || problems[0] != "app_accounts.gmail is not an account's address" {
			t.Errorf("%q: apps %+v problems %q", bad, apps, problems)
		}
	}
	if apps, problems := appAccounts(nil); apps != nil || problems != nil {
		t.Fatalf("none configured: %+v %q", apps, problems)
	}
}

// The account reaches the pad in topic_source.links, beside whatever the
// topics file itself says there, and a feed with none sends none.
func TestAppAccountsReachThePad(t *testing.T) {
	master, err := openLink(filepath.Join(t.TempDir(), "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer master.close()
	pad := clientLink(t, chatDDL, false)
	apps, _ := appAccounts(map[string]string{"gmail": "owner@example.com"})
	f := &topicFeed{source: topicFile{
		Topics: []record{{"id": "a", "title": "A", "links": []record{{"label": "Open the draft", "url": "app:gmail/thread/1a2b3c4d5e6f7a8b"}}}},
		Links:  record{"other": "kept"},
	}, revision: 1, apps: apps}
	l := &session{chat: master, feed: f}
	read := func() (string, string) {
		t.Helper()
		if err := l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		directSync(t, l.chat, pad)
		return pad.scalar(t, "SELECT links FROM topic_source WHERE pk = 1"), pad.scalar(t, "SELECT links FROM topic WHERE id = 'a'")
	}
	source, topic := read()
	var got struct {
		Apps  map[string]appAccount
		Other string
	}
	if err := json.Unmarshal([]byte(source), &got); err != nil {
		t.Fatal(source)
	}
	if got.Apps["gmail"].Account != "owner@example.com" || got.Other != "kept" {
		t.Fatalf("topic_source.links %s", source)
	}
	if topic != `[{"label":"Open the draft","url":"app:gmail/thread/1a2b3c4d5e6f7a8b"}]` {
		t.Fatalf("topic.links %s", topic)
	}
	f.mu.Lock()
	f.apps = nil
	f.revision++
	f.mu.Unlock()
	if source, _ := read(); strings.Contains(source, "apps") || !strings.Contains(source, "kept") {
		t.Fatalf("no account configured: %s", source)
	}
}

// A link may start an app by the name it is listed under (the owner,
// 2026-12-25, of a try card for a game: "[Is there a] facility that lets me
// start an app while the card is open, or from the card?"). The list is the
// topics file's own links.launch; what is not an app to start is taken out
// before a pad sees it, and a link to an app nobody listed is named.
func TestLaunchLinksAndTheAppsTheyStart(t *testing.T) {
	topic := record{"id": "game", "links": []any{
		record{"label": "Open Kite Rally Dev", "url": "app:launch/app/kite-rally-dev"},
		record{"label": "Open nobody", "url": "app:launch/app/nobody"},
		record{"label": "By its package", "url": "app:launch/app/com.squz.kiterally.dev"},
		record{"label": "No name", "url": "app:launch/app"},
		record{"label": "Another kind", "url": "app:launch/package/kite-rally-dev"},
	}}
	text := strings.Join(prepareTopicLinks(topic), "\n")
	for _, want := range []string{
		"game: links[2] is not an app link a pad can open (its id is not one that kind takes)",
		"game: links[3] is not an app link a pad can open (its id is not one that kind takes)",
		"game: links[4] is not an app link a pad can open (that app has no such kind of link; write app:launch/app/<id>)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if kept, _ := topic["links"].([]record); len(kept) != 2 {
		t.Fatalf("kept %+v", kept)
	}
	var links record
	if err := json.Unmarshal([]byte(`{"other": "kept", "launch": {
		"kite-rally-dev": {"name": "Kite Rally Dev", "android": "com.squz.kiterally.dev"},
		"two-doors": {"name": "Two Doors", "android": "com.example.doors/.Front", "ios": "twodoors://"},
		"ipad-only": {"name": "Pad Only", "ios": "padonly:start"},
		"Shouting": {"name": "Shouting", "android": "com.example.shout"},
		"a-string": "com.example.string",
		"no-name": {"android": "com.example.noname"},
		"no-way-in": {"name": "No Way In"},
		"not-a-package": {"name": "Spaces", "android": "not a package"},
		"one-word": {"name": "One Word", "android": "package"},
		"a-web-page": {"name": "Web", "ios": "https://example.com/"},
		"a-system-link": {"name": "Phone", "ios": "tel:000"}
	}}`), &links); err != nil {
		t.Fatal(err)
	}
	problems := strings.Join(launchApps(links, []record{topic}), "\n")
	for _, want := range []string{
		"links.launch: Shouting is not a name an address can carry",
		"links.launch: a-string is not an object",
		"links.launch: no-name has no name the owner can read",
		"links.launch: no-way-in has nothing that starts it",
		"links.launch: not-a-package has an android that is not a package",
		"links.launch: one-word has an android that is not a package",
		"links.launch: a-web-page has an ios that is not a link in a scheme of the app's own",
		"links.launch: a-system-link has an ios that is not a link in a scheme of the app's own",
		"game: links[1] starts an app that links.launch does not list: nobody",
	} {
		if !strings.Contains(problems, want) {
			t.Errorf("missing %q in:\n%s", want, problems)
		}
	}
	if strings.Count(problems, "\n") != 8 {
		t.Errorf("problems:\n%s", problems)
	}
	kept, _ := links["launch"].(record)
	if len(kept) != 3 || kept["kite-rally-dev"] == nil || kept["two-doors"] == nil || kept["ipad-only"] == nil || links["other"] != "kept" {
		t.Fatalf("kept %+v", links)
	}
	// A file with no list has none, and is left as it was; a list that is
	// not one is taken out.
	if problems := launchApps(nil, nil); problems != nil {
		t.Fatal(problems)
	}
	wrong := record{"launch": []any{"kite-rally-dev"}}
	if problems := launchApps(wrong, nil); len(problems) != 1 || wrong["launch"] != nil {
		t.Fatalf("%q %+v", problems, wrong)
	}
}

// The list reaches the pad in topic_source.links as the topics file gave it,
// without the entries no pad could use, and the clerk's check of the file
// passes with them named.
func TestLaunchAppsReachThePadFromTheTopicsFile(t *testing.T) {
	const text = `{"topics": [{"id": "game", "title": "Try the game", "state": "in_progress",
		"links": [{"label": "Open Kite Rally Dev", "url": "app:launch/app/kite-rally-dev"}]}],
		"links": {"launch": {"kite-rally-dev": {"name": "Kite Rally Dev", "android": "com.squz.kiterally.dev"}, "broken": {"name": "Broken"}}}}`
	path := filepath.Join(t.TempDir(), "topics.json")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckTopicFile(path); err != nil {
		t.Fatal(err)
	}
	var file topicFile
	if err := json.Unmarshal([]byte(text), &file); err != nil {
		t.Fatal(err)
	}
	for _, topic := range file.Topics {
		prepareTopicLinks(topic)
	}
	if problems := launchApps(file.Links, file.Topics); len(problems) != 1 {
		t.Fatal(problems)
	}
	master, err := openLink(filepath.Join(t.TempDir(), "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer master.close()
	pad := clientLink(t, chatDDL, false)
	l := &session{chat: master, feed: &topicFeed{source: file, revision: 1}}
	if err := l.projectTopics(); err != nil {
		t.Fatal(err)
	}
	directSync(t, l.chat, pad)
	if got := pad.scalar(t, "SELECT links FROM topic_source WHERE pk = 1"); got != `{"launch":{"kite-rally-dev":{"android":"com.squz.kiterally.dev","name":"Kite Rally Dev"}}}` {
		t.Fatalf("topic_source.links %s", got)
	}
	if got := pad.scalar(t, "SELECT links FROM topic WHERE id = 'game'"); got != `[{"label":"Open Kite Rally Dev","url":"app:launch/app/kite-rally-dev"}]` {
		t.Fatalf("topic.links %s", got)
	}
}
