// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What an agent is not shown of a text: where anyone is, how to reach them,
// and what opens anything. This is the only redactor. Every answer of `jevons
// mcp` goes through it (RedactJSON, or Redact for text), and so does every
// text of a state view. It errs towards hiding: a pair of prices that could
// be a place is hidden too.
//
// It reads forms, not meaning: a street address in words, or a number spelt
// out, stays.

// redaction replaces each match of re by with. ok, when set, must hold for
// the match: text[at[0]:at[1]], and its groups as FindSubmatchIndex gives them.
type redaction struct {
	re   *regexp.Regexp
	with string
	ok   func(text string, at []int) bool
}

const (
	redactPlace = "[a place]"
	redactMap   = "[a map link]"
	redactPhone = "[a phone number]"

	// The hosts and paths that name a place, with or without a scheme, plain
	// or percent-encoded inside another link.
	redactScheme = `(?:https?(?::|%3A)(?:/|%2F){2})?(?:[a-z0-9-]+\.)*`
	redactMaps   = redactScheme + `(?:maps\.google\.[a-z.]{2,6}|google\.[a-z.]{2,6}(?:/|%2F)maps|maps\.apple(?:\.com)?|maps\.app\.goo\.gl|goo\.gl(?:/|%2F)maps|` +
		`openstreetmap\.org|osm\.org|waze\.com|bing\.com(?:/|%2F)maps|what3words\.com|w3w\.co)`
	// The rest of a link: to a space, a quote or an angle bracket. An
	// apostrophe is part of it: a place's name has them (O'Connell+St).
	redactRest = `[^\s"<>]*`

	redactNumber = `[-+−–]?\d{1,3}\.\d{2,}`
	redactDegree = `(?:\s*[°º]|\s*deg(?:rees?)?\b\.?)`
	// Minutes and seconds, each with its mark, written or escaped.
	redactMinutes = `\s*\d{1,2}(?:\.\d+)?\s*(?:\\?['′’]|min(?:utes?)?\b|m\b)?`
	redactSeconds = `\s*\d{1,2}(?:\.\d+)?\s*(?:\\?["″”]|''|sec(?:onds?)?\b|s\b)?`
	redactSide    = `\s*(?:[NSEW]\b|north\b|south\b|east\b|west\b)`
)

// redactRelay is links to a live location share on host.
func redactRelay(host string) redaction {
	return redaction{re: regexp.MustCompile(`(?i)(?:https?(?::|%3A)(?:/|%2F){2})?` + regexp.QuoteMeta(host) + redactRest), with: "[a live location link]"}
}

func redactHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Host
}

// redactions, in order: a link before the parts of it, a place before the
// numbers in it.
var redactions = []redaction{
	redactRelay(redactHost(signalRelay)),
	// A link's label is the place's name as often as not.
	{re: regexp.MustCompile(`(?i)!?\[[^\]\n]*\]\(\s*<?` + redactMaps + redactRest), with: redactMap},
	{re: regexp.MustCompile(`(?i)<` + redactMaps + `[^>\n]*>`), with: redactMap},
	{re: regexp.MustCompile(`(?i)<a\s[^>]*` + redactMaps + `[^>]*>[^<]*(?:</a>)?`), with: redactMap},
	{re: regexp.MustCompile(`(?i)` + redactMaps + redactRest), with: redactMap, ok: redactWordStart},
	{re: regexp.MustCompile(`(?i)\b(?:maps|comgooglemaps|comgooglemaps-x-callback|waze|google\.navigation):` + redactRest), with: redactMap,
		ok: func(text string, at []int) bool {
			m := strings.ToLower(text[at[0]:at[1]])
			return strings.Contains(m, "://") || strings.Contains(m, "q=")
		}},
	{re: regexp.MustCompile(`(?i)\bgeo:[-+]?\d[^\s"']*`), with: redactPlace},
	{re: regexp.MustCompile(`///\p{L}+\.\p{L}+\.\p{L}+`), with: redactPlace, ok: func(text string, at []int) bool { return at[0] == 0 || text[at[0]-1] != ':' }},
	{re: regexp.MustCompile(`\b[23456789CFGHJMPQRVWX]{4,8}\+[23456789CFGHJMPQRVWX]{2,3}\b`), with: redactPlace},

	{re: regexp.MustCompile(`(?i)\b(https?://)[^\s/@"']+@`), with: "${1}[hidden]@"},
	{re: regexp.MustCompile(`(?i)\b(https?://[^\s"'?#]+)[?#][^\s"']*`), with: "$1?[query]"},

	// Coordinates that say what they are.
	{re: regexp.MustCompile(`(?i)\b(?:lat|latitude|lon|lng|long|longitude)\\?["']?\s*[:=]\s*\\?["']?` + `[-+−–]?\d{1,3}(?:\.\d+)?`), with: redactPlace},
	{re: regexp.MustCompile(`[a-z0-9_](?:Lat|Latitude|Lon|Lng|Long|Longitude|_lat|_latitude|_lon|_lng|_longitude)\\?["']?\s*[:=]\s*\\?["']?` + `[-+−–]?\d{1,3}(?:\.\d+)?`), with: redactPlace},
	{re: regexp.MustCompile(`(?i)\b(?:lat|latitude|lon|lng|longitude)\.?(?:\s+(?:is|of|about))?\s+[-+−–]?\d{1,3}(?:\.\d+)?`), with: redactPlace},
	// Degrees, minutes and seconds, or decimal degrees, with a side.
	{re: regexp.MustCompile(`(?i)[-+−–]?\d{1,3}(?:\.\d+)?` + redactDegree + `(?:` + redactMinutes + `(?:` + redactSeconds + `)?)?` + redactSide), with: redactPlace},
	{re: regexp.MustCompile(`\b[NSEW]\s*\d{1,3}(?:\.\d+)?` + `\s*[°º]` + `(?:` + redactMinutes + `(?:` + redactSeconds + `)?)?`), with: redactPlace},
	{re: regexp.MustCompile(`\d{1,3}\s*[°º]\s*\d{1,2}(?:\.\d+)?\s*\\?['′’](?:` + redactSeconds + `)?`), with: redactPlace},
	{re: regexp.MustCompile(`\d{1,3}[ -]\d{1,2}[ -]\d{1,2}(?:\.\d+)?\s*[NSEW]\b`), with: redactPlace, ok: redactAlone},
	{re: regexp.MustCompile(`\d{1,3}\.\d{2,}\s*[NSEW]\b`), with: redactPlace, ok: redactAlone},
	{re: regexp.MustCompile(`\b[NSEW]\s*\d{1,3}\.\d{2,}`), with: redactPlace, ok: redactAlone},
	// A bare pair, whatever stands between.
	{re: regexp.MustCompile(`(` + redactNumber + `)\s*[°º]?(?:\s*(?:,|;|/|\||%2C|\band\b)\s*(?:%20)?|\s+)(` + redactNumber + `)`), with: redactPlace, ok: redactPair},

	{re: regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`), with: "Bearer [a token]"},
	{re: regexp.MustCompile(`(?i)\b((?:token|secret|password|passwd|key|auth|cookie|session|code)\\?["']?\s*[:=]\s*\\?["']?)[^\s"',&\[][^\s"',&]*`), with: "${1}[hidden]"},
	{re: regexp.MustCompile(`[\p{L}\p{N}._%+-]+(?:@|%40)[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)*\.\p{L}{2,}`), with: "[an email address]"},

	{re: regexp.MustCompile(`\+\d(?:[\s().‑–-]{0,3}\d){6,14}`), with: redactPhone, ok: redactOneLine},
	{re: regexp.MustCompile(`\(0\d\)[ .-]?\d{4}[ .-]?\d{4}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`0[2-478][ .-]?\d{4}[ .-]?\d{4}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`04\d{2}[ .-]?\d{3}[ .-]?\d{3}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`(?:00\d{2}|61)[ .-]?4\d{2}[ .-]?\d{3}[ .-]?\d{3}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`1[38]00[ .-]?\d{3}[ .-]?\d{3}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`\(?[2-9]\d{2}\)?[ .-]{1,2}\d{3}[ .-]\d{4}`), with: redactPhone, ok: redactAlone},
	{re: regexp.MustCompile(`[3-9]\d{3}[ -]\d{4}`), with: redactPhone, ok: redactAlone},
}

// redactOpaque are names that mean something to a program: a value that is
// one (redactNames) keeps its own.
var redactOpaque = []redaction{
	{re: regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.ts\.net\b`), with: "[a tailnet name]"},
	{re: regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`), with: "[a key]"},
	{re: regexp.MustCompile(`\b[A-Za-z0-9_-]{40,}={0,2}`), with: "[a token]"},
	// The service's random names (rand.Text): an approval's id, a secret.
	{re: regexp.MustCompile(`\b[A-Z2-7]{26}\b`), with: "[a key]"},
}

// redactWordStart: the match does not begin inside a word.
func redactWordStart(text string, at []int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:at[0]])
	return at[0] == 0 || !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// redactAlone: the match is not part of a longer number, name or id.
func redactAlone(text string, at []int) bool {
	joined := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' }
	if at[0] > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		if joined(r) || strings.ContainsRune(".:+$", r) {
			return false
		}
	}
	if at[1] < len(text) {
		r, n := utf8.DecodeRuneInString(text[at[1]:])
		next, _ := utf8.DecodeRuneInString(text[at[1]+n:])
		if joined(r) || (r == '.' || r == ':') && unicode.IsDigit(next) {
			return false
		}
	}
	return true
}

func redactOneLine(text string, at []int) bool { return !strings.Contains(text[at[0]:at[1]], "\n") }

// redactUnits follow a number that measures something and is no coordinate.
var redactUnits = regexp.MustCompile(`^\s?(?:%|ms\b|s\b|sec\b|min\b|h\b|[KMGT]i?B\b|kW|W\b|V\b|A\b|km\b|kg\b|°C|x\b)`)

// redactPair: two numbers that can be a latitude and a longitude, either way
// round, and are not part of longer ones.
func redactPair(text string, at []int) bool {
	number := func(i int) float64 {
		s := strings.NewReplacer("−", "-", "–", "-").Replace(text[at[i]:at[i+1]])
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return math.Inf(1)
		}
		return math.Abs(v)
	}
	a, b := number(2), number(4)
	if a > 180 || b > 180 || a > 90 && b > 90 {
		return false
	}
	if at[0] > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(".:$_", r) {
			return false
		}
	}
	if rest := text[at[1]:]; len(rest) > 1 && rest[0] == '.' && rest[1] >= '0' && rest[1] <= '9' {
		return false
	}
	return !redactUnits.MatchString(text[at[1]:])
}

func (r redaction) apply(text string) string {
	if r.ok == nil {
		return r.re.ReplaceAllString(text, r.with)
	}
	var out strings.Builder
	from, look := 0, 0
	for look <= len(text) {
		at := r.re.FindStringSubmatchIndex(text[look:])
		if at == nil {
			break
		}
		for i := range at {
			if at[i] >= 0 {
				at[i] += look
			}
		}
		if !r.ok(text, at) {
			// The next one may begin inside this one.
			_, n := utf8.DecodeRuneInString(text[at[0]:])
			look = at[0] + max(n, 1)
			continue
		}
		out.WriteString(text[from:at[0]])
		out.WriteString(r.with)
		from, look = at[1], at[1]
	}
	if from == 0 {
		return text
	}
	return out.String() + text[from:]
}

// Redact is text with what an agent is not shown replaced by what it is.
func Redact(text string) string { return redactField("", text) }

// redactField is Redact for the value of a field.
func redactField(field, text string) string {
	for _, r := range redactions {
		text = r.apply(text)
	}
	if !redactNames[field] && !strings.HasSuffix(field, "_id") {
		for _, r := range redactOpaque {
			text = r.apply(text)
		}
	}
	return text
}

// redactNames, and every field that ends in _id, are the fields of a tool's answer that hold a name a program
// made, which the agent gives back or compares: hidden, the tools stop
// working together. Such a value keeps the hashes, keys and nodes in it, and
// nothing else.
var redactNames = map[string]bool{
	"id": true, "topic": true, "job": true, "device": true, "node": true, "revision": true, "rev": true,
	"bundle": true, "hash": true, "head": true, "commit": true, "run": true,
}

// redactLatLon is a field that holds one coordinate as a number.
var redactLatLon = regexp.MustCompile(`(?i)^(?:.*_)?(?:lat|latitude|lon|lng|longitude)$|(?:Lat|Latitude|Lon|Lng|Longitude)$`)

// RedactJSON is a JSON text with every string in it redacted, field names
// too, and every coordinate written as a number. The value of a field named
// in whole (an applet's source, which an agent writes back) is left as it is.
// The text keeps its layout and the order of its fields.
func RedactJSON(raw []byte, whole ...string) []byte {
	var out bytes.Buffer
	field := ""
	// The last number written, for a pair in an array: where it stands in
	// out, or -1, and its value.
	last, lastValue := -1, 0.0
	for i := 0; i < len(raw); {
		switch c := raw[i]; {
		case c == '"':
			end := i + 1
			for end < len(raw) && raw[end] != '"' {
				if raw[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(raw))
			literal := raw[i:end]
			i, last = end, -1
			after := bytes.TrimLeft(raw[end:], " \t\r\n")
			isName := len(after) > 0 && after[0] == ':'
			var text string
			if json.Unmarshal(literal, &text) != nil {
				out.WriteString(`"[unreadable]"`)
				continue
			}
			said := text
			if isName {
				field = text
				said = Redact(text)
			} else if !slices.Contains(whole, field) {
				said = redactField(field, text)
			}
			if said == text {
				out.Write(literal)
			} else {
				quoted, _ := json.Marshal(said)
				out.Write(quoted)
			}
		case c == '-' || c >= '0' && c <= '9':
			end := i + 1
			for end < len(raw) && strings.IndexByte("0123456789+-.eE", raw[end]) >= 0 {
				end++
			}
			literal := string(raw[i:end])
			i = end
			v, _ := strconv.ParseFloat(literal, 64)
			_, places, _ := strings.Cut(literal, ".")
			switch {
			case redactLatLon.MatchString(field):
				out.WriteString(`"` + redactPlace + `"`)
				last = -1
				continue
			case len(places) < 4 || math.Abs(v) > 180:
				last = -1
			case last >= 0 && math.Min(math.Abs(v), math.Abs(lastValue)) <= 90:
				out.Truncate(last)
				out.WriteString(`"` + redactPlace + `"`)
				last = -1
				continue
			default:
				last, lastValue = out.Len(), v
			}
			out.WriteString(literal)
		default:
			if strings.IndexByte("[]{}:", c) >= 0 {
				last = -1
			}
			out.WriteByte(c)
			i++
		}
	}
	return out.Bytes()
}
