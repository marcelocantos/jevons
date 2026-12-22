// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Speech is what is said for an agent reply. It is the only function the
// daemon speaks a reply through, and it must never speak a private value.
//
// Five rounds of review each heard a secret through a new spelling of one
// move: get a sentence, line or token holding the secret's name dropped,
// and the next one, holding its value, is said. So nothing here drops part
// of what it reads and goes on (the Overseer, 2026-12-21). Every rule is a
// veto on the whole reply:
//
//   - The spoken unit is the reply's opening, up to its first blank line
//     (an empty or ASCII-whitespace line). A unit that opens with code or
//     holds a list item or rule says nothing (openingUnit).
//   - Bold around whole words ("the **build** is green") comes off the
//     unit first, only when every "**" pairs and flanks whole words
//     (unbold); any other "*" stays and refuses the unit.
//   - The unit holds only ASCII letters and digits, the space, and
//     . , ; : ! ? ' " ( ) - with the typographic quotes and dashes
//     (plainUnit). Any other character, Markdown or HTML (a backtick,
//     < > [ ] \ & * _ | # =), emoji, a look-alike or invisible rune, says
//     nothing.
//   - Its quotes and brackets balance (balanced): a unit that does not
//     is a piece of something larger, cut where it should not have been.
//   - Every token of the unit is ordinary (ordinary): a listed word or
//     name, a number of at most three digits, or a date, time or version
//     of a strict shape; no two numbers side by side, no two short
//     capitals, no run of short words. One token that is not says nothing.
//   - The whole reply, not only the unit, names no secret (namesSecret),
//     and holds no HTML that hides text (hiddenMarkup).
//
// Only when the whole unit passes is it said, as written, up to the last
// whole sentence that fits in MaxChars. That trim is the only part left
// out, and it only ever removes speech from a unit already cleared whole.
//
// The voice says only words that are on the owner's screen (the owner,
// 2026-12-18): nothing is said in place of what is left out, and when
// nothing is left Speech is "". The service then says OnScreen, one fixed
// sentence, for a reply that was to be spoken (spokenWordsWhy).
func Speech(reply string) string {
	said, _ := judge(reply)
	return said
}

// Check is what is said for a reply, and why nothing is when it is "": the
// rule that refuses it, and whether the opening or a later paragraph breaks
// it. The rule is fixed text that holds no word of the reply, so it may be
// printed or logged; what broke it is often the secret itself.
func Check(reply string) (said, rule string) {
	if Unshown(reply) {
		return "", "a reply the pad does not show"
	}
	return judge(reply)
}

// judge is Speech, and the first rule that refuses the reply when one does.
func judge(reply string) (said, rule string) {
	// A byte order mark opening the reply is its encoding, not text on the
	// screen; it is no letter, so the naming scan never reads it either.
	reply = strings.TrimPrefix(reply, "\ufeff")
	raw, ok := openingUnit(reply)
	if !ok {
		return "", "opening: it is not a paragraph of prose"
	}
	unit := unbold(raw)
	if !plainUnit(unit) {
		return "", "opening: a character that is not spoken"
	}
	if !balanced(unit) {
		return "", "opening: a quote or bracket that does not close"
	}
	if hiddenMarkup(reply) {
		return "", "later paragraph: HTML"
	}
	toks := strings.Fields(strings.ReplaceAll(unit, "—", " — "))
	say, rule := sayUnit(toks)
	if rule != "" {
		return "", "opening: " + rule
	}
	if namesSecret(reply) {
		if namesSecret(raw) {
			return "", "opening: words that can name a secret"
		}
		return "", "later paragraph: words that can name a secret"
	}
	var out []string
	length, start := 0, 0
	for i := range toks {
		if i+1 < len(toks) && !(endsSentence(toks[i]) && startsSentence(toks[i+1])) {
			continue
		}
		sent := strings.Join(say[start:i+1], " ")
		start = i + 1
		n := utf8.RuneCountInString(sent)
		if length > 0 {
			n++
		}
		if length+n > MaxChars {
			break
		}
		out = append(out, sent)
		length += n
	}
	if len(out) == 0 {
		return "", "opening: its first sentence is too long to speak"
	}
	return strings.Join(out, " "), ""
}

// unbold is the unit with its bold marks off, when every "*" in it is one
// of a "**" pair around whole words: an opening "**" at the unit's start
// or after a space or opening mark, before a rune that is neither a space
// nor "*"; a closing "**" after a rune that is neither, at the end or
// before a space or closing mark; openings and closings alternating, none
// nested, none left open. Otherwise the unit is returned as it is, and its
// "*" refuses it (plainUnit). The naming scan reads the raw reply, marks
// and all, so taking them off here hides nothing from it; the value rules
// read the words as the screen shows them ("**482** **917**" is two
// numbers).
func unbold(unit string) string {
	if !strings.Contains(unit, "*") {
		return unit
	}
	rs := []rune(unit)
	at := func(i int) rune {
		if i < 0 || i >= len(rs) {
			return ' '
		}
		return rs[i]
	}
	var b strings.Builder
	open := false
	for i := 0; i < len(rs); i++ {
		if rs[i] != '*' {
			b.WriteRune(rs[i])
			continue
		}
		if at(i+1) != '*' || at(i+2) == '*' {
			return unit // a single "*", or three or more
		}
		before, after := at(i-1), at(i+2)
		if !open {
			if !(before == ' ' || strings.ContainsRune(leadMarks, before)) || after == ' ' {
				return unit
			}
		} else if before == ' ' || !(after == ' ' || strings.ContainsRune(trailMarks, after)) {
			return unit
		}
		open = !open
		i++
	}
	if open {
		return unit
	}
	return b.String()
}

// unitMarks are the marks the spoken unit may hold besides ASCII letters,
// digits and the space.
const unitMarks = ".,;:!?'\"()-‘’“”–—"

// plainUnit is whether the unit holds only ASCII letters, digits, the
// space and unitMarks. It is an allowlist: invalid UTF-8, a control, a tab,
// a look-alike, an invisible, enclosed or letterlike rune, an emoji and
// every Markdown or HTML mark fail it without being named.
func plainUnit(unit string) bool {
	for _, r := range unit {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ':
		case strings.ContainsRune(unitMarks, r):
		default:
			return false
		}
	}
	return true
}

// balanced is whether the unit's brackets and quotes all close, each kind
// on its own count, and close nothing that was not open. A single quote
// inside a word is an apostrophe ("it's"); one after an s may close a
// quote or be a plural's ("users'"); one with no letter or digit before it
// opens, unless nothing or a closing mark follows it; any other closes.
func balanced(unit string) bool {
	var paren, curly, single int
	double := false
	rs := []rune(unit)
	for i, r := range rs {
		prev, next := rune(-1), rune(-1)
		if i > 0 {
			prev = rs[i-1]
		}
		if i+1 < len(rs) {
			next = rs[i+1]
		}
		switch r {
		case '(':
			paren++
		case ')':
			if paren--; paren < 0 {
				return false
			}
		case '“':
			curly++
		case '”':
			if curly--; curly < 0 {
				return false
			}
		case '"':
			double = !double
		case '‘':
			single++
		case '\'', '’':
			switch {
			case isAlnum(prev) && isAlnum(next): // "it's"
			case prev == 's' || prev == 'S':
				// "users'": a plural's, or the end of a quote.
				if single > 0 {
					single--
				}
			case isAlnum(prev) || next == -1 || strings.ContainsRune(".,;:!?)\"”’' ", next):
				if single--; single < 0 {
					return false
				}
			default:
				single++
			}
		}
	}
	return paren == 0 && curly == 0 && single == 0 && !double
}

func isAlnum(r rune) bool { return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }

// edge marks are what may wrap a token without being part of it: quotes,
// brackets and the marks that end a clause or a sentence.
const (
	leadMarks  = "(\"'“‘"
	trailMarks = ".,;:!?)\"'”’"
)

// trim is tok's core, without the marks around it.
func trim(tok string) (lead, core, trail string) {
	core = strings.TrimLeft(tok, leadMarks)
	lead = tok[:len(tok)-len(core)]
	c := strings.TrimRight(core, trailMarks)
	return lead, c, core[len(c):]
}

// endsSentence is whether tok ends with a mark that ends a sentence after
// an ordinary word that is not an abbreviation. It only places the trim to
// MaxChars, so a wrong answer costs speech, never a secret.
func endsSentence(tok string) bool {
	body := strings.TrimRight(tok, ")\"'”’")
	word := strings.TrimRight(body, ".!?")
	if word == body || strings.Contains(body[len(word):], "..") {
		return false // no mark, or an ellipsis
	}
	word = strings.TrimLeft(word, leadMarks)
	if utf8.RuneCountInString(word) < 2 || strings.ContainsAny(word, ".") {
		return false
	}
	return !abbreviations[strings.ToLower(word)] && known(word)
}

// startsSentence is whether tok begins with a capital, after at most an
// opening quote or bracket.
func startsSentence(tok string) bool {
	r, _ := utf8.DecodeRuneInString(strings.TrimLeft(tok, leadMarks))
	return unicode.IsUpper(r)
}

var abbreviations = setOf("mr mrs ms dr st vs etc approx jr sr inc ltd co fig rd ave mt dept est prof apt no vol jan feb mar apr jun jul aug sep sept oct nov dec mon tue wed thu fri sat sun")

// maxShortRun is the most words of one or two letters said in a row:
// "ad be do eh em ex go" spells a code in dictionary words, and English
// rarely runs past four ("if it is up to us" is five; it is left out).
const maxShortRun = 4

// sayUnit is how each token of the unit is said, and whether the unit may
// be said at all: rule is "", or the one that refuses it. It is only when
// every token is ordinary, no two numbers stand side by side, no two short capital names do ("OK AI", "T3 M4") and no
// more than maxShortRun short words do, anywhere in the unit.
func sayUnit(toks []string) (say []string, rule string) {
	said := make([]string, len(toks))
	var prev, prev2 string // the last two word cores that may date a year
	lastNumber, lastCapital, any := false, false, false
	shortRun := 0
	for i, tok := range toks {
		out, k := ordinary(tok, prev, prev2)
		lead, core, trail := trim(tok)
		switch k {
		case bad:
			return nil, "a word not on the list"
		case number:
			if lastNumber {
				return nil, "two numbers side by side" // "492 817": two numbers are a code
			}
			lastNumber, lastCapital, shortRun = true, false, 0
		case dateYear:
			// "Dec 15, 2026": the year follows its day, and a number after
			// it is a code.
			lastNumber, lastCapital, shortRun = true, false, 0
		case word:
			lastNumber = false
			capital := shortCapital(core)
			if capital && lastCapital {
				return nil, "two short names in capitals side by side" // "OK AI": two short capitals are a code
			}
			lastCapital = capital
			if len(contractionBase(core)) <= 2 {
				if shortRun++; shortRun > maxShortRun {
					return nil, "more than four short words in a row"
				}
			} else {
				shortRun = 0
			}
		}
		if k == mark {
			// Nothing dates a year across a mark ("in - 1987").
			prev, prev2 = "", ""
		} else {
			// Nor across a stop, a colon or a dash: only a day's comma
			// and a month's abbreviating dot keep a date going. Nor into
			// a bracket or quote ("Dec (15, 2026)").
			if !(trail == "" || trail == "," && dayOfMonth.MatchString(core) || trail == "." && monthAbbr[core]) {
				core = ""
			}
			if lead != "" {
				prev = ""
			}
			prev2, prev = prev, core
		}
		if k != mark {
			any = true
		}
		said[i] = out
	}
	if !any {
		return nil, "no words, only marks"
	}
	return said, ""
}

// shortCapital is whether a word is a short name in capitals ("OK", "AI",
// "T3"): two such side by side spell a code. "I" and "A" are words.
func shortCapital(core string) bool {
	core = contractionBase(core)
	return len(core) == 2 && strings.ToUpper(core) == core && core != strings.ToLower(core)
}

// contractionBase is a word without its possessive or contraction, with
// either apostrophe: "OK’s" is OK, "ad'd" is ad, "don't" is don.
func contractionBase(core string) string {
	base, suffix, cut := strings.Cut(strings.ReplaceAll(core, "’", "'"), "'")
	if !cut {
		return core
	}
	switch suffix {
	case "s", "d", "ll", "re", "ve", "m", "t":
		return base
	}
	return core
}

type kind int

const (
	bad kind = iota
	word
	number
	dateYear
	mark
)

// ordinary is how one token is said and what kind it is; bad if it is not
// provably ordinary. prev and prev2 are the two word cores before it, as
// written, for a year after "in" or a month.
func ordinary(tok, prev, prev2 string) (string, kind) {
	if strings.Trim(tok, leadMarks+trailMarks+"-–—") == "" {
		return tok, mark
	}
	lead, core, trail := trim(tok)
	if lead != "" {
		prev, prev2 = "", "" // "in (1987)": a bracket or quote parts a date
	}
	if said, ok := numeral(core, prev, prev2); ok {
		if year.MatchString(core) && dayOfMonth.MatchString(prev) && monthNames[prev2] {
			if !calendarDay(prev2, prev, core) {
				return "", bad // "Feb 31, 2026"
			}
			return lead + said + trail, dateYear
		}
		return lead + said + trail, number
	}
	if said, ok := spokenNames[core]; ok {
		// "e.g." is "for example": its own dot is not a stop.
		return lead + said + strings.TrimPrefix(trail, "."), word
	}
	if known(core) {
		return tok, word
	}
	return "", bad
}

// known is whether core is a word: a listed name exactly as listed, with
// at most a possessive; a listed compound or word all in lowercase or with
// a capital first, with a contraction or possessive on a word. Only ASCII
// is known. An unlisted acronym, a camelCase name or a word in capitals is
// not known.
func known(core string) bool {
	core = strings.ReplaceAll(core, "’", "'")
	if core == "" {
		return false
	}
	for i := 0; i < len(core); i++ {
		if core[i] >= utf8.RuneSelf {
			return false
		}
	}
	base, suffix, cut := strings.Cut(core, "'")
	if names[core] || cut && suffix == "s" && names[base] {
		return true // "iPad", "iPad's"
	}
	if strings.ContainsAny(core[1:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return false
	}
	lower := strings.ToLower(core)
	if listed(lower) || compounds[lower] || prefixed(lower) {
		return true // "o'clock", "don't"
	}
	if !cut {
		return false
	}
	switch suffix {
	case "s", "d", "ll", "re", "ve", "m":
		lowerBase := strings.ToLower(base)
		return listed(lowerBase) || compounds[lowerBase] || prefixed(lowerBase)
	}
	return false
}

// numeral is how a number of an ordinary shape is said: a plain number of
// at most three digits; a decimal or a version of three parts, of at most
// four digits; an ordinal; a count with a unit of at most four digits; a
// time of day; a calendar date in
// ISO form; and a year after "in", "since" and the like, after a month, or
// after a month and its day. No number but zero starts with a zero.
func numeral(core, prev, prev2 string) (string, bool) {
	switch {
	case plainNumber.MatchString(core), decimal.MatchString(core) && digitCount(core) <= 4,
		withUnit.MatchString(core) && digitCount(core) <= 4:
		return core, true
	case ordinal.MatchString(core):
		return core, ordinalSuffix(core)
	case clock.MatchString(core):
		m := clock.FindStringSubmatch(core)
		hour, minute := atoi(m[1]), atoi(m[2])
		if m[3] != "" {
			// "3:30pm": a twelve-hour time, no leading zero.
			return core, hour >= 1 && hour <= 12 && m[1][0] != '0' && minute < 60
		}
		return core, hour < 24 && minute < 60 && m[1] != "0" // "00:30", not "0:30"
	case isoDate.MatchString(core):
		if _, err := time.Parse("2006-01-02", core); err != nil {
			return "", false
		}
		m := isoDate.FindStringSubmatch(core)
		return strings.TrimPrefix(m[3], "0") + " " + months[atoi(m[2])] + " " + m[1], true
	case year.MatchString(core):
		return core, yearLead[strings.ToLower(prev)] || monthNames[prev] ||
			dayOfMonth.MatchString(prev) && monthNames[prev2]
	}
	return "", false
}

// ordinalSuffix is whether an ordinal's suffix is its number's: 1st,
// 2nd, 3rd, 11th, 12th, 13th, 21st.
func ordinalSuffix(core string) bool {
	n, suffix := atoi(core[:len(core)-2]), core[len(core)-2:]
	want := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			want = "st"
		case 2:
			want = "nd"
		case 3:
			want = "rd"
		}
	}
	return suffix == want
}

const n3 = `(?:0|[1-9]\d{0,2})` // a number of at most three digits, no leading zero

var (
	plainNumber = regexp.MustCompile(`^` + n3 + `$`)
	decimal     = regexp.MustCompile(`^v?` + n3 + `(?:\.\d{1,3}|(?:\.` + n3 + `){2})$|^v` + n3 + `$`)
	ordinal     = regexp.MustCompile(`^[1-9]\d{0,2}(?:st|nd|rd|th)$`)
	withUnit    = regexp.MustCompile(`^` + n3 + `(?:\.\d)?(?:x|k|ms|s|m|h|kb|mb|gb|tb|KB|MB|GB|TB|px|fps|Hz|kHz|MHz|GHz)$`)
	clock       = regexp.MustCompile(`^(\d{1,2}):(\d{2})(am|pm)?$`)
	isoDate     = regexp.MustCompile(`^((?:19|20)\d{2})-(\d{2})-(\d{2})$`)
	year        = regexp.MustCompile(`^(?:19|20)\d{2}$`)
	dayOfMonth  = regexp.MustCompile(`^(?:[1-9]|[12]\d|3[01])$`)
	months      = []string{"", "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	yearLead    = setOf("in since by until till from before after during of early late mid")
	// monthNames are written with their capital: "may" and "march" are verbs.
	monthNames = setOf("January February March April May June July August September October November December Jan Feb Mar Apr Jun Jul Aug Sep Sept Oct Nov Dec")
	// monthAbbr are the months whose dot abbreviates: after "May." or
	// "June." the dot is a stop.
	monthAbbr = setOf("Jan Feb Mar Apr Jun Jul Aug Sep Sept Oct Nov Dec")
)

// calendarDay is whether a month's name, a day and a year name a day
// that exists: not "Feb 31, 2026".
func calendarDay(month, day, yr string) bool {
	m := 0
	for i, name := range months {
		if i > 0 && name[:3] == month[:min(3, len(month))] {
			m = i
			break
		}
	}
	d := atoi(day)
	return m > 0 && time.Date(atoi(yr), time.Month(m), d, 0, 0, 0, 0, time.UTC).Day() == d
}

func digitCount(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			n++
		}
	}
	return n
}

func atoi(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		n = n*10 + int(s[i]-'0')
	}
	return n
}

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// Unshown is whether the pad hides an agent reply from the transcript: one
// that is only the Overseer's "·" (U+00B7), or empty, whatever whitespace is around
// it. It mirrors is_dot_reply in the pad's shown.luau, which decides what
// the transcript shows and so what the pad asks to have spoken; this is
// the daemon's own refusal of the same thing.
func Unshown(reply string) bool {
	bare := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, reply)
	// A reply with no words yet is not shown either (shown.luau).
	return bare == "·" || bare == ""
}
