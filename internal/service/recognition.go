// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/marcelocantos/jevons/internal/voice"
)

// What the recogniser is told to expect when the owner dictates, relayed or
// direct (owner, 2026-12-13 and 2026-12-14): the words the owner uses that a
// recogniser gets wrong, and the topic they have selected. Measured on
// Soniox (cv 3803), the glossary took word error from 10.6% to 3.0% and
// names right from 23 to 40 of 41.
//
// Only text the system authored, or vetted as boring, ever leaves for a
// provider; free-form owner or agent text never does (the Overseer,
// 2026-12-14, after a security review found the owner's recent words
// carrying 2FA codes, keys and passwords past every masker). Authored: the
// standing terms and the built-in glossary and corrections, which are in
// this source and reviewed with it. Vetted: every other term (the
// service's own files) and each topic field sent, whole or not at all, by
// voice.Boring. A learned term is one substituted word, and only after the
// same word has been corrected twice. Agent replies contribute single
// corroborated names, never their prose. The owner's messages and topic
// detail are never included.

// standingTerms are the names the recogniser is always told to spell right.
var standingTerms = []string{"Jevons", "T3 Code", "Luau", "Soniox"}

// The glossary and the heard-to-written corrections the service starts
// with. A file of the same name in the service's directory replaces each,
// so the list can grow without a release.
var (
	//go:embed recognition-glossary.json
	defaultGlossary []byte
	//go:embed recognition-replacements.json
	defaultReplacements []byte
)

const (
	glossaryFile     = "recognition-glossary.json"
	replacementsFile = "recognition-replacements.json"
	// maxTopicOptions is the most of a topic's options whose labels are
	// looked at.
	maxTopicOptions = 8
	// maxRecentReplies is how many completed assistant turns are looked at.
	// A turn that contributes nothing does not use a slot. A turn tainted
	// by the owner's question before it still does, and contributes nothing,
	// so an old reply cannot slide in behind a run of tainted ones.
	maxRecentReplies = 8
	// minReplyUses is how many of those replies must contain a word before
	// it is a term, unless the word is already in a system-authored source.
	minReplyUses  = 2
	maxReplyTerms = 24
)

// A Replacement is a word the recogniser writes wrongly and how it is
// written: applied to the finished words on the device (voice.luau).
type Replacement struct {
	Heard   []string `json:"heard"`
	Written string   `json:"written"`
	// Vocabulary false keeps Written out of the terms the recogniser is
	// told: a plural of a term, say.
	Vocabulary *bool `json:"vocabulary,omitempty"`
	// When limits the correction to a context, for a word that is also a
	// word in its own right (Astro, the web framework, for Astra, a model).
	// With no When the correction applies wherever the heard words stand.
	// With one, it applies where any clause holds (voice.luau, in_context).
	When []ReplacementContext `json:"when,omitempty"`
}

// A ReplacementContext is one way a correction's context can hold: the
// word before the heard words is one of After, the word after them is one
// of Before, or both when both are given. Items are whole words, case
// ignored; "#" in one is a number, so "#.#" is a version like 6.3. A clause
// naming neither side never holds.
type ReplacementContext struct {
	After  []string `json:"after,omitempty"`
	Before []string `json:"before,omitempty"`
}

// recognitionLists are the glossary's terms and the corrections, read again
// when either file changes.
type recognitionLists struct {
	mu      sync.Mutex
	stamp   string
	terms   []string
	replace []Replacement
	// vocab is the proper nouns in terms, keyed by the lowercased word.
	// It is replaced whole when the lists are read again, never mutated.
	vocab map[string]bool
}

// recognition is the terms the recogniser is told and the corrections
// applied to what it wrote: the service's own files when it has them (an
// unreadable or malformed one is said in the log and the built-in one
// used), else the built-in ones.
func (s *Server) recognition() ([]string, []Replacement) {
	var stamp strings.Builder
	paths := map[string]string{}
	for _, name := range []string{glossaryFile, replacementsFile} {
		if s.registry.Root == "" {
			continue
		}
		path := filepath.Join(s.registry.Root, name)
		if info, err := os.Stat(path); err == nil {
			paths[name] = path
			fmt.Fprintf(&stamp, "%s:%d:%d;", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	r := &s.lists
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.terms != nil && r.stamp == stamp.String() {
		return r.terms, r.replace
	}
	read := func(name string, fallback []byte, into any) {
		if path, ok := paths[name]; ok {
			b, err := os.ReadFile(path)
			if err == nil && json.Unmarshal(b, into) == nil {
				return
			}
			log.Printf("recognition: %s unreadable or malformed, using the built-in one", name)
		}
		if err := json.Unmarshal(fallback, into); err != nil {
			panic("recognition: built-in " + name + ": " + err.Error())
		}
	}
	var glossary []string
	read(glossaryFile, defaultGlossary, &glossary)
	var file struct{ Replacements []Replacement }
	read(replacementsFile, defaultReplacements, &file)
	r.stamp, r.terms, r.replace = stamp.String(), termsOf(glossary, file.Replacements), file.Replacements
	r.vocab = vocabularyFrom(r.terms)
	return r.terms, r.replace
}

// glossaryVocabulary is the proper nouns in the current glossary. The map
// is immutable; callers copy it before adding anything.
func (s *Server) glossaryVocabulary() map[string]bool {
	s.recognition()
	s.lists.mu.Lock()
	defer s.lists.mu.Unlock()
	return s.lists.vocab
}

// builtinRecognition is a service with no files of its own: the built-in
// lists, for the lab without live providers.
var builtinRecognition Server

// withRecognitionLists is status with the terms the recogniser is told and
// the corrections, which the pad applies to every recogniser's words
// (voice.luau) and gives the device's recogniser as hints. Neither is
// secret.
func (s *Server) withRecognitionLists(status record) record {
	terms, replace := s.recognition()
	status["terms"], status["replacements"] = terms, replace
	return status
}

// authoredTerms are the terms this source wrote: the standing terms and
// the built-in glossary and corrections. They are sent as they are; any
// other term must be boring (voice.Boring). "T3 Code" mixes a letter and a
// digit in a word, and is said every day.
var authoredTerms = sync.OnceValue(func() map[string]bool {
	var glossary []string
	var file struct{ Replacements []Replacement }
	if json.Unmarshal(defaultGlossary, &glossary) != nil || json.Unmarshal(defaultReplacements, &file) != nil {
		panic("recognition: the built-in lists are malformed")
	}
	authored := map[string]bool{}
	for _, t := range append(append([]string{}, standingTerms...), glossary...) {
		authored[t] = true
	}
	for _, r := range file.Replacements {
		authored[r.Written] = true
	}
	return authored
})

// termsOf is the standing terms, the glossary and the written form of each
// correction, once each, in that order. A term this source did not write
// is sent only when it is boring (voice.Boring), and left out otherwise.
func termsOf(glossary []string, replacements []Replacement) []string {
	seen := map[string]bool{}
	var terms []string
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || len(t) > voice.MaxFactChars || seen[strings.ToLower(t)] || !(authoredTerms()[t] || voice.Boring(t)) {
			return
		}
		seen[strings.ToLower(t)] = true
		terms = append(terms, t)
	}
	for _, t := range standingTerms {
		add(t)
	}
	for _, t := range glossary {
		add(t)
	}
	for _, r := range replacements {
		if r.Vocabulary == nil || *r.Vocabulary {
			add(r.Written)
		}
	}
	return terms
}

// briefFor is what the recogniser is told for a dictation from l's device:
// the brief stored as l's requests were served (storeBrief), or the terms
// alone when there is none. Each start reads the latest shared corrections
// and the cached brief, including while a conversation read holds l.mu.
func (s *Server) briefFor(l *session) voice.Brief {
	if s.remembered != nil {
		s.remembered.refresh()
	}
	if s.learning != nil {
		s.learning.refresh()
	}
	var base *voice.Brief
	names := s.nicknameTerms.Load()
	var terms *[]string
	if s.learning != nil {
		terms = s.learning.terms.Load()
	}
	if l != nil {
		base = l.brief.Load()
		if start := l.recognitionStart.Load(); start != nil && start.base == base && start.terms == terms && start.names == names {
			return start.brief
		}
	}
	var brief voice.Brief
	if base != nil {
		brief = *base
	} else {
		brief.Terms, _ = s.recognition()
	}
	if terms != nil {
		brief.LearnedTerms = *terms
	}
	if names != nil && len(*names) > 0 {
		brief.LearnedTerms = slices.Concat(*names, brief.LearnedTerms)
	}
	if l != nil && base != nil {
		brief = brief.PrepareSoniox()
		l.recognitionStart.Store(&recognitionStart{base, terms, names, brief})
	}
	return brief
}

type recognitionStart struct {
	base  *voice.Brief
	terms *[]string
	names *[]string
	brief voice.Brief
}

// topicContext is the owner's selected topic as the recogniser is told of
// it, so the names and terms in it are heard right.
type topicContext struct{ title, text string }

// topicFields are the fields of a topic that may be sent, each only if it
// is boring. A topic's detail is never one of them.
var topicFields = []struct{ key, label string }{
	{"badge", "Selected topic: "}, {"title", "Title: "}, {"summary", "Summary: "}, {"ask", "Question: "},
}

// optionLabels is the labels of a topic's options, at most
// maxTopicOptions of them, as a topic from the file (decoded JSON) or
// from a test holds them.
func optionLabels(topic record) []any {
	var labels []any
	switch options := topic["options"].(type) {
	case []any:
		for _, o := range options {
			o, _ := o.(record)
			labels = append(labels, o["label"])
		}
	case []record:
		for _, o := range options {
			labels = append(labels, o["label"])
		}
	}
	return labels[:min(len(labels), maxTopicOptions)]
}

// Outbound. topicContextOf is topic as recogniser context: its badge, title,
// summary, question and the labels of its options, which carry the names
// and terms the owner will say. Each is sent whole if it is boring
// (voice.Boring) and left out if not.
func topicContextOf(topic record) *topicContext {
	var b strings.Builder
	var title string
	line := func(label string, v any) string {
		s, _ := v.(string)
		// guard:topic-unvetted
		if !voice.Boring(s) {
			return ""
		}
		s = strings.Join(strings.Fields(s), " ")
		b.WriteString(label + s + "\n")
		return s
	}
	for _, f := range topicFields {
		if s := line(f.label, topic[f.key]); f.key == "title" { // not-guard: the title is copied into a fact; the other fields are only lines
			title = s
		}
	}
	for _, label := range optionLabels(topic) {
		line("Option: ", label)
	}
	if b.Len() == 0 { // not-guard: a topic with no boring field is sent as no topic
		return nil
	}
	return &topicContext{title: title, text: strings.TrimRight(b.String(), "\n")}
}

// dictationBrief is what the recogniser is told: the terms, and the
// selected topic as a fact and as text. The caller holds l.mu.
func (l *session) dictationBrief(terms []string, topic record) voice.Brief {
	brief := voice.Brief{Terms: terms}
	if t := topicContextOf(topic); t != nil {
		if t.title != "" {
			brief.Facts = []voice.Fact{{Key: "topic", Value: t.title}}
		}
		brief.Topic = t.text
	}
	return brief
}

// selectedTopic is the topic this session's device has selected. The
// caller holds l.mu.
func (l *session) selectedTopic() string {
	if l.user != nil {
		return l.user.state.Selected
	}
	return l.labSelected
}

// backend is the service whose providers this session's dictation uses:
// the paired device's, or the lab's live one; nil for a lab without them.
func (l *session) backend() *Server {
	if l.user != nil {
		return l.user.service
	}
	return l.live
}

// briefInputs is what a stored brief was made from: the service's terms
// (one slice, kept until its files change) and the selected topic's
// fields that can be sent.
type briefInputs struct {
	terms   []string
	topic   string
	replies [maxRecentReplies]string
}

// Outbound. replyWords is the vocabulary of one message. Boring and
// VocabularyWord are the only vetting. Selection and emission both call
// this, so a reply that is kept is vetted the same way it is sent.
func replyWords(part string) []string {
	if part == "" || // not-guard: an empty part has no words
		!voice.Boring(part) { // guard:reply-no-boring
		return nil
	}
	var words []string
	for _, token := range strings.Fields(part) {
		if word := voice.VocabularyWord(token); word != "" { // not-guard: VocabularyWord already refused what is not one proper noun
			words = append(words, word)
		}
	}
	return words
}

func turnContributes(parts []string) bool {
	for _, part := range parts {
		if len(replyWords(part)) > 0 {
			return true
		}
	}
	return false
}

// packParts keeps each message whole. Joining them and vetting the join
// would refuse two short messages whose concatenation is over the limit.
func packParts(parts []string) string {
	var b strings.Builder
	for _, p := range parts {
		fmt.Fprintf(&b, "%d\n%s", len(p), p)
	}
	return b.String()
}

func unpackParts(packed string) []string {
	var parts []string
	rest := packed
	for rest != "" {
		nl := strings.IndexByte(rest, '\n')
		if nl < 0 {
			return nil
		}
		n, err := strconv.Atoi(rest[:nl])
		if err != nil || n < 0 || nl+1+n > len(rest) {
			return nil
		}
		parts = append(parts, rest[nl+1:nl+1+n])
		rest = rest[nl+1+n:]
	}
	return parts
}

// Outbound. Only a nonblank string can clear an owner field. Failed type
// assertions give the empty string, including for absent fields.
func ordinaryOwnerText(value any) bool {
	text, _ := value.(string)               // guard:taint-text-type
	return strings.TrimSpace(text) != "" && // guard:taint-unreadable
		!voice.NamesSecret(text) // guard:reply-owner-taint
}

// privatePadLabel reverses padMessage's header, leaving out the device,
// the escaped body (checked separately) and the final machine line. A
// badge can itself contain ": ", so strip the known suffix from the right.
func privatePadLabel(text, body string) bool {
	header, _, _ := strings.Cut(text, "\n")
	_, label, ok := strings.Cut(header, " › ")
	if !ok { // guard:label-device
		return false
	}
	first, _, _ := strings.Cut(escapeMachine(body), "\n")
	name := strings.TrimSuffix(label, ": "+first)
	return voice.NamesSecret(name) || // guard:label-body
		voice.NamesSecret(label) // guard:label-value
}

// Outbound. The lab and older records can omit the flag. Only an explicit
// false clears a flag that is present.
func truncatedRow(m record) bool {
	value, present := m["truncated"]
	return present && value != false // guard:truncated-present guard:truncated-value
}

// Outbound. An edit exposes both versions to the agent. Neither captions
// nor partial text tell us what was in the rest of the message.
func ordinaryOwnerRow(m record) bool {
	if truncatedRow(m) || // guard:taint-truncated
		m["pictures"] != nil || // guard:taint-pictures
		m["attachments"] != nil || // guard:taint-attachments
		!ordinaryOwnerText(m["text"]) { // guard:taint-owner-text
		return false
	}
	return m["from"] == "owner" || // guard:taint-owner
		m["from"] == "edit" && // guard:taint-edit-text
			ordinaryOwnerText(m["original"]) // guard:taint-original
}

// Outbound. A reply needs at least one ordinary owner message and an
// unbroken window back to the preceding completed turn or thread start.
// Live lines and other parts of this run do not close the window.
func ownerTaintsReply(messages []record, newest int) bool {
	run, _ := messages[newest]["run"].(string)
	sawOwner := false
	for j := newest - 1; j >= 0; j-- { // not-guard: the walk moves toward the start of the page
		m := messages[j]
		from, _ := m["from"].(string)
		if from == "agent" || // guard:taint-agent-turn
			from == "revision" { // guard:taint-revision
			if m["live"] == true { // guard:taint-skip-live
				continue
			}
			other, _ := m["run"].(string)
			if run != "" && other == run { // guard:taint-named-run guard:taint-same-run
				continue
			}
			return !sawOwner // guard:taint-no-owner-in-window
		}
		if !ordinaryOwnerRow(m) { // guard:taint-row
			return true
		}
		sawOwner = true
	}
	return !sawOwner || // guard:taint-page-edge
		messages[0]["position"] != 0 // guard:taint-thread-start
}

// Outbound. recentReplies selects completed assistant turns, newest first.
// Messages of one non-empty run are one turn, so a turn split across
// several assistant messages cannot corroborate itself. An empty run is
// its own turn. A turn that contributes nothing does not use a slot. A
// tainted turn still does. Its text is left out at the one place a part
// is kept; the slot is what stops an older term sliding forward.
func recentReplies(messages []record) (replies [maxRecentReplies]string) {
	n := 0
	var parts []string
	var openRun string
	open := false
	tainted := false
	flush := func() {
		if !open { // not-guard: flush before a turn starts stores nothing
			return
		}
		open = false
		if tainted || turnContributes(parts) { // guard:reply-taint-uses-slot guard:reply-empty-uses-slot
			// A tainted turn's parts are empty: the collection guard below
			// is the only place the text is withheld. Storing them again
			// here would repeat that guard and hide a missing test.
			replies[n] = packParts(parts)
			n++
		}
		parts = nil
	}
	for i := len(messages) - 1; i >= 0 && n < len(replies); i-- { // not-guard: the walk stops at the oldest message or when the slots are full
		m := messages[i]
		if m["from"] != "agent" { // guard:reply-only-agent
			continue
		}
		if m["live"] == true { // guard:reply-skip-live
			continue
		}
		run, _ := m["run"].(string)
		// Two empty ids compare equal, so the empty-id split is its own
		// clause. The other clause splits two different ids.
		if open { // not-guard: the first message of a turn has nothing to close
			if run == "" || run != openRun { // guard:reply-empty-run guard:reply-once-per-run
				flush()
				if n >= len(replies) { // not-guard: the reply slots are full
					break
				}
			}
		}
		if !open { // not-guard: a turn starts on its newest message
			open = true
			openRun = run
			tainted = ownerTaintsReply(messages, i)
			parts = nil
		}
		text, _ := m["text"].(string)
		// len(text) <= MaxPlainChars repeated Boring, which refuses an
		// over-long field before it reads it. The type-assert ok repeated
		// text != "", since a non-string text is empty.
		if text == "" { // not-guard: an empty reply has no words
			continue
		}
		// An amendment was written in a later turn whose owner window
		// cannot be checked at this position.
		if !tainted && // guard:taint-drops-reply
			m["edited"] != true && // guard:reply-skip-edited
			!truncatedRow(m) { // guard:reply-skip-truncated
			parts = append([]string{text}, parts...)
		}
	}
	if n < len(replies) { // not-guard: the last open turn is flushed after the page
		flush()
	}
	return replies
}

// Outbound. noteVocabulary records the proper nouns in s. A field Boring
// refuses contributes nothing, and Boring rejects an over-long field
// before it looks at the text, so a huge topic costs the same as a short one.
func noteVocabulary(authored map[string]bool, s string) {
	if !voice.Boring(s) { // guard:vocab-boring
		return
	}
	for _, token := range strings.Fields(s) {
		if word := voice.VocabularyWord(token); word != "" { // not-guard: VocabularyWord already refused what is not one proper noun
			authored[strings.ToLower(word)] = true
		}
	}
}

func vocabularyFrom(terms []string) map[string]bool {
	authored := map[string]bool{}
	for _, term := range terms {
		noteVocabulary(authored, term)
	}
	return authored
}

// systemVocabulary is the proper nouns already in the glossary or the
// selected topic. A reply word that is one of these is corroborated
// without a second reply. The key is the lowercased word. fromTerms is
// the glossary's cached set and is not modified.
func systemVocabulary(fromTerms map[string]bool, topic record) map[string]bool {
	authored := make(map[string]bool, len(fromTerms)+8)
	for key := range fromTerms {
		authored[key] = true
	}
	for _, f := range topicFields {
		s, _ := topic[f.key].(string)
		noteVocabulary(authored, s)
	}
	for _, label := range optionLabels(topic) {
		s, _ := label.(string)
		noteVocabulary(authored, s)
	}
	return authored
}

type replyHit struct {
	word, key string
	n         int
}

// Outbound. vettedReplyTerms is the proper nouns in replies that are safe to send.
// A reply is kept or dropped whole, on its unstripped text. A word is sent
// only when at least minReplyUses replies contain it, or it is already in
// authored. One reply's passphrase, spelled-out code or echoed sentence
// contributes nothing.
func vettedReplyTerms(replies []string, authored map[string]bool) []string {
	counts := map[string]*replyHit{}
	var order []string
	for _, reply := range replies {
		seen := map[string]bool{}
		for _, part := range unpackParts(reply) {
			for _, word := range replyWords(part) {
				key := strings.ToLower(word)
				if seen[key] { // not-guard: a word already counted in this reply
					continue
				}
				seen[key] = true
				h := counts[key]
				if h == nil { // not-guard: the first sight of a word starts its count
					h = &replyHit{word: word, key: key}
					counts[key] = h
					order = append(order, key)
				}
				h.n++
				h.word = word
			}
		}
	}
	var kept []replyHit
	for _, key := range order {
		h := counts[key]
		if h.n < minReplyUses && !authored[key] { // guard:reply-needs-two guard:reply-needs-authored
			continue
		}
		// VocabularyWord already required Boring on this word, and replyWords
		// required Boring on the message. A second Boring here cannot fail
		// and was removed so a mutation of it could not pass unseen.
		kept = append(kept, *h)
	}
	slices.SortFunc(kept, func(a, b replyHit) int {
		if a.n != b.n { // not-guard: sort order is not a decision to send
			return b.n - a.n
		}
		return strings.Compare(a.key, b.key)
	})
	if len(kept) > maxReplyTerms { // guard:reply-term-cap
		kept = kept[:maxReplyTerms]
	}
	out := make([]string, len(kept))
	for i, h := range kept {
		out[i] = h.word
	}
	return out
}

// storeBrief keeps the dictation brief as of now for the voice paths,
// which read it without l.mu (briefFor). It is called whenever l.mu is
// released after a request that could change what it is made of: the
// topics, the selection or the service's lists, and it is made again only
// when one of those changed. Each field is looked at only up to what
// voice.Boring accepts, so a huge topic costs no more than a small one.
// The caller holds l.mu.
func (l *session) storeBrief() {
	backend := l.backend()
	if backend == nil {
		return
	}
	terms, _ := backend.recognition()
	selected := l.selectedTopic()
	var topic record
	if selected != "" {
		for _, t := range l.topics {
			if t["id"] == selected {
				topic = t
				break
			}
		}
	}
	var k strings.Builder
	k.WriteString(selected)
	for _, f := range topicFields {
		s, _ := topic[f.key].(string)
		fmt.Fprintf(&k, "\x00%d:%s", len(s), s[:min(len(s), voice.MaxPlainChars+1)])
	}
	for _, label := range optionLabels(topic) {
		s, _ := label.(string)
		fmt.Fprintf(&k, "\x00%d:%s", len(s), s[:min(len(s), voice.MaxPlainChars+1)])
	}
	in := briefInputs{terms: terms, topic: k.String()}
	if !l.messageGap { // guard:taint-history-gap
		rows := l.briefRows
		if rows == nil { // guard:taint-projection
			rows = l.messages
		}
		in.replies = recentReplies(rows)
	}
	if l.brief.Load() != nil && in.topic == l.briefFrom.topic && len(in.terms) == len(l.briefFrom.terms) &&
		(len(in.terms) == 0 || &in.terms[0] == &l.briefFrom.terms[0]) && in.replies == l.briefFrom.replies {
		backend.briefFor(l)
		return
	}
	b := l.dictationBrief(terms, topic)
	b.ReplyTerms = vettedReplyTerms(in.replies[:], systemVocabulary(backend.glossaryVocabulary(), topic))
	l.brief.Store(&b)
	l.briefFrom = in
	backend.briefFor(l)
}
