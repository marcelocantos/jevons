// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Learned terms (docs/design/learned-terms.md, 🎯T1487). The owner
// dictates, the recogniser mishears a name, the owner corrects it. A word
// corrected that way in two different messages is told to the recogniser
// from then on, as one of the context terms it already takes.
const (
	// maxLearnedTerms is how many learned words there are at once: the ones
	// a start message carries and Settings lists.
	maxLearnedTerms = 24
	// maxLearnedRows is how many corrections the service keeps. Older rows
	// go first, after the age limit below.
	maxLearnedRows = 256
	// minLearnedUses is how many different messages a word must have been
	// corrected in before it is told to a provider. A re-paired device has a
	// new id, and rows kept under the old id must not count the same message
	// again.
	minLearnedUses = 2
	// minListedUses is how many a word on the common-passwords list needs.
	// The list (zxcvbn's first 12,000) is mostly ordinary words and names:
	// 5,764 of its entries pass every other check, and Astra, Gemini,
	// Mythos and Galadriel are among them. Refusing them taught the owner's
	// own model name nothing. A hit is weak evidence of a secret, since
	// anything on a public list protects little, so it asks for one more
	// message instead of refusing. Passphrases are still refused outright
	// (passwordCompound, letterRun, spellsSecret).
	minListedUses = 3
	// minUnchangedWords is how much of what was heard must stand as it was,
	// so a one-word message or a rewrite is not a correction.
	minUnchangedWords = 2
	// learnedKeep is how long a correction stays. The device's own rows age
	// out sooner; this is the shared copy.
	learnedKeep = 90 * 24 * time.Hour
	// maxHeardSpan is the most words the recogniser may have written for
	// one word said: "Solo Mun" for Solomon, "work tree" for worktree. A
	// join of heard words is vetted as what was said (pairTeaches).
	maxHeardSpan = 2
	// maxCorrectionsPerMessage is the most words one message may teach. A
	// message with more than that many like changes is a rewrite.
	maxCorrectionsPerMessage = 3
	// Allow a short name (the longest single word in the built-in
	// glossary, Canticode, plus three letters), well below a key-length
	// run.
	minTermLetters, maxTermLetters = 3, 12
	// vetWords is how many words either side of a correction are vetted
	// with it (voice.Boring), in what was heard and in what was written.
	vetWords = 8
	// maxEvidenceBytes is the longest text read as evidence.
	maxEvidenceBytes = 4096
)

// learned_evidence is the evidence: one row for each word a message
// taught. learned_term is the list that follows from it, with an id that
// is never used twice (learned_serial), so a pad can name the word it
// removes without writing the word anywhere. learned_removal is the owner
// taking a word out, kept as a digest: the word itself is gone.
// learned_correction is the first rule's table (one word a message, 16 to
// 19 December 2026): its rows are moved to learned_evidence when the
// database opens, and nothing writes it.
const learnedDDL = `CREATE TABLE learned_evidence (
    pk INTEGER PRIMARY KEY,
    device_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    heard TEXT NOT NULL,
    written TEXT NOT NULL,
    folded TEXT NOT NULL,
    corrected_at INTEGER NOT NULL,
    UNIQUE (device_id, message_id, folded)
);
CREATE TABLE learned_correction (
    pk INTEGER PRIMARY KEY,
    device_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    heard TEXT NOT NULL,
    written TEXT NOT NULL,
    folded TEXT NOT NULL,
    corrected_at INTEGER NOT NULL,
    UNIQUE (device_id, message_id)
);
CREATE TABLE learned_term (
    pk INTEGER PRIMARY KEY,
    folded TEXT NOT NULL UNIQUE,
    term TEXT NOT NULL,
    uses INTEGER NOT NULL,
    learned_at INTEGER NOT NULL,
    last_at INTEGER NOT NULL
);
CREATE TABLE learned_serial (
    pk INTEGER PRIMARY KEY,
    last INTEGER NOT NULL
);
CREATE TABLE learned_removal (
    pk INTEGER PRIMARY KEY,
    digest TEXT NOT NULL UNIQUE,
    removed_at INTEGER NOT NULL
);`

// learnedTerm is one learned word as every pad is shown it.
type learnedTerm struct {
	pk                int64
	term              string
	uses              int64
	learnedAt, lastAt int64
}

// Device replicas can go away and be rebuilt from their masters. Retain the
// approved pairs in the service's sqlpipe database so every pad can use
// them, even while the other device is offline after a service restart.
type recognitionLearning struct {
	mu    sync.Mutex
	db    *sqlpipe.Database
	watch *sqlpipe.QueryWatch
	subID sqlpipe.SubscriptionID
	terms atomic.Pointer[[]string]
	// list is the learned words as the pads are shown them, and version
	// goes up when it changes (session.writeLearnedTerms).
	list        []learnedTerm
	version     int
	dataVersion int64
	onChange    func()
}

const learnedTermsQuery = `SELECT pk, term, uses, learned_at, last_at FROM learned_term ORDER BY uses DESC, last_at DESC, folded ASC`

func openRecognitionLearning(path string) (*recognitionLearning, error) {
	db, err := openServiceDB(path, learnedDDL)
	if err != nil {
		return nil, err
	}
	// sqlite creates the file with the process umask. The vocabulary is
	// the owner's, so the file is private whatever the umask was.
	if path != "" && path != ":memory:" {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	r := &recognitionLearning{db: db, version: 1}
	if err := inTx(db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`INSERT INTO learned_evidence(device_id, message_id, heard, written, folded, corrected_at)
SELECT device_id, message_id, heard, written, folded, corrected_at FROM learned_correction WHERE true
ON CONFLICT(device_id, message_id, folded) DO NOTHING`); err != nil {
			return err
		}
		return tx.Exec(`DELETE FROM learned_correction`)
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := r.updateTerms(); err != nil {
		r.close()
		return nil, err
	}
	watch, err := sqlpipe.NewQueryWatch(db)
	if err != nil {
		r.close()
		return nil, err
	}
	first, err := watch.Subscribe(learnedTermsQuery)
	if err != nil {
		_ = watch.Close()
		r.close()
		return nil, err
	}
	r.watch = watch
	r.subID = first.ID
	r.dataVersion = dataVersion(r.db)
	return r, nil
}

func (r *recognitionLearning) setOnChange(fn func()) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

func (r *recognitionLearning) applyTermRowsLocked(rows []record) bool {
	list := make([]learnedTerm, 0, len(rows))
	terms := make([]string, 0, len(rows))
	for _, row := range rows {
		term := rowText(row, "term")
		if len(list) >= maxLearnedTerms || !voice.Boring(term) {
			continue
		}
		list = append(list, learnedTerm{
			pk:        rowInt(row, "pk"),
			term:      term,
			uses:      rowInt(row, "uses"),
			learnedAt: rowInt(row, "learned_at"),
			lastAt:    rowInt(row, "last_at"),
		})
		terms = append(terms, term)
	}
	same := len(list) == len(r.list)
	if same {
		for i := range list {
			if list[i] != r.list[i] {
				same = false
				break
			}
		}
	}
	if same && r.terms.Load() != nil {
		return false
	}
	r.list = list
	r.version++
	r.terms.Store(&terms)
	return true
}

// refresh drains sqlpipe QueryWatch notifications (and detects cross-connection
// writes via PRAGMA data_version) so an independent write to learned_term
// reaches recognition and connected pads immediately.
func (r *recognitionLearning) refresh() {
	if r == nil {
		return
	}
	var notify func()
	r.mu.Lock()
	if r.db != nil && r.watch != nil {
		changed := false
		results, err := r.watch.Notify()
		if err != nil {
			log.Printf("learned terms watch: %v", err)
		}
		notified := false
		for _, res := range results {
			if res.ID == r.subID {
				notified = true
				changed = r.applyTermRowsLocked(rowsOf(res)) || changed
			}
		}
		if dv := dataVersion(r.db); dv != 0 && dv != r.dataVersion {
			r.dataVersion = dv
			if !notified {
				if res, qerr := r.db.Query(learnedTermsQuery); qerr == nil {
					changed = r.applyTermRowsLocked(rowsOf(res)) || changed
				}
			}
		}
		if changed {
			notify = r.onChange
		}
	}
	r.mu.Unlock()
	if notify != nil {
		notify()
	}
}

func (r *recognitionLearning) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.watch != nil {
		_ = r.watch.Close()
		r.watch = nil
	}
	if r.db != nil {
		if err := r.db.Close(); err != nil {
			log.Printf("close the recognition database: %v", err)
		}
		r.db = nil
	}
}

// snapshot is the learned words and the version they are.
func (r *recognitionLearning) snapshot() ([]learnedTerm, int) {
	r.refresh()
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]learnedTerm(nil), r.list...), r.version
}

// Outbound. One most recently written spelling per word, and only words corrected
// in at least two messages. Frequency ranks them, with recency and
// spelling breaking ties. Rows older than learnedKeep, and rows past
// maxLearnedRows, are dropped here, on the read that rebuilds the list.
// Every word is vetted again as it is read, with what was heard for it
// (pairTeaches), so a row written by an older rule, or by hand, is never
// told. Called with r.mu held, or before the
// value is shared.
func (r *recognitionLearning) updateTerms() error {
	now := time.Now().UnixMilli()
	cutoff := time.Now().Add(-learnedKeep).UnixMilli()
	if err := r.db.Exec(`DELETE FROM learned_evidence WHERE corrected_at < ?`, cutoff); err != nil { // not-guard: a database error stops the rebuild
		return err
	}
	if err := r.db.Exec(`DELETE FROM learned_removal WHERE removed_at < ?`, cutoff); err != nil { // not-guard: a database error stops the rebuild
		return err
	}
	if err := r.db.Exec(`DELETE FROM learned_evidence WHERE pk NOT IN (
SELECT pk FROM learned_evidence ORDER BY corrected_at DESC, device_id, message_id LIMIT ?)`, maxLearnedRows); err != nil { // not-guard: a database error stops the rebuild
		return err
	}
	type ranked struct {
		term, folded string
		uses, last   int64
	}
	var keep []ranked
	for row := range r.db.Rows(`WITH per_message AS (
    SELECT heard, written, folded, corrected_at, device_id, message_id,
        ROW_NUMBER() OVER (PARTITION BY folded, message_id ORDER BY corrected_at DESC, device_id) AS one
    FROM learned_evidence
), ranked AS (
    SELECT heard, written, folded, corrected_at,
        COUNT(*) OVER (PARTITION BY folded) AS uses,
        ROW_NUMBER() OVER (PARTITION BY folded ORDER BY corrected_at DESC, device_id, message_id) AS spelling
    FROM per_message
    WHERE one = 1
)
SELECT written, folded, uses, corrected_at, heard FROM ranked
WHERE spelling = 1 AND uses >= ?
ORDER BY uses DESC, corrected_at DESC, folded`, minLearnedUses) {
		if err := row.Err(); err != nil { // not-guard: a database error stops the rebuild
			return err
		}
		heard := wordCores(strings.Fields(row.Text(4)))
		if word := row.Text(0); len(keep) < maxLearnedTerms && pairTeaches(heard, word) && voice.Boring(word) && listedWordHasUses(word, row.Int64(2)) { // guard:corr-list-cap guard:corr-revet-pair guard:corr-revet-boring guard:corr-password-list
			keep = append(keep, ranked{word, row.Text(1), row.Int64(2), row.Int64(3)})
		}
	}
	// The list follows the evidence. A word keeps its id while it is on the
	// list; one that comes back after leaving has a new one.
	have := map[string]learnedTerm{}
	for row := range r.db.Rows(`SELECT pk, folded, term, uses, learned_at, last_at FROM learned_term`) {
		if err := row.Err(); err != nil { // not-guard: a database error stops the rebuild
			return err
		}
		have[row.Text(1)] = learnedTerm{row.Int64(0), row.Text(2), row.Int64(3), row.Int64(4), row.Int64(5)}
	}
	changed := false
	list := make([]learnedTerm, 0, len(keep))
	terms := make([]string, 0, len(keep))
	if err := inTx(r.db, func(tx *sqlpipe.Tx) error {
		for _, k := range keep {
			t, ok := have[k.folded]
			delete(have, k.folded)
			switch {
			case !ok:
				serial, err := nextLearnedSerial(tx)
				if err != nil { // not-guard: a database error stops the rebuild
					return err
				}
				t = learnedTerm{serial, k.term, k.uses, now, k.last}
				if err := tx.Exec(`INSERT INTO learned_term(pk, folded, term, uses, learned_at, last_at) VALUES (?, ?, ?, ?, ?, ?)`,
					t.pk, k.folded, t.term, t.uses, t.learnedAt, t.lastAt); err != nil { // not-guard: a database error stops the rebuild
					return err
				}
				changed = true
			case t.term != k.term || t.uses != k.uses || t.lastAt != k.last:
				t.term, t.uses, t.lastAt = k.term, k.uses, k.last
				if err := tx.Exec(`UPDATE learned_term SET term = ?, uses = ?, last_at = ? WHERE pk = ?`, t.term, t.uses, t.lastAt, t.pk); err != nil { // not-guard: a database error stops the rebuild
					return err
				}
				changed = true
			}
			list = append(list, t)
			terms = append(terms, t.term)
		}
		for _, gone := range have {
			if err := tx.Exec(`DELETE FROM learned_term WHERE pk = ?`, gone.pk); err != nil { // not-guard: a database error stops the rebuild
				return err
			}
			changed = true
		}
		return nil
	}); err != nil { // not-guard: a database error stops the rebuild
		return err
	}
	r.list = list
	if changed || r.terms.Load() == nil { // not-guard: the version tracks changes to the list
		r.version++
	}
	r.terms.Store(&terms)
	if r.watch != nil { // not-guard: told already, so the watch has nothing to add
		_, _ = r.watch.Notify()
		r.dataVersion = dataVersion(r.db)
	}
	return nil
}

// listedWordHasUses is whether a word may be told after uses messages: two
// (minLearnedUses, applied by the query) for most, minListedUses for a word
// on the common-passwords list that the built-in vocabulary does not hold.
func listedWordHasUses(word string, uses int64) bool {
	return uses >= minListedUses || !commonPasswords()[strings.ToLower(word)] || authoredWord(word)
}

// authoredWord is whether word is in the built-in vocabulary, case aside.
func authoredWord(word string) bool {
	for known := range authoredTerms() {
		if strings.EqualFold(known, word) {
			return true
		}
	}
	return false
}

// nextLearnedSerial is an id no learned word has had.
func nextLearnedSerial(tx *sqlpipe.Tx) (int64, error) {
	if err := tx.Exec(`INSERT INTO learned_serial(pk, last) VALUES (1, 1) ON CONFLICT(pk) DO UPDATE SET last = last + 1`); err != nil {
		return 0, err
	}
	for row := range tx.Rows(`SELECT last FROM learned_serial WHERE pk = 1`) {
		if err := row.Err(); err != nil {
			return 0, err
		}
		return row.Int64(0), nil
	}
	return 0, os.ErrNotExist
}

// Only accept the original ASCII spelling. Folding a lookalike to decide
// it was safe would still leave the original spelling in the evidence.
var learnedWord = regexp.MustCompile(`^[A-Za-z]+$`)
var capitalizedName = regexp.MustCompile(`^[A-Z][a-z]+$`)

func termShape(word string) bool {
	return len(word) >= minTermLetters && len(word) <= maxTermLetters && learnedWord.MatchString(word)
}

// plausibleName requires a mix of vowels and consonants (at least one
// of each per four letters). Armstrong has two vowels in nine letters.
// Admit that spelling without relaxing the ratio for arbitrary strings.
func plausibleName(word string) bool {
	if !capitalizedName.MatchString(word) {
		return false
	}
	if word == "Armstrong" {
		return true
	}
	const lettersPerVowelOrConsonant = 4
	vowels := 0
	for _, c := range strings.ToLower(word) {
		if strings.ContainsRune("aeiouy", c) {
			vowels++
		}
	}
	return min(vowels, len(word)-vowels)*lettersPerVowelOrConsonant >= len(word)
}

//go:embed common-words.txt
var commonWordsFile string

// commonWords is the words of a small English dictionary (SCOWL to size
// 35, about 40,000 with their inflections; common-words.NOTICE). A
// recogniser already knows them, so correcting one teaches it nothing:
// "taking" for "thinking" is a mishearing, and not a term.
var commonWords = sync.OnceValue(func() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(commonWordsFile) {
		words[w] = true
	}
	return words
})

func commonWord(word string) bool { return commonWords()[strings.ToLower(word)] }

//go:embed common-passwords.txt
var commonPasswordsFile string

var commonPasswords = sync.OnceValue(func() map[string]bool {
	passwords := map[string]bool{}
	for _, p := range strings.Fields(commonPasswordsFile) {
		passwords[p] = true
	}
	return passwords
})

func numberWord(s string) bool {
	switch s {
	case "zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
		"twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety":
		return true
	}
	return false
}

// Split the lower-case ASCII spelling at every boundary. Short ordinary
// words occur inside names (sole + dad), but a number can be short.
func passwordCompound(s string) bool {
	const minPart = 4
	for i := 1; i < len(s); i++ {
		left, right := s[:i], s[i:]
		leftWord := len(left) >= minPart && commonWord(left)
		rightWord := len(right) >= minPart && commonWord(right)
		if leftWord && rightWord || leftWord && numberWord(right) || rightWord && numberWord(left) {
			return true
		}
	}
	return false
}

func letterRun(s string) bool {
	const run = 5
	const rows = "abcdefghijklmnopqrstuvwxyz qwertyuiop asdfghjkl zxcvbnm poiuytrewq lkjhgfdsa mnbvcxz"
	for i := 0; i+run <= len(s); i++ {
		if strings.Contains(rows, s[i:i+run]) {
			return true
		}
	}
	return false
}

// learnedPair is one word a message taught: what the recogniser wrote
// for it, and the word.
type learnedPair struct{ heard, written string }

// Outbound. correctedTerms is the words that heard, as the owner left it in
// written, teaches. A correction is one uncommon word written where up to
// maxHeardSpan heard words stood, sounding like them or spelt like them
// (pairTeaches, which also vets a join of heard words as what was said),
// with at least half of what was heard, and minUnchangedWords of it, left
// as it was. said is every word that was dictated into the message: a
// word that was typed is not a mishearing, and with no said nothing is
// known to have been dictated, so nothing is taught.
//
// Vetting comes before any of it. Either text that MaskSecrets would
// change teaches nothing at all, and each correction is vetted with the
// words around it (voice.Boring over vetWords each side, in both texts),
// so a word next to a password, a number, a command or an address cannot
// become a term. The pair is stored even the first time; updateTerms is
// what withholds it until it has happened twice.
func correctedTerms(heard, written, said string) []learnedPair {
	if heard == "" || written == "" || len(heard) > maxEvidenceBytes || len(written) > maxEvidenceBytes || len(said) > maxEvidenceBytes || // not-guard: empty or oversized evidence is outside the diff budget
		voice.MaskSecrets(heard) != heard || voice.MaskSecrets(written) != written { // guard:corr-masked-heard guard:corr-masked-written
		return nil
	}
	rawBefore, rawAfter := strings.Fields(heard), strings.Fields(written)
	before, after := wordCores(rawBefore), wordCores(rawAfter)
	spans, ok := diffSpans(before, after)
	if !ok { // not-guard: the diff exceeded its work budget
		return nil
	}
	dictated := map[string]bool{}
	for _, w := range wordCores(strings.Fields(said)) {
		dictated[strings.ToLower(w)] = true
	}
	unchanged := 0
	for _, s := range spans {
		for _, w := range s.equal {
			if w != "" { // not-guard: count unchanged words
				unchanged++
			}
		}
	}
	if unchanged < minUnchangedWords || unchanged*2 < len(before) { // guard:corr-needs-context guard:corr-mostly-stands
		return nil
	}
	var pairs []learnedPair
	seen := map[string]bool{}
	i, j := 0, 0
	for _, s := range spans {
		if s.equal != nil { // not-guard: advance over the unchanged span
			i, j = i+len(s.equal), j+len(s.equal)
			continue
		}
		at, to := i, j
		i, j = i+len(s.old), j+len(s.new)
		if len(s.new) != 1 || len(s.old) < 1 { // not-guard: only a substitution has both a source and a single destination
			continue
		}
		term := s.new[0]
		was := strings.Join(s.old, " ")
		if seen[strings.ToLower(term)] || !pairTeaches(s.old, term) { // not-guard: deduplicate and vet each pair in pairTeaches below
			continue
		}
		// No record of what was said is not "every word was said": a row
		// from a pad that keeps none teaches nothing.
		spoken := true
		for _, w := range s.old {
			if !dictated[strings.ToLower(w)] { // guard:corr-only-dictated
				spoken = false
			}
		}
		if !spoken { // not-guard: spoken is the result of corr-only-dictated
			continue
		}
		if !boringAround(rawBefore, at, len(s.old)) || !boringAround(rawAfter, to, 1) { // guard:corr-boring-heard guard:corr-boring-written
			continue
		}
		seen[strings.ToLower(term)] = true
		pairs = append(pairs, learnedPair{was, term})
	}
	if len(pairs) > maxCorrectionsPerMessage { // guard:corr-few-a-message
		return nil
	}
	return pairs
}

// wordCores is each word without the punctuation at its edges and without
// a possessive, so "Solomon." and "Solomon's" are the word Solomon, and a
// change of punctuation alone is no change.
func wordCores(words []string) []string {
	cores := make([]string, len(words))
	for i, w := range words {
		w = strings.Trim(w, voice.WordEdges)
		for _, s := range []string{"'s", "’s"} {
			w = strings.TrimSuffix(w, s)
		}
		cores[i] = w
	}
	return cores
}

// boringAround is whether the n words at i, with vetWords either side,
// may be told to a provider as they are (voice.Boring). A window too long
// for Boring is refused, not narrowed: a narrower one would not see a
// secret word at the edge of the full one.
func boringAround(words []string, i, n int) bool {
	window := strings.Join(words[max(0, i-vetWords):min(len(words), i+n+vetWords)], " ")
	// A mixed-script label beside a name can hide what the name is for.
	// Keep typographic punctuation, including curly possessives.
	for _, r := range window {
		if r > unicode.MaxASCII && !unicode.IsPunct(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return len(window) <= voice.MaxPlainChars && voice.Boring(window)
}

// Outbound. pairTeaches is whether term, written where the words old were heard,
// may be a learned word: its shape, the dictionary, what it spells and
// whether it sounds like what was heard. It knows nothing of the words
// around the pair or of what was said; correctedTerms vets those. A
// stored row is vetted with it again as it is read.
//
// The built-in vocabulary can teach spacing alone. An unfamiliar name
// heard as two words needs a spelling correction with the same sound:
// "Solo Mun" for Solomon. Dictionary membership of the heard words says
// nothing about safety: even a passphrase can be misheard.
func pairTeaches(old []string, term string) bool {
	was := strings.Join(old, " ")
	if len(old) == 0 || // not-guard: an empty source is not a substitution
		len(old) > maxHeardSpan || !termShape(term) || // guard:corr-heard-span guard:corr-word-shape
		was == term || // not-guard: identical text is not a correction
		commonWord(term) { // guard:corr-not-common
		return false
	}
	for _, w := range old {
		if !learnedWord.MatchString(w) { // guard:corr-heard-letters
			return false
		}
	}
	join := len(old) > 1
	if hexWord(term) || spellsSecret(letters(term), join) || spellsSecret(letters(was), join) { // guard:corr-hex guard:corr-written-spells-secret guard:corr-heard-spells-secret
		return false
	}
	known := authoredWord(term) // guard:corr-glossary-case
	if !known {                 // guard:corr-join-glossary
		a, b := letters(was), letters(term)
		if !plausibleName(term) || a == b { // guard:corr-plausible guard:corr-join-ordinary
			return false
		}
		if passwordCompound(b) || letterRun(b) { // guard:corr-compound guard:corr-letter-run
			return false
		}
		if join { // not-guard: choose the sound check for a join
			return soundKey(a) == soundKey(b) // guard:corr-join-sound
		}
	}
	return similarWords(was, term)
}

// secretStems are the words that name a secret, as voice.Boring's list
// has them, with the parts a recogniser splits them into (pass, auth,
// api), in lower case and letters only.
var secretStems = []string{
	"password", "passwd", "pwd", "passcode", "passphrase", "passkey", "pass",
	"pin", "code", "token", "key", "apikey", "api", "secret", "credential", "cred",
	"login", "auth", "ssh", "card", "cvv", "cvc", "otp", "totp", "mfa", "bearer",
	"pair", "pairing", "recovery", "seed", "mnemonic", "cookie", "vault",
	"keychain", "combination",
}

// spellsSecret is whether s, letters only and in lower case, spells a
// word that names a secret, or nearly does. A join is held to the most:
// it may not hold one anywhere, or be within two edits of one, since the
// owner said the words apart and the secret word is what they said. A
// single word may not hold a long one (six letters or more), or be within
// one edit of one of six or seven letters or two edits of a longer one:
// a word that holds "key" or is an edit from "login" is too often a name
// (Vellkeyora, Logan) to refuse for it.
func spellsSecret(s string, join bool) bool {
	r := []rune(s)
	for _, stem := range secretStems {
		if join {
			if strings.Contains(s, stem) || runeDistance(r, []rune(stem)) <= 2 {
				return true
			}
			continue
		}
		if len(stem) < 6 {
			continue
		}
		limit := 1
		if len(stem) >= 8 {
			limit = 2
		}
		if strings.Contains(s, stem) || runeDistance(r, []rune(stem)) <= limit {
			return true
		}
	}
	return false
}

// hexWord is whether word reads as hexadecimal: six or more letters, all
// of them a to f (deadbeef, cafebabe). A key is written that way.
func hexWord(word string) bool {
	if len(word) < 6 {
		return false
	}
	for _, r := range strings.ToLower(word) {
		if r < 'a' || r > 'f' {
			return false
		}
	}
	return true
}

// similarWords is whether term could have been heard as was: the two
// sound alike, or are nearly the same letters. "Solo Mun" and Solomon
// are; "that's" and "wifi was" are not, and neither are "hour" and
// "two hours".
func similarWords(was, term string) bool {
	a, b := letters(was), letters(term)
	if a == "" || b == "" {
		return false
	}
	if x, y := soundKey(a), soundKey(b); max(len(x), len(y)) >= 2 && runeDistance([]rune(x), []rune(y))*3 <= max(len(x), len(y)) {
		return true
	}
	return similarWord(a, b)
}

// letters is s in lower case with everything but its letters dropped, so
// the words of a heard span run together as the one word they stood for.
func letters(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// soundKey is roughly how lower-case letters sound: the consonants, with
// the pairs a recogniser confuses folded together (b and p, d and t, g
// and k, f and v, s and z, m and n) and the vowels left out, save one that
// opens the word. "solomun" and "solomon" are both SLNN; "countycode" and
// "canticode" are both KNTKT.
func soundKey(s string) string {
	vowel := func(c byte) bool { return strings.IndexByte("aeiouyhw", c) >= 0 }
	soft := func(i int) bool { return i < len(s) && strings.IndexByte("eiy", s[i]) >= 0 }
	var key []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i > 0 && s[i-1] == c {
			continue
		}
		rest := s[i:]
		var code string
		switch {
		case strings.HasPrefix(rest, "tch"), strings.HasPrefix(rest, "sch"):
			code, i = "X", i+2
		case strings.HasPrefix(rest, "ph"):
			code, i = "F", i+1
		case strings.HasPrefix(rest, "sh"), strings.HasPrefix(rest, "ch"):
			code, i = "X", i+1
		case strings.HasPrefix(rest, "th"):
			code, i = "T", i+1
		case strings.HasPrefix(rest, "ck"), strings.HasPrefix(rest, "qu"):
			code, i = "K", i+1
		case strings.HasPrefix(rest, "gh"):
			// Silent inside a word (night, though); a hard g at its start.
			if i == 0 {
				code = "K"
			}
			i++
		case i == 0 && (strings.HasPrefix(rest, "kn") || strings.HasPrefix(rest, "gn") || strings.HasPrefix(rest, "pn")):
			code, i = "N", i+1
		case i == 0 && strings.HasPrefix(rest, "wr"):
			code, i = "R", i+1
		case i == 0 && strings.HasPrefix(rest, "ps"):
			code, i = "S", i+1
		case strings.HasPrefix(rest, "dg") && soft(i+2):
			code, i = "X", i+1
		case c == 'w' && i+1 < len(s) && strings.IndexByte("aeiouy", s[i+1]) >= 0 && (i == 0 || !vowel(s[i-1])):
			code = "W"
		case vowel(c):
			if i == 0 {
				code = "A"
			}
		case c == 'x':
			code = "KS"
		case c == 'c':
			code = "K"
			if soft(i + 1) {
				code = "S"
			}
		case c == 'g':
			code = "K"
			if soft(i + 1) {
				code = "X"
			}
		case c == 'j':
			code = "X"
		case c == 'b' || c == 'p':
			code = "P"
		case c == 'd' || c == 't':
			code = "T"
		case c == 'f' || c == 'v':
			code = "F"
		case c == 'k' || c == 'q':
			code = "K"
		case c == 's' || c == 'z':
			code = "S"
		case c == 'm' || c == 'n':
			code = "N"
		case c == 'l':
			code = "L"
		case c == 'r':
			code = "R"
		}
		key = append(key, code...)
	}
	return string(key)
}

// Outbound. similarWord is a small edit a recogniser would make: at most four runes,
// and at most a third of the longer word. "Velkyora" to "Velkiora" is one;
// "Yeah" to "swordfish" is not. The same letters are similar too: only
// the spacing or the capitals changed ("work tree", worktree).
func similarWord(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	d := runeDistance(ar, br)
	n := max(len(ar), len(br))
	return d <= 4 && // guard:similar-four
		d*3 <= n // guard:similar-third
}

func runeDistance(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur[j] = min(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

type correction struct {
	id, heard, written string
	at                 int64
}

// removalDigest names a removed word without keeping it.
func removalDigest(folded string) string {
	sum := sha256.Sum256([]byte("learned-term\x00" + folded))
	return hex.EncodeToString(sum[:])
}

// record keeps corrections as evidence. A word the owner has removed is
// not brought back by a correction made before they removed it: the pad
// keeps its own rows for days and offers them again after a restart.
func (r *recognitionLearning) record(device string, corrections []correction) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.db == nil {
		return nil
	}
	if err := inTx(r.db, func(tx *sqlpipe.Tx) error {
		for _, c := range corrections {
			folded := strings.ToLower(c.written)
			if err := tx.Exec(`INSERT INTO learned_evidence(device_id, message_id, heard, written, folded, corrected_at)
SELECT ?, ?, ?, ?, ?, ?
WHERE NOT EXISTS (SELECT 1 FROM learned_removal WHERE digest = ? AND removed_at >= ?)
ON CONFLICT(device_id, message_id, folded) DO NOTHING`,
				device, c.id, c.heard, c.written, folded, c.at, removalDigest(folded), c.at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return r.updateTerms()
}

// remove takes a learned word out, by the id and the time the pad was
// shown it with: its evidence goes, and what is left is a digest, so a
// correction from before now cannot bring it back. Corrections the owner
// makes from now on count afresh. An id that names no word, or another
// word than the pad saw, removes nothing.
func (r *recognitionLearning) remove(pk, learnedAt int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.db == nil {
		return nil
	}
	var folded string
	for row := range r.db.Rows(`SELECT folded FROM learned_term WHERE pk = ? AND learned_at = ?`, pk, learnedAt) {
		if err := row.Err(); err != nil {
			return err
		}
		folded = row.Text(0)
	}
	if folded == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	if err := inTx(r.db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`DELETE FROM learned_evidence WHERE folded = ?`, folded); err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO learned_removal(digest, removed_at) VALUES (?, ?)
ON CONFLICT(digest) DO UPDATE SET removed_at = excluded.removed_at`, removalDigest(folded), now)
	}); err != nil {
		return err
	}
	return r.updateTerms()
}

// Read new immutable edit evidence from this pad's replica. Only accepted
// pairs are retained in the shared vocabulary; surrounding text never
// enters the vocabulary database, logs or voice brief. It says whether
// the learned words changed.
func (l *session) takeCorrections() (bool, error) {
	r := l.user.service.learning
	if r == nil || !l.hasDeviceColumns("dictation_correction", "pk", "id", "heard", "written", "corrected_at") {
		return false, nil
	}
	// A later bundle says which message a row is about (an edit of a sent
	// message has an id of its own) and every word that was dictated into it.
	extra := l.hasDeviceColumns("dictation_correction", "message", "said")
	query := `SELECT pk, id, heard, written, corrected_at FROM dictation_correction WHERE pk > ? ORDER BY pk`
	if extra {
		query = `SELECT pk, id, heard, written, corrected_at, message, said FROM dictation_correction WHERE pk > ? ORDER BY pk`
	}
	var corrections []correction
	seen := l.correctionSeen
	for row := range l.device.db.Rows(query, seen) {
		if err := row.Err(); err != nil {
			return false, err
		}
		seen = row.Int64(0)
		id, at, said := row.Text(1), row.Int64(4), ""
		if extra {
			if message := row.Text(5); message != "" {
				id = message
			}
			said = row.Text(6)
		}
		if id == "" || len(id) > 128 || at <= 0 {
			continue
		}
		// A device clock set ahead would keep the row past learnedKeep.
		// The earlier of the two clocks ages out with the rest.
		now := time.Now().UnixMilli()
		if at > now {
			at = now
		}
		for _, pair := range correctedTerms(row.Text(2), row.Text(3), said) {
			corrections = append(corrections, correction{id, pair.heard, pair.written, at})
		}
	}
	changed := false
	if len(corrections) != 0 {
		_, before := r.snapshot()
		if err := r.record(l.user.dev.ID, corrections); err != nil {
			return false, err
		}
		_, after := r.snapshot()
		changed = after != before
	}
	l.correctionSeen = seen
	return changed, nil
}

// takeRemovals reads the words the owner removed on this pad (Settings):
// each row names a learned word by the id and time the pad was shown. It
// says whether the learned words changed.
func (l *session) takeRemovals() (bool, error) {
	r := l.user.service.learning
	if r == nil || !l.hasDeviceColumns("learned_term_removal", "pk", "learned_at", "at") {
		return false, nil
	}
	type removal struct{ pk, learnedAt, at int64 }
	var removals []removal
	now := time.Now()
	for row := range l.device.db.Rows(`SELECT pk, learned_at, at FROM learned_term_removal WHERE at > ? ORDER BY at`, l.removalSeen) {
		if err := row.Err(); err != nil {
			return false, err
		}
		// A removal dated ahead is left until the clock reaches it: taken, its
		// time would be how far removals are read, and hide every later one.
		if l.aheadOfClock("learned word removal", strconv.FormatInt(row.Int64(0), 10), row.Int64(2), now) {
			continue
		}
		removals = append(removals, removal{row.Int64(0), row.Int64(1), row.Int64(2)})
	}
	if len(removals) == 0 {
		return false, nil
	}
	_, before := r.snapshot()
	for _, x := range removals {
		if err := r.remove(x.pk, x.learnedAt); err != nil {
			return false, err
		}
		l.removalSeen = max(l.removalSeen, x.at)
	}
	_, after := r.snapshot()
	return after != before, nil
}

// writeLearnedTerms writes the learned words to this pad's chat database
// when it holds an older version: the same list on every device, by each
// word's own id. A row that already matches is not written, so a sync with
// nothing new does not move the chat sequence. The caller holds l.mu.
func (l *session) writeLearnedTerms() error {
	if l.user == nil || l.chat == nil || l.user.service.learning == nil {
		return nil
	}
	list, version := l.user.service.learning.snapshot()
	if version == l.learnedWritten || !l.hasTable(l.chat, "learned_term") {
		return nil
	}
	keep := map[int64]bool{}
	for _, t := range list {
		keep[t.pk] = true
		if err := l.chat.db.Exec(`INSERT INTO learned_term (pk, term, uses, learned_at, last_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET term = excluded.term, uses = excluded.uses, learned_at = excluded.learned_at, last_at = excluded.last_at
			WHERE excluded.term != learned_term.term OR excluded.uses != learned_term.uses
				OR excluded.learned_at != learned_term.learned_at OR excluded.last_at != learned_term.last_at`,
			t.pk, t.term, t.uses, t.learnedAt, t.lastAt); err != nil {
			return err
		}
	}
	var gone []int64
	for row := range l.chat.db.Rows(`SELECT pk FROM learned_term`) {
		if err := row.Err(); err != nil {
			return err
		}
		if !keep[row.Int64(0)] {
			gone = append(gone, row.Int64(0))
		}
	}
	for _, pk := range gone {
		if err := l.chat.db.Exec(`DELETE FROM learned_term WHERE pk = ?`, pk); err != nil {
			return err
		}
	}
	l.learnedWritten = version
	return nil
}

// shareLearnedTerms writes the learned words to the database of every
// open session that holds an older version.
func (s *Server) shareLearnedTerms() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeLearnedTerms()
		if err != nil {
			log.Printf("learned terms: %v", err)
		}
	}
}
