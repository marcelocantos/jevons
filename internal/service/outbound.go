// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	_ "image/jpeg" // a picture's bytes are read to say it is one
	_ "image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Outbound messages (docs/design/outbound-messages.md): an agent proposes a
// message to a person, the owner reads exactly what would be sent and to
// whom on a pad, and it is sent only on the owner's fingerprint over
// exactly that. This is the one route by which an agent's words reach a
// person. Signal is the only channel now.
//
// The service holds the drafts and who they are for, and decides
// nothing that matters: the Signal sender (its own program, under its own
// macOS user, holding the Signal credentials) checks the fingerprint
// signature itself, against keys an admin installed there, and composes
// again the words the owner was shown. A draft is a row keyed by its id; an
// approval is a signed fact a pad writes; this reacts to both.

// The step-up actions of an outbound message. Like a tap on Run on Mac,
// the pad makes the challenge: a local requester cannot ask for them.
const (
	stepUpSendMessage   = "send-message"
	stepUpVerifyContact = "verify-contact"
	// stepUpSignalApprovers changes which devices' fingerprints the Signal
	// sender takes. The sender takes it only from a device it already takes.
	stepUpSignalApprovers = "signal-approvers"
)

const (
	outboundTopicPrefix = "context:outbound/"
	// What Signal shows inline. Longer words go as a file.
	outboundBodyBytes = 2000
	outboundFileBytes = 256 << 10
	// The most text a file may hold: all of it is shown before the
	// fingerprint, and a longer one could not be read first.
	outboundShownBytes = stepUpBlockBytes
	// The most a picture may be across, and in all: what a device draws.
	outboundPictureSide   = 8192
	outboundPicturePixels = 24 << 20
	outboundNameBytes     = 48
	outboundNoteBytes     = 400
	// The most drafts waiting at once.
	outboundWaiting = 8
	// The most proposals that make a draft in an hour. Each asks the Signal
	// sender to look the person up, and it does 40 of those a day.
	outboundProposeHourly = 6
	// And in a day: the hour's bound alone would let one loop spend all of
	// the sender's lookups in seven hours, and leave none for the owner's
	// own proposals or for asking again about a person already waiting.
	outboundProposeDaily = 24
	// The most bytes of who asks for a message (From).
	outboundFromBytes = 64
	// OutboundSelfName is the owner's own Signal account, as the sender names
	// it. It verifies nobody under this name or one that reads like it, so an
	// account trusted as this is the owner's (approved.rs, SELF_NAME).
	OutboundSelfName = "Note to Self"
	// outboundAgentMark begins every message there (outboundMarked).
	outboundAgentMark = "From an agent, not typed by you"
	// How long the card of a sent message that is not watched stays to say
	// so (delivery, below, is what retires one that is), and how long a
	// settled draft answers its proposer's status.
	outboundShown = 10 * time.Minute
	outboundKept  = 24 * time.Hour
	// How long a sent message may go without the person's device saying it
	// has it before its card says so, with a way to put it away.
	outboundLate = 10 * time.Minute
	// How long a sent message is asked about at all. Past it the card says
	// it was not delivered, and stays until the owner puts it away.
	outboundWatched = 24 * time.Hour
	// The least time before the sender is asked again when it could not be
	// asked at all.
	outboundDeliveryRetry = 5 * time.Second
	// The least time between two questions to the sender when it answers
	// sooner than the listening it was asked for (it could not connect, or
	// had nothing to listen to). Otherwise it is asked again at once, about
	// every second, for as long as that goes on.
	outboundDeliveryFloor = 2 * time.Second
	// The most approvals the sender answers in one `outcome`.
	outboundOutcomes = 64
	// How often the Signal sender is asked which devices approve there.
	outboundApproversEvery = 10 * time.Minute
	// How often the sender is asked whether the owner's own key is still not
	// the one Note to Self was set up with, while a notice says so.
	outboundOwnKeyEvery = 3 * time.Hour
	// How often the sender is asked again about a contact who waits to be
	// verified because it was too old to know they need not be.
	outboundOpenEvery = 3 * time.Hour
	// How old the sender's word on who someone is may be before it is
	// asked again for a person still to be verified. The sender refuses to
	// trust on a record a day old.
	outboundLookedFresh = 20 * time.Hour
)

var (
	outboundAddress = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	outboundSafety  = regexp.MustCompile(`^[0-9]{60}$`)
	outboundNumber  = regexp.MustCompile(`^\+[0-9]{8,15}$`)
	// How a number ends, as the sender says it: at most three digits.
	outboundNumberEnd = regexp.MustCompile(`^[0-9]{0,3}$`)
)

var outboundFileName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,47}$`)

// outboundFileTypes is what a file may be, by its name's ending: only what
// the owner's device shows whole before the fingerprint, so text and
// pictures. The sender holds the same list.
var outboundFileTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
}

func outboundAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

// outboundName says a person's name can stand in a fingerprint prompt:
// ASCII letters and digits, with space, dash, dot and apostrophe between
// them, so nothing in it can pass for the prompt's own words and no letter
// of another script can pass for one of these. The sender holds the same
// rule (approved.rs, name_ok; testdata/outbound-vectors.json, names).
func outboundName(name string) bool {
	if name == "" || len(name) > outboundNameBytes || strings.Contains(name, "  ") {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !outboundAlnum(name[i]) && !strings.ContainsRune(" -'.", rune(name[i])) {
			return false
		}
	}
	last := name[len(name)-1]
	return outboundAlnum(name[0]) && (outboundAlnum(last) || last == '.')
}

// outboundLookalike is what a name looks like at a glance: case, spacing
// and marks aside, with the digits and letters that pass for one another
// made the same, and the pairs that pass for one letter (rn, vv, cl) read
// as it. The sender trusts no two accounts whose names agree here
// (approved.rs, lookalike; names in outbound-vectors.json).
func outboundLookalike(name string) string {
	var out []byte
	for i := 0; i < len(name); i++ {
		b := name[i]
		if !outboundAlnum(b) {
			continue
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		switch b {
		case '0':
			b = 'o'
		case '1', 'i':
			b = 'l'
		case '5':
			b = 's'
		}
		out = append(out, b)
	}
	// In this order, each over the whole name, as the sender folds them.
	folded := string(out)
	for _, pair := range [][2]string{{"rn", "m"}, {"vv", "w"}, {"cl", "d"}} {
		folded = strings.ReplaceAll(folded, pair[0], pair[1])
	}
	return folded
}

// outboundReadsAsSelf says a name could be taken for the owner's own account:
// it holds "Note to Self" or a near form of it, as outboundLookalike reads
// both. The sender verifies nobody under one (approved.rs, reads_as_self).
func outboundReadsAsSelf(name string) bool {
	name = outboundLookalike(name)
	for _, own := range []string{OutboundSelfName, "Notes to Self", "Note to Myself", "Notes to Myself"} {
		if strings.Contains(name, outboundLookalike(own)) {
			return true
		}
	}
	return false
}

// outboundMarked is a message to Note to Self as it is sent. Text there shows
// on every device of the owner's as if they had typed it, so a reader that
// takes it for the owner's own words could be steered by whoever wrote it. Its
// first line therefore says an agent did, and which, by the request's word.
// The sender composes the same line and sends no words signed without it
// (approved.rs agent_marked; own_message in outbound-vectors.json).
func outboundMarked(from, body string) string {
	marked := "[" + outboundAgentMark
	if from = strings.TrimSpace(from); from != "" {
		marked += ": " + from
	}
	marked += "]"
	if body != "" {
		marked += "\n" + body
	}
	return marked
}

// outboundLetters are the letters Unicode does not take apart into an ASCII
// one and a mark.
var outboundLetters = map[rune]string{'ß': "ss", 'æ': "ae", 'Æ': "AE", 'œ': "oe", 'Œ': "OE", 'ø': "o", 'Ø': "O", 'đ': "d", 'Đ': "D", 'ð': "d", 'Ð': "D",
	'ł': "l", 'Ł': "L", 'þ': "th", 'Þ': "Th", 'ı': "i", '‘': "'", '’': "'", '–': "-", '—': "-"}

// OutboundFrom is who asks for a message, as it can stand in that line
// whatever it was: printable ASCII, so no letter of another script passes for
// one of these, without the brackets that would close the line early, at most
// 64 bytes (approved.rs, from_ok). An accented letter loses its accent, and
// what has no ASCII form is a question mark, one for a run of them: a name is
// never why a message is refused.
func OutboundFrom(from string) string {
	var out strings.Builder
	for _, r := range norm.NFKD.String(from) {
		plain, known := outboundLetters[r]
		switch {
		case known:
			out.WriteString(plain)
		case r == '[' || r == ']' || unicode.Is(unicode.Mn, r):
		case unicode.IsSpace(r):
			out.WriteByte(' ')
		case r < ' ' || r > '~':
			if !strings.HasSuffix(out.String(), "?") {
				out.WriteByte('?')
			}
		default:
			out.WriteRune(r)
		}
	}
	plain := strings.Join(strings.Fields(out.String()), " ")
	return strings.TrimSpace(plain[:min(len(plain), outboundFromBytes)])
}

// outboundHiddenIn is the first character of text that does not show
// (stepUpHidden), as its code point for the proposer, or "".
func outboundHiddenIn(text string) string {
	for _, r := range text {
		if stepUpHidden(r) {
			return "U+" + strings.ToUpper(strconv.FormatInt(int64(r), 16))
		}
	}
	return ""
}

// outboundKeyGroups is a key's name in sixteen groups of four, as it is
// read out and compared with the one the device itself shows.
func outboundKeyGroups(key string) string {
	var groups []string
	for len(key) > 4 {
		groups, key = append(groups, key[:4]), key[4:]
	}
	return strings.Join(append(groups, key), " ")
}

func outboundDigest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

// outboundGroups is a Signal safety number as twelve groups of five.
func outboundGroups(number string) string {
	var groups []string
	for len(number) > 5 {
		groups, number = append(groups, number[:5]), number[5:]
	}
	return strings.Join(append(groups, number), " ")
}

// outboundWords is what a fingerprint approves: the challenge's subject,
// the line the prompt shows, and the detail, which the device draws whole
// before the fingerprint and which holds every byte that is sent. The
// sender composes the same from the bytes it would send (signal-helper's
// approved.rs; testdata/outbound-vectors.json holds both to them).
type outboundWords struct {
	Subject, Summary string
	Detail           []StepUpLine
}

// outboundTrustName is the name a person is trusted under: theirs in the
// owner's Signal contacts, by the sender's own record, when that can stand
// in a prompt; else the name the request gave.
func outboundTrustName(inContacts bool, known, given string) string {
	if inContacts && outboundName(known) {
		return known
	}
	return given
}

// outboundNameSource says where the name on a trust prompt came from. A
// name that only the request gave is said to be that, not checked.
func outboundNameSource(inContacts bool, known string) string {
	switch {
	case inContacts && outboundName(known):
		return "From your Signal contacts"
	case inContacts && known != "":
		return "Given by the request, not checked. Your Signal contacts call this account " + known
	case inContacts:
		return "Given by the request, not checked. This account is in your Signal contacts with no name"
	}
	return "Given by the request, not checked. This account is not in your Signal contacts"
}

// outboundMovedLine says that the owner approved another account before, on a
// message's prompt and on the one to verify (approved.rs, moved_line).
func outboundMovedLine(was string) StepUpLine {
	return StepUpLine{Label: "DIFFERENT ACCOUNT", Text: "You approved " + was + " before, on another Signal account with this name or number ending. They may have set Signal up again, or someone may be posing as them"}
}

// moved is as outboundWho has it: verifying this account ends that warning,
// so the prompt says it, first in the summary (approved.rs, trust_words).
func outboundTrustWords(address, name string, inContacts bool, known, moved, identity, safety string) outboundWords {
	w := outboundWords{
		Subject: "signal;to=" + address + ";key=" + outboundDigest([]byte(identity)) + ";name=" + outboundDigest([]byte(name)),
		Summary: "Trust " + name + " on Signal with safety number " + outboundGroups(safety),
		Detail: []StepUpLine{{Label: "Name", Text: name}, {Label: "Where the name is from", Text: outboundNameSource(inContacts, known)},
			{Label: "Signal account", Text: address}, {Label: "Safety number", Text: outboundGroups(safety)}},
	}
	if moved != "" {
		w.Summary = "CHECK ACCOUNT. " + w.Summary
		w.Detail = slices.Insert(w.Detail, 2, outboundMovedLine(moved))
	}
	return w
}

func outboundFileDigest(f *outboundFile) string {
	return outboundDigest(slices.Concat([]byte(f.Name), []byte{0}, []byte(f.Type), []byte{0}, f.Data))
}

// outboundTimerSpan is a disappearing-messages timer in the owner's words:
// the largest unit that divides it.
func outboundTimerSpan(seconds uint32) string {
	n, unit := seconds, "second"
	for _, u := range []struct {
		size uint32
		name string
	}{{604800, "week"}, {86400, "day"}, {3600, "hour"}, {60, "minute"}} {
		if seconds%u.size == 0 {
			n, unit = seconds/u.size, u.name
			break
		}
	}
	if n != 1 {
		unit += "s"
	}
	return strconv.FormatUint(uint64(n), 10) + " " + unit
}

// outboundTimerWords is what a message states about disappearing, as the
// prompt says it. A Signal message that states no timer turns the chat's
// timer off for both people, so the sender states the timer it read from
// the owner's phone with the contact; when it knows none (the account is
// not a contact), the message states none and the line says what that may
// do. The sender composes the same line from its own record
// (approved.rs timer_words; the timers in outbound-vectors.json).
func outboundTimerWords(known bool, seconds uint32) string {
	switch {
	case !known:
		return "Never. This chat's timer is not known here, so if it has one this message may turn it off"
	case seconds == 0:
		return "Never: this chat has no disappearing-messages timer"
	}
	return "After " + outboundTimerSpan(seconds) + ", this chat's timer"
}

// outboundWho is what a message's prompt says of the person beside their
// name: how their number ends, that another name reads like theirs, and
// their safety number when it changed. The sender composes the same from its
// own record (approved.rs, Who; who in outbound-vectors.json).
type outboundWho struct {
	InContacts bool
	NumberEnd  string
	Alike      bool
	// Moved is the name of another account the owner approved before, when
	// this one has its name or number ending now, or "".
	Moved string
	// Changed is the safety number now, or "" when it did not change.
	Changed string
	// Called is what approving teaches of a name the owner uses, or nil.
	Called *outboundMeaning
}

// says is what a name has meant, and what approving makes it mean
// (approved.rs, called_words).
func (m *outboundMeaning) says(person string) string {
	switch m.Was {
	case "":
		return `"` + m.Name + `" is a new name to Jevons: no message you approved has used it. Approving makes it ` + person
	case person:
		return `"` + m.Name + `" has meant another Signal account of ` + person + ". Approving makes it this one"
	}
	return `"` + m.Name + `" has meant ` + m.Was + ". Approving makes it " + person
}

// stops is what the owner should stop at and read above, first in the summary:
// that is the one line the system's own fingerprint prompt shows, whatever a
// long message has scrolled out of sight. A summary is at most 200 bytes on
// every device, so with the longest name and file it has 36 to say it in
// (approved.rs, stop_words).
func (o *outboundWho) stops() string {
	if o == nil {
		return ""
	}
	var stops []string
	if o.Moved != "" {
		stops = append(stops, "ACCOUNT")
	}
	if o.Changed != "" {
		stops = append(stops, "SAFETY NUMBER")
	}
	if o.Called != nil && o.Called.Was != "" {
		stops = append(stops, "NAME")
	}
	if len(stops) == 0 {
		return ""
	}
	return "CHECK " + strings.Join(stops, ", ") + ". "
}

func (o *outboundWho) lines(person string) []StepUpLine {
	if o == nil {
		return nil
	}
	number := "Not known: this account is not in your Signal contacts"
	switch {
	case o.InContacts && o.NumberEnd != "":
		number = "Ends in " + o.NumberEnd + ", from your Signal contacts"
	case o.InContacts:
		number = "Not known: your Signal contacts hold none for this account"
	}
	lines := []StepUpLine{{Label: "Number", Text: number}}
	if o.Alike {
		lines = append(lines, StepUpLine{Label: "Check who this is", Text: "Someone else you know on Signal has a name that reads like this one"})
	}
	if o.Moved != "" {
		lines = append(lines, outboundMovedLine(o.Moved))
	}
	if o.Changed != "" {
		lines = append(lines, StepUpLine{Label: "Safety number CHANGED", Text: "They may have a new phone, or someone may be posing as them. It is now " + outboundGroups(o.Changed)})
	}
	if o.Called != nil {
		lines = append(lines, StepUpLine{Label: "What you call them", Text: o.Called.says(person)})
	}
	return lines
}

// who is nil for Note to Self, and for a sender from before it said these.
func outboundMessageWords(address, name string, who *outboundWho, identity, body string, file *outboundFile, timerKnown bool, timer uint32) outboundWords {
	w := outboundWords{
		Summary: who.stops() + "Send " + name + " a Signal message of " + strconv.Itoa(len(body)) + " bytes",
		Detail:  append(append([]StepUpLine{{Label: "To", Text: name}}, who.lines(name)...), StepUpLine{Label: "Signal account", Text: address}),
	}
	// The words whole, as they are sent: the device draws them before the
	// fingerprint, and the challenge holds their digest with the rest.
	if body == "" {
		w.Detail = append(w.Detail, StepUpLine{Label: "Message", Text: "No words: only the file is sent"})
	} else {
		w.Detail = append(w.Detail, StepUpLine{Label: "Message", Block: body})
	}
	held := "none"
	if file != nil {
		of := strconv.Itoa(len(file.Data)) + " bytes"
		w.Summary += " with the file " + file.Name + " (" + of + ")"
		w.Detail = append(w.Detail, StepUpLine{Label: "File", Text: file.Name + ", " + file.Type + ", " + of})
		if strings.HasPrefix(file.Type, "image/") {
			w.Detail = append(w.Detail, StepUpLine{Label: "The picture", Image: base64.StdEncoding.EncodeToString(file.Data)})
		} else {
			w.Detail = append(w.Detail, StepUpLine{Label: "What the file says", Block: string(file.Data)})
		}
		held = outboundFileDigest(file)
	}
	w.Detail = append(w.Detail, StepUpLine{Label: "Disappears", Text: outboundTimerWords(timerKnown, timer)})
	w.Subject = "signal;to=" + address + ";key=" + outboundDigest([]byte(identity)) + ";body=" + outboundDigest([]byte(body)) + ";file=" + held
	return w
}

// outboundApproversWords is what a fingerprint approves when it changes
// which devices approve at the Signal sender: every device by name, with
// its key's name. A key that installed (the sender's list, as it last said
// it) does not hold under that name is marked NEW, with where to compare
// it: on that device's own screen (host.step_up_show_key), before the
// fingerprint. The sender composes the lines again from its own list, so
// a list that lets a key in is signed only over lines that asked for that
// comparison, and a key swapped in Jevons has its own name drawn, not the
// one the new device shows (approved.rs approvers_words;
// outbound-vectors.json, approvers).
func outboundApproversWords(keys []OutboundApprover, installed []OutboundListed) outboundWords {
	w := outboundWords{Summary: "Let " + strconv.Itoa(len(keys)) + " devices approve Signal messages"}
	switch len(keys) {
	case 0:
		w.Summary = "Let no device approve Signal messages"
	case 1:
		w.Summary = "Let 1 device approve Signal messages"
	}
	sum := sha256.New()
	added := 0
	for _, k := range keys {
		sum.Write([]byte(k.Name + "\x00" + k.PublicKey + "\n"))
		key := stepUpKeyName(k.PublicKey)
		text := "key " + outboundKeyGroups(key)
		if !slices.Contains(installed, OutboundListed{Name: k.Name, Key: key}) {
			text = "NEW: compare with " + k.Name + "'s own screen: " + text
			added++
		}
		w.Detail = append(w.Detail, StepUpLine{Label: k.Name, Text: text})
	}
	if added > 0 {
		w.Summary += ", " + strconv.Itoa(added) + " new"
	}
	w.Subject = "signal-approvers;keys=" + hex.EncodeToString(sum.Sum(nil))
	return w
}

type outboundFile struct {
	Name, Type string
	Data       []byte
	digest     string
}

// kept is the digest the file is kept by: of its name, its type and its bytes.
func (f *outboundFile) kept() string {
	if f.digest == "" {
		f.digest = outboundFileDigest(f)
	}
	return f.digest
}

// outboundContact is a person a message may go to. Status is resolving
// (the sender is asked who they are), unresolved (it could not say, with
// why), known (one of the owner's own Signal contacts, by the sender's
// record: the fingerprint for a message is the whole approval), unverified
// (anyone else, until the owner compares the safety number), verified, or
// changed (their Signal key is not the one the owner compared: nothing is
// sent until they are verified again). A known person whose key changed stays
// known, with Changed, and the message's own card and prompt say so.
type outboundContact struct {
	ID, Channel string
	// Rev counts the changes to anything an approval of a message to them
	// rests on. The store counts (outboundContactTable); nothing here sets it.
	Rev int `json:"-"`
	// Name is what the owner is shown and approves: the sender's own record
	// of the account (their name in the owner's Signal contacts, or the
	// name they were verified under) when it has one that can stand in a
	// prompt, else Given, the name the request gave.
	Name, Given string
	// By the sender's own record: whether the account is one of the owner's
	// Signal contacts, their name there, and how their number ends. The
	// sender never says a whole number. Number is a number the request gave
	// that the sender itself matched to this account (it was found by it).
	InContacts      bool
	KnownAs, Number string
	NumberEnd       string
	// NumberGiven is a number the request gave that the sender did not find
	// for this account: nothing checked it, and the card says so.
	NumberGiven string
	// The chat's disappearing-messages timer in seconds, by the sender's
	// last lookup, when it knows one: a message states it.
	TimerKnown bool
	Timer      uint32
	// Looked is when the sender last said who this is.
	Looked int64
	// Address is their Signal account id, Identity the key Signal holds
	// for it now and Safety the safety number with it.
	Address, Identity, Safety string
	Status, Problem           string
	// Lines says the sender composes what outboundWho holds into a message's
	// prompt: it answered with what those lines go by. One from before does
	// not, and there every person is verified first, as they were.
	Lines bool `json:",omitempty"`
	// Moved is who the owner approved before on another account, when this one
	// has that name or number ending now, by the sender's own record.
	Moved string `json:",omitempty"`
	// Changed says their key is not the one gone by before, and Alike that
	// someone else the owner knows has a name that reads like theirs, by the
	// sender's own record.
	Changed bool `json:",omitempty"`
	Alike   bool `json:",omitempty"`
	// Avatar is their Signal picture, as a small JPEG made here
	// (outboundAvatar). It is a help to the eye, and signed by nothing.
	Avatar []byte `json:",omitempty"`
	// Pinned says Address is only what a nickname last meant: when it is
	// nobody in the owner's contacts now, the person is looked for by name,
	// and the prompt says that the account is another.
	Pinned bool `json:",omitempty"`
	// Own is the owner's own account, Note to Self: asked of the sender as
	// such, or what it answered an account id with. It is verified by the
	// sender's install-self at the Mac, never by a card.
	Own            bool `json:",omitempty"`
	At, VerifiedAt int64
	VerifiedBy     string
	// Answered is, by device, the time of the newest answer acted on.
	Answered map[string]int64 `json:",omitempty"`
}

// sent is a draft's words as they go to this person: as they are, or to Note
// to Self under the line that says an agent wrote them.
func (c *outboundContact) sent(d *outboundDraft) string {
	if c.Own {
		return outboundMarked(d.From, d.Body)
	}
	return d.Body
}

// ready says the owner may send to this person on a message's own
// fingerprint, with nothing to do first.
func (c *outboundContact) ready() bool { return c.Status == "known" || c.Status == "verified" }

func (c *outboundContact) who() *outboundWho {
	if c.Own || !c.Lines {
		return nil
	}
	who := &outboundWho{InContacts: c.InContacts, NumberEnd: c.NumberEnd, Alike: c.Alike, Moved: c.Moved}
	if c.Status == "known" && c.Changed {
		who.Changed = c.Safety
	}
	return who
}

// outboundOpen says the sender's record of a person lets the owner message
// them with no verifying first: one of the owner's own Signal contacts, with
// a name that can stand at the prompt and a number whose end it can show.
// The sender decides it and holds to it (approved.rs, open_contact); this is
// the service's own check of its answer.
func outboundOpen(f *outboundFound) bool {
	return f.lines() && *f.Open && f.InContacts && len(f.NumberEnd) == 3 && outboundName(f.Name) && !outboundReadsAsSelf(f.Name)
}

// words is what a fingerprint approves when it sends d to this person. The
// sender reads no disappearing timer for Note to Self, so none is stated.
func (c *outboundContact) words(d *outboundDraft) outboundWords {
	who := c.who()
	if who != nil && d.Teaches != nil && !d.Teaches.Said {
		who.Called = d.Teaches
	}
	return outboundMessageWords(c.Address, c.Name, who, c.Identity, c.sent(d), d.File, c.TimerKnown && !c.Own, c.Timer)
}

// outboundDraft is one proposed message. Status is draft (waits for the
// owner), sending, sent, failed (not sent, with why; the owner may approve
// again), unsure (Signal may have taken it), changes (the owner asked the
// proposer for changes), declined or withdrawn.
type outboundDraft struct {
	ID      string
	Rev     int
	Contact string
	Body    string
	File    *outboundFile `json:",omitempty"`
	// Note is the proposer's words to the owner about this message, and
	// From who proposed it. Neither is sent.
	Note, From string
	// Asked is the name the proposal gave, and Request the digest of the
	// whole proposal (outboundRequestKey), by which the same one again is
	// known while this waits untouched.
	Asked   string `json:",omitempty"`
	Request string `json:",omitempty"`
	// Called is what the owner calls the person, when the proposal gave that
	// and nicknames said who it is, or gave both. Picked says it gave both
	// (the owner said which of several), or that a program had entered this
	// person for the name: it goes to them for that alone, whatever is entered
	// or removed while it waits. Approving it is what teaches either.
	Called string `json:",omitempty"`
	Picked bool   `json:",omitempty"`
	// Teaches is what approving it as it stands now would change about who a
	// name means (teachLocked), and Taught the same as the prompt that was
	// signed said it: what is learned once it is sent.
	Teaches         *outboundMeaning `json:",omitempty"`
	Taught          *outboundMeaning `json:",omitempty"`
	Status, Problem string
	// Changes is what the owner asked the proposer to change.
	Changes       string
	Edited        bool
	At, SettledAt int64
	SentBy        string
	// Nonce and Expires are the approval the last send was handed over
	// with: how it ended is asked of the sender by that nonce.
	Nonce   string `json:",omitempty"`
	Expires int64  `json:",omitempty"`
	// Checking says that send may or may not have left, and the sender has
	// not yet said which: nothing more is sent of this message until it has,
	// or cannot (settleLocked).
	Checking bool `json:",omitempty"`
	// Earlier is what is known of a send before the words as they stand now:
	// sent (it went), maybe (it may have, and the sender cannot say), or "".
	Earlier  string           `json:",omitempty"`
	Answered map[string]int64 `json:",omitempty"`
	// Delivery is how a sent message got on once Signal had it, by the
	// sender's record of the person's delivery receipt: waiting (none yet),
	// late (none within outboundLate), undelivered (none within
	// outboundWatched: it is asked about no more), delivered, or "" for a
	// send that is not watched (one from before this, or a sender too old
	// to say).
	// DeliveredAt is when the service learned it had arrived.
	Delivery    string `json:",omitempty"`
	DeliveredAt int64  `json:",omitempty"`
	// Dismissed says the owner put away the card of a message that was sent
	// and not yet seen to arrive.
	Dismissed bool `json:",omitempty"`
	// sentOn is SentBy's name, in a view.
	sentOn string
}

// alias is the name a person was asked for by.
func (d *outboundDraft) alias(c *outboundContact) string { return cmp.Or(d.Called, d.Asked, c.Name) }

// called is the name a person was asked for by, when it is not their own.
func (d *outboundDraft) called(c *outboundContact) string {
	if name := d.alias(c); !c.Own && nicknameKey(name) != nicknameKey(c.Name) {
		return name
	}
	return ""
}

func (d *outboundDraft) waits() bool {
	return d.Status == "draft" || d.Status == "failed" || d.Status == "unsure" || d.Status == "changes" || d.Status == "sending"
}

// watched says the sender is still being asked whether this sent message
// reached the person.
func (d *outboundDraft) watched() bool {
	return d.Status == "sent" && !d.Dismissed && (d.Delivery == "waiting" || d.Delivery == "late")
}

// shows says the draft has a card on the pads now. One that waits for the
// owner does. A sent one does while it is in flight: until the person's
// device has it, when the card goes at once, or until the owner puts it
// away. One that never arrived (undelivered) stays for the owner to put
// away. A sent one that is not watched says so for outboundShown.
func (d *outboundDraft) shows(now int64) bool {
	if d.waits() {
		return true
	}
	if d.Status != "sent" || d.Dismissed || d.Delivery == "delivered" {
		return false
	}
	return d.Delivery != "" || now-d.SettledAt <= outboundShown.Milliseconds()
}

// progress is how a send the owner approved is getting on, as the pads'
// outbound_delivery row says it: sending, sent (Signal has it), late (sent,
// and the person's device has not said it has it within outboundLate),
// undelivered (nor within outboundWatched), delivered, failed or unsure. ""
// is a draft nobody has approved sending.
func (d *outboundDraft) progress() string {
	if d.SentBy == "" {
		return ""
	}
	switch d.Status {
	case "sending", "failed", "unsure":
		return d.Status
	case "sent":
		if d.Delivery == "delivered" || d.Delivery == "late" || d.Delivery == "undelivered" {
			return d.Delivery
		}
		return "sent"
	}
	return ""
}

// outboundWatch is the one question to the sender about every sent message
// still in flight: when it is next asked, and whether it is out. In memory:
// a restart asks at once.
type outboundWatch struct {
	next   time.Time
	asking bool
}

// outboundDeliveryPace is how the sender is asked whether sent messages
// have arrived, by how long ago the newest of them was sent: how long it
// listens to Signal for a receipt, and how long after its answer it is
// asked again. One listen records the receipt of every message, so there
// is one question however many are in flight. The sender holds its lock
// while it listens and lets go of it the moment any other run wants it
// (signal-helper, "How long the lock is held"), so a location send, a
// lookup or another message is not kept waiting. It listens almost without
// a gap for the first two minutes, when nearly every receipt comes, and
// after that only reads what Signal already holds, every five minutes.
// Nothing is asked about a message past outboundWatched.
func outboundDeliveryPace(age time.Duration) (listen, gap time.Duration) {
	switch {
	case age < 2*time.Minute:
		return 15 * time.Second, 0
	case age < outboundLate:
		return 5 * time.Second, 15 * time.Second
	}
	return 0, 5 * time.Minute
}

// OutboundListed is a device whose fingerprint the Signal sender takes, as
// the sender says it: its name there and its key's name (the SHA-256 of
// the key, hex).
type OutboundListed struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// outboundApprovers is the Signal sender's list of approving devices as it
// last gave it. Known says it has answered at all. Notice is what changed
// there since the owner last looked, and stays until an approving device
// says it was seen: an install is never silent.
type outboundApprovers struct {
	Known     bool
	Installed []OutboundListed
	Notice    string
	NoticeAt  int64
	// Problem is why the owner's last change of the list was not taken.
	Problem  string
	Answered map[string]int64 `json:",omitempty"`
}

// outboundSigned is a list with a new device in it that an approving
// device's fingerprint signed, waiting for the other half: the admin at a
// terminal on the Mac (`jevons outbound install-approvers`), where the
// sender shows the new key to be compared. It is held in memory only, for
// as long as the signature lives.
type outboundSigned struct {
	request []byte
	expires int64
	device  string
}

// outboundSender asks the Signal sender one thing (lookup, trust, message,
// outcome, approvers or set-approvers), with the request on its stdin. Its
// answer is one JSON value.
type outboundSender func(ctx context.Context, verb string, request []byte) ([]byte, error)

// outboundSignalPath is the Signal sender's narrow entry on this Mac. The
// package's tests point it at nothing: a test that opens a whole service
// must never run the real sender, which holds the owner's Signal account.
var outboundSignalPath = "/usr/local/libexec/jevons-signal-helper"

// Only the real server wires this. The lab has no route to Signal.
func runOutboundSignal(ctx context.Context, verb string, request []byte) ([]byte, error) {
	if _, err := os.Stat(outboundSignalPath); err != nil {
		// Not set up here: said without starting a process.
		return nil, os.ErrNotExist
	}
	cmd := exec.CommandContext(ctx, outboundSignalPath, verb)
	cmd.Stdin = bytes.NewReader(request)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

type outboundBook struct {
	factBook
	// facts are the rows the operation under way has read (outbound_store.go):
	// only between lock and unlock.
	facts outboundFacts
	send  outboundSender
	// verify says why this device's signed challenge does not approve the
	// action with exactly these words ("" when it does), and enrolled which
	// devices can approve at all. An error, here and below, is that step-up's
	// facts cannot be read.
	verify   func(device, text, signature, action string, w outboundWords, now time.Time) string
	enrolled func(device string) (bool, error)
	name     func(device string) string
	changed  func()
	now      func() time.Time
	// approvers is the enrolled devices' keys: the list the sender should
	// hold. keyOf is one device's enrolled key's name, or "".
	approvers func() ([]OutboundApprover, error)
	keyOf     func(device string) (string, error)
	// pause waits between asking the sender how a send ended.
	pause func(time.Duration)
	// asked is when the sender was last asked which devices approve, and
	// asking that the question is out.
	asked  time.Time
	asking bool
	// signed is a list that adds a device, signed and waiting for the Mac.
	signed *outboundSigned
	// shown is how many drafts the pads were last shown (view).
	shown int
	// work is the calls to the sender still running, for a test to wait on.
	work sync.WaitGroup
	// names is what the owner calls people, or nil, and notice puts up a
	// notice for the owner, for a change to one.
	names  *nicknames
	notice func(NoticeChange) error
	// noticeUp is the service's own notice that stands under a key, as it was
	// raised, or nil: none, or one the owner dismissed. naming is held while a
	// name and its notice change, so each notice says what the last one did.
	noticeUp func(source, key string) *NoticeChange
	naming   sync.Mutex
	// delivery is the question to the sender about the sent messages that
	// are watched: one for all of them.
	delivery outboundWatch
	// out is the sends handed to the sender whose answer is not back, by
	// draft, looking the same for the people it is asked about, and settling
	// the sends it is asked the end of, by nonce.
	out, looking map[string]bool
	settling     map[string]*outboundSettling
	// unresumed says resume could not read the store: the sweep does it.
	unresumed bool
}

// outboundSettling is one question of how a send ended: whether it is being
// asked, and once the sender could not answer, when it is asked again.
type outboundSettling struct {
	asking bool
	again  time.Time
}

// outboundSettleEvery is how long after the sender could not be asked how a
// send ended it is asked again.
const outboundSettleEvery = 5 * time.Minute

// later begins an operation that has an answer of the sender's to take in,
// which is given once: a store that cannot be read is tried again for a few
// seconds first. When it says false nothing is begun, and the sweep sees to
// what was left without its answer.
func (b *outboundBook) later() bool {
	for try := range 5 {
		if try > 0 {
			b.pause(time.Second)
		}
		if b.begin() == nil {
			return true
		}
	}
	return false
}

func openOutboundBook(path string) (*outboundBook, error) {
	store, err := openTrustStore(path)
	if err != nil {
		return nil, fmt.Errorf("outbound: %w", err)
	}
	b, err := openOutboundBookInStore(store, "")
	if err != nil {
		_ = store.close()
		return nil, err
	}
	b.ownsStore = true
	return b, nil
}

// openOutboundBookInStore opens the book the store holds, with what an
// outbound.json at legacyPath ("" is none) holds taken into it.
func openOutboundBookInStore(store *trustStore, legacyPath string) (*outboundBook, error) {
	b := &outboundBook{factBook: factBook{store: store, title: "outbound", version: 1}, facts: newOutboundFacts(store), now: time.Now, pause: time.Sleep,
		out: map[string]bool{}, looking: map[string]bool{}, settling: map[string]*outboundSettling{}}
	b.sets = b.facts.each
	if legacyPath != "" {
		if err := b.takeLegacyOutbound(legacyPath); err != nil {
			return nil, fmt.Errorf("outbound.json: %w", err)
		}
	}
	// A store that cannot be read is no empty book.
	if err := b.begin(); err != nil {
		return nil, err
	}
	defer b.unlock()
	// A send that was under way when the service stopped may or may not
	// have left. It is never sent again without the owner, nor before the
	// sender has been asked how it ended (resume).
	for _, d := range b.facts.draft.all() {
		if d.Status == "sending" {
			d.Status, d.Problem, d.Checking = "unsure", "The Mac restarted while this was being sent. Check Signal before sending it again.", d.Nonce != ""
		}
	}
	for _, c := range b.facts.contact.all() {
		if c.Status == "resolving" {
			c.Status, c.Problem = "unresolved", "The Mac restarted before Signal answered. Propose the message again."
		}
	}
	return b, b.keep()
}

// teachLocked works out again what each message that waits would teach,
// before the pads are shown it: who a name means may have changed under it. A
// message on its way keeps what was signed.
func (b *outboundBook) teachLocked() {
	for _, d := range b.facts.draft.all() {
		if !d.waits() || d.Status == "sending" {
			continue
		}
		d.Teaches = nil
		c := b.contact(d.Contact)
		if b.names == nil || c == nil || c.Own || !c.Lines || c.Address == "" || !outboundName(c.Name) {
			continue
		}
		alias := d.alias(c)
		n, err := b.names.known(alias)
		if err != nil {
			// Nothing is learned that the prompt does not say.
			log.Printf("outbound: draft %s: who the owner's names mean could not be read: %v", d.ID, err)
			continue
		}
		if m := n.teaches(alias, c.Name, c.Address, d.Picked); m != nil {
			m.Said = m.Was == c.Name && nicknameKey(c.Moved) == nicknameKey(c.Name)
			d.Teaches = m
		}
	}
}

// commitLocked writes what the operation changed, in one transaction, and
// tells the sessions. A change that cannot be saved is still told: the pads show what the service holds.
func (b *outboundBook) commitLocked() error {
	b.teachLocked()
	b.version++
	err := b.keep()
	if b.changed != nil {
		b.changed()
	}
	return err
}

func (b *outboundBook) noteLocked(device, id, problem string) {
	if !noteTrustRefusal(&b.facts.result, device, id, problem) {
		return
	}
	b.version++
	if b.changed != nil {
		b.changed()
	}
}

// OutboundCommand is one local request, over the notice socket. Op is
// propose (To*, Body, File a path, Note, From), revise (ID, Body, File, Note, From),
// withdraw (ID), status (ID), list, approvers, approvers-signed (the signed
// list that waits for the Mac, if one does) or approvers-asked (the sender
// was just given a list at the terminal: ask it what it holds).
//
// nicknames lists what the owner calls people, nickname enters one (Spoken
// means ToName) and nickname-remove drops one (Spoken); the owner is told of
// both, with From as who asked.
type OutboundCommand struct {
	Op                          string
	ID                          string `json:",omitempty"`
	ToName, ToNumber, ToAddress string `json:",omitempty"`
	// Spoken is, on propose, the shorter name the owner used, when ToName is
	// who they said they meant by it: it is learned if they approve.
	Spoken                 string `json:",omitempty"`
	Body, File, Note, From string `json:",omitempty"`
}

// OutboundDraftInfo is a draft as its proposer sees it.
type OutboundDraftInfo struct {
	ID              string
	Rev             int
	To, Status      string
	Problem         string `json:",omitempty"`
	Changes         string `json:",omitempty"`
	Edited          bool   `json:",omitempty"`
	Addressee       string // the person's status: known, verified, unverified, ...
	AddresseeDetail string `json:",omitempty"`
	// Asked is the name the proposal gave for the person, which To (the
	// name Signal and the owner hold) must name.
	Asked string `json:",omitempty"`
	At    int64
	// Delivery is, for a sent message, whether the person's device has it:
	// waiting, late (not within ten minutes), undelivered (not within a
	// day: no longer asked about) or delivered; "" when the sender could
	// not say.
	Delivery string `json:",omitempty"`
	// Own says it is for the owner's own account, Note to Self, where no
	// delivery receipt is expected: sent is its end.
	Own bool `json:",omitempty"`
}

// OutboundApprover is a device whose fingerprint approves, as the Signal
// sender's install-approvers and set-approvers read it.
type OutboundApprover struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// OutboundNickname is one name the owner calls people by. Person is who it
// means, "" when it could be several of People (most messaged first).
type OutboundNickname struct {
	Alias   string           `json:"alias"`
	Person  string           `json:"person"`
	Entered bool             `json:"entered"`
	People  []OutboundCalled `json:"people"`
}

type OutboundCalled struct {
	Name string `json:"name"`
	// Uses is how many messages the owner approved to them by this name.
	Uses     int    `json:"uses"`
	LastUsed string `json:"last_used,omitempty"`
}

type OutboundReply struct {
	Nicknames []OutboundNickname  `json:",omitempty"`
	Draft     *OutboundDraftInfo  `json:",omitempty"`
	Drafts    []OutboundDraftInfo `json:",omitempty"`
	Approvers *struct {
		Keys []OutboundApprover `json:"keys"`
	} `json:",omitempty"`
	// Signed is a list that adds a device, with an approving device's
	// fingerprint signature, as the sender's install-approvers reads it.
	// Adds says the enrolled list has a device the sender does not take
	// yet, and First that the sender takes none at all.
	Signed  []byte `json:",omitempty"`
	Adds    bool   `json:",omitempty"`
	First   bool   `json:",omitempty"`
	Problem string `json:",omitempty"`
	// Outbound marks the reply as this service's.
	Outbound bool
}

// problemLocked is what is to be said of a draft as it stands: what became of
// its last send, and whether words of it may be with the person already. The
// second is made here each time and never kept as words, so nothing that
// changes the draft can take it away.
func (b *outboundBook) problemLocked(d *outboundDraft) string {
	earlier := ""
	switch {
	case !d.waits() || d.Status == "sending":
	case d.Checking:
		went := "it went"
		if d.Status != "unsure" {
			earlier, went = "The words before this change may or may not have gone. ", "they did"
		}
		switch s := b.settling[d.Nonce]; {
		case b.send == nil:
			earlier += "Nobody can say whether " + went + ": the Signal sender is not set up on the Mac. Nothing more of this is sent until it can."
		case s != nil && !s.again.IsZero():
			earlier += "The Signal sender could not be asked whether " + went + ". It is asked again every few minutes, and nothing more of this is sent until it answers."
		default:
			earlier += "The Signal sender is being asked whether " + went + ", and nothing more of this is sent until it answers."
		}
	case d.Earlier == "sent":
		earlier = "The words before this change were sent after all. Send this only if they should get both."
	case d.Earlier == "maybe" && d.Status != "unsure":
		earlier = "An earlier send of this may or may not have gone, and the Signal sender cannot say. Check Signal before you send this, or they may get both."
	}
	return strings.TrimSpace(d.Problem + " " + earlier)
}

// changing is said of a draft before its words or its state are changed:
// that a send of it may have gone outlasts what is said of that send.
func (d *outboundDraft) changing() {
	if d.Status == "unsure" && !d.Checking && d.Earlier == "" {
		d.Earlier = "maybe"
	}
}

func (b *outboundBook) infoLocked(d *outboundDraft) *OutboundDraftInfo {
	info := &OutboundDraftInfo{ID: d.ID, Rev: d.Rev, Status: d.Status, Problem: b.problemLocked(d), Changes: d.Changes, Edited: d.Edited, At: d.At, Asked: d.Asked}
	if d.Status == "sent" {
		info.Delivery = d.Delivery
	}
	if c := b.contact(d.Contact); c != nil {
		info.To, info.Addressee, info.AddresseeDetail, info.Own = c.Name, c.Status, c.Problem, c.Own
	}
	return info
}

// readFile takes a proposer's file as it stands now: the draft holds these
// bytes, whatever the file becomes. Only what the owner's device can show
// whole is taken, by its bytes as well as its name.
func outboundReadFile(path string) (*outboundFile, error) {
	if path == "" {
		return nil, nil
	}
	name := filepath.Base(path)
	kind := outboundFileTypes[strings.ToLower(filepath.Ext(name))]
	if !outboundFileName.MatchString(name) || kind == "" {
		return nil, errors.New("a file's name is letters, digits, dot, dash and underscore, up to 48, ending in .txt, .md, .png, .jpg or .jpeg: only text and pictures can be shown whole before they are sent")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("that file cannot be read")
	}
	if info.Size() == 0 || info.Size() > outboundFileBytes {
		return nil, errors.New("a file is at most 256 KiB, and not empty")
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > outboundFileBytes {
		return nil, errors.New("that file cannot be read")
	}
	f := &outboundFile{Name: name, Type: kind, Data: data}
	if err := outboundFileShown(f); err != nil {
		return nil, err
	}
	return f, nil
}

// outboundFileShown says why a file cannot be shown whole to the owner, by
// what its bytes are: text is text of at most 64 KiB with no character
// that does not show, a picture is one the named type's reader takes.
func outboundFileShown(f *outboundFile) error {
	if !strings.HasPrefix(f.Type, "image/") {
		text := string(f.Data)
		switch {
		case !utf8.Valid(f.Data):
			return errors.New("that file is not text, whatever its name says")
		case len(f.Data) > outboundShownBytes:
			return errors.New("a text file is at most 64 KiB: the owner reads all of it before it is sent")
		case outboundHiddenIn(text) == "U+D":
			return errors.New("that file has carriage returns (Windows line endings), which do not show; save it with plain line feeds")
		case outboundHiddenIn(text) != "":
			return errors.New("that file holds a character that does not show or that reorders what is read (" + outboundHiddenIn(text) + "); remove it")
		case !outboundHasWords(text):
			return errors.New("that file is only spaces")
		case !outboundGaps(text):
			return errors.New("that file has more than three line breaks, or 80 spaces, in a row: the owner could take the gap for its end and miss what comes after")
		}
		return nil
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(f.Data))
	want := strings.TrimPrefix(f.Type, "image/")
	only := outboundPNG
	if want == "jpeg" {
		only = outboundJPEG
	}
	switch {
	case err != nil || format != want:
		return errors.New("that file is not a " + strings.ToUpper(want) + " picture, whatever its name says")
	case !only(f.Data):
		return errors.New("that picture holds more than its picture: metadata (Exif with a place or time, text, a comment, a colour profile, a thumbnail), interlacing, or bytes after its end. " +
			"The owner is shown only the pixels, so only the pixels are sent: export it again with no metadata, as a plain PNG or JPEG")
	case config.Width < 1 || config.Height < 1 || config.Width > outboundPictureSide || config.Height > outboundPictureSide || config.Width*config.Height > outboundPicturePixels:
		return errors.New("a picture is at most 8,192 across and 24 megapixels")
	}
	if _, _, err := image.Decode(bytes.NewReader(f.Data)); err != nil {
		return errors.New("that picture cannot be drawn")
	}
	return nil
}

// outboundPNG says a PNG is its picture and nothing else: the header, a
// palette for a palette picture, the pixels, the end. No text, time, Exif
// or colour-profile chunk, nothing after the end, every chunk's check good,
// not interlaced, pixel data that unpacks to exactly the picture's rows
// with nothing left over, and nothing transparent (no alpha channel, no
// tRNS): a transparent pixel is drawn on whatever is behind it, so the
// owner's screen and the person's chat could show two pictures. A drawing
// shows only pixels, so the file holds only pixels. The sender holds the
// same rule (approved.rs png_ok; the pictures in outbound-vectors.json).
func outboundPNG(b []byte) bool {
	rest, ok := bytes.CutPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	if !ok {
		return false
	}
	var head, packed []byte
	palette := false
	for {
		if len(rest) < 12 {
			return false
		}
		size := binary.BigEndian.Uint32(rest)
		if uint64(size) > uint64(len(rest)-12) {
			return false
		}
		n := int(size)
		kind, data := string(rest[4:8]), rest[8:8+n]
		if crc32.ChecksumIEEE(rest[4:8+n]) != binary.BigEndian.Uint32(rest[8+n:]) {
			return false
		}
		rest = rest[12+n:]
		switch {
		case kind == "IHDR" && head == nil && n == 13:
			head = data
		case kind == "PLTE" && head != nil && head[9] == 3 && !palette && len(packed) == 0 && n%3 == 0 && n >= 3 && n <= 768:
			palette = true
		case kind == "IDAT" && head != nil:
			packed = append(packed, data...)
		case kind == "IEND" && head != nil && n == 0:
			return len(rest) == 0 && outboundPNGPixels(head, palette, packed)
		default:
			return false
		}
	}
}

func outboundPNGPixels(h []byte, palette bool, packed []byte) bool {
	width, height, depth := int(binary.BigEndian.Uint32(h)), int(binary.BigEndian.Uint32(h[4:])), int(h[8])
	is := func(depths ...int) bool { return slices.Contains(depths, depth) }
	channels := 0
	switch {
	case h[9] == 0 && is(1, 2, 4, 8, 16), h[9] == 3 && is(1, 2, 4, 8) && palette:
		channels = 1
	case h[9] == 2 && is(8, 16):
		channels = 3
	}
	// Compression and filter 0 are the only ones there are; 0 is not interlaced.
	if channels == 0 || h[10] != 0 || h[11] != 0 || h[12] != 0 || !outboundPictureSize(width, height) {
		return false
	}
	row := 1 + (width*channels*depth+7)/8
	size := row * height
	if size > 32<<20 {
		return false
	}
	// A bytes.Reader is read a byte at a time, so what is left of it after
	// the stream's end is what the stream did not use.
	src := bytes.NewReader(packed)
	unpack, err := zlib.NewReader(src)
	if err != nil {
		return false
	}
	out, err := io.ReadAll(io.LimitReader(unpack, int64(size)+1))
	if err != nil || len(out) != size || src.Len() != 0 {
		return false
	}
	for i := 0; i < size; i += row {
		if out[i] > 4 {
			return false
		}
	}
	return true
}

// outboundPictureSize says a picture is no larger than a device is asked to
// draw. The sender holds the same (approved.rs size_ok).
func outboundPictureSize(width, height int) bool {
	return width >= 1 && height >= 1 && width <= outboundPictureSide && height <= outboundPictureSide && width*height <= outboundPicturePixels
}

// outboundJPEG says a JPEG is its picture and nothing else: a JFIF header
// with no thumbnail, tables, one frame, its scans, the end. No Exif (where
// a camera puts the place and time), no other application segment, no
// comment, nothing after the end. The scan itself is not decoded here. The
// sender holds the same rule (approved.rs jpeg_ok).
func outboundJPEG(b []byte) bool {
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xd8 {
		return false
	}
	i, frame, scans, tables := 2, false, 0, 0
	for {
		if len(b) < i+2 || b[i] != 0xff {
			return false
		}
		marker := b[i+1]
		i += 2
		if marker == 0xd9 {
			return i == len(b) && frame && scans > 0
		}
		if len(b) < i+2 {
			return false
		}
		n := int(binary.BigEndian.Uint16(b[i:]))
		if n < 2 || len(b) < i+n {
			return false
		}
		segment := b[i+2 : i+n]
		switch {
		case marker == 0xe0 && i == 4 && len(segment) == 14 && bytes.HasPrefix(segment, []byte("JFIF\x00")) && segment[12] == 0 && segment[13] == 0:
			// The header, first and once, with no thumbnail in it.
		case (marker == 0xdb || marker == 0xc4 || marker == 0xdd) && tables < 64:
			tables++
		case marker >= 0xc0 && marker <= 0xc2 && !frame && len(segment) >= 5:
			// The frame, once, of a size a device is asked to draw.
			if !outboundPictureSize(int(binary.BigEndian.Uint16(segment[3:])), int(binary.BigEndian.Uint16(segment[1:]))) {
				return false
			}
			frame = true
		case marker == 0xda && frame && scans < 64:
			scans++
			i += n
			// The scan runs to the next marker that is not a stuffed byte
			// or a restart.
			for i < len(b) && (b[i] != 0xff || i+1 < len(b) && (b[i+1] == 0 || b[i+1] >= 0xd0 && b[i+1] <= 0xd7)) {
				if b[i] == 0xff {
					i++
				}
				i++
			}
			continue
		default:
			return false
		}
		i += n
	}
}

// outboundBody says why words cannot be a message: every character of them
// has to show, as the owner reads them and as the person they go to will.
func outboundBody(body string, file *outboundFile) error {
	switch {
	case !utf8.ValidString(body):
		return errors.New("a message is text")
	case len(body) > outboundBodyBytes:
		return errors.New("a message is at most 2,000 bytes; send longer words as a file")
	case outboundHiddenIn(body) == "U+D":
		return errors.New("a message has no carriage returns; end lines with a line feed")
	case outboundHiddenIn(body) != "":
		return errors.New("a message cannot hold a character that does not show or that reorders what is read (" + outboundHiddenIn(body) + "); remove it")
	case body != "" && !outboundHasWords(body):
		return errors.New("a message is not only spaces")
	case !outboundGaps(body):
		return errors.New("a message cannot hold more than three line breaks, or 80 spaces, in a row: the owner could take the gap for its end and miss what comes after")
	case body == "" && file == nil:
		return errors.New("a message needs words or a file")
	}
	return nil
}

// outboundSelfBody is outboundBody for a message to Note to Self: the words,
// and then the words under their first line, which counts towards the limit.
func outboundSelfBody(from, body string, file *outboundFile) error {
	if err := outboundBody(body, file); err != nil {
		return err
	}
	marked := outboundMarked(from, body)
	if len(marked) > outboundBodyBytes {
		return fmt.Errorf("a message to Note to Self is at most 2,000 bytes with its first line, which says an agent wrote it and takes %d; send longer words as a file", len(marked)-len(body))
	}
	return outboundBody(marked, file)
}

// outboundBlank is a character that takes room and draws nothing: white
// space, and the braille blank (approved.rs, blank).
func outboundBlank(r rune) bool {
	switch r {
	case ' ', '\t', '\n', 0xa0, 0x1680, 0x202f, 0x205f, 0x2800, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// outboundSelector is a text or emoji variation selector: allowed, for emoji,
// and nothing on its own (approved.rs, selector).
func outboundSelector(r rune) bool { return r == 0xfe0e || r == 0xfe0f }

func outboundHasWords(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return !outboundBlank(r) && !outboundSelector(r) })
}

// The most line feeds, and the most blank characters, in one blank run.
const (
	outboundGapLines = 3
	outboundGapChars = 80
)

// outboundGaps says words have no gap the owner could take for their end:
// no run of blank characters with more than three line feeds or more than
// 80 characters in it, so nothing sits a screen below what looks like the
// last line. A variation selector neither fills a gap nor ends one. The
// sender holds the same rule (approved.rs gaps_ok; gaps in
// outbound-vectors.json).
func outboundGaps(text string) bool {
	lines, chars := 0, 0
	for _, r := range text {
		if outboundSelector(r) {
			continue
		}
		if !outboundBlank(r) {
			lines, chars = 0, 0
			continue
		}
		if r == '\n' {
			lines++
		}
		chars++
		if lines > outboundGapLines || chars > outboundGapChars {
			return false
		}
	}
	return true
}

// outboundAside says words for the owner (a note, who proposes, what to
// change) are text that shows whole.
func outboundAside(text string, limit int) bool {
	return len(text) <= limit && stepUpShown(text)
}

var (
	errOutboundNote   = errors.New("a note is at most 400 bytes of text that shows: no control or invisible characters")
	errOutboundSpoken = errors.New("a nickname is plain letters and digits, with single spaces, dash, dot or apostrophe between them, up to 48 bytes, and not one for Note to Self")
	errOutboundFrom   = errors.New("who asks (from) is at most 64 bytes of text that shows: no control or invisible characters")
)

// outboundUnread is said in place of an answer when trust.db cannot be read:
// never that there is no such draft, person or device.
func outboundUnread(err error) error {
	return fmt.Errorf("the Mac could not read its record of messages and approvals, so nothing was done; try again: %w", err)
}

func (b *outboundBook) command(c OutboundCommand) OutboundReply {
	reply := OutboundReply{Outbound: true}
	fail := func(err error) OutboundReply { reply.Problem = err.Error(); return reply }
	switch c.Op {
	case "propose":
		// The owner's own account is one, whatever else the request says of it.
		own := outboundLookalike(c.ToName) == outboundLookalike(OutboundSelfName)
		if own {
			c.ToName, c.ToNumber, c.ToAddress, c.From = OutboundSelfName, "", "", OutboundFrom(c.From)
		}
		file, err := outboundReadFile(c.File)
		if err == nil {
			err = outboundBody(c.Body, file)
		}
		if err == nil && !outboundAside(c.Note, outboundNoteBytes) {
			err = errOutboundNote
		}
		if err == nil && !outboundAside(c.From, outboundFromBytes) {
			err = errOutboundFrom
		}
		if err == nil && !outboundName(c.ToName) {
			err = errors.New("a person's name is plain letters and digits, with single spaces, dash, dot or apostrophe between them, up to 48 bytes")
		}
		if err == nil && own {
			err = outboundSelfBody(c.From, c.Body, file)
		}
		if err == nil && !own && outboundReadsAsSelf(c.ToName) {
			err = errors.New("that name reads like the owner's own Note to Self, and no person can be messaged under it; for the owner's own account the name is Note to Self")
		}
		if err == nil && c.Spoken != "" && (own || !outboundName(c.Spoken) || outboundReadsAsSelf(c.Spoken)) {
			err = errOutboundSpoken
		}
		if err == nil && c.ToAddress != "" && !outboundAddress.MatchString(c.ToAddress) {
			err = errors.New("a Signal account is its id, a lowercase UUID")
		}
		if err == nil && c.ToNumber != "" && !outboundNumber.MatchString(c.ToNumber) {
			err = errors.New("a number is + and 8 to 15 digits")
		}
		if err != nil {
			return fail(err)
		}
		picked, pinned := false, false
		if !own {
			if picked, pinned, err = b.meant(&c); err != nil {
				return fail(err)
			}
		}
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		// The same proposal again, while the first still waits untouched, is
		// that one: no second card, and no second lookup spent.
		request := outboundRequestKey(c, file)
		for _, d := range b.facts.draft.all() {
			if d.Status == "draft" && d.Rev == 1 && !d.Edited && d.Request == request {
				reply.Draft = b.infoLocked(d)
				return reply
			}
		}
		waiting := 0
		for _, d := range b.facts.draft.all() {
			if d.waits() {
				waiting++
			}
		}
		if waiting >= outboundWaiting {
			return fail(errors.New("too many messages already wait for the owner"))
		}
		// Each new proposal asks Signal who the person is, and the sender
		// answers a few dozen of those a day: an hour's proposals, and a
		// day's, are held well under that, so one loop cannot spend them.
		now := b.now().UnixMilli()
		hour, day := 0, 0
		for _, p := range b.facts.proposed.all() {
			switch age := now - p.At; {
			case age >= (24*time.Hour).Milliseconds() || age < 0:
				b.facts.proposed.drop(p.Draft)
			case age < time.Hour.Milliseconds():
				hour, day = hour+1, day+1
			default:
				day++
			}
		}
		if hour >= outboundProposeHourly {
			return fail(fmt.Errorf("%d messages were proposed in the last hour, the most there may be; propose again later", outboundProposeHourly))
		}
		if day >= outboundProposeDaily {
			return fail(fmt.Errorf("%d messages were proposed in the last day, the most there may be; propose again when the first of them is a day old", outboundProposeDaily))
		}
		restore := b.snapshot()
		contact := b.contactLocked(c)
		d := &outboundDraft{ID: "m" + strings.ToLower(rand.Text()[:12]), Rev: 1, Contact: contact.ID, Body: c.Body, File: file, Note: c.Note, From: c.From,
			Asked: c.ToName, Called: c.Spoken, Picked: picked, Request: request, Status: "draft", At: now}
		if pinned {
			// The account is who the owner approved by this name before,
			// whatever their contacts call them now. The card still says what
			// they were asked for by, when that is not their name.
			d.Asked, d.Called = "", cmp.Or(c.Spoken, c.ToName)
			contact.Pinned = contact.Status == "resolving"
		}
		b.facts.draft.add(d)
		b.facts.proposed.add(&outboundProposed{Draft: d.ID, At: now})
		b.wrongPersonLocked(contact)
		if err := b.commitLocked(); err != nil {
			restore()
			return fail(errors.New("the Mac could not keep the draft"))
		}
		reply.Draft = b.infoLocked(d)
	case "nicknames", "nickname", "nickname-remove":
		if err := b.nickname(c, &reply); err != nil {
			return fail(err)
		}
	case "revise":
		file, err := outboundReadFile(c.File)
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		d := b.draft(c.ID)
		own := false
		if d != nil && b.contact(d.Contact) != nil {
			own = b.contact(d.Contact).Own
		}
		if own {
			c.From = OutboundFrom(c.From)
		}
		switch {
		case d == nil:
			return fail(errors.New("no such draft"))
		case d.Status != "draft" && d.Status != "changes" && d.Status != "failed":
			return fail(errors.New("that draft is " + d.Status + " and cannot be revised"))
		case err != nil:
			return fail(err)
		case !outboundAside(c.Note, outboundNoteBytes):
			return fail(errOutboundNote)
		case !outboundAside(c.From, outboundFromBytes):
			return fail(errOutboundFrom)
		}
		if file == nil && c.File == "" {
			file = d.File
		}
		check := outboundBody(c.Body, file)
		if own {
			check = outboundSelfBody(c.From, c.Body, file)
		}
		if check != nil {
			return fail(check)
		}
		// Other words are another revision: an approval of the old ones
		// names their digest and their revision, and approves nothing now.
		restore := b.snapshot()
		d.Body, d.File, d.Rev, d.Status, d.Problem, d.Changes, d.Edited = c.Body, file, d.Rev+1, "draft", "", "", false
		// Who asks, and the note, are the reviser's: another agent's words
		// never stand on the card under the name, or beside the note, of the
		// one that proposed first.
		if c.Note != "" || c.From != d.From {
			d.Note = c.Note
		}
		d.From = c.From
		if b.commitLocked() != nil {
			restore()
			return fail(errors.New("the Mac could not keep the new words, so the draft is as it was; try again"))
		}
		reply.Draft = b.infoLocked(d)
	case "withdraw":
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		d := b.draft(c.ID)
		if d == nil || d.Status == "sending" || d.Status == "sent" {
			return fail(errors.New("no draft of that id can be withdrawn"))
		}
		restore := b.snapshot()
		d.Status, d.SettledAt = "withdrawn", b.now().UnixMilli()
		if b.commitLocked() != nil {
			restore()
			return fail(errors.New("the Mac could not keep that, so the draft still waits; try again"))
		}
		reply.Draft = b.infoLocked(d)
	case "status":
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		d := b.draft(c.ID)
		if d == nil {
			return fail(errors.New("no such draft"))
		}
		reply.Draft = b.infoLocked(d)
	case "list":
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		for _, d := range b.facts.draft.all() {
			reply.Drafts = append(reply.Drafts, *b.infoLocked(d))
		}
		slices.SortFunc(reply.Drafts, func(x, y OutboundDraftInfo) int { return int(x.At - y.At) })
	case "approvers":
		reply.Approvers = &struct {
			Keys []OutboundApprover `json:"keys"`
		}{Keys: []OutboundApprover{}}
		// As the sender reads them: each by a name that can stand at its
		// prompt.
		b.lock()
		wanted, err := b.wantedLocked()
		b.unlock()
		if err != nil {
			// An empty list would be installed as nobody.
			reply.Approvers = nil
			return fail(outboundUnread(err))
		}
		reply.Approvers.Keys = append(reply.Approvers.Keys, wanted...)
	case "approvers-signed":
		if err := b.begin(); err != nil {
			return fail(outboundUnread(err))
		}
		defer b.unlock()
		wanted, err := b.wantedLocked()
		if err != nil {
			return fail(outboundUnread(err))
		}
		a := b.metaLocked().Approvers
		if !a.Known {
			return fail(errors.New("the Signal sender has not said which devices approve there; it may not be set up on this Mac"))
		}
		reply.First = len(a.Installed) == 0
		reply.Adds = len(outboundAdded(a.Installed, outboundListedOf(wanted))) > 0
		if s := b.signedLocked(); s != nil {
			reply.Signed = s.request
		}
	case "approvers-asked":
		b.lock()
		defer b.unlock()
		if b.signed != nil {
			b.signed = nil
			b.version++
		}
		b.asking = false
		b.askApproversLocked()
	default:
		reply.Problem = "expected propose, revise, withdraw, status, list, nicknames, nickname, nickname-remove, approvers or install-approvers"
	}
	return reply
}

// meant puts who the owner means by the name a proposal gives in its place: a
// name entered or learned before is looked up here, before Signal is asked
// for it. A number or an account says who already. When it could be several,
// nothing is proposed, and the error names them. picked says the proposal
// itself said who the owner meant by a shorter name, or that a program had
// entered them for it (outboundDraft.Picked), and pinned that the account is
// one learned here.
func (b *outboundBook) meant(c *OutboundCommand) (picked, pinned bool, err error) {
	if b.names == nil {
		return false, false, nil
	}
	if c.Spoken != "" {
		// Whom the name meant before is on the prompt, and approving that is
		// what moves it: even from someone who was entered, since a program
		// enters a name and only the owner approves.
		if nicknameKey(c.Spoken) == nicknameKey(c.ToName) {
			c.Spoken = ""
		}
		return c.Spoken != "", false, nil
	}
	if c.ToNumber != "" || c.ToAddress != "" {
		return false, false, nil
	}
	p, several := b.names.who(c.ToName)
	if p == nil {
		if len(several) > 0 {
			return false, false, errors.New("nothing was proposed: " + c.ToName + " could be " + strings.Join(nicknameNames(several), ", or ") +
				" (most messaged first). Ask the owner which, then propose it to that full name with " + c.ToName + " as the name they used (spoken): their approval teaches it")
		}
		return false, false, nil
	}
	if nicknameKey(p.Name) != nicknameKey(c.ToName) {
		c.Spoken = c.ToName
	}
	c.ToName, c.ToAddress = p.Name, p.Account
	return p.Entered, p.Account != "", nil
}

// nickname lists, enters or drops what the owner calls someone. It sends
// nothing and approves nothing, and any program on the Mac can ask for it, so
// the owner is told of each change (nicknameNotice), and the prompt of a
// message says when approving it goes against what they approved before
// (teaches).
func (b *outboundBook) nickname(c OutboundCommand, reply *OutboundReply) error {
	if b.names == nil {
		return errors.New("this service keeps no nicknames")
	}
	if c.Op != "nicknames" && (!outboundName(c.Spoken) || outboundReadsAsSelf(c.Spoken)) {
		return errOutboundSpoken
	}
	var err error
	switch {
	case c.Op == "nickname" && (!outboundName(c.ToName) || outboundReadsAsSelf(c.ToName)):
		return errors.New("say who it means by their name in the owner's Signal contacts: plain letters and digits, up to 48 bytes, and not Note to Self")
	case c.Op == "nickname" && !outboundAside(c.From, outboundFromBytes):
		return errOutboundFrom
	case c.Op == "nickname":
		err = b.tellNickname(c, func(before []string) error { return b.names.enter(c.Spoken, c.ToName, before) })
	case c.Op == "nickname-remove":
		all, _ := b.names.all()
		if !slices.ContainsFunc(all, func(n nickname) bool { return !n.Removed && nicknameKey(n.Alias) == nicknameKey(c.Spoken) }) {
			return errors.New("nobody is known as " + c.Spoken)
		}
		if !outboundAside(c.From, outboundFromBytes) {
			return errOutboundFrom
		}
		err = b.tellNickname(c, func(before []string) error { return b.names.forget(c.Spoken, before) })
	}
	if err == nil && c.Op != "nicknames" {
		// The messages that wait say what approving them would change now.
		b.lock()
		_ = b.commitLocked()
		b.unlock()
	}
	all, listed := b.names.all()
	if err = cmp.Or(err, listed); err != nil {
		log.Printf("outbound: nicknames: %v", err)
		return errors.New("the Mac could not keep or read the nicknames")
	}
	reply.Nicknames = []OutboundNickname{}
	for _, n := range all {
		if n.Removed {
			continue
		}
		out := OutboundNickname{Alias: n.Alias}
		if p := n.meant(); p != nil {
			out.Person, out.Entered = p.Name, p.Entered
		}
		slices.SortStableFunc(n.People, nicknameOrder)
		for _, p := range n.People {
			called := OutboundCalled{Name: p.Name, Uses: p.Uses}
			if p.Last > 0 {
				called.LastUsed = time.UnixMilli(p.Last).UTC().Format(time.RFC3339)
			}
			out.People = append(out.People, called)
		}
		reply.Nicknames = append(reply.Nicknames, out)
	}
	return nil
}

// tellNickname makes a change to who a name means, and puts up the notice of
// it first: one the owner cannot be told of is not made. Entering what already
// holds is no change to tell. change is given whom the notice says the name
// meant, to keep for the next one.
func (b *outboundBook) tellNickname(c OutboundCommand, change func(before []string) error) error {
	b.naming.Lock()
	defer b.naming.Unlock()
	n, err := b.names.known(c.Spoken)
	if err != nil {
		return err
	}
	if p := n.meant(); c.Op == "nickname" && p != nil && nicknameKey(p.Name) == nicknameKey(c.ToName) {
		return change(n.Before)
	}
	if b.notice == nil || b.noticeUp == nil {
		return errors.New("there is no way to tell the owner")
	}
	var before []string
	up := b.noticeUp(nicknameNoticeSource, nicknameNoticeKey(c.Spoken))
	if up != nil {
		// The owner has not put the last one away: what it said stays said.
		before = n.Before
	}
	before = nicknameJoin(before, n.has())
	notice := nicknameNotice(n.Alias, before, c)
	if err := b.notice(notice); err != nil {
		return err
	}
	if err := change(before); err != nil {
		back := NoticeChange{Op: "clear", Source: notice.Source, Key: notice.Key}
		if up != nil {
			back = *up
		}
		return errors.Join(err, b.notice(back))
	}
	return nil
}

const nicknameNoticeSource = "signal"

// nicknameNoticeKey is the key of the one notice a name has. A name holds no
// underscore, so no two of them share a key.
func nicknameNoticeKey(alias string) string {
	return "nickname-" + strings.ReplaceAll(nicknameKey(alias), " ", "_")
}

// nicknameNotice tells the owner that a program changed who one of their
// names means: whom it means now, everyone it meant since the owner last put
// such a notice away (before), who asked for it, by their own word, and how to
// put it back. One stands for each name, about the latest change of it, and
// it never says less than the one it replaces: a second change could
// otherwise take down the warning of the first. Each is a new occurrence, so
// one that was dismissed or snoozed hides no later change. The title has the
// name in it: under one title for all of them, dismissing the first of three
// showed the owner the next, and Dismiss looked broken (2026-12-25).
func nicknameNotice(alias string, before []string, c OutboundCommand) NoticeChange {
	by := cmp.Or(c.From, "A command on the Mac")
	if c.From != "" {
		by += " (its own word, not checked)"
	}
	notice := NoticeChange{Op: "raise", Source: nicknameNoticeSource, Severity: "info", Title: "Who \"" + alias + "\" means changed", Key: nicknameNoticeKey(c.Spoken), Kind: noticeEvent, Anew: true}
	if c.Op == "nickname-remove" {
		notice.Body = "\"" + alias + "\" no longer means anyone to Jevons."
	} else {
		notice.Body = "\"" + alias + "\" now means " + c.ToName + " in your Signal messages."
	}
	if last := len(before) - 1; last >= 0 {
		was := before[last]
		if last > 0 {
			was = strings.Join(before[:last], ", ") + " and " + was
		}
		notice.Body += " It meant " + was + " before."
		notice.Severity = "warning"
	}
	notice.Body += "\n\n" + by + " changed it. Nothing was sent. If you didn't ask for this, tell any agent who \"" + alias + "\" is."
	return notice
}

// learnLocked remembers who the owner meant by the name a message was
// proposed with, now that they approved it and it was sent, as the prompt
// they approved said it.
func (b *outboundBook) learnLocked(d *outboundDraft) {
	c := b.contact(d.Contact)
	if b.names == nil || c == nil || c.Own || c.Address == "" || !outboundName(c.Name) {
		return
	}
	if err := b.names.learn(d.alias(c), c.Name, c.Address, d.Picked, d.Taught); err != nil {
		log.Printf("outbound: draft %s: who it was for was not learned: %v", d.ID, err)
	}
}

// contactLocked is the person a proposal names: one already known on the
// account it gives, or a new one the sender is asked about. Either way their
// key is asked of Signal again, so a change is seen before the owner is
// asked to send.
//
// Only an account id is matched against a person already known. A name and a
// number are the request's words, and an earlier proposal could have tied
// either to any account (`--to Imogen --number <someone else>`, or `--address
// <someone else> --number <Imogen's>`); and a number the sender once matched
// may be somebody else's by now. So those are asked of the sender every time,
// and the draft goes to the account it answers (lookupLocked), which is then
// the same person as any already known on that account. Nor is a person
// Signal could not name reused: what waits on them stays as it was.
func (b *outboundBook) contactLocked(c OutboundCommand) *outboundContact {
	own := c.ToName == OutboundSelfName
	for _, k := range b.facts.contact.all() {
		if own && k.Own && k.Status != "unresolved" {
			b.lookupLocked(k, "")
			return k
		}
		if c.ToAddress != "" && k.Address == c.ToAddress && k.Status != "unresolved" {
			b.lookupLocked(k, "")
			return k
		}
	}
	contact := &outboundContact{ID: "c" + strings.ToLower(rand.Text()[:12]), Channel: "signal", Name: c.ToName, Given: c.ToName, NumberGiven: c.ToNumber, Address: c.ToAddress,
		Status: "resolving", Own: own, At: b.now().UnixMilli()}
	b.facts.contact.add(contact)
	b.lookupLocked(contact, "")
	return contact
}

// wrongPersonLocked withdraws each message waiting on a person who is not
// who its proposal asked for: the number or account it gave is somebody
// else's by the sender's own record. The proposer is told whose; the owner is
// never asked to approve it. A name that only a request gave is nobody's
// record: the person's card says so, and the owner decides.
func (b *outboundBook) wrongPersonLocked(c *outboundContact) {
	switch {
	case c.ready() || c.Status == "changed":
	case c.Status == "unverified" && c.InContacts && outboundName(c.KnownAs):
	default:
		return
	}
	for _, d := range b.facts.draft.all() {
		if d.Contact != c.ID || d.Status != "draft" && d.Status != "changes" || d.Asked == "" || outboundNames(c.Name, d.Asked) {
			continue
		}
		d.Status, d.SettledAt = "withdrawn", b.now().UnixMilli()
		d.Problem = "Signal's answer for " + d.Asked + " is " + c.Name + ", who is not that person. Propose it again with the right number, or with the name Signal has for them."
		log.Printf("outbound: draft %s is withdrawn: the person is not the one it asked for", d.ID)
	}
}

// outboundRequestKey is a proposal's digest: who it names, as it names
// them, and everything it would show the owner.
func outboundRequestKey(c OutboundCommand, file *outboundFile) string {
	raw, _ := json.Marshal([]any{strings.ToLower(c.ToName), c.ToNumber, c.ToAddress, c.Body, file, c.Note, c.From, nicknameKey(c.Spoken)})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// outboundNames says the name Signal holds names the person asked for: each
// of the asked words, in order, as whole words of it (case aside), so that
// "Imogen" names "Imogen Example" and not "Imogenia". The sender matches a
// name the same way (signal-helper's approved.rs); this is the service's own
// check of its answer.
func outboundNames(held, asked string) bool {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	h, a := split(held), split(asked)
	if len(a) == 0 {
		return false
	}
	for i := 0; i+len(a) <= len(h); i++ {
		if slices.Equal(h[i:i+len(a)], a) {
			return true
		}
	}
	return false
}

// outboundFound is the sender's own record of an account: whether it is one
// of the owner's Signal contacts, their name there and the last three
// digits of their number (never the number), the chat's disappearing
// timer when it knows one, its key now, and whether (and under what name)
// the owner verified it.
type outboundFound struct {
	ACI        string `json:"aci"`
	InContacts bool   `json:"in_contacts"`
	Name       string `json:"name"`
	NumberEnd  string `json:"number_end"`
	TimerKnown bool   `json:"timer_known"`
	Timer      uint32 `json:"timer"`
	Identity   string `json:"identity"`
	Safety     string `json:"safety_number"`
	Trusted    bool   `json:"trusted"`
	TrustedAs  string `json:"trusted_as"`
	// Open says a message to them needs no verifying first, and MovedFrom who
	// the owner approved before on another account, when this one has that name
	// or number ending ("" for nobody); each is absent from a sender from
	// before it. KeyChanged and Alike are the rest its prompt warns of. Avatar is their picture, base64: "" when they have none, absent when
	// this lookup did not find out.
	Open       *bool   `json:"open,omitempty"`
	MovedFrom  *string `json:"moved_from,omitempty"`
	KeyChanged bool    `json:"key_changed"`
	Alike      bool    `json:"alike"`
	Avatar     *string `json:"avatar,omitempty"`
}

// lines says the sender that answered composes all that outboundWho holds.
func (f *outboundFound) lines() bool { return f.Open != nil && f.MovedFrom != nil }

// outboundSaid is the sender's answer: a bare word (sent, trusted,
// installed, unknown), or one of found, approvers (its list), outcome (how
// an approval ended), outcomes (the same for several, by nonce) and refused
// (a fixed reason). Anything else, or no
// answer, is the zero value: unsure.
type outboundSaid struct {
	Word      string            `json:"-"`
	Found     *outboundFound    `json:"found"`
	Approvers *[]OutboundListed `json:"approvers"`
	Outcome   string            `json:"outcome"`
	Outcomes  map[string]string `json:"outcomes"`
	Refused   string            `json:"refused"`
}

func outboundAnswerOf(out []byte) (said outboundSaid) {
	out = bytes.TrimSpace(out)
	if json.Unmarshal(out, &said.Word) == nil {
		return said
	}
	if json.Unmarshal(out, &said) != nil {
		return outboundSaid{}
	}
	return said
}

// lookupLocked asks the sender who the contact is and what key Signal holds
// for them now, off the lock. note is why it is asked again, for the owner:
// it stays on the card of a person still to be verified.
func (b *outboundBook) lookupLocked(contact *outboundContact, note string) {
	if b.send == nil {
		if contact.Status == "resolving" {
			contact.Status, contact.Problem = "unresolved", "The Signal sender is not set up on the Mac."
		}
		return
	}
	// The owner's own account is asked for as that and by nothing else: it is
	// never found by a name or a number.
	ask, own := map[string]any{}, contact.Own
	switch {
	case own:
		ask["self"] = true
	case contact.Address != "":
		ask["aci"] = contact.Address
	case contact.NumberGiven != "":
		ask["number"] = contact.NumberGiven
	default:
		ask["name"] = contact.Given
	}
	id := contact.ID
	// Asked by a number the request gave: an answer is the sender itself
	// matching that number to the account.
	byNumber, _ := ask["number"].(string)
	byName, _ := ask["name"].(string)
	request, _ := json.Marshal(ask)
	b.looking[id] = true
	b.work.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		out, err := b.send(ctx, "lookup", request)
		cancel()
		said := outboundAnswerOf(out)
		found, refused := said.Found, said.Refused
		read := b.later()
		if !read {
			b.lock()
		}
		defer b.unlock()
		delete(b.looking, id)
		if !read {
			return // the sweep says so of one still being looked up
		}
		c := b.contact(id)
		if c == nil {
			return
		}
		valid := found != nil && outboundAddress.MatchString(found.ACI) && found.Identity != "" && len(found.Identity) <= 128 && outboundSafety.MatchString(found.Safety) &&
			stepUpShown(found.Name) && len(found.Name) <= 256 && outboundNumberEnd.MatchString(found.NumberEnd) &&
			(found.MovedFrom == nil || *found.MovedFrom == "" || outboundName(*found.MovedFrom))
		isOwn := valid && found.Trusted && found.TrustedAs == OutboundSelfName
		if b.ownKeyLocked(isOwn, own, refused) {
			_ = b.commitLocked()
		}
		if c.Pinned && (refused == "not_found" || valid && !isOwn && !found.InContacts && !found.Trusted) {
			// The account a nickname last meant is no contact now (they have a
			// new one, or are gone): look for the person by their name.
			c.Pinned, c.Address = false, ""
			b.lookupLocked(c, note)
			return
		}
		switch {
		case valid && own && !isOwn:
			c.Status, c.Problem = "unresolved", "The Signal sender's answer for Note to Self is another account, so nothing is sent."
			log.Printf("outbound: contact %s: the sender answered for Note to Self with an account it does not call that", c.ID)
		case valid && byName != "" && !(found.InContacts && outboundNames(found.Name, byName)) && !(found.Trusted && outboundNames(found.TrustedAs, byName)):
			// Asked by a name alone, the answer must be an account the name
			// names in the owner's own words: their Signal contacts, or the
			// name they verified it under. A profile name is the account's
			// own word, and anything else is not who the request meant,
			// whatever the sender said.
			c.Status, c.Problem = "unresolved", "Signal's answer for "+byName+" is not a contact of that name. Say which person by their number or Signal account id."
		case valid && !own && c.Address != "" && found.ACI != c.Address:
			// The person is an account already: an answer that names another
			// (a number given to someone else since) moves nothing waiting
			// for them onto it.
			c.Problem = "Signal now answers for this person with another account. Nothing waiting for them was moved to it."
			log.Printf("outbound: contact %s: the sender answered with another account; kept the one it had", c.ID)
		case valid:
			// Two proposals that turn out to name one account are one person.
			for _, other := range b.facts.contact.all() {
				if other != c && other.Address == found.ACI {
					for _, d := range b.facts.draft.all() {
						if d.Contact == c.ID {
							d.Contact = other.ID
						}
					}
					b.facts.contact.drop(c.ID)
					c = other
					break
				}
			}
			// Said again by every answer: the line that marks a message as an
			// agent's goes by it, and so does what the sender is sent.
			c.Own, c.Pinned = isOwn, false
			c.Address, c.Identity, c.Safety, c.Problem = found.ACI, found.Identity, found.Safety, ""
			// Who they are is the sender's own record, never the request's
			// word: a number the request gave stays only as that.
			c.InContacts, c.KnownAs, c.NumberEnd = found.InContacts, found.Name, found.NumberEnd
			c.TimerKnown, c.Timer, c.Looked = found.TimerKnown, found.Timer, b.now().UnixMilli()
			c.Lines, c.Changed, c.Alike, c.Moved = found.lines(), found.KeyChanged, found.Alike, ""
			if found.MovedFrom != nil {
				c.Moved = *found.MovedFrom
			}
			if found.Avatar != nil {
				c.Avatar = outboundAvatar(*found.Avatar)
			}
			switch {
			case byNumber != "" && found.InContacts:
				c.Number = byNumber
				if c.NumberGiven == byNumber {
					c.NumberGiven = ""
				}
			case !strings.HasSuffix(c.Number, found.NumberEnd) || found.NumberEnd == "":
				// The number the sender once matched is not theirs now.
				c.Number = ""
			}
			if c.Given == "" {
				c.Given = c.Name
			}
			c.Name = outboundTrustName(found.InContacts, found.Name, c.Given)
			open := !isOwn && outboundOpen(found)
			if found.Trusted && outboundName(found.TrustedAs) && !open {
				c.Name = found.TrustedAs
			}
			switch {
			case open:
				// One of the owner's own contacts: the message's own card and
				// fingerprint are the whole approval, and they say what
				// changed. Verified or not, the sender goes by the contact.
				c.Status = "known"
			case found.Trusted:
				// The sender's copy is the one that decides: the owner
				// verified this account, with this key.
				if c.Status != "verified" {
					c.VerifiedAt = b.now().UnixMilli()
				}
				c.Status = "verified"
			case c.ready() || c.Status == "changed":
				// The sender no longer trusts them on this key.
				if c.Status == "known" {
					// They were a contact and are not one now (removed, or
					// renamed to a name no prompt can hold).
					c.Status, c.Problem = "unverified", note
					break
				}
				if c.Status == "verified" {
					log.Printf("outbound: contact %s is no longer verified: their key changed", c.ID)
				}
				c.Status = "changed"
				c.Problem = c.Name + "'s Signal safety number changed since you verified them. Compare it with them again before anything is sent."
			default:
				c.Status, c.Problem = "unverified", note
			}
			b.wrongPersonLocked(c)
		case c.Status == "resolving" || own && (refused == "no_policy" || refused == "own_identity_changed" || refused == "malformed"):
			// Note to Self that was fine and is refused now is not sent to on a
			// fingerprint the sender would turn down.
			c.Status, c.Problem = "unresolved", outboundLookupProblem(c, refused, err)
			if refused == "ambiguous" && b.names != nil {
				if people := b.names.messaged(c.Given); len(people) > 0 {
					c.Problem += " You have messaged " + strings.Join(people, ", then ") + ", most often first."
				}
			}
		default:
			// A person already known, and Signal did not answer now: the
			// sender checks their key again when it sends.
			return
		}
		_ = b.commitLocked()
	})
}

// ownKeyLocked keeps whether the owner's own key changed, by an answer the
// sender gave, and says whether that is news. Any lookup or send can find that
// it did. It is over when the sender answers for the account again, or holds
// no pin a key could differ from.
func (b *outboundBook) ownKeyLocked(answered, own bool, refused string) bool {
	switch {
	case refused == "own_identity_changed" && b.metaLocked().OwnKeyChanged == 0:
		b.metaLocked().OwnKeyChanged = b.now().UnixMilli()
		b.metaLocked().OwnKeyAsked = b.metaLocked().OwnKeyChanged
		log.Printf("outbound: the Signal sender says the owner's own key changed: Note to Self is refused until install-self is run")
		return true
	case (answered || own && refused == "no_policy") && b.metaLocked().OwnKeyChanged != 0:
		b.metaLocked().OwnKeyChanged, b.metaLocked().OwnKeyAsked = 0, 0
		log.Printf("outbound: the notice that the owner's own key changed is over")
		return true
	}
	return false
}

// askOwnKeyLocked asks the sender whether the notice still stands, so that it
// goes after install-self with no message proposed. A question is one of the
// sender's forty lookups of a day, so it is asked every few hours.
func (b *outboundBook) askOwnKeyLocked() bool {
	now := b.now().UnixMilli()
	if b.send == nil || b.metaLocked().OwnKeyChanged == 0 || now-b.metaLocked().OwnKeyAsked < outboundOwnKeyEvery.Milliseconds() {
		return false
	}
	b.metaLocked().OwnKeyAsked = now
	b.work.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		out, _ := b.send(ctx, "lookup", []byte(`{"self":true}`))
		cancel()
		said := outboundAnswerOf(out)
		if !b.later() {
			return // asked again in a few hours, or by the next message there
		}
		defer b.unlock()
		if b.ownKeyLocked(said.Found != nil && said.Found.Trusted && said.Found.TrustedAs == OutboundSelfName, true, said.Refused) {
			_ = b.commitLocked()
		}
	})
	return true
}

// outboundInstallSelf is the one command the service itself puts on a card.
// It is this constant and never holds a word from anywhere else.
const outboundInstallSelf = "sudo -u signalhelper /usr/local/libexec/signal-helper install-self"

// ownKeyNotice is the notice that the owner's own key changed, or none. Its
// command is typed on the Mac and never run by a tap: it holds sudo
// (noticeHeld), and it wants a password there anyway.
func (b *outboundBook) ownKeyNotice() (map[string]contextTopic, error) {
	if err := b.begin(); err != nil {
		return nil, err
	}
	defer b.unlock()
	if b.metaLocked().OwnKeyChanged == 0 {
		return nil, nil
	}
	n := NoticeChange{Op: "raise", Source: "signal", Key: "own-key", Severity: "warning", Title: "Your Signal key changed",
		Kind: noticeState, Revision: strconv.FormatInt(b.metaLocked().OwnKeyChanged, 10), Run: []string{outboundInstallSelf}}
	n.Body = "The key of your own Signal account is not the one Note to Self was set up with, so agents cannot send there. Relinking Signal on your phone or setting it up again changes it. If you did neither, find out why before you accept the new key.\n\n" +
		"To accept it, run install-self at the Mac: the button below types the command there, and you press Return and give your password. This card goes when Jevons next asks, within three hours, or at the next message to Note to Self."
	return map[string]contextTopic{"notice:" + n.Source + "/" + n.Key: toolTopic(n, b.metaLocked().OwnKeyChanged)}, nil
}

// outboundSelfProblem is why the sender will not write to the owner's own
// account, which only its install-self at the Mac puts right.
func outboundSelfProblem(refused string) string {
	if refused == "own_identity_changed" {
		return "Your own Signal account's key changed since Note to Self was set up. If you did not relink Signal or set it up again, find out why first. Then run install-self at the Mac (the card \"Your Signal key changed\" has the command) and have the message proposed again."
	}
	return "Note to Self is not set up at the Signal sender, or Signal was linked again since. At the Mac, run " + outboundInstallSelf + ", then have the message proposed again."
}

func outboundLookupProblem(c *outboundContact, refused string, err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission):
		return "The Signal sender is not set up on the Mac."
	case refused == "ambiguous":
		return "More than one of your Signal contacts is called " + c.Name + ". Ask for changes and say which one: their number settles it."
	case refused == "not_found" && c.Address == "" && c.NumberGiven != "":
		// Asked by the number the request gave (lookupLocked): another
		// number is the way forward, not the same one again. The sender
		// never offers the owner's own account among their contacts.
		return "Nobody in your Signal contacts has the number given for " + c.Name + ", so Signal cannot name them. It must be someone saved in your Signal contacts, and never yourself. Ask for changes with another number, or don't send."
	case refused == "not_found":
		return "Nobody in your Signal contacts matches " + c.Name + ". Ask for changes and give their number."
	case refused == "limit":
		return "The Signal sender has looked up as many people as it will in a day. Propose the message again tomorrow."
	case refused == "no_policy" || refused == "own_identity_changed":
		return outboundSelfProblem(refused)
	case refused == "malformed" && c.Own:
		return "The Signal sender on the Mac is too old for Note to Self. It needs updating at the Mac."
	case refused == "malformed":
		return "The Signal sender on the Mac is too old to look people up. It needs updating at the Mac."
	}
	return "The Mac could not ask Signal who " + c.Name + " is. Propose the message again later."
}

// outboundAnswer is one row a pad wrote: its decision on a draft (send,
// dont, edit, changes) or a contact (verify, reject).
type outboundAnswer struct {
	ID        string
	Rev       int
	Decision  string
	Text      string
	Challenge string
	Signature string
	At        int64
}

// answer takes a pad's decision. Only a device enrolled to approve is shown
// a message or a person at all (view), so only one answers: it may decline,
// edit or ask for changes with a tap, and only its key's signature sends,
// verifies or changes who approves. The sender checks that signature again
// itself.
func (b *outboundBook) answer(device string, a outboundAnswer) {
	if b.begin() != nil {
		return // it stays in the pad's rows and is read again at its next sync
	}
	defer b.unlock()
	now := b.now()
	if b.enrolled == nil {
		return
	}
	if can, err := b.enrolled(device); err != nil || !can {
		return
	}
	if a.ID == outboundApproversID {
		b.answerApproversLocked(device, a, now)
		return
	}
	if c := b.contact(a.ID); c != nil {
		if c.Answered[device] >= a.At {
			return
		}
		if c.Answered == nil {
			c.Answered = map[string]int64{}
		}
		c.Answered[device] = a.At
		switch a.Decision {
		case "reject":
			if c.Status == "unverified" || c.Status == "changed" || c.Status == "unresolved" {
				b.rejectLocked(c, now)
			}
		case "verify":
			if c.Status != "unverified" && c.Status != "changed" {
				break
			}
			w := outboundTrustWords(c.Address, c.Name, c.InContacts, c.KnownAs, c.Moved, c.Identity, c.Safety)
			if why := b.verify(device, a.Challenge, a.Signature, stepUpVerifyContact, w, now); why != "" {
				b.noteLocked(device, c.ID, why)
				log.Printf("outbound: device %s: verifying contact %s was not taken: %s", device, c.ID, why)
				break
			}
			b.noteLocked(device, c.ID, "")
			b.trustLocked(device, c, a, w)
		}
		_ = b.commitLocked()
		return
	}
	d := b.draft(a.ID)
	if d == nil || d.Answered[device] >= a.At {
		return
	}
	// Dismiss is of a sent message's card. On any other draft it is not an
	// answer at all, and does not count as this device's newest one.
	if a.Decision == "dismiss" && d.Status != "sent" {
		return
	}
	if d.Answered == nil {
		d.Answered = map[string]int64{}
	}
	d.Answered[device] = a.At
	defer func() { _ = b.commitLocked() }()
	if a.Decision == "dismiss" {
		// The owner puts away the card of a message that was sent. It is
		// asked about no more: what it had come to stays on the record.
		if !d.Dismissed {
			d.Dismissed = true
			log.Printf("outbound: draft %s: its card was dismissed on device %s (delivery %q)", d.ID, device, d.Delivery)
		}
		return
	}
	open := d.Status == "draft" || d.Status == "failed" || d.Status == "unsure" || d.Status == "changes"
	if !open {
		return
	}
	if a.Rev != d.Rev {
		// The owner answered words that have since changed.
		b.noteLocked(device, d.ID, "This message changed after you answered it. Read it again.")
		return
	}
	b.noteLocked(device, d.ID, "")
	switch a.Decision {
	case "dont":
		d.Status, d.Problem, d.SettledAt = "declined", "", now.UnixMilli()
	case "changes":
		if text := strings.TrimSpace(a.Text); text != "" && outboundAside(text, outboundBodyBytes) {
			d.changing()
			d.Status, d.Changes, d.Problem = "changes", text, ""
		}
	case "edit":
		err := outboundBody(a.Text, d.File)
		if c := b.contact(d.Contact); c != nil && c.Own {
			err = outboundSelfBody(d.From, a.Text, d.File)
		}
		if err != nil {
			b.noteLocked(device, d.ID, "That edit was not taken: "+err.Error()+".")
			return
		}
		if a.Text != d.Body {
			// The owner's own words now. Any approval of the old ones named
			// their digest, and this is another revision.
			d.changing()
			d.Body, d.Rev, d.Edited, d.Status, d.Problem, d.Changes = a.Text, d.Rev+1, true, "draft", "", ""
		}
	case "send":
		if d.Checking {
			// Whatever it says now: an earlier send of it may have left.
			b.noteLocked(device, d.ID, "Still checking with Signal whether the last send of this went through. Nothing more is sent until that is known: try again in a few minutes.")
			if b.settling[d.Nonce] != nil {
				b.settleLocked(d) // the sender could not be asked last time
			}
			return
		}
		if d.Status == "changes" {
			b.noteLocked(device, d.ID, "You asked for changes to this message. Nothing is sent until the new draft is here.")
			return
		}
		c := b.contact(d.Contact)
		if c == nil || !c.ready() {
			b.noteLocked(device, d.ID, "This person has to be verified before anything is sent to them.")
			return
		}
		w := c.words(d)
		if why := b.verify(device, a.Challenge, a.Signature, stepUpSendMessage, w, now); why != "" {
			b.noteLocked(device, d.ID, why)
			log.Printf("outbound: device %s: sending draft %s was not taken: %s", device, d.ID, why)
			return
		}
		b.sendLocked(device, d, c, a, w)
	}
}

// rejectLocked is the owner saying this is not who it should be: they are
// forgotten, and what waited for them is declined.
func (b *outboundBook) rejectLocked(c *outboundContact, now time.Time) {
	for _, d := range b.facts.draft.all() {
		if d.Contact == c.ID && d.waits() && d.Status != "sending" {
			d.Status, d.Problem, d.SettledAt = "declined", "You did not trust the person it was for.", now.UnixMilli()
		}
	}
	b.facts.contact.drop(c.ID)
}

// trustLocked hands the owner's signed verification to the sender, which
// checks the signature, asks Signal for the key again, and remembers the
// person only if it is the one the owner compared.
func (b *outboundBook) trustLocked(device string, c *outboundContact, a outboundAnswer, w outboundWords) {
	request, _ := json.Marshal(map[string]string{"challenge": a.Challenge, "signature": a.Signature, "detail": stepUpDetailText(w.Detail), "aci": c.Address, "name": c.Name})
	id, send := c.ID, b.send
	c.Problem = ""
	b.work.Go(func() {
		var out []byte
		err := error(os.ErrNotExist)
		if send != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			out, err = send(ctx, "trust", request)
			cancel()
		}
		said := outboundAnswerOf(out)
		word, refused := said.Word, said.Refused
		if !b.later() {
			log.Printf("outbound: what the Signal sender said to verifying contact %s (%q %q) could not be kept: its card stays, to verify again", id, word, refused)
			return
		}
		defer b.unlock()
		c := b.contact(id)
		if c == nil {
			return
		}
		switch {
		case word == "trusted":
			c.Status, c.Problem, c.VerifiedAt, c.VerifiedBy = "verified", "", b.now().UnixMilli(), device
			log.Printf("outbound: contact %s verified on device %s", c.ID, device)
		case refused == "identity_changed":
			c.Problem = "Their Signal safety number changed while you were checking it. Compare the new one."
			b.lookupLocked(c, c.Problem)
		case refused == "name_taken":
			c.Problem = "They were not verified: someone else you verified or messaged is already called " + c.Name + ", or a name that reads like it, or it reads like Note to Self, and a prompt to send could not tell the two apart. Reject this, and have it proposed under a name that does."
		case refused == "own_account":
			c.Problem = "This is your own Signal account, which is never verified as a person. A message to yourself goes to Note to Self."
			b.lookupLocked(c, c.Problem)
		case refused == "stale":
			// The sender's record of who this is was more than a day old.
			c.Problem = "They were not verified yet: the Mac last asked Signal who this is more than a day ago, so it has asked again. Read the card and verify once more."
			b.lookupLocked(c, c.Problem)
		case refused == "name" || refused == "unknown_contact" || refused == "mismatch":
			// The sender's record of who this is has moved on from the
			// one shown: ask it again, and the owner reads that.
			c.Problem = "They were not verified: what the Signal sender knows of this account is not what was shown here. Read the card again."
			b.lookupLocked(c, c.Problem)
		default:
			c.Problem = outboundSenderProblem(refused, err, "They were not verified.")
			if refused == "signature" || refused == "no_approvers" {
				b.askApproversLocked()
			}
		}
		_ = b.commitLocked()
	})
}

// sendLocked records the attempt, then hands the owner's signed approval,
// the words and the file to the sender. Saved as sending before the call
// that cannot be taken back: a crash after Signal took it never sends twice.
func (b *outboundBook) sendLocked(device string, d *outboundDraft, c *outboundContact, a outboundAnswer, w outboundWords) {
	request := map[string]any{"challenge": a.Challenge, "signature": a.Signature, "detail": stepUpDetailText(w.Detail), "aci": c.Address, "body": d.Body}
	d.Taught = nil
	if c.Lines {
		d.Taught = d.Teaches
	}
	if d.Taught != nil && !d.Taught.Said {
		// The sender puts this on the prompt it composes, and takes nothing it
		// was not signed with.
		request["called"] = d.Taught
	}
	if c.Own {
		// The sender puts the line that says an agent wrote it over these
		// words itself, and takes the name in it from here. For a person it
		// refuses a request that has one.
		request["from"] = d.From
	}
	if d.File != nil {
		request["file"] = map[string]string{"name": d.File.Name, "type": d.File.Type, "data": base64.StdEncoding.EncodeToString(d.File.Data)}
	}
	raw, _ := json.Marshal(request)
	signed, err := ParseStepUp(a.Challenge)
	if err != nil {
		// It verified, so it parses. Nothing is sent whose ending could not be
		// asked for.
		b.noteLocked(device, d.ID, "The fingerprint approval was not for this, so nothing was done.")
		return
	}
	if b.facts.decision.get(signed.Nonce) != nil {
		// Spent, whatever became of the send. The sender takes none twice either.
		b.noteLocked(device, d.ID, "That fingerprint approval was already used. Try again.")
		return
	}
	// The approval this send goes with: how it ended can be asked of the
	// sender by its nonce, once it can no longer begin. It is kept with the
	// message as sending, in one transaction, or nothing is sent.
	restore := b.snapshot()
	d.changing()
	d.Status, d.Problem, d.SentBy, d.Nonce, d.Expires = "sending", "", device, signed.Nonce, signed.Expires
	b.facts.decision.add(&outboundDecision{Nonce: signed.Nonce, Message: d.ID, MessageRev: d.Rev, Contact: c.ID, ContactRev: c.Rev, Device: device,
		At: b.now().UnixMilli(), Expires: signed.Expires, Challenge: a.Challenge, Signature: a.Signature, Detail: stepUpDetailText(w.Detail)})
	id, send := d.ID, b.send
	if err := b.keep(); err != nil {
		log.Printf("outbound: draft %s: the approval could not be kept, so it is not sent: %v", id, err)
		restore()
		d := b.draft(id) // d was of the facts put aside
		d.changing()
		d.Status, d.Problem = "failed", "The Mac could not record the send, so nothing was sent. Try again."
		return
	}
	b.out[id] = true
	b.work.Go(func() {
		var out []byte
		err := error(os.ErrNotExist)
		if send != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			out, err = send(ctx, "message", raw)
			cancel()
		}
		said := outboundAnswerOf(out)
		read := b.later()
		if !read {
			// Left as sending: the sweep has the sender asked how it ended.
			log.Printf("outbound: draft %s: what the Signal sender said of it (%q %q) could not be kept", id, said.Word, said.Refused)
			b.lock()
		}
		defer b.unlock()
		delete(b.out, id)
		if !read {
			return
		}
		d := b.draft(id)
		if d == nil {
			return
		}
		switch {
		case said.Word == "sent":
			b.sentLocked(d)
		case said.Refused != "":
			b.refusedLocked(d, said.Refused, err)
		case errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission):
			d.Status, d.Problem = "failed", "Nothing was sent: the Signal sender is not set up on the Mac."
		default:
			d.Status, d.Problem, d.Checking = "unsure", outboundUnsure, true
			// No answer: the sender may have been waiting its turn, and may
			// have sent since. It is asked how the approval ended.
			b.settleLocked(d)
		}
		log.Printf("outbound: draft %s is %s", d.ID, d.Status)
		_ = b.commitLocked()
	})
}

const outboundUnsure = "Signal may or may not have taken it. Check Signal before sending it again."

// refusedLocked is a send the sender said it did not make, with why.
func (b *outboundBook) refusedLocked(d *outboundDraft, refused string, err error) {
	c := b.contact(d.Contact)
	b.ownKeyLocked(false, c != nil && c.Own, refused)
	switch refused {
	case "identity_changed":
		if c != nil && c.Status == "known" {
			// It changed after this card was made. The card says so once the
			// sender has been asked again, and the owner decides there.
			d.Status, d.Problem = "failed", "Nothing was sent: "+c.Name+"'s Signal safety number has just changed. Read what this card says about it before you send again."
			b.lookupLocked(c, "")
			break
		}
		d.Status, d.Problem = "failed", "Nothing was sent: their Signal safety number changed. Verify them again first."
		if c != nil {
			c.Status = "changed"
			c.Problem = c.Name + "'s Signal safety number changed since you verified them. Compare it with them again before anything is sent."
			b.lookupLocked(c, "")
		}
	case "no_policy", "own_identity_changed":
		d.Status, d.Problem = "failed", "Nothing was sent. "+outboundSelfProblem(refused)
		if c != nil {
			// Asked again, the sender says the same, and Send goes from the card.
			b.lookupLocked(c, "")
		}
	case "mismatch":
		// The sender's record of the person, or its words, moved on from the
		// ones signed (a contact renamed, a newer sender): it is asked again,
		// so the next approval is of what it says now.
		d.Status, d.Problem = "failed", outboundSenderProblem(refused, err, "Nothing was sent.")+" It has been asked about this person again: read this card once more and approve it."
		if c != nil {
			b.lookupLocked(c, "")
		}
	case "unknown_contact":
		d.Status, d.Problem = "failed", "Nothing was sent: the Signal sender does not hold this person as one of your contacts or as verified. It has been asked again: read this card once more."
		if c != nil {
			c.Status, c.Problem = "unverified", ""
			b.lookupLocked(c, "")
		}
	case "stale":
		// The sender's record of who this is, and of the chat's timer on the
		// prompt, was more than a day old: it is read again, and the owner
		// approves what it says.
		d.Status, d.Problem = "failed", "Nothing was sent: the Mac last asked Signal about this person more than a day ago, so the chat's timer on the screen may not be today's. It has asked again: read the message once more and approve it."
		if c != nil {
			b.lookupLocked(c, "")
		}
	default:
		d.Status, d.Problem = "failed", outboundSenderProblem(refused, err, "Nothing was sent.")
		if refused == "signature" || refused == "no_approvers" {
			b.askApproversLocked()
		}
	}
}

// settleLocked asks the sender how the approval of an unsure send ended,
// once that approval has lapsed: from then the sender can no longer begin
// it, so a send it has no record of was never made. "sent" corrects the
// card; a refusal says nothing was sent; a send the sender itself is unsure
// of (begun, with no ending) stays for the owner to check. While it cannot be
// asked, nothing is known: the draft stays as being checked, says so
// (problemLocked), and the sweep asks again.
func (b *outboundBook) settleLocked(d *outboundDraft) {
	if d.Nonce == "" {
		// From before approvals were kept: there is nothing to ask by.
		if d.Checking {
			d.Checking = false
			d.changing()
			if d.Status != "unsure" {
				d.Earlier = cmp.Or(d.Earlier, "maybe")
			}
		}
		return
	}
	if b.send == nil {
		return
	}
	id, nonce, rev, send := d.ID, d.Nonce, d.Rev, b.send
	if s := b.settling[nonce]; s != nil && s.asking {
		return
	}
	b.settling[nonce] = &outboundSettling{asking: true}
	wait := time.UnixMilli(d.Expires).Sub(b.now()) + time.Second
	request, _ := json.Marshal(map[string]string{"nonce": nonce})
	b.work.Go(func() {
		if wait > 0 {
			b.pause(wait)
		}
		var said outboundSaid
		for try := range 3 {
			if try > 0 {
				b.pause(20 * time.Second)
			}
			// The sender answers after whatever it is doing, a send of
			// this approval included.
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			out, _ := send(ctx, "outcome", request)
			cancel()
			if said = outboundAnswerOf(out); said.Outcome != "" || said.Refused == "not_found" || said.Refused == "malformed" {
				break
			}
		}
		read := b.later()
		if !read {
			b.lock()
		}
		defer b.unlock()
		answered := read && (said.Outcome != "" || said.Refused == "not_found" || said.Refused == "malformed")
		if answered {
			delete(b.settling, nonce)
		} else {
			b.settling[nonce] = &outboundSettling{again: b.now().Add(outboundSettleEvery)}
		}
		if !read {
			return
		}
		d := b.draft(id)
		if d == nil || d.Nonce != nonce || !d.Checking && d.Status != "unsure" {
			delete(b.settling, nonce)
			return
		}
		defer func() { _ = b.commitLocked() }()
		if !answered {
			// It stays as it is, and says so.
			if d.Checking {
				log.Printf("outbound: draft %s: the Signal sender could not be asked how its send ended; it is asked again in %s", id, outboundSettleEvery)
			}
			return
		}
		d.Checking = false
		sent := said.Outcome == "sent" || said.Outcome == "delivered" || said.Outcome == "read"
		unknown := said.Outcome == "unknown" || said.Outcome == "attempt" || said.Refused == "malformed"
		if d.Status != "unsure" || d.Rev != rev {
			// The owner has changed it since, or put it away. If the words
			// before went, a send of these would be a second message.
			switch {
			case sent:
				d.Earlier = "sent"
			case unknown:
				d.Earlier = cmp.Or(d.Earlier, "maybe")
			}
			log.Printf("outbound: draft %s is %s, and the send before it was changed: %s", d.ID, d.Status, cmp.Or(said.Outcome, said.Refused))
			return
		}
		switch {
		case said.Outcome == "sent":
			b.sentLocked(d)
		case sent:
			// A sender from before receipts were asked about, reading a
			// ledger that holds one (it was rolled back), answers with the
			// receipt's row. A receipt is only ever recorded for a message
			// that left: it was sent, and it has arrived.
			b.sentLocked(d)
			d.Delivery, d.DeliveredAt = "delivered", b.now().UnixMilli()
		case said.Refused == "malformed":
			d.Problem = "Signal may or may not have taken it, and the Signal sender on the Mac is too old to say. Check Signal before sending it again."
		case unknown:
			d.Problem = "Signal may or may not have taken it: the Signal sender began sending it and cannot say how that ended. Check Signal before sending it again."
		case said.Refused == "not_found":
			d.Status, d.Problem = "failed", "Nothing was sent: the Signal sender never began it. Try again."
		default:
			b.refusedLocked(d, said.Outcome, nil)
		}
		log.Printf("outbound: draft %s is %s, by the sender's record", d.ID, d.Status)
	})
}

// sentLocked is Signal having taken the message. From here it is watched:
// the sender is asked whether the person's device has it, at once and then
// by sweep, until it has, the owner puts the card away, or outboundWatched
// has passed.
func (b *outboundBook) sentLocked(d *outboundDraft) {
	d.Status, d.Problem, d.SettledAt = "sent", "", b.now().UnixMilli()
	d.Delivery, d.DeliveredAt, d.Dismissed, d.Checking, d.Earlier = "waiting", 0, false, false, ""
	if c := b.contact(d.Contact); c != nil && c.Own {
		// Signal copies what this account sends to the phone, and no receipt
		// is expected for that. Nobody has checked that one never comes, so
		// the log says what was assumed.
		d.Delivery = ""
		log.Printf("outbound: draft %s went to Note to Self: sent is its end, as no delivery receipt is expected there (assumed, not verified); its arrival is not checked", d.ID)
		return
	}
	// A new message is asked about at once, whatever older ones wait for.
	b.delivery.next = time.Time{}
	b.askDeliveriesLocked()
	b.learnLocked(d)
}

// askDeliveriesLocked asks the sender, off the lock, whether the sent
// messages still in flight have reached their people: one `outcome` for all
// of their nonces, with a wait, which has the sender listen to Signal for a
// delivery receipt and answer `delivered` for each it has recorded one for
// (signal-helper, approved.rs). One question at a time, however many
// messages are in flight, paced by outboundDeliveryPace on the newest.
//
// Delivered retires a card at once. A sender that cannot say (one from
// before receipts answers `malformed`; none at all; one that never saw the
// approval) leaves a message that was still waiting unwatched, so its card
// says it was sent and goes after outboundShown, as cards did before; one
// already late stays late, for the owner to put away.
func (b *outboundBook) askDeliveriesLocked() {
	var watched []*outboundDraft
	for _, d := range b.facts.draft.all() {
		if !d.watched() {
			continue
		}
		if b.send == nil || d.Nonce == "" {
			if d.Delivery == "waiting" {
				d.Delivery = ""
			}
			continue
		}
		watched = append(watched, d)
	}
	now := b.now()
	if len(watched) == 0 || b.delivery.asking || now.Before(b.delivery.next) {
		return
	}
	// The newest first: when there are more than one question holds, the
	// oldest wait for the next.
	slices.SortFunc(watched, func(x, y *outboundDraft) int {
		return cmp.Or(cmp.Compare(y.SettledAt, x.SettledAt), strings.Compare(x.ID, y.ID))
	})
	watched = watched[:min(len(watched), outboundOutcomes)]
	asked, nonces := map[string]string{}, make([]string, 0, len(watched))
	for _, d := range watched {
		asked[d.Nonce] = d.ID
		nonces = append(nonces, d.Nonce)
	}
	listen, _ := outboundDeliveryPace(now.Sub(time.UnixMilli(watched[0].SettledAt)))
	request, _ := json.Marshal(map[string]any{"nonces": nonces, "wait_ms": listen.Milliseconds()})
	send := b.send
	b.delivery.asking = true
	b.work.Go(func() {
		// The sender answers after whatever it is doing, then listens.
		ctx, cancel := context.WithTimeout(context.Background(), listen+4*time.Minute)
		began := b.now()
		out, err := send(ctx, "outcome", request)
		cancel()
		said := outboundAnswerOf(out)
		read := b.later()
		if !read {
			b.lock()
		}
		defer b.unlock()
		b.delivery.asking = false
		now := b.now()
		if !read {
			b.delivery.next = now.Add(outboundDeliveryRetry)
			return
		}
		// A sender from before batches refuses any request that names
		// `nonces` as malformed. One that knows them says bad_nonces for a
		// batch it cannot use, which is no reason to stop watching.
		cannot := said.Refused == "malformed" || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission)
		changed := false
		for nonce, id := range asked {
			d := b.draft(id)
			if d == nil || d.Nonce != nonce || !d.watched() {
				continue
			}
			switch word := said.Outcomes[nonce]; {
			case word == "delivered":
				d.Delivery, d.DeliveredAt = "delivered", now.UnixMilli()
				changed = true
				log.Printf("outbound: draft %s was delivered, %s after it was sent", id, time.Duration(d.DeliveredAt-d.SettledAt)*time.Millisecond)
			case (cannot || word == "not_found") && d.Delivery == "waiting":
				d.Delivery = ""
				changed = true
				log.Printf("outbound: draft %s: the Signal sender cannot say whether it was delivered (refused %q, said %q, %v); its card goes after %s", id, said.Refused, word, err, outboundShown)
			}
		}
		// When it is asked next, by the newest message still in flight.
		newest := int64(0)
		for _, d := range b.facts.draft.all() {
			if d.watched() {
				newest = max(newest, d.SettledAt)
			}
		}
		_, gap := outboundDeliveryPace(now.Sub(time.UnixMilli(newest)))
		if said.Refused == "bad_nonces" {
			log.Printf("outbound: the Signal sender refused a batch of %d approvals as not valid; still watching them", len(asked))
		}
		switch {
		case cannot:
			// It will not learn to say within the hour. A message sent
			// meanwhile is asked about at once all the same (sentLocked).
			gap = time.Hour
		case said.Outcomes == nil:
			// The sender could not be asked. Not every second.
			gap = max(gap, outboundDeliveryRetry)
		case now.Sub(began) < listen:
			// It answered before the listening it was asked for was over
			// (it could not connect, say). Not every second.
			gap = max(gap, outboundDeliveryFloor)
		}
		b.delivery.next = now.Add(gap)
		if changed {
			_ = b.commitLocked()
		}
	})
}

// resume asks about every send whose ending this service never learned (a
// restart mid-send among them), whether what was sent has arrived, and
// which devices approve at the sender.
func (b *outboundBook) resume() {
	if b.begin() != nil {
		b.mu.Lock()
		b.unresumed = true
		b.mu.Unlock()
		return
	}
	defer b.unlock()
	b.resumeLocked()
}

func (b *outboundBook) resumeLocked() {
	b.unresumed = false
	for _, d := range b.facts.draft.all() {
		if d.Status == "unsure" || d.Checking {
			b.settleLocked(d)
		}
	}
	b.askDeliveriesLocked()
	b.askApproversLocked()
	b.askWaitingLocked(0)
	_ = b.commitLocked()
}

// askWaitingLocked asks again about each of the owner's contacts who waits to
// be verified only because the sender that answered was from before a contact
// needed none. Once a newer one is installed, its answer takes their "New
// person to message" card away and leaves the message's own. The question is
// one of the sender's forty a day, so it is asked when the service starts and
// then every outboundOpenEvery.
func (b *outboundBook) askWaitingLocked(every time.Duration) bool {
	now, asked := b.now().UnixMilli(), false
	for _, c := range b.facts.contact.all() {
		if c.Status != "unverified" || c.Lines || !c.InContacts || !outboundName(c.KnownAs) || now-c.Looked < every.Milliseconds() || !b.wantedByLocked(c.ID) {
			continue
		}
		c.Looked = now
		b.lookupLocked(c, c.Problem)
		asked = true
	}
	return asked
}

// wantedByLocked says a message still waits for the owner on this person.
func (b *outboundBook) wantedByLocked(contact string) bool {
	for _, d := range b.facts.draft.all() {
		if d.Contact == contact && d.waits() {
			return true
		}
	}
	return false
}

// outboundApproversID is the id of the one card about who approves at the
// Signal sender, in outbound_answer and outbound_result.
const outboundApproversID = "approvers"

// outboundDeviceNames gives each approving device a name that can stand at
// a prompt and that no other in the list has: its own when that will do,
// else one made from it or from its key.
func outboundDeviceNames(keys []OutboundApprover) []OutboundApprover {
	slices.SortFunc(keys, func(x, y OutboundApprover) int {
		return strings.Compare(stepUpKeyName(x.PublicKey), stepUpKeyName(y.PublicKey))
	})
	taken := map[string]bool{}
	for i, k := range keys {
		var kept []byte
		for j := 0; j < len(k.Name); j++ {
			if c := k.Name[j]; outboundAlnum(c) || c == ' ' || c == '-' || c == '.' || c == '\'' {
				kept = append(kept, c)
			}
		}
		name := strings.Join(strings.Fields(string(kept)), " ")
		if len(name) > 36 {
			name = strings.TrimSpace(name[:36])
		}
		if !outboundName(name) {
			name = "Device"
		}
		if !outboundName(name) || taken[name] {
			name += " " + stepUpKeyName(k.PublicKey)[:8]
		}
		taken[name] = true
		keys[i].Name = name
	}
	return keys
}

// wantedLocked is the list the sender should hold: the devices enrolled to
// approve in Jevons, each by a name that can stand at a prompt.
func (b *outboundBook) wantedLocked() ([]OutboundApprover, error) {
	if b.approvers == nil {
		return nil, nil
	}
	keys, err := b.approvers()
	if err != nil {
		return nil, err
	}
	return outboundDeviceNames(keys), nil
}

func outboundListedOf(keys []OutboundApprover) []OutboundListed {
	out := make([]OutboundListed, 0, len(keys))
	for _, k := range keys {
		out = append(out, OutboundListed{Name: k.Name, Key: stepUpKeyName(k.PublicKey)})
	}
	return out
}

func outboundSameList(x, y []OutboundListed) bool {
	sorted := func(l []OutboundListed) []OutboundListed {
		l = slices.Clone(l)
		slices.SortFunc(l, func(p, q OutboundListed) int { return strings.Compare(p.Key+p.Name, q.Key+q.Name) })
		return l
	}
	return slices.Equal(sorted(x), sorted(y))
}

func outboundListWords(list []OutboundListed) string {
	if len(list) == 0 {
		return "none"
	}
	names := make([]string, 0, len(list))
	for _, k := range list {
		names = append(names, k.Name)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// askApproversLocked asks the sender which devices approve there, off the
// lock. Whatever it holds that it did not hold when last asked is a notice
// for the owner: an install at the sender, by whatever route, is never
// silent. A device the owner removed in Jevons whose key still approves
// there is seen the same way, by comparing the two lists (approversView).
func (b *outboundBook) askApproversLocked() {
	if b.send == nil || b.asking {
		return
	}
	b.asking, b.asked = true, b.now()
	send := b.send
	b.work.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		out, err := send(ctx, "approvers", nil)
		cancel()
		said := outboundAnswerOf(out)
		read := b.later()
		if !read {
			b.lock()
		}
		defer b.unlock()
		b.asking = false
		if !read {
			// Asked again in a minute, not in outboundApproversEvery.
			b.asked = b.now().Add(time.Minute - outboundApproversEvery)
			return
		}
		if said.Approvers == nil {
			// Not set up or busy: what was last known stands. A sender that
			// ended with an error and no answer is too old, and the card says so.
			if said.Refused == "" && outboundSenderSilent(err) && b.metaLocked().Approvers.Problem != outboundSenderOld {
				b.metaLocked().Approvers.Problem = outboundSenderOld
				_ = b.commitLocked()
			}
			return
		}
		list := *said.Approvers
		for _, k := range list {
			if !outboundName(k.Name) || !stepUpDigest.MatchString(k.Key) {
				return
			}
		}
		a := &b.metaLocked().Approvers
		if a.Known && outboundSameList(a.Installed, list) {
			return
		}
		if a.Known || len(list) > 0 {
			a.Notice = "The devices whose fingerprints approve Signal messages changed at the Signal sender on the Mac. Now: " + outboundListWords(list) +
				". Before: " + outboundListWords(a.Installed) + ". If you did not do this, nothing should be sent until you have looked at the Mac."
			a.NoticeAt = b.now().UnixMilli()
			log.Printf("outbound: the Signal sender's approving devices changed: %d now", len(list))
		}
		a.Known, a.Installed, a.Problem = true, list, ""
		_ = b.commitLocked()
	})
}

// answerApproversLocked is the owner's decision on the approvers card: seen
// (the notice of a change was read) or approvers, with this device's
// signature over exactly the list Jevons holds now, which the sender takes
// only if this device already approves there.
func (b *outboundBook) answerApproversLocked(device string, a outboundAnswer, now time.Time) {
	s := &b.metaLocked().Approvers
	if s.Answered[device] >= a.At {
		return
	}
	if s.Answered == nil {
		s.Answered = map[string]int64{}
	}
	s.Answered[device] = a.At
	defer func() { _ = b.commitLocked() }()
	switch a.Decision {
	case "seen":
		if int64(a.Rev) == s.NoticeAt/1000 {
			s.Notice = ""
		}
	case "approvers":
		wanted, err := b.wantedLocked()
		if err != nil {
			b.noteLocked(device, outboundApproversID, "The Mac could not read its record of who approves (trust.db), so nothing was changed. Try again.")
			return
		}
		w := outboundApproversWords(wanted, s.Installed)
		if why := b.verify(device, a.Challenge, a.Signature, stepUpSignalApprovers, w, now); why != "" {
			b.noteLocked(device, outboundApproversID, why)
			log.Printf("outbound: device %s: changing the Signal approvers was not taken: %s", device, why)
			return
		}
		b.noteLocked(device, outboundApproversID, "")
		request, _ := json.Marshal(map[string]any{"challenge": a.Challenge, "signature": a.Signature, "detail": stepUpDetailText(w.Detail), "keys": wanted})
		s.Problem = ""
		if len(outboundAdded(s.Installed, outboundListedOf(wanted))) > 0 {
			// A list that lets a device in: the fingerprint is half of it.
			// The sender takes it only at a terminal on the Mac, where an
			// admin compares the new key with the one its device shows.
			signed, err := ParseStepUp(a.Challenge)
			if err != nil {
				return
			}
			b.signed = &outboundSigned{request: request, expires: signed.Expires, device: device}
			log.Printf("outbound: a list that adds an approving device was signed on device %s and waits for the Mac", device)
			return
		}
		send := b.send
		b.work.Go(func() {
			var out []byte
			err := error(os.ErrNotExist)
			if send != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
				out, err = send(ctx, "set-approvers", request)
				cancel()
			}
			said := outboundAnswerOf(out)
			if !b.later() {
				log.Printf("outbound: what the Signal sender said to changing who approves (%q %q) could not be kept: it is asked what it holds later", said.Word, said.Refused)
				return
			}
			defer b.unlock()
			switch {
			case said.Word == "installed":
				log.Printf("outbound: the Signal sender's approving devices were changed on device %s", device)
			case said.Refused == "signature":
				b.metaLocked().Approvers.Problem = "Nothing was changed: this device's fingerprint does not approve at the Signal sender yet, so it cannot change who does. Use a device that already approves there."
			case said.Refused == "keys":
				b.metaLocked().Approvers.Problem = "Nothing was changed: the Signal sender would not take that list of devices."
			case said.Refused == "adds_key":
				b.metaLocked().Approvers.Problem = "Nothing was changed: that list has a device the Signal sender does not take yet, and a fingerprint alone never adds one. Adding a device is finished at the Mac."
			default:
				b.metaLocked().Approvers.Problem = outboundSenderProblem(said.Refused, err, "Nothing was changed.")
			}
			// What the sender holds now is read from the sender.
			b.askApproversLocked()
			_ = b.commitLocked()
		})
	}
}

// outboundAdded is the devices in wanted that installed does not hold, by
// name and key both: what a change of the list would let in.
func outboundAdded(installed, wanted []OutboundListed) (added []OutboundListed) {
	for _, k := range wanted {
		if !slices.Contains(installed, k) {
			added = append(added, k)
		}
	}
	return added
}

// signedLocked is the signed list that waits for the Mac, while its
// signature lives.
func (b *outboundBook) signedLocked() *outboundSigned {
	if b.signed != nil && b.now().UnixMilli() >= b.signed.expires {
		b.signed = nil
	}
	return b.signed
}

// outboundSenderProblem is the sender's refusal in the owner's words. Its
// output is never forwarded: only its fixed reasons are read.
func outboundSenderProblem(refused string, err error, nothing string) string {
	switch refused {
	case "no_approvers":
		return nothing + " The Signal sender does not yet know which devices' fingerprints approve. That is a one-time step at the Mac (signal-helper install-approvers)."
	case "signature":
		return nothing + " The Signal sender does not hold this device's fingerprint key. Its list is updated at the Mac (signal-helper install-approvers)."
	case "expired":
		return nothing + " The fingerprint approval had lapsed before the Mac could use it. Try again."
	case "duplicate":
		return nothing + " That fingerprint approval was already used. Try again."
	case "no_policy", "own_identity_changed":
		return nothing + " " + outboundSelfProblem(refused)
	case "own_account":
		return nothing + " This is your own Signal account: a message to yourself goes to Note to Self."
	case "from":
		return nothing + " The Signal sender would not take the name of who asked, which stands in the first line of a message to Note to Self. Ask for changes, and have it proposed under a plain name."
	case "mismatch", "action", "name", "body", "file", "keys":
		return nothing + " The Signal sender would not take it as approved: what it would send is not what your fingerprint named. The Mac's Jevons and Signal sender may be different versions."
	case "limit":
		return nothing + " The day's limit at the Signal sender was reached. Try again tomorrow."
	case "failed":
		return nothing + " The file could not be handed to Signal. Try again."
	case "unavailable":
		return nothing + " The Mac could not reach Signal. Try again."
	case "malformed":
		return nothing + " The Signal sender on the Mac is too old for approved messages. It needs updating at the Mac."
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return nothing + " The Signal sender is not set up on the Mac."
	}
	if outboundSenderSilent(err) {
		return nothing + " " + outboundSenderOld
	}
	return nothing + " The Signal sender refused it."
}

// outboundSenderOld is said when the sender ended without an answer of its
// own. A sender from before approved messages does that for every verb it
// does not know, and its sudo rule and entry script, which are installed
// with it, refuse the new verbs the same way.
const outboundSenderOld = "The Signal sender on the Mac did not answer: it is probably too old for approved messages. Update it at the Mac (signal-helper install, with its entry script and sudo rule)."

// outboundSenderSilent is a sender that ran and ended on its own with an
// error but gave no refusal: not one that was killed for taking too long.
func outboundSenderSilent(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.Exited() && exit.ExitCode() != 0
}

// sweep drops what is long settled, and contacts nobody verified that no
// draft names any more. The sent messages that are watched are asked about
// together. One that has gone outboundLate without arriving says so, and
// one that has gone outboundWatched is asked about no more. The card of a
// sent message that is not watched leaves the pads once it has been up a
// while: the sessions are told when what is shown changes.
func (b *outboundBook) sweep() {
	if b.begin() != nil {
		return // said once, and tried again at the next
	}
	defer b.unlock()
	if b.unresumed {
		b.resumeLocked()
	}
	now := b.now().UnixMilli()
	changed, shown := false, 0
	named := map[string]bool{}
	for _, d := range b.facts.draft.all() {
		id := d.ID
		if d.Status == "sending" && !b.out[id] {
			// The sender's answer came while the store could not be read.
			d.Status, d.Problem, d.Checking = "unsure", outboundUnsure, d.Nonce != ""
			b.settleLocked(d)
			changed = true
			log.Printf("outbound: draft %s is unsure: the answer to sending it was lost", id)
		}
		if s := b.settling[d.Nonce]; d.Checking && s != nil && !s.asking && !b.now().Before(s.again) {
			b.settleLocked(d)
		}
		// A card that is still up is never dropped from under the owner.
		if !d.shows(now) && now-d.SettledAt > outboundKept.Milliseconds() {
			b.facts.draft.drop(id)
			changed = true
			continue
		}
		if d.watched() {
			switch age := now - d.SettledAt; {
			case age > outboundWatched.Milliseconds():
				// Not for ever: the card says so and waits to be put away.
				d.Delivery = "undelivered"
				changed = true
				log.Printf("outbound: draft %s was sent %s ago and never delivered: it is asked about no more", id, outboundWatched)
			case d.Delivery == "waiting" && age > outboundLate.Milliseconds():
				d.Delivery = "late"
				changed = true
				log.Printf("outbound: draft %s was sent %s ago and is not delivered yet", id, outboundLate)
			}
		}
		if d.shows(now) {
			shown++
		}
		named[d.Contact] = true
	}
	b.askDeliveriesLocked()
	for _, c := range b.facts.contact.all() {
		if !named[c.ID] && c.Status != "verified" && c.Status != "changed" {
			b.facts.contact.drop(c.ID)
			changed = true
		} else if c.Status == "resolving" && !b.looking[c.ID] {
			c.Status, c.Problem = "unresolved", "The Mac could not keep Signal's answer about this person. Propose the message again."
			changed = true
		}
	}
	for _, r := range b.facts.result.all() {
		if r.Item != outboundApproversID && b.draft(r.Item) == nil && b.contact(r.Item) == nil {
			b.facts.result.drop(r.ID)
			changed = true
		}
	}
	// A person still to be verified, or a contact a message waits for, whom the sender last placed most of a
	// day ago is asked about again: it trusts nobody, and sends nothing, on a record more than
	// a day old, and the owner should not spend a fingerprint to find out.
	for _, c := range b.facts.contact.all() {
		if (c.Status == "unverified" || c.Status == "known" && b.wantedByLocked(c.ID)) && named[c.ID] && c.Looked > 0 && now-c.Looked > outboundLookedFresh.Milliseconds() {
			c.Looked = now
			b.lookupLocked(c, c.Problem)
			changed = true
		}
	}
	if b.askOwnKeyLocked() {
		changed = true
	}
	if b.askWaitingLocked(outboundOpenEvery) {
		changed = true
	}
	// A signed list that waited for the Mac past its signature's life.
	if b.signed != nil && b.signedLocked() == nil {
		changed = true
	}
	// The sender is asked now and then which devices approve there, so a
	// change made at the Mac, or a device removed in Jevons, is seen.
	if b.now().Sub(b.asked) >= outboundApproversEvery {
		b.askApproversLocked()
	}
	if changed {
		_ = b.commitLocked()
	} else if shown != b.shown {
		b.shown = shown
		b.version++
		if b.changed != nil {
			b.changed()
		}
	}
}

// outboundView is what one device's rows are written from.
type outboundView struct {
	// err is a book that could not be read: the rest is then empty, and says
	// nothing of what is there.
	err      error
	version  int
	drafts   []outboundDraft
	contacts []outboundContact
	// can says this device's fingerprint approves. Only such a device is
	// shown who a message is for or what it says.
	can bool
	// now is when the view was made (ms).
	now int64
	// approvers is the card about who approves at the Signal sender, or
	// nil when there is nothing to say of it.
	approvers *outboundApproversView
	// progress is every send the owner approved that the book still holds,
	// with how it is getting on: the pads' outbound_delivery rows. It
	// outlasts the card, which goes when the message arrives.
	progress []outboundProgress
	// refused is why this device's last answers were not taken.
	refused []trustRefusal
}

// outboundProgress is one outbound_delivery row: the draft's id, the state
// (outboundDraft.progress), why for failed and unsure, whether the sender is
// still being asked, and when the state began.
type outboundProgress struct {
	id, state, problem string
	watched            bool
	at                 int64
}

// outboundApproversView is who approves at the Signal sender beside who
// approves in Jevons, for one device. Words is what this device signs to
// make the sender's list the Jevons one, when a device approves there
// already; with none there, the first list is installed at the Mac.
type outboundApproversView struct {
	installed, wanted []OutboundListed
	differs           bool
	// extra is the devices that approve at the sender and no longer in
	// Jevons (removed there, their keys still taken here), and missing the
	// ones that approve in Jevons and not yet at the sender.
	extra, missing []OutboundListed
	words          outboundWords
	// can says this device's key approves at the sender, so its fingerprint
	// can change the list there.
	can             bool
	notice, problem string
	// pending says a list that adds a device was signed and waits for the
	// Mac, and by which device.
	pending      string
	noticeAt, at int64
}

func (b *outboundBook) approversViewLocked(device string) (*outboundApproversView, error) {
	a := b.metaLocked().Approvers
	if b.send == nil {
		return nil, nil
	}
	// A sender that ended without an answer, and has never given a list, is
	// setup that is not finished (too old): the owner is told so, with the
	// first step, where each device's key can be shown to compare with the
	// Mac's. A Mac with no sender at all, or one that has not answered yet,
	// has nothing to say.
	if !a.Known && a.Problem == "" {
		return nil, nil
	}
	wanted, err := b.wantedLocked()
	if err != nil {
		return nil, err
	}
	v := &outboundApproversView{installed: slices.Clone(a.Installed), wanted: outboundListedOf(wanted), notice: a.Notice, noticeAt: a.NoticeAt, problem: a.Problem, at: a.NoticeAt}
	v.differs = !outboundSameList(v.installed, v.wanted)
	if !v.differs && v.notice == "" && v.problem == "" {
		return nil, nil
	}
	for _, k := range v.installed {
		if !slices.Contains(v.wanted, k) {
			v.extra = append(v.extra, k)
		}
	}
	for _, k := range v.wanted {
		if !slices.Contains(v.installed, k) {
			v.missing = append(v.missing, k)
		}
	}
	own := ""
	if b.keyOf != nil {
		if own, err = b.keyOf(device); err != nil {
			return nil, err
		}
	}
	v.can = own != "" && slices.ContainsFunc(v.installed, func(k OutboundListed) bool { return k.Key == own })
	if s := b.signedLocked(); s != nil {
		by := "a device"
		if b.name != nil && b.name(s.device) != "" {
			by = b.name(s.device)
		}
		v.pending = "Signed on " + by + ". The Mac has it for the next minute or so: finish in the terminal there, where it asks for Touch ID and shows the new device's key."
	}
	// A list of nobody is never offered to sign: the sender takes none.
	if v.differs && len(v.installed) > 0 && len(wanted) > 0 {
		v.words = outboundApproversWords(wanted, v.installed)
	}
	return v, nil
}

func (b *outboundBook) view(device string) outboundView {
	if err := b.begin(); err != nil {
		return outboundView{err: err}
	}
	defer b.unlock()
	now := b.now().UnixMilli()
	v := outboundView{version: b.version, now: now, refused: refusalsFor(&b.facts.result, device)}
	// Who approves is step-up's to say, and when it cannot be read this is no
	// view either: a device not known to approve has its cards taken away.
	if b.enrolled != nil {
		v.can, v.err = b.enrolled(device)
	}
	if v.err == nil {
		v.approvers, v.err = b.approversViewLocked(device)
	}
	if v.err != nil {
		return outboundView{err: v.err}
	}
	shownContacts := map[string]bool{}
	for _, d := range b.facts.draft.all() {
		if state := d.progress(); state != "" {
			at := d.SettledAt
			if state == "delivered" {
				at = d.DeliveredAt
			}
			v.progress = append(v.progress, outboundProgress{id: d.ID, state: state, problem: b.problemLocked(d), watched: d.watched(), at: at})
		}
		if d.shows(now) {
			shown := *d
			shown.Problem = b.problemLocked(d)
			if d.SentBy != "" && b.name != nil {
				shown.sentOn = b.name(d.SentBy)
			}
			v.drafts = append(v.drafts, shown)
			shownContacts[d.Contact] = true
		}
	}
	for _, c := range b.facts.contact.all() {
		if shownContacts[c.ID] {
			v.contacts = append(v.contacts, *c)
		}
	}
	// What the pads are shown now: sweep tells them when time changes it.
	b.shown = len(v.drafts)
	slices.SortFunc(v.drafts, func(x, y outboundDraft) int { return strings.Compare(x.ID, y.ID) })
	slices.SortFunc(v.progress, func(x, y outboundProgress) int { return strings.Compare(x.id, y.id) })
	slices.SortFunc(v.contacts, func(x, y outboundContact) int { return strings.Compare(x.ID, y.ID) })
	return v
}

// outboundTopics is a topic for each message that waits and each person to
// be verified. A topic says only that something waits: who and what are on
// the card, and nowhere a notification shows. A device that cannot approve
// is told only that, and where it can be done: it holds no card.
func outboundTopics(v outboundView) map[string]contextTopic {
	items := map[string]contextTopic{}
	elsewhere := func(t contextTopic) contextTopic {
		if !v.can {
			t.Summary += " It is shown only on a device that approves with your fingerprint."
		}
		return t
	}
	if a := v.approvers; a != nil {
		t := contextTopic{Title: "Signal approvers", Badge: "Check", Summary: "Which devices' fingerprints approve Signal messages needs your attention.",
			Purpose: "answer", Severity: "warning", Action: "outbound", Raised: a.at, Kind: noticeState, Revision: strconv.FormatInt(a.at, 10)}
		items[outboundTopicPrefix+outboundApproversID] = elsewhere(t)
	}
	byID := map[string]outboundContact{}
	for _, c := range v.contacts {
		byID[c.ID] = c
		// One still being asked about is none yet: most turn out to be the
		// owner's contacts, and the message's own card says it is asking.
		if c.Status == "unverified" || c.Status == "changed" || c.Status == "unresolved" {
			t := contextTopic{Title: "New person to message", Badge: "Verify?", Summary: "Check who this is before Jevons may send them anything.",
				Purpose: "answer", Severity: "warning", Action: "outbound", Raised: c.At, Kind: noticeState, Revision: c.Status}
			if c.Status == "changed" {
				t.Title, t.Summary = "Safety number changed", "Someone you verified has a new Signal safety number. Nothing is sent to them until you check it."
			}
			if c.Status == "unresolved" {
				// There is nothing to verify: the card only says so and offers
				// to drop it, so its badge never asks for a fingerprint.
				t.Title, t.Badge, t.Summary = "Person not found", "Not found", "Signal could not tell who this is. Nothing is sent to them."
				if c.Own {
					t.Title, t.Badge, t.Summary = "Note to Self not ready", "Not ready", "The Signal sender does not write to your own account now. The card says what to do at the Mac."
				}
			}
			items[outboundTopicPrefix+"contact-"+c.ID] = elsewhere(t)
		}
	}
	for _, d := range v.drafts {
		t := contextTopic{Title: "Message to send", Badge: "Send?", Summary: "A message waits for you to read and approve.",
			Purpose: "answer", Severity: "warning", Action: "outbound", Raised: d.At, Kind: noticeState}
		if c, ok := byID[d.Contact]; ok && c.Status == "unresolved" && d.Status == "draft" {
			t.Badge, t.Summary = "Who?", "Signal could not tell who this message is for, so it cannot be sent. Ask for changes with a number, or don't send."
			if c.Own {
				t.Badge, t.Summary = "Not ready", "Note to Self cannot be written to now, so this cannot be sent."
			}
		}
		switch d.Status {
		case "sent":
			t.Badge, t.Summary, t.Purpose, t.Severity = "Sent", "The message was sent.", "result", "info"
			if !v.can {
				// A device that cannot approve has no card to watch or to
				// put away: it is told the message was sent, for as long as
				// it always was, and nothing of how it got on after.
				if v.now-d.SettledAt > outboundShown.Milliseconds() {
					continue
				}
				break
			}
			switch d.Delivery {
			case "waiting":
				t.Summary = "The message was sent. This goes when it reaches their phone."
			case "late":
				t.Badge, t.Summary = "Not delivered", "The message was sent, and their phone has not received it yet."
			case "undelivered":
				t.Badge, t.Summary = "Not delivered", "The message was sent, and their phone did not receive it within a day. Jevons has stopped checking."
			}
		case "failed", "unsure":
			t.Badge, t.Summary = "Not sent", "A message you approved was not sent, or may not have been."
		case "changes":
			t.Badge, t.Summary, t.Severity = "Waiting", "You asked for changes to a message. A new draft will follow.", "info"
		case "sending":
			t.Badge, t.Summary, t.Severity = "Sending", "The message is being sent.", "info"
		}
		// What it says now is its state: a message put away as sent still says
		// it was not delivered. Being sent and sent are one, in a moment.
		t.Revision = t.Badge
		if d.Status == "sending" {
			t.Revision = "Sent"
		} else if d.Delivery == "undelivered" {
			t.Revision = "Undelivered"
		}
		items[outboundTopicPrefix+d.ID] = elsewhere(t)
	}
	return items
}
