// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A link that opens another app at one thing in it (the owner, 2026-12-25,
// of a card's link to mail.google.com: "takes me to the web app ... can it
// be for that specific draft to be opened"). docs/design/app-links.md.
//
// An agent writes one address for every device, as a topic link's url or a
// Markdown link's target in a reply:
//
//	app:gmail/thread/1a2b3c4d5e6f7a8b
//
// app, then the kind of thing, then its id: ids only, never an account or a
// credential. The pad that is tapped decides what it comes to (applink.luau):
// the app's own link where the app takes one from another app, else the same
// thing on the web. Whose account an app's links open in is this service's to
// say (app_accounts in jevons.json), and goes to the pads in
// topic_source.links, beside where Markdown paths open.
//
// One address starts an app instead of opening a thing in it:
//
//	app:launch/app/kite-rally-dev
//
// The name is one listed in the topics file's own links.launch, which says
// what starts the app on each kind of device (launchApps below). That list
// is data the clerk writes and the pads are sent, so an app is added with
// no new build of anything.
//
// appLinkKinds is what each app takes, and the shape of each kind's id. It
// must agree with APPS in applink.luau and APP_LINKS in the clerk's
// record.cjs; a kind here that the pad does not know is a link that says so
// when tapped. A file that owns another app's links adds its kinds in an
// init (appLinkKinds["name"] = ...), as its pad module does with
// applink.register.

const appLinkScheme = "app:"

var appLinkKinds = map[string]map[string]*regexp.Regexp{
	// A conversation by the Gmail API's thread id: 64 bits in hex.
	"gmail": {"thread": regexp.MustCompile(`^[0-9a-fA-F]{1,16}$`)},
	// An app to start, by the name it is listed under (launchApps).
	"launch": {"app": launchName},
}

// appLinkNotes is what to write instead of a kind an app has no way to
// open, by app and kind.
var appLinkNotes = map[string]map[string]string{
	"gmail": {
		"drafts":  "Gmail's app lets no other app open a folder; link the draft's own thread, app:gmail/thread/<threadId>",
		"inbox":   "Gmail's app lets no other app open a folder; link a thread, app:gmail/thread/<threadId>",
		"label":   "Gmail's app lets no other app open a folder; link a thread, app:gmail/thread/<threadId>",
		"draft":   "Gmail's app opens a draft by the thread it is in; write app:gmail/thread/<threadId>",
		"message": "Gmail's app opens a message by the thread it is in; write app:gmail/thread/<threadId>",
	},
}

// launchName is a name an app is listed under: what an address can carry.
var launchName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

const launchLinkPrefix = appLinkScheme + "launch/app/"

// What starts an app: on Android its package (and, after a slash, one
// activity of it, for an app with more than one a launcher shows); on an
// iPad or iPhone a link in a scheme of the app's own.
var (
	launchPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+(/[A-Za-z.][A-Za-z0-9_.$]*)?$`)
	launchIOSLink = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):[^\s[:cntrl:]]*$`)
	notAnAppLink  = map[string]bool{"http": true, "https": true, "file": true, "javascript": true, "data": true, "tel": true, "sms": true, "mailto": true, "intent": true, "app": true}
)

// launchApps reads the list of apps a link may start, the topics file's
// links.launch:
//
//	"links": {"launch": {"kite-rally-dev": {"name": "Kite Rally Dev", "android": "com.squz.kiterally.dev"}}}
//
// name is what the owner reads; android and ios are as above, and an entry
// has at least one of them. An entry that is not that is taken out of links
// (a pad is sent only what it can use) and named in problems, as is each
// topic's link to an app that is not listed: the pad that is tapped says so,
// which is late for the owner to find out.
func launchApps(links record, topics []record) (problems []string) {
	listed := map[string]bool{}
	switch raw := links["launch"].(type) {
	case nil:
	case map[string]any:
		names := make([]string, 0, len(raw))
		for name := range raw {
			names = append(names, name)
		}
		sort.Strings(names)
		kept := record{}
		for _, name := range names {
			if why := launchEntryProblem(name, raw[name]); why != "" {
				problems = append(problems, "links.launch: "+logSafeWord(name)+" "+why)
				continue
			}
			kept[name] = raw[name]
			listed[name] = true
		}
		links["launch"] = kept
	default:
		problems = append(problems, "links.launch is not an object of apps by name")
		delete(links, "launch")
	}
	for _, topic := range topics {
		id, _ := topic["id"].(string)
		kept, _ := topic["links"].([]record)
		for i, link := range kept {
			url, _ := link["url"].(string)
			if name, ok := strings.CutPrefix(url, launchLinkPrefix); ok && !listed[name] {
				problems = append(problems, fmt.Sprintf("%s: links[%d] starts an app that links.launch does not list: %s", id, i, logSafeWord(name)))
			}
		}
	}
	return problems
}

func launchEntryProblem(name string, raw any) string {
	if !launchName.MatchString(name) {
		return "is not a name an address can carry (lower-case letters, digits and dashes)"
	}
	entry, ok := raw.(map[string]any)
	if !ok {
		return "is not an object"
	}
	title, _ := entry["name"].(string)
	if strings.TrimSpace(title) == "" || len(title) > 60 || strings.ContainsFunc(title, func(r rune) bool { return r < ' ' }) {
		return "has no name the owner can read (name: up to 60 characters)"
	}
	android, hasAndroid := entry["android"]
	ios, hasIOS := entry["ios"]
	if !hasAndroid && !hasIOS {
		return "has nothing that starts it (android: a package; ios: a link in the app's own scheme)"
	}
	if hasAndroid {
		if pkg, _ := android.(string); len(pkg) > 200 || !launchPackage.MatchString(pkg) {
			return "has an android that is not a package (or package/activity)"
		}
	}
	if hasIOS {
		link, _ := ios.(string)
		m := launchIOSLink.FindStringSubmatch(link)
		if m == nil || len(link) > 200 || notAnAppLink[strings.ToLower(m[1])] {
			return "has an ios that is not a link in a scheme of the app's own"
		}
	}
	return ""
}

func isAppLink(raw string) bool {
	return strings.HasPrefix(raw, appLinkScheme)
}

// appLinkProblem is why raw is not an app link a pad can open, in words that
// never repeat any of raw, or "" when it is one.
func appLinkProblem(raw string) string {
	if strings.ContainsAny(raw, " \t\r\n") {
		return "it has a space in it"
	}
	parts := strings.Split(strings.TrimPrefix(raw, appLinkScheme), "/")
	kinds := appLinkKinds[parts[0]]
	if kinds == nil {
		return "no such app; this service knows " + strings.Join(appLinkApps(), ", ")
	}
	kind := ""
	if len(parts) > 1 {
		kind = parts[1]
	}
	shape := kinds[kind]
	if shape == nil {
		if note := appLinkNotes[parts[0]][kind]; note != "" {
			return note
		}
		var known []string
		for k := range kinds {
			known = append(known, "app:"+parts[0]+"/"+k+"/<id>")
		}
		sort.Strings(known)
		return "that app has no such kind of link; write " + strings.Join(known, " or ")
	}
	if len(parts) != 3 || !shape.MatchString(parts[2]) {
		return "its id is not one that kind takes"
	}
	return ""
}

func appLinkApps() []string {
	var apps []string
	for app := range appLinkKinds {
		apps = append(apps, app)
	}
	sort.Strings(apps)
	return apps
}

// appAccount is one app's entry in links' "apps".
type appAccount struct {
	Account string `json:"account"`
}

// accountShape is an address a mail account is known by: something, an at
// sign, a host with a dot; nothing a URL would read differently.
var accountShape = regexp.MustCompile(`^[^\s@/?#&%]+@[^\s@/?#&%]+\.[^\s@/?#&%]+$`)

// appAccounts is links' "apps" entry from the configuration: whose account
// each known app's links open in. An app this service does not know, or an
// account that is not an address, is left out and named in problems (the
// app only, never the account).
func appAccounts(configured map[string]string) (apps map[string]appAccount, problems []string) {
	names := make([]string, 0, len(configured))
	for app := range configured {
		names = append(names, app)
	}
	sort.Strings(names)
	for _, app := range names {
		account := strings.TrimSpace(configured[app])
		switch {
		case appLinkKinds[app] == nil:
			problems = append(problems, "app_accounts names an app this service does not know: "+logSafeWord(app))
		case !accountShape.MatchString(account):
			problems = append(problems, "app_accounts."+app+" is not an account's address")
		default:
			if apps == nil {
				apps = map[string]appAccount{}
			}
			apps[app] = appAccount{Account: account}
		}
	}
	return apps, problems
}

// logSafeWord is a configuration key as a log line may carry it: letters,
// digits and dashes, and not much of it.
func logSafeWord(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 24 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
