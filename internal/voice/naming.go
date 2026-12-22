// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// namesSecret is whether the reply, anywhere in it and not only in its
// spoken unit, names a secret: a secret's value may be in the unit and its
// name in a later paragraph ("Velvet sunset.\n\nThat is your password.").
//
// The reply is folded to a stream of letters
// (letterStream): NFKC, lower case, accents off, look-alikes to the letter
// they look like, and every rune that is not a letter dropped, so no mark,
// emphasis, joiner, space, link or digit between two letters can part
// them. Any stem (stems) anywhere in that stream names a secret, across
// words too ("pass word", "p i n", "**pa**ss"). There are two exceptions,
// each checked per occurrence: an exact whitespace-delimited word on a
// short list (excused), and two ordinary words side by side whose ends
// happen to spell a stem (joinedAt). Both read only what is written plainly:
// a mark, a boundary or a folded character (foldMark) in the way means no
// exception. No phrase is an exception: "the voice code" and "the backup
// failed" are also how a secret is named (the review of 2026-12-22).
//
// The stream is read in several views, and any view naming a secret is
// enough, so a view that takes out too much costs nothing: the reply as
// written (a stem in a link's destination); as rendered, a destination with
// no space in it gone (rendered), which reads a link inside a parenthesis
// with spaces ("[a](b pa[](u)ssword c)") that CommonMark does not take as a
// link; and with every link's tail, reference label and footnote mark gone
// whatever it holds, a title, spaces, a "<...>" destination (stripped),
// with images as their alt text and gone. A stem that something hidden on
// the screen splits is whole in one of them. Each view is read as written
// and with digits and signs read as the letters they stand for inside a
// word ("p4ssw0rd", "l0g1n", "cr3d3n714l").
//
// "2FA" holds a digit, so it is looked for in each view on its own, with
// digits kept (names2FA).
func namesSecret(reply string) bool {
	reply = folded(reply)
	for _, view := range []string{reply, rendered(reply), stripped(reply, true), stripped(reply, false)} {
		if names2FA(view) {
			return true
		}
		for _, leet := range []bool{false, true} {
			if streamNamesSecret(view, leet) {
				return true
			}
		}
	}
	return false
}

// foldMark is put where a view does not show the reply as it was written: a
// rune NFKC turned into a letter, a digit or a space, or something a link
// or footnote hid. It is a word joiner: every rule that finds a name looks
// past it, and no word that holds one is plain (pureWord), so what it marks
// is never excused.
const foldMark = '\u2060'

// folded is s in NFKC, with a foldMark at every letter, digit and space
// NFKC made of another rune ("𝐢𝐧", "ⓘⓝ", "ｉｎ", a no-break space).
func folded(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteRune(r)
		if r < utf8.RuneSelf {
			continue
		}
		for _, f := range norm.NFKC.String(string(r)) {
			if f < utf8.RuneSelf && f != r && (isAlnum(f) || f == ' ') {
				if f == ' ' {
					b.WriteRune(' ') // a word of its own: it parts two words, and spoils neither
				}
				b.WriteRune(foldMark)
				if f == ' ' {
					b.WriteRune(' ')
				}
				break
			}
		}
	}
	return norm.NFKC.String(b.String())
}

// names2FA is whether a view names "2FA" or "2-factor": the view's letters
// and ASCII digits, every other mark dropped ("2-FA", "2 FA", "２ＦＡ" after
// NFKC), hold "2fa" or "2fas" ending its word, or "2factor". Any rune that
// is neither a letter nor an ASCII digit ends a word, not only whitespace
// ("2FA-enabled", "2FA/SMS", "2FA=482"). "2 fails" does not match.
func names2FA(view string) bool {
	var b []byte
	var end []bool // whether b[i] is the last letter or digit of its word
	for _, r := range view {
		c, letter := letterOf(r)
		if r >= '0' && r <= '9' {
			c = byte(r)
		} else if !letter {
			if len(end) > 0 {
				end[len(end)-1] = true
			}
			continue
		}
		if c != 0 { // a letter read as none neither joins nor parts
			b, end = append(b, c), append(end, false)
		}
	}
	if len(end) > 0 {
		end[len(end)-1] = true
	}
	for at := 0; ; {
		i := bytes.Index(b[at:], []byte("2f"))
		if i < 0 {
			return false
		}
		i += at
		at = i + 1
		rest := b[i:]
		if bytes.HasPrefix(rest, []byte("2factor")) {
			return true
		}
		if bytes.HasPrefix(rest, []byte("2fa")) && (end[i+2] || len(rest) > 3 && rest[3] == 's' && end[i+3]) {
			return true
		}
	}
}

// stems are what name a secret anywhere in the letter stream. None holds
// another, so each is needed on its own: "pass" holds password,
// passphrase, passcode, passkey and passwd; "key" apikey, privatekey and
// keychain; "pin" pincode; "otp" totp and hotp.
var stems = []string{
	"pass", "pwd", "pin", "otp", "mfa", "cvv", "cvc", "puk", "key", "code", "token", "secret",
	"credential", "login", "signin", "seed", "mnemonic", "recovery", "backup", "wallet", "vault",
	"cookie", "bearer", "authoriz", "authoris", "combination", "creds", "twofactor",
}

// excused are the exact words, by stem, whose occurrence of the stem does
// not name a secret: the whole whitespace-delimited word, folded to its
// letters, must be one of them. "pass", "key" and "code" alone are never
// excused, nor is any plural or compound not listed.
var excused = map[string]map[string]bool{
	"pass": setOf("passed passes passing passage passages compass bypass bypassed bypasses bypassing " +
		"passion passionate compassion encompass encompasses impasse passenger passengers passive surpass surpassed overpass trespass"),
	"pin": setOf("ping pings pinged pinging spin spins spinning spinner opinion opinions " +
		"pinned pinning unpinned happiness spine spines pink pine pines pinch pinched pinpoint pinpointed pinpointing pint"),
	"key": setOf("keyboard keyboards keystroke keystrokes keyword keywords monkey turkey hockey " +
		"whiskey donkey jockey keymap keymaps"),
	"signin": setOf("designing redesigning assigning reassigning resigning consigning"),
	"otp":    setOf("footprint footprints footpath footpaths hotplate"),
	"code": setOf("codex codexs codebase codebases decode decoded decoder decodes decoding " +
		"encode encoded encoder encodes encoding unicode codec codecs xcode"),
}

// excusedAt is whether the stem found at stream[i:] is excused: it lies
// within one word, that word is plain (pureWord), and it is listed for the
// stem, or the stem is "pin" and the word a dictionary word ending "-ping"
// or "-pings" ("typing", "keeping", "dropping"; none holds a second "pin"). A word glued to anything by a mark, a
// digit or an operator ("code=x", "my_pin_g", "key/board") is never
// excused, though its letters spell a listed word.
func (s *letterStream) excusedAt(stem string, i int) bool {
	t := s.tokOf[i]
	if s.tokOf[i+len(stem)-1] != t || !s.pure[t] {
		return false
	}
	word := s.letters[s.starts[t]:s.ends[t]]
	if len(word) <= maxExcused && excused[stem][string(word)] {
		return true
	}
	return stem == "pin" && words()[string(word)] &&
		(bytes.HasSuffix(word, []byte("ping")) || bytes.HasSuffix(word, []byte("pings")))
}

// maxExcused is the length of the longest excused word.
var maxExcused = func() int {
	n := 0
	for _, ws := range excused {
		for w := range ws {
			n = max(n, len(w))
		}
	}
	return n
}()

// pureMarks are what may wrap a word that is excused: prose's quotes,
// brackets and stops, and emphasis or code marks around the whole word.
const pureMarks = leadMarks + trailMarks + "*_`"

// pureWord is whether a whitespace-delimited token is a plain word: ASCII
// letters alone once the marks around it are off, with at most a
// possessive "'s" ("Codex's"), in lowercase, with a capital first or in
// capitals. Nothing inside it parts or joins letters, nor picks some of them
// out ("PASSage").
func pureWord(tok string) bool {
	core := strings.Trim(tok, pureMarks)
	core = strings.TrimSuffix(strings.TrimSuffix(core, "'s"), "’s")
	if core == "" {
		return false
	}
	for i := 0; i < len(core); i++ {
		if c := core[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return core[1:] == strings.ToLower(core[1:]) || core == strings.ToUpper(core)
}

// bareWord is whether a token is lowercase ASCII letters and nothing else.
func bareWord(tok string) bool {
	for i := 0; i < len(tok); i++ {
		if tok[i] < 'a' || tok[i] > 'z' {
			return false
		}
	}
	return tok != ""
}

// letterStream is a view's letters, with each letter's word: the words are
// what whitespace parts.
type letterStream struct {
	letters      []byte   // ASCII letters; any other letter is 0
	tokOf        []int32  // the word of each letter
	starts, ends []int    // each word's letters
	pure         []bool   // whether each word is plain (pureWord)
	toks         []string // each word, as the view has it
	spaced       []bool   // whether one plain space, and nothing else, parts each word from the one before
}

// joinedAt is whether the stem found at stream[i:] is only an accident of
// two ordinary words side by side: "not play" (otp), "map inside" (pin).
// Both are bare lowercase words of the dictionary with one space between
// them; a capital, a mark, a line break or a folded character on either is
// no accident to rely on. The stem begins after the first word's first
// letter and ends before the second word's last, so a reader sees neither
// end of it as a word: "pass word", "log in", "temp ass word" and "auto
// ken" are names spelled apart. Nor may the second word go on as the name
// itself does, in a plural or a past ("auto kens").
//
// "pin" alone may end with its word, "in", and only after the words of
// beforeIn: "keep in", "up in".
func (s *letterStream) joinedAt(stem string, i int) bool {
	first, last := int(s.tokOf[i]), int(s.tokOf[i+len(stem)-1])
	if last != first+1 || !s.spaced[last] || i == s.starts[first] {
		return false
	}
	a, b := s.toks[first], s.toks[last]
	if !bareWord(a) || !bareWord(b) || !words()[a] || !words()[b] {
		return false
	}
	if stem == "pin" && b == "in" {
		return beforeIn[a]
	}
	return !nameEndings[string(s.letters[i+len(stem):s.ends[last]])]
}

// beforeIn are the words "in" may follow though the two spell "pin".
var beforeIn = setOf("keep stop up step drop jump pop slip wrap group sleep loop")

// nameEndings are what is left of the second word when the stem runs to its
// end, or to the ending a name takes: "" and "s" ("wal let", "wal lets").
var nameEndings = map[string]bool{"": true, "s": true, "es": true, "d": true, "ed": true}

// wild is a glyph in a word that the fold cannot read but a reader may
// read as a letter: it matches any letter of a stem. iOrL is a "1", "|" or
// "!" read as a letter: it matches i or l.
const (
	wild = '?'
	iOrL = '1'
)

// streamNamesSecret is whether a view, read with leet (digits and signs
// inside a word as letters) or without, names a secret: a stem found and
// not excused.
func streamNamesSecret(view string, leet bool) bool {
	var s letterStream
	var wilds []int
	end := 0 // where the word before ends in the view
	for w := range strings.FieldsFuncSeq(view, unicode.IsSpace) {
		at := end + strings.Index(view[end:], w)
		s.toks = append(s.toks, w)
		s.spaced = append(s.spaced, view[end:at] == " ")
		end = at + len(w)
		start := len(s.letters)
		s.letters = foldWord(s.letters, w, leet)
		for i := start; i < len(s.letters); i++ {
			s.tokOf = append(s.tokOf, int32(len(s.starts)))
			if s.letters[i] == wild || s.letters[i] == iOrL {
				wilds = append(wilds, i)
			}
		}
		s.starts = append(s.starts, start)
		s.ends = append(s.ends, len(s.letters))
		s.pure = append(s.pure, pureWord(w))
	}
	for _, stem := range stems {
		b := []byte(stem)
		for at := 0; ; {
			i := bytes.Index(s.letters[at:], b)
			if i < 0 {
				break
			}
			i += at
			if !s.excusedAt(stem, i) && !s.joinedAt(stem, i) {
				return true
			}
			at = i + 1
		}
		// A stem over a wild glyph or an i-or-l is never excused: no listed
		// word holds one. Each window that holds one is tried once.
		next := 0
		for _, w := range wilds {
			for i := max(next, w-len(b)+1); i <= w && i+len(b) <= len(s.letters); i++ {
				if wildMatch(s.letters[i:i+len(b)], b) {
					return true
				}
			}
			next = w + 1
		}
	}
	return false
}

// wildMatch is whether letters spell stem, a wild glyph matching any
// letter and an i-or-l matching i or l.
func wildMatch(letters, stem []byte) bool {
	for i, c := range letters {
		if c != stem[i] && c != wild && !(c == iOrL && (stem[i] == 'i' || stem[i] == 'l')) {
			return false
		}
	}
	return true
}

// foldWord appends a word's letters to out. In a word with an ASCII
// letter, a letter outside ASCII that no fold maps ("pаss" with an
// unlisted look-alike) is wild; in a word with any letter, so is a symbol
// outside ASCII ("℘assword"): a glyph drawn like a letter that no table
// lists still holds a stem's place. A word of other letters alone
// ("пароль" read as itself) gives no letter a stem can match.
//
// Read with leet, a digit is a letter wherever it stands, also in a word
// of digits alone ("533 d" for "seed"), and a sign ("$", "@", "+") is one
// in a word with a letter; "!" and "|" only between two letters (between),
// since they end and open words as marks ("Done!").
//
// A ligature is its two letters ("paßword", "cꝏkie"). A number outside ASCII that NFKC leaves alone
// ("❶", "⓿") in a word with a letter is wild, like a symbol.
func foldWord(out []byte, w string, leet bool) []byte {
	hasLetter, hasASCII := false, false
	for _, r := range w {
		if c, ok := letterOf(r); ok {
			hasLetter = true
			hasASCII = hasASCII || c != 0
		}
	}
	rs := []rune(w)
	for i, r := range rs {
		if two, ok := ligatures[r]; ok {
			out = append(out, two...)
			continue
		}
		if c, ok := letterOf(r); ok {
			if c == 0 && hasASCII {
				c = wild
			}
			out = append(out, c)
			continue
		}
		if leet && (r >= '0' && r <= '9' || hasLetter && (!strings.ContainsRune("!|", r) || between(rs, i))) {
			if c := leetOf(r); c != 0 {
				out = append(out, c)
				continue
			}
		}
		if hasLetter && r >= 0x80 && (unicode.IsSymbol(r) || unicode.IsNumber(r)) {
			out = append(out, wild)
		}
	}
	return out
}

// ligatures are letters NFKC leaves alone that a reader reads as two.
var ligatures = map[rune]string{'ß': "ss", 'ẞ': "ss", 'ꝏ': "oo", 'Ꝏ': "oo", 'ꜷ': "au", 'Ꜷ': "au"}

// between is whether rs[i] has a letter on each side: "!" and "|" end
// and open words as marks ("Done!"), and stand for a letter only inside
// one ("p!n"). A digit, another "!" or "|" counts as a letter beside it
// ("cr3d3n7!4l", "wa||et"), and emphasis, a joiner or a combining mark
// between is looked past ("p**!**n"). The look stops at the first rune that
// is none of these, so each rune is looked at from at most the "!" or "|"
// on each side of it: linear.
func between(rs []rune, i int) bool {
	return inWord(rs, i, -1) && inWord(rs, i, 1)
}

// inWord is whether the rune next to rs[i] in direction dir, past any
// emphasis marks, joiners and combining marks, is a letter, a digit, "!" or
// "|".
func inWord(rs []rune, i, dir int) bool {
	for j := i + dir; j >= 0 && j < len(rs); j += dir {
		r := rs[j]
		if _, ok := letterOf(r); ok || r >= '0' && r <= '9' || r == '!' || r == '|' {
			return true
		}
		if !(r == '*' || r == '_' || r == '~' || unicode.Is(unicode.Cf, r) || unicode.IsMark(r)) {
			return false
		}
	}
	return false
}

// letterOf is the lower-case ASCII letter r is read as, 0 for a letter
// that is read as none, and false for a rune that is no letter. Accents
// come off ("é" is e) and look-alikes map (confusables).
func letterOf(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r), true
	case r >= 'A' && r <= 'Z':
		return byte(r) + 'a' - 'A', true
	case r < 0x80:
		return 0, false
	}
	if c, ok := confusables[r]; ok {
		return c, true
	}
	if !unicode.IsLetter(r) {
		return 0, false
	}
	for _, d := range norm.NFD.String(string(unicode.ToLower(r))) {
		if d >= 'a' && d <= 'z' {
			return byte(d), true
		}
		if !unicode.IsMark(d) {
			break
		}
	}
	return 0, true
}

// leetOf is the letter a digit or sign stands for: 0 for none.
func leetOf(r rune) byte {
	switch r {
	case '0':
		return 'o'
	case '3':
		return 'e'
	case '4', '@':
		return 'a'
	case '5', '$':
		return 's'
	case '6', '9':
		return 'g'
	case '7', '+':
		return 't'
	case '2':
		return 'z'
	case '8':
		return 'b'
	case '1', '|', '!':
		return iOrL
	}
	return 0
}

// confusables are runes a reader takes for a Latin letter that NFKC leaves
// alone: Cyrillic, Greek and Armenian look-alikes, Latin small capitals
// and IPA letters, and the letter symbols (regional indicators, negative
// circled and squared letters, ©, ®, ℗, ℮).
var confusables = func() map[rune]byte {
	m := map[rune]byte{}
	for _, pair := range strings.Fields(
		"аa еe оo рp сc уy хx іi јj ѕs ԁd һh ӏl ԛq ԝw үy вb кk мm нh тt " +
			"Аa Вb Еe Кk Мm Нh Оo Рp Сc Тt Хx Уy Іi Јj Ѕs Ԁd Ԛq Ԝw Үy " +
			"Αa Βb Εe Ζz Ηh Ιi Κk Μm Νn Οo Ρp Τt Υy Χx αa οo ρp νv τt ιi κk υu χx εe " +
			"օo սu հh ոn ɡg ɑa ɩi ıi ȷj " +
			"ᴀa ʙb ᴄc ᴅd ᴇe ɢg ʜh ɪi ᴊj ᴋk ʟl ᴍm ɴn ᴏo ᴘp ʀr ꜱs ᴛt ᴜu ᴠv ᴡw ʏy ᴢz " +
			"©c ®r ℗p ℮e ¡i §s ¶p") {
		r := []rune(pair)
		m[r[0]] = byte(r[1])
	}
	for i := range rune(26) {
		for _, base := range []rune{0x1F130, 0x1F150, 0x1F170, 0x1F1E6} {
			m[base+i] = byte('a' + i)
		}
	}
	return m
}()

// hiddenMarkupPattern is HTML a reader does not see as written: a tag,
// comment, declaration or autolink, or a character reference.
var hiddenMarkupPattern = regexp.MustCompile(`<[A-Za-z/!?]|&(?:#[0-9]+|#[xX][0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);`)

// hiddenMarkup is whether the reply holds, anywhere, HTML that can hide or
// spell text ("p<b></b>assword", "&#x70;assword"). Agent replies almost
// never do, so it silences the reply rather than being rendered.
func hiddenMarkup(reply string) bool {
	return hiddenMarkupPattern.MatchString(reply)
}

// rendered is s as a reader sees a link whose destination holds no space:
// the destination gone ("[pa](https://a.co)ssword" reads "password").
// Brackets and parentheses are matched, nested, in one pass, so it is
// linear. Every other shape of a link is read by stripped.
func rendered(s string) string {
	paren := matches(s)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == ']' && i+1 < len(s) && s[i+1] == '(' && paren[i+1] > 0 {
			b.WriteByte(']')
			b.WriteRune(foldMark)
			i = paren[i+1]
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// matches is, for each "(" in s, the index of the parenthesis that closes
// it, or 0. A backslash escapes the byte after it. A parenthesis does not
// close across whitespace, as such a destination holds none.
func matches(s string) (paren []int) {
	paren = make([]int, len(s))
	var ps []int
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			ps = append(ps, i)
		case ')':
			if len(ps) > 0 {
				paren[ps[len(ps)-1]] = i
				ps = ps[:len(ps)-1]
			}
		case ' ', '\t', '\n', '\r', '\f', '\v':
			ps = ps[:0]
		}
	}
	return paren
}

// stripped is s with what a link hides taken out bluntly, whatever its
// shape: each "(...)" right after a "]" (a link's tail, its destination and
// title, spaces and all), each "[...]" right after a "]" (a reference
// label), each "[^...]" (a footnote mark), and each "![...]" unless alt,
// all with what they hold; every other bracket goes and what it holds
// stays. Only brackets that close are taken (closers). It is linear.
func stripped(s string, alt bool) string {
	bracket, paren := closers(s)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		after := i > 0 && s[i-1] == ']'
		switch {
		case s[i] == '(' && paren[i] > 0 && after:
			b.WriteRune(foldMark)
			i = paren[i]
		case s[i] == '[' && bracket[i] > 0 &&
			(after || s[i+1] == '^' || !alt && i > 0 && s[i-1] == '!'):
			b.WriteRune(foldMark)
			i = bracket[i]
		case strings.IndexByte("[]()", s[i]) >= 0:
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// closers is, for each "[" and "(" in s, the index of what closes it, or
// 0. Each kind nests on its own stack, across whitespace. A backslash
// escapes the byte after it. A "<" that opens a parenthesis, spaces aside,
// is a "<...>" destination up to the next ">", and its brackets are not
// read ("(<1)b>)").
func closers(s string) (bracket, paren []int) {
	bracket, paren = make([]int, len(s)), make([]int, len(s))
	var bs, ps []int
	last := byte(0)  // the last byte that is not a space
	noClose := false // whether no ">" is left: looked for once, so linear
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '<':
			if last == '(' && !noClose {
				if j := strings.IndexByte(s[i:], '>'); j > 0 {
					i += j
				} else {
					noClose = true
				}
			}
		case '[':
			bs = append(bs, i)
		case ']':
			if len(bs) > 0 {
				bracket[bs[len(bs)-1]] = i
				bs = bs[:len(bs)-1]
			}
		case '(':
			ps = append(ps, i)
		case ')':
			if len(ps) > 0 {
				paren[ps[len(ps)-1]] = i
				ps = ps[:len(ps)-1]
			}
		}
		if i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' {
			last = s[i]
		}
	}
	return bracket, paren
}
