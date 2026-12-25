// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// What the recogniser's context is worth, measured against Soniox itself:
// sentences full of the owner's hard names, rendered by macOS `say` with an
// Australian voice into files (never played; no microphone), streamed to
// Soniox under three briefs, and scored for word error and for each name
// heard right. The words are the device's, after the owner's corrections
// (voice.luau), as the owner would see them; raw figures are reported too.
//
// Opt in with JEVONS_LIVE_RECOGNITION=1 (make recognition-measure). It uses
// the service's Soniox key from the login keychain and costs about three
// minutes of real-time recognition.
func TestLiveRecognitionContext(t *testing.T) {
	if os.Getenv("JEVONS_LIVE_RECOGNITION") != "1" {
		t.Skip("live recognition measurement: set JEVONS_LIVE_RECOGNITION=1")
	}
	keychainTests(t)
	key, err := loadSecret(sonioxService, sonioxAccount)
	if err != nil {
		t.Fatal(err)
	}
	s := &builtinRecognition
	glossary, replacements := s.recognition()
	topic := topicContextOf(measureTopic)
	conditions := []struct {
		name  string
		brief voice.Brief
	}{
		{"four terms", voice.Brief{Terms: standingTerms}},
		{"+ glossary", voice.Brief{Terms: glossary}},
		{"+ glossary + topic", voice.Brief{Terms: glossary, Topic: topic.text, Facts: []voice.Fact{{Key: "topic", Value: topic.title}}}},
	}
	dir := t.TempDir()
	type score struct {
		errors, words, rawErrors int
		hits, names              map[string]int
	}
	scores := make([]score, len(conditions))
	for i := range scores {
		scores[i] = score{hits: map[string]int{}, names: map[string]int{}}
	}
	for n, sentence := range measureSentences {
		pcm := sayToPCM(t, dir, n, sentence)
		heard := make([]string, len(conditions))
		var wg sync.WaitGroup
		errs := make([]error, len(conditions))
		for i, c := range conditions {
			wg.Go(func() { heard[i], errs[i] = recognise(t.Context(), key, c.brief, pcm) })
		}
		wg.Wait()
		for i, c := range conditions {
			if errs[i] != nil {
				t.Fatalf("%s, sentence %d: %v", c.name, n+1, errs[i])
			}
			corrected := applyReplacements(heard[i], replacements)
			e, w := wordErrors(sentence, corrected)
			raw, _ := wordErrors(sentence, heard[i])
			sc := &scores[i]
			sc.errors, sc.words, sc.rawErrors = sc.errors+e, sc.words+w, sc.rawErrors+raw
			for _, name := range measureNames {
				want := strings.Count(sentence, name)
				if want == 0 {
					continue
				}
				sc.names[name] += want
				sc.hits[name] += min(want, strings.Count(corrected, name))
			}
			if e > 0 {
				t.Logf("%-20s %2d: %q", c.name, n+1, corrected)
			}
		}
	}
	var report strings.Builder
	fmt.Fprintf(&report, "\n%-20s %8s %8s %10s\n", "brief", "WER", "raw WER", "names")
	for i, c := range conditions {
		sc := scores[i]
		hit, total := 0, 0
		for name, n := range sc.names {
			hit, total = hit+sc.hits[name], total+n
		}
		fmt.Fprintf(&report, "%-20s %7.1f%% %7.1f%% %5d/%-4d\n", c.name, 100*float64(sc.errors)/float64(sc.words),
			100*float64(sc.rawErrors)/float64(sc.words), hit, total)
	}
	names := slices.Clone(measureNames)
	sort.Strings(names)
	fmt.Fprintf(&report, "\n%-12s", "name")
	for _, c := range conditions {
		fmt.Fprintf(&report, " %20s", c.name)
	}
	report.WriteString("\n")
	for _, name := range names {
		if scores[0].names[name] == 0 {
			continue
		}
		fmt.Fprintf(&report, "%-12s", name)
		for i := range conditions {
			fmt.Fprintf(&report, " %20s", fmt.Sprintf("%d/%d", scores[i].hits[name], scores[i].names[name]))
		}
		report.WriteString("\n")
	}
	t.Log(report.String())
	if out := os.Getenv("JEVONS_LIVE_RECOGNITION_REPORT"); out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			t.Error(err)
		}
	}
	// The glossary must not lose names the four terms got.
	hits := func(sc score) (n int) {
		for _, h := range sc.hits {
			n += h
		}
		return n
	}
	if hits(scores[1]) < hits(scores[0]) {
		t.Errorf("the glossary heard fewer names right (%d) than the four terms (%d)", hits(scores[1]), hits(scores[0]))
	}
}

// measureNames are the hard names scored one by one, as they are written.
var measureNames = []string{"Squz", "Canticode", "sqlpipe", "Wispr Flow", "Jevons", "Loadmon",
	"Spyder", "Loadmon", "mnemo", "bullseye", "Pippa", "Soniox", "Luau", "worktree", "Vellum", "Codex", "Grok",
	"Fable", "Overseer", "Sentinel", "Pixel Fold", "T3 Code", "Claude", "Imogen", "Astra"}

// measureSentences are what the owner might say, full of the hard names.
var measureSentences = []string{
	"Ask Tamsin whether the Squz build went out this morning.",
	"Canticode should own the Wispr Flow comparison, not Jevons.",
	"Move the topic list onto sqlpipe and drop the old queue.",
	"Spyder should push the pairing code straight to Pippa.",
	"Loadmon paged me twice about the Sentinel daemon.",
	"Search mnemo for the session where we fixed the bullseye frontier.",
	"Have Codex review the worktree before Grok touches it.",
	"Fable is for design work, not for reading logs.",
	"The Overseer should tell me when Soniox runs out of allowance.",
	"Luau defines the interface and the hosts only add primitives.",
	"Open Loadmon on the Pixel Fold and check the pairing flow.",
	"Send the Vellum export to Imogen before Friday.",
	"Check whether T3 Code shows the topic badge on Pippa.",
	"Tamsin said the new icons are in the shared drive.",
	"Is Wispr Flow better than Soniox for dictation with names?",
	"Make a worktree for the Squz fix and keep it off master.",
	"Claude and Codex both declined the credential review.",
	"Ask the Overseer why sqlpipe stalled on the Pixel Fold.",
	"Canticode needs release notes for the Squz build.",
	"Jevons should read the glossary before Soniox opens the stream.",
	"Get Astra six point three to have a look at the Quillfern build.",
	"Ask Codex Astra to review the worktree.",
}

// The two new groups reuse disjoint names from synthetic corrections and
// replies. Keep both the audio and the scoring fixed across the two runs.
var learningGroups = []struct {
	source    string
	names     []string
	sentences []string
}{
	{"Original corpus", measureNames, measureSentences},
	{"Corrections", []string{"Qorvanta", "Velkiora", "Oristelle"}, []string{
		"Please ask Qorvanta when the release is ready.",
		"I need the latest draft from Velkiora before lunch.",
		"Can you move the Oristelle meeting to Friday?",
		"The next note to Qorvanta should include the time.",
		"Tell Velkiora that the printer is working again.",
		"Put the Oristelle sketch beside the other one.",
	}},
	{"Agent replies", []string{"Nymetra", "Vantrel", "Tessalune"}, []string{
		"Can you look for a Nymetra update tomorrow?",
		"Move the Vantrel notes into the shared folder.",
		"I think Tessalune is ready for another look.",
		"Open the Nymetra page at the top.",
		"Send me the address of the Vantrel office.",
		"What did Tessalune say about the new layout?",
	}},
}

// TestLiveRecognitionLearning sends only the fixture audio and synthetic
// context. The runner can supply the key on stdin without exposing it in
// arguments or requiring UI interaction with the login keychain.
func TestLiveRecognitionLearning(t *testing.T) {
	mode := os.Getenv("JEVONS_LEARNING_MEASURE")
	if mode == "" {
		t.Skip("opt in with JEVONS_LEARNING_MEASURE=before or after")
	}
	if mode != "before" && mode != "after" {
		t.Fatal("JEVONS_LEARNING_MEASURE must be before or after")
	}
	secret, err := io.ReadAll(io.LimitReader(os.Stdin, 8193))
	key := strings.TrimSpace(string(secret))
	if err != nil || !keychainSafe(key) {
		t.Fatal("no Soniox key available on stdin")
	}
	terms, replace := builtinRecognition.recognition()
	brief := (&session{}).dictationBrief(terms, measureTopic)
	if mode == "after" {
		s := recognitionServer(t)
		writeTopics(t, s, []record{measureTopic})
		c, l, device := pairedClient(t, s)
		now := time.Now().UnixMilli()
		for i, pair := range [][2]string{{"Corvanta", "Qorvanta"}, {"Velkyora", "Velkiora"}, {"Oristel", "Oristelle"}} {
			heard, written := "Please check the "+pair[0]+" update today.", "Please check the "+pair[1]+" update today."
			writeCorrection(t, device, fmt.Sprint(i), heard, written, now+int64(i))
			writeCorrection(t, device, fmt.Sprint(i)+"-again", heard, written, now+int64(i)+10)
		}
		l.mu.Lock()
		l.messages = []record{
			ownerAsk(),
			{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
			ownerAsk(),
			{"from": "agent", "text": "Vantrel will review the drawing later today."},
			ownerAsk(),
			{"from": "agent", "text": "The Tessalune layout is open in the lab."},
			ownerAsk(),
			{"from": "agent", "text": "Nymetra and Vantrel compared notes with Tessalune."},
		}
		l.mu.Unlock()
		selectTopic(t, c, device, "squz")
		brief = s.briefFor(l)
		if len(brief.LearnedTerms) != 3 || len(brief.ReplyTerms) != 3 {
			t.Fatalf("synthetic inputs did not converge: learned %v reply %v", brief.LearnedTerms, brief.ReplyTerms)
		}
	}
	dir := t.TempDir()
	type result struct {
		heard  string
		opened time.Duration
		err    error
	}
	var jobs [][]result
	var opens []time.Duration
	var workers sync.WaitGroup
	// Independent real-time streams overlap without changing audio duration
	// or the number of billed streams.
	slots := make(chan struct{}, 4)
	for i, group := range learningGroups {
		results := make([]result, len(group.sentences))
		jobs = append(jobs, results)
		for j, sentence := range group.sentences {
			pcm := sayToPCM(t, dir, i*100+j, sentence)
			slots <- struct{}{}
			workers.Go(func() {
				defer func() { <-slots }()
				r := &results[j]
				r.heard, r.opened, r.err = recogniseTimed(t.Context(), key, brief, pcm)
			})
		}
	}
	workers.Wait()
	for i, group := range learningGroups {
		var errors, words, hits, names int
		for j, r := range jobs[i] {
			if r.err != nil {
				t.Fatalf("%s sentence %d: %v", group.source, j+1, r.err)
			}
			want := group.sentences[j]
			got := applyReplacements(r.heard, replace)
			e, w := wordErrors(want, got)
			errors, words = errors+e, words+w
			for _, name := range group.names {
				n := strings.Count(want, name)
				names += n
				hits += min(n, strings.Count(got, name))
			}
			opens = append(opens, r.opened)
		}
		t.Logf("%s %s: WER %.1f%% (%d/%d), hard names %d/%d", mode, group.source,
			100*float64(errors)/float64(words), errors, words, hits, names)
	}
	slices.Sort(opens)
	t.Logf("%s stream open: p50 %s, p95 %s (%d streams)", mode, opens[len(opens)/2], opens[(95*len(opens)+99)/100-1], len(opens))
}

// measureTopic is a selected topic as the owner might have it: about one
// piece of work, so it helps the sentences on it and not the rest.
var measureTopic = record{
	"id": "squz", "badge": "Squz release", "title": "Squz release",
	"summary": "Tamsin is checking the Squz build; Canticode signs it off.",
	"ask":     "Ship the Squz build now?",
	"options": []record{{"label": "Ship it"}, {"label": "Wait for Tamsin"}},
}

// sayToPCM renders sentence with an Australian voice to 16 kHz 16-bit mono
// PCM in a file. `say -o` writes the file and plays nothing.
func sayToPCM(t *testing.T, dir string, n int, sentence string) []byte {
	t.Helper()
	wav := filepath.Join(dir, fmt.Sprintf("s%02d.wav", n))
	if out, err := exec.Command("/usr/bin/say", "-v", "Karen", "-o", wav, "--file-format=WAVE", "--data-format=LEI16@16000", "--channels=1", sentence).CombinedOutput(); err != nil {
		t.Fatal("say:", err, string(out))
	}
	raw, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, []byte("data"))
	if at < 0 || len(raw) < at+8 {
		t.Fatal("no audio in the rendered file")
	}
	// A second of quiet after the words, as a speaker would leave.
	return append(raw[at+8:], make([]byte, 2*voice.SampleRate)...)
}

// recognise streams pcm to Soniox under brief at real time and returns its
// final words.
func recognise(ctx context.Context, key string, brief voice.Brief, pcm []byte) (string, error) {
	heard, _, err := recogniseTimed(ctx, key, brief, pcm)
	return heard, err
}

func recogniseTimed(ctx context.Context, key string, brief voice.Brief, pcm []byte) (string, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	start := time.Now()
	stream, err := voice.Soniox{}.Open(ctx, key, brief)
	opened := time.Since(start)
	if err != nil {
		return "", opened, err
	}
	defer stream.Close()
	const frame = 3200 // 100 ms
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var text strings.Builder
	read := make(chan error, 1)
	go func() {
		for {
			r, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				read <- nil
				return
			}
			if err != nil {
				read <- err
				return
			}
			text.WriteString(r.Final)
			if r.Finished {
				read <- nil
				return
			}
		}
	}()
	for off := 0; off < len(pcm); off += frame {
		if err := stream.WriteAudio(ctx, pcm[off:min(off+frame, len(pcm))]); err != nil {
			return "", opened, err
		}
		<-tick.C
	}
	if err := stream.EndAudio(ctx); err != nil {
		return "", opened, err
	}
	if err := <-read; err != nil {
		return "", opened, err
	}
	return strings.TrimSpace(text.String()), opened, nil
}

// applyReplacements is voice.luau's corrected(): whole words and phrases,
// case ignored, the longest first, a correction with a When list only in
// its context (voice.luau, in_context).
func applyReplacements(text string, list []Replacement) string {
	type fix struct {
		heard, written string
		when           []ReplacementContext
	}
	var fixes []fix
	for _, r := range list {
		for _, h := range r.Heard {
			fixes = append(fixes, fix{h, r.Written, r.When})
		}
	}
	sort.SliceStable(fixes, func(i, j int) bool { return len(fixes[i].heard) > len(fixes[j].heard) })
	for _, f := range fixes {
		re := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])(` + regexp.QuoteMeta(f.heard) + `)($|[^A-Za-z0-9])`)
		for at := 0; at <= len(text); {
			m := re.FindStringSubmatchIndex(text[at:])
			if m == nil {
				break
			}
			first, last := at+m[4], at+m[5]
			if f.when != nil && !inContext(f.when, text, first, last) {
				at = first + 1
				continue
			}
			text = text[:first] + f.written + text[last:]
			at = first + len(f.written)
		}
	}
	return text
}

// inContext is voice.luau's in_context: some clause holds for the heard
// word at text[first:last].
func inContext(when []ReplacementContext, text string, first, last int) bool {
	before := regexp.MustCompile(`(\S+)\s+$`).FindStringSubmatch(strings.ToLower(text[:first]))
	after := regexp.MustCompile(`^\s+(\S+)`).FindStringSubmatch(strings.ToLower(text[last:]))
	matches := func(items []string, found []string, trim string) bool {
		if found == nil {
			return false
		}
		word := strings.TrimRight(found[1], trim)
		for _, item := range items {
			pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(strings.ToLower(item)), "#", `\d+`) + "$"
			if regexp.MustCompile(pattern).MatchString(word) {
				return true
			}
		}
		return false
	}
	for _, c := range when {
		if (c.After != nil || c.Before != nil) && (c.After == nil || matches(c.After, before, "")) && (c.Before == nil || matches(c.Before, after, ".,;:!?")) {
			return true
		}
	}
	return false
}

// wordErrors is the word-level edit distance from want to got, and want's
// length in words, case and punctuation ignored.
func wordErrors(want, got string) (int, int) {
	words := func(s string) []string {
		return strings.Fields(strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '\'':
				return r
			case r >= 'A' && r <= 'Z':
				return r + 'a' - 'A'
			}
			return ' '
		}, s))
	}
	a, b := words(want), words(got)
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)], len(a)
}
