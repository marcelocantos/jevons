// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Step-up (docs/design/step-up.md): an especially unsafe action waits for
// the owner's fingerprint on a pad. One step-up is one challenge, a short
// text that names the action and exactly what is approved; an enrolled
// device signs it with a key that signs only inside its secure hardware,
// after a biometric match. Nothing else is an approval: this file has no
// way to mark a challenge approved except a signature that verifies.

// stepUpMagic is the challenge's first line. A text that does not start
// with it is not a step-up, so the device's key signs nothing else.
const stepUpMagic = "jevons-step-up/1"

const (
	// stepUpMaxText bounds a challenge; a device refuses a longer one.
	stepUpMaxText = 2048
	// stepUpTTL is how long a challenge waits by default, and stepUpMaxTTL
	// the longest a requester may ask for.
	stepUpTTL    = 10 * time.Minute
	stepUpMaxTTL = 15 * time.Minute
	// stepUpKeep is how long a settled challenge's row stays for the pads
	// to see how it ended.
	stepUpKeep = 10 * time.Minute
	// stepUpStands is how long a refusal answers the same action and
	// subject asked again, so a retrying requester cannot nag.
	stepUpStands = 30 * time.Minute
	// stepUpWaiting is the most challenges waiting at once, and stepUpBurst
	// the most made in stepUpWindow.
	stepUpWaiting = 8
	stepUpBurst   = 12
	stepUpWindow  = 10 * time.Minute
	// stepUpRunLife is the longest a pad's own challenge for a tap may
	// live. A pad makes one that lives ninety seconds (stepup.luau,
	// RUN_LIFE_MS); the half minute over is for the two clocks. It is the one
	// value everything that takes a tap's challenge holds: this service and
	// the Signal sender (approved.rs, LIFE).
	stepUpRunLife = 2 * time.Minute
	// stepUpBlockBytes is the most a detail's block (words that run over
	// lines) may be, and stepUpImageBytes a picture: what an owner can be
	// asked to read before a fingerprint.
	stepUpBlockBytes = 64 << 10
	stepUpImageBytes = 256 << 10
)

// The actions the service itself gives a meaning to. A local requester
// cannot ask for them.
const (
	stepUpRunOnMac = "run-on-mac"
	stepUpEnrolKey = "enrol-key"
	// stepUpDismiss is the owner's Dismiss of a warning that who approves
	// changed. Like a tap on Run on Mac, the pad makes the challenge.
	stepUpDismiss = "dismiss-warning"
)

// stepUpActions is every action a challenge may name. A device signs for no
// other, and shows each under a heading of its own, so a slug made to look
// like one of these (pub1ish, run-on-rnac) is not a challenge at all. A new
// gated action is added here and in each host's parser together
// (testdata/step-up-vectors.json holds them to it).
var stepUpActions = []string{"publish", stepUpRunOnMac, stepUpEnrolKey, stepUpDismiss, stepUpSendMessage, stepUpVerifyContact, stepUpSignalApprovers}

// stepUpClock is the allowance for two devices' clocks, over the longest
// life a challenge is made with.
const stepUpClock = 30 * time.Second

// stepUpLives is the longest each action's challenge lives when it is made:
// a tap's (stepUpRunLife) for the actions a pad makes, and the service's own
// longest (stepUpMaxTTL) for those it makes itself: publish, whose
// requester asks for a life, and enrol-key. A device draws and signs a
// challenge only when it ends no further ahead than this and stepUpClock;
// testdata/step-up-lives.json holds each host's table to it. A new gated
// action is added here too.
var stepUpLives = map[string]time.Duration{
	"publish":             stepUpMaxTTL,
	stepUpEnrolKey:        stepUpMaxTTL,
	stepUpPairDevice:      stepUpMaxTTL,
	stepUpForgetKey:       stepUpMaxTTL,
	stepUpRunOnMac:        stepUpRunLife,
	stepUpDismiss:         stepUpRunLife,
	stepUpSendMessage:     stepUpRunLife,
	stepUpVerifyContact:   stepUpRunLife,
	stepUpSignalApprovers: stepUpRunLife,
}

const stepUpTopicPrefix = "context:stepup/"

var (
	stepUpAction = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	stepUpNonce  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	stepUpDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// StepUpChallenge is what a device signs. Everything the owner is shown
// when asked is in it: the action (the card's heading), the summary, and
// Detail, the SHA-256 (hex) of the detail lines exactly as the pad is given
// them (stepUpDetailText). Nothing the owner reads is outside the signed
// bytes.
type StepUpChallenge struct {
	Action, Subject, Summary, Detail, Nonce string
	Expires                                 int64 // Unix milliseconds
}

// stepUpDetailText is a challenge's detail as the pad is given it, in the
// step_up row's detail column: a JSON array of lines, each a label with a
// text (one line), a block (words that run over lines) or an image (a
// picture's bytes, base64). The digest in the challenge is of exactly these
// bytes, and the host draws every line of them before it asks for the
// fingerprint.
func stepUpDetailText(detail []StepUpLine) string {
	if len(detail) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		// A line is two strings: this cannot fail. A text no digest was made
		// of matches no challenge.
		return ""
	}
	return string(raw)
}

func stepUpDetailDigest(detail []StepUpLine) string {
	sum := sha256.Sum256([]byte(stepUpDetailText(detail)))
	return hex.EncodeToString(sum[:])
}

// stepUpValue says a value can stand on one line of a challenge: valid
// UTF-8, not empty, no control or format character (a bidi override would
// change what the owner reads at the prompt), no line or paragraph
// separator, no space at either end.
func stepUpValue(v string, limit int) bool {
	if v == "" || len(v) > limit || !utf8.ValidString(v) || strings.TrimSpace(v) != v {
		return false
	}
	return !strings.ContainsFunc(v, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError || stepUpHidden(r)
	})
}

// stepUpHidden says a character does not show, or changes how what is
// beside it reads: a control character other than tab and line feed, soft
// hyphen, a zero-width or joining character, a bidirectional mark or
// override, an invisible operator, a filler, a variation selector other
// than the text and emoji ones, a tag character, a private-use or
// replacement character. Words that hold one are not what the owner would
// read, so they are neither shown at a fingerprint prompt nor sent to a
// person. The list is by code point, not by a Unicode table that differs
// from one runtime to the next: the two hosts and the Signal sender hold
// the same one (testdata/outbound-vectors.json, hidden).
func stepUpHidden(r rune) bool {
	switch {
	case r <= 0x08, r >= 0x0B && r <= 0x1F, r >= 0x7F && r <= 0x9F, r == 0xAD, r == 0x34F,
		r >= 0x600 && r <= 0x605, r == 0x61C, r == 0x6DD, r == 0x70F, r >= 0x890 && r <= 0x891, r == 0x8E2,
		r >= 0x115F && r <= 0x1160, r >= 0x17B4 && r <= 0x17B5, r >= 0x180B && r <= 0x180F,
		r >= 0x200B && r <= 0x200F, r >= 0x2028 && r <= 0x202E, r >= 0x2060 && r <= 0x206F, r == 0x3164,
		r >= 0xE000 && r <= 0xF8FF, r >= 0xFE00 && r <= 0xFE0D, r == 0xFEFF, r == 0xFFA0, r >= 0xFFF0 && r <= 0xFFFF,
		r == 0x110BD, r == 0x110CD, r >= 0x13430 && r <= 0x1343F, r >= 0x1BCA0 && r <= 0x1BCA3,
		r >= 0x1D173 && r <= 0x1D17A, r >= 0xE0000:
		return true
	}
	return false
}

// stepUpShown says words can be shown whole: text, every character of which
// shows. Line feeds and tabs are words' own.
func stepUpShown(v string) bool {
	return utf8.ValidString(v) && !strings.ContainsFunc(v, stepUpHidden)
}

// stepUpBlock says words that run over lines can stand in a detail: not
// empty, not only space, within the limit, and shown whole.
func stepUpBlock(v string) bool {
	return strings.TrimSpace(v) != "" && len(v) <= stepUpBlockBytes && stepUpShown(v)
}

func (c StepUpChallenge) valid() error {
	switch {
	case !stepUpAction.MatchString(c.Action):
		return errors.New("an action is a lowercase slug")
	case !slices.Contains(stepUpActions, c.Action):
		return errors.New("that is not an action a step-up is asked for (" + strings.Join(stepUpActions, ", ") + ")")
	case !stepUpValue(c.Subject, 512):
		return errors.New("a subject is one line of up to 512 bytes")
	case !stepUpValue(c.Summary, 200):
		return errors.New("a summary is one line of up to 200 bytes")
	case !stepUpDigest.MatchString(c.Detail):
		return errors.New("a detail digest is 64 lowercase hex digits")
	case !stepUpNonce.MatchString(c.Nonce):
		return errors.New("a nonce is 1 to 64 letters, digits, - or _")
	case c.Expires <= 0:
		return errors.New("a challenge needs an expiry")
	}
	return nil
}

// Text is the bytes a device signs: seven lines in a fixed order.
func (c StepUpChallenge) Text() string {
	return stepUpMagic + "\naction=" + c.Action + "\nsubject=" + c.Subject + "\nsummary=" + c.Summary +
		"\ndetail=" + c.Detail + "\nnonce=" + c.Nonce + "\nexpires=" + strconv.FormatInt(c.Expires, 10) + "\n"
}

// ParseStepUp reads a challenge, and accepts only the exact form Text
// writes: a text that parses is the text its fields write back.
func ParseStepUp(text string) (StepUpChallenge, error) {
	var c StepUpChallenge
	bad := errors.New("not a step-up challenge")
	if len(text) > stepUpMaxText || !utf8.ValidString(text) {
		return c, bad
	}
	lines := strings.Split(text, "\n")
	if len(lines) != 8 || lines[0] != stepUpMagic || lines[7] != "" {
		return c, bad
	}
	var expires string
	for i, f := range []struct {
		key string
		to  *string
	}{{"action", &c.Action}, {"subject", &c.Subject}, {"summary", &c.Summary}, {"detail", &c.Detail}, {"nonce", &c.Nonce}, {"expires", &expires}} {
		v, ok := strings.CutPrefix(lines[i+1], f.key+"=")
		if !ok {
			return StepUpChallenge{}, bad
		}
		*f.to = v
	}
	n, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != expires {
		return StepUpChallenge{}, bad
	}
	c.Expires = n
	if c.valid() != nil || c.Text() != text {
		return StepUpChallenge{}, bad
	}
	return c, nil
}

// stepUpPublicKey reads a device's key: base64 of a DER SubjectPublicKeyInfo
// holding a P-256 key, in its one canonical encoding.
func stepUpPublicKey(encoded string) (*ecdsa.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(der) > 256 {
		return nil, errors.New("not a step-up key")
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, errors.New("not a step-up key")
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("a step-up key is a P-256 key")
	}
	again, err := x509.MarshalPKIXPublicKey(key)
	if err != nil || base64.StdEncoding.EncodeToString(again) != encoded {
		return nil, errors.New("not a step-up key")
	}
	return key, nil
}

// stepUpVerify says the signature (base64 of a DER ECDSA signature) is the
// key's over exactly text.
func stepUpVerify(publicKey, text, signature string) bool {
	key, err := stepUpPublicKey(publicKey)
	if err != nil {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || len(sig) == 0 || len(sig) > 80 {
		return false
	}
	sum := sha256.Sum256([]byte(text))
	return ecdsa.VerifyASN1(key, sum[:], sig)
}

// stepUpKeyName is the short name of a key in logs and rows: the SHA-256 of
// its bytes, hex.
func stepUpKeyName(publicKey string) string {
	der, _ := base64.StdEncoding.DecodeString(publicKey)
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// StepUpLine is one line of a challenge's detail: one thing the owner is shown under a label before the
// fingerprint: Text (one line), or Block (words that run over lines, shown
// whole in a box), or Image (a picture's bytes, base64, drawn). Exactly one
// of the three. A local requester's lines are Text only.
type StepUpLine struct {
	Label string `json:"label"`
	Text  string `json:"text,omitempty"`
	Block string `json:"block,omitempty"`
	Image string `json:"image,omitempty"`
}

// stepUpRecord is one challenge as the service keeps it.
type stepUpRecord struct {
	ID, Action, Subject, Summary string
	Detail                       []StepUpLine `json:",omitempty"`
	// DetailDigest is the digest of the detail that Text holds. It stays
	// when the detail is blanked.
	DetailDigest string
	// Text is what a device signs. It is kept, not rebuilt, so what is
	// verified is byte for byte what was shown.
	Text    string
	Expires int64
	// Status is pending, approved, refused, expired or cancelled. Only
	// answer sets approved, and only after a signature verified.
	Status string
	// By is the device that decided, At when the status last changed.
	By string `json:",omitempty"`
	At int64
	// Redeemed says the approval has been spent by the requester.
	Redeemed bool `json:",omitempty"`
	// SecretHash is the digest of the secret given to whoever asked, which
	// status, redeem and cancel take with the id (held). "" for a challenge
	// the service made itself, whose approval the service carries out.
	SecretHash string `json:",omitempty"`
	// secret is that secret, in the answer to the request alone: it is
	// never kept.
	secret string
	// Enrols, for an enrol-key challenge: the device whose offered key an
	// approval enrols. That device cannot approve it.
	Enrols string `json:",omitempty"`
	// Pairs, for a pair-device challenge: the pairing an approval gives chat.
	// Forgets, for a forget-key challenge: the device whose enrolled key an
	// approval drops (stepup_pairing.go).
	Pairs   string `json:",omitempty"`
	Forgets string `json:",omitempty"`
}

type stepUpKey struct {
	// PublicKey is the enrolled key ("" while a first key waits for another
	// device's approval); EnrolledAt when (ms).
	PublicKey  string
	EnrolledAt int64
	// Proof is why the key is trusted: strongbox or tee (the device's
	// secure hardware attested it), software (a lab's emulator), or
	// approved (it came with no proof, and another enrolled device's
	// fingerprint approved it).
	Proof string `json:",omitempty"`
	// Offered is a key the device presents that is not enrolled, which
	// waits for another device's approval (Challenge); OfferedAt when it
	// came, OfferedProof what its attestation said ("" for none).
	Offered      string `json:",omitempty"`
	OfferedAt    int64  `json:",omitempty"`
	OfferedProof string `json:",omitempty"`
	Challenge    string `json:",omitempty"`
	// Serials are the serial numbers of the attestation chain the key was
	// taken on, comma-separated, as the revocation list may write them
	// (stepup_revoked.go): a key whose chain Google later revokes is dropped.
	// OfferedSerials are the offered key's.
	Serials        string `json:",omitempty"`
	OfferedSerials string `json:",omitempty"`
	// OfferedAttest is the digest of the attestation the offered key came
	// with (stepUpAttestDigest), which the approval of it signs for.
	OfferedAttest string `json:",omitempty"`
	// Platform is what the host that presented the enrolled key said it is
	// (stepUpPlatform), kept so that a rule about a platform (blockedLocked)
	// holds for a key already in the book, not only for one being offered.
	// "" is a key kept before this was recorded: the device's next sync
	// fills it in. OfferedPlatform is the offered key's.
	Platform        string `json:",omitempty"`
	OfferedPlatform string `json:",omitempty"`
}

// stepUpWarning is a change to whose fingerprint approves that no
// fingerprint approved: a first key taken on its attestation, or a key
// forgotten on the Mac. It is shown on every pad until the owner dismisses
// it with a fingerprint on an enrolled device (dismiss). Nothing on the
// Mac's local socket can clear it, and no row a bundle writes does.
type stepUpWarning struct {
	ID, Device, Name, Key string
	// Pairing, for a warning about a pairing's chat and not a key (paired,
	// kept): the pairing's credential (stepUpPairCred). Key is then "".
	Pairing string `json:",omitempty"`
	// Kind is enrolled, forgotten, or revoked (an enrolled key dropped
	// because Google revoked a certificate of its attestation; Why says
	// which way). After says an enrolment followed a forget. The kinds about
	// who has chat are stepup_pairing.go's (paired, kept, open).
	Kind  string
	After bool   `json:",omitempty"`
	Why   string `json:",omitempty"`
	Proof string
	// StaleList, for a key taken on its attestation: when the revocation
	// list it was checked against was fetched, if that copy was out of date
	// (the refresh had failed); 0 when it was current.
	StaleList int64 `json:",omitempty"`
	// By is the device whose fingerprint approved the key, by name; "" when
	// none did and the key was taken on its attestation.
	By string `json:",omitempty"`
	At int64
	// Seen is when the owner dismissed it on a pad, and SeenBy that pad by
	// name. Dismissed, it is no longer a topic; it stays in the book, and in
	// `jevons stepup keys`, until it is too old to keep.
	Seen   int64  `json:",omitempty"`
	SeenBy string `json:",omitempty"`
}

type stepUpState struct {
	Keys       map[string]stepUpKey
	Challenges map[string]*stepUpRecord
	// Refused is when the owner last refused an action and subject, by the
	// digest of the two.
	Refused map[string]int64 `json:",omitempty"`
	// PairAsked is when a card to give a pairing chat was last put up, by
	// the digest of the action and the pairing's subject, as Refused is
	// kept. The pairing itself forgets this when chat is turned off (it is
	// dropped), so the throttle on putting a card up again is kept here,
	// where turning chat off and on cannot reset it (stepup_pairing.go).
	PairAsked map[string]int64 `json:",omitempty"`
	// Asks is, by device, the challenge its next key must be made for: the
	// service's own random words, which the key's attestation must carry. A
	// forget makes a new one.
	Asks map[string]string `json:",omitempty"`
	// Forgotten is when a device's key was last forgotten, until its next
	// enrolment.
	Forgotten map[string]int64 `json:",omitempty"`
	Warnings  []stepUpWarning  `json:",omitempty"`
	// Pairings is which paired devices have chat by an approval, and
	// PairingGate when that first came to be asked (stepup_pairing.go).
	Pairings    map[string]stepUpPairing `json:",omitempty"`
	PairingGate int64                    `json:",omitempty"`
	// Approving says a device could approve when the service last looked,
	// and NobodySince when that last went from some device to none: the
	// Mac's word is not taken for stepUpCoolOff after (stepup_pairing.go).
	Approving   bool  `json:",omitempty"`
	NobodySince int64 `json:",omitempty"`
}

// clone is the state with nothing shared with the original: every plain
// field by value, every map, slice and challenge copied. A field added to
// the state is carried by the first line; one that is a map, a slice or a
// pointer must be copied here too (TestASnapshotPutsBackTheWholeState holds
// every field to that).
func (s stepUpState) clone() stepUpState {
	c := s
	c.Keys, c.Refused, c.Asks, c.Forgotten = maps.Clone(s.Keys), maps.Clone(s.Refused), maps.Clone(s.Asks), maps.Clone(s.Forgotten)
	c.PairAsked = maps.Clone(s.PairAsked)
	c.Pairings, c.Warnings = maps.Clone(s.Pairings), slices.Clone(s.Warnings)
	if s.Challenges != nil {
		c.Challenges = make(map[string]*stepUpRecord, len(s.Challenges))
		for id, r := range s.Challenges {
			kept := *r
			kept.Detail = slices.Clone(r.Detail)
			c.Challenges[id] = &kept
		}
	}
	return c
}

// stepUpApple is what the Apple host says its platform is: an iPhone, an iPad and
// the Mac's Catalyst app alike.
const stepUpApple = "ios"

// stepUpAppleNotYet is what a device is told while the Apple host is not an
// approver.
const stepUpAppleNotYet = "An iPhone, iPad or Mac app cannot approve yet: its approval screen has not been checked with Face ID or Touch ID over it."

// stepUpPlatformUnsaid is what a device is told while its key, kept before
// the platform was recorded and with no attestation, approves nothing.
const stepUpPlatformUnsaid = "This device's fingerprint key approves nothing until Jevons has heard what kind of device it is. It says so at its next sync."

// stepUpPlatform is what a host said its platform is, as it is kept with a
// key: ios, android, or other for anything else (nothing, or words of its
// own, which are not kept).
func stepUpPlatform(said string) string {
	switch said {
	case stepUpApple, "android":
		return said
	}
	return "other"
}

// blockedLocked says a key of that platform and proof is one the Apple host
// holds, or may be, while that host is not an approver (appleApproves). A
// key kept before the platform was recorded ("") is taken for Android's only
// on an attestation, which only the Android Keystore gives: with none it
// may be an iPhone's, and it stays out until its device says what it is,
// which it does at its next sync (offer).
func (b *stepUpBook) blockedLocked(platform, proof string) bool {
	if b.appleApproves {
		return false
	}
	attested := proof == "strongbox" || proof == "tee" || proof == "software"
	return platform == stepUpApple || (platform == "" && !attested)
}

// signerLocked is the device's key, and whether its fingerprint approves
// now: the device is listed, a key of its is enrolled, and that key is not
// blocked by its platform. Everything that takes a signature, and
// everything that says who approves, asks here. The caller holds b.mu.
func (b *stepUpBook) signerLocked(device string) (stepUpKey, bool) {
	k := b.state.Keys[device]
	return k, k.PublicKey != "" && b.listed(device) && !b.blockedLocked(k.Platform, k.Proof)
}

// withdrawLocked takes down the key a device has put up for approval, with
// its card. The caller holds b.mu, keeps k and commits.
func (b *stepUpBook) withdrawLocked(k *stepUpKey, now time.Time) {
	if c := b.state.Challenges[k.Challenge]; c != nil && c.Status == "pending" {
		c.Status, c.At, c.Detail = "cancelled", now.UnixMilli(), nil
	}
	k.Offered, k.OfferedAt, k.OfferedProof, k.OfferedSerials, k.OfferedAttest, k.OfferedPlatform, k.Challenge = "", 0, "", "", "", "", ""
}

// stepUpOffer is a device's step-up key as its host presents it (the
// pad_state fact step_up_key, which only the host writes): the public key,
// the challenge it was made for, and, where the platform can give one, the
// hardware's certificate chain for it.
type stepUpOffer struct {
	PublicKey   string   `json:"public_key"`
	Challenge   string   `json:"challenge"`
	Attestation []string `json:"attestation"`
	Platform    string   `json:"platform"`
}

// How long a warning is kept once dismissed (until then it stays), and the
// most kept.
const (
	stepUpWarningKeep = 30 * 24 * time.Hour
	stepUpWarnings    = 16
)

// stepUpBook is every challenge and every enrolled key. version counts its
// changes; a session writes its rows when it holds an older one.
type stepUpBook struct {
	mu      sync.Mutex
	path    string // "" keeps nothing on disk (the lab, tests)
	state   stepUpState
	version int
	now     func() time.Time
	// listed says a device may approve: named in step_up_devices and, for
	// the service, still paired with chat. name is what the owner calls it.
	listed func(device string) bool
	name   func(device string) string
	// named is the registry's word alone: the device is named in
	// step_up_devices and paired with chat on, whether or not that chat has
	// its approval (which listed also asks, in the service). nil: as listed.
	named func(device string) bool
	// devices is every device named to approve (step_up_devices), enrolled
	// or not, for `jevons stepup keys` to say why one has no key. nil: none
	// is known beyond those with a key.
	devices func() []string
	// changed is called, outside the lock, after a change the pads should
	// see.
	changed func()
	// policy is what a key's attestation must say.
	policy stepUpAttestPolicy
	// appleApproves lets an iPhone's or iPad's key be put up for approval.
	// Off (only a test turns it on): their sheet and the system's Face ID or
	// Touch ID alert have not been seen together, and the alert is drawn over
	// the middle of the screen, where the words are.
	appleApproves bool
	// made is when the last challenges were made, for the rate limit.
	made []time.Time
	// results are approvals not taken, by device and challenge, with why.
	results map[string]map[string]string
	// problems are, by device, why the key it offers was not taken.
	problems map[string]string
	// unsaved says the last save failed: what is in memory is not what is on
	// disk. The next commit, or the next sweep, saves it again.
	unsaved bool
	// knocks is when each pairing that has no chat last asked for it
	// (stepup_pairing.go).
	knocks map[string]int64
}

func openStepUpBook(path string, listed func(string) bool, name func(string) string) (*stepUpBook, error) {
	b := &stepUpBook{path: path, version: 1, now: time.Now, listed: listed, named: listed, name: name, results: map[string]map[string]string{},
		problems: map[string]string{}, policy: stepUpAttestPolicy{roots: stepUpGoogleRoots}}
	if path != "" {
		if err := readPrivate(path, &b.state); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("step-up: %w", err)
		}
	}
	if b.state.Keys == nil {
		b.state.Keys = map[string]stepUpKey{}
	}
	if b.state.Challenges == nil {
		b.state.Challenges = map[string]*stepUpRecord{}
	}
	if b.state.Refused == nil {
		b.state.Refused = map[string]int64{}
	}
	if b.state.PairAsked == nil {
		b.state.PairAsked = map[string]int64{}
	}
	if b.state.Asks == nil {
		b.state.Asks = map[string]string{}
	}
	if b.state.Forgotten == nil {
		b.state.Forgotten = map[string]int64{}
	}
	if b.state.Pairings == nil {
		b.state.Pairings = map[string]stepUpPairing{}
	}
	return b, nil
}

// commitLocked keeps the state and counts the change, kept or not. A state
// that cannot be kept is an error to the caller, who must not act on it
// (or, for a drop that must stand, says so). The caller holds b.mu.
func (b *stepUpBook) commitLocked() error {
	// The version moves whether or not the book could be kept. A change the
	// callers let stand in memory when the save fails (a key dropped because
	// Google revoked it, one forgotten) is a change the pads must be told of
	// all the same: a drop that is not kept must not also go unseen. A caller
	// that puts its change back on a failure leaves pads one extra refresh.
	b.version++
	// Whether anyone approves now is part of what is kept, whatever the
	// change was (stepup_pairing.go).
	b.noteApproversLocked()
	if b.path != "" {
		if err := save(b.path, b.state); err != nil {
			b.unsaved = true
			return err
		}
	}
	b.unsaved = false
	return nil
}

func (b *stepUpBook) notify() {
	if b.changed != nil {
		b.changed()
	}
}

// approversLocked is the enrolled devices that may approve now, except one.
func (b *stepUpBook) approversLocked(except string) []string {
	var out []string
	for id := range b.state.Keys {
		if _, signs := b.signerLocked(id); id != except && signs {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func stepUpPair(action, subject string) string { return digest(action + "\x00" + subject) }

// sweepLocked lapses what has expired and drops what is long settled. It
// reports whether anything changed. The caller holds b.mu and commits.
func (b *stepUpBook) sweepLocked(now time.Time) bool {
	changed := false
	ms := now.UnixMilli()
	for id, c := range b.state.Challenges {
		switch {
		case c.Status == "pending" && ms >= c.Expires:
			c.Status, c.At, c.Detail = "expired", ms, nil
			changed = true
			log.Printf("step-up %s (%s): expired unanswered", stepUpRef(id), c.Action)
		case c.Status != "pending" && ms-c.At >= stepUpKeep.Milliseconds() && (c.Status != "approved" || c.Redeemed || ms >= c.Expires):
			delete(b.state.Challenges, id)
			changed = true
		}
	}
	for k, at := range b.state.Refused {
		if ms-at >= stepUpStands.Milliseconds() {
			delete(b.state.Refused, k)
			changed = true
		}
	}
	for k, at := range b.state.PairAsked {
		if ms-at >= stepUpPairAgain.Milliseconds() {
			delete(b.state.PairAsked, k)
			changed = true
		}
	}
	for device, r := range b.results {
		for id := range r {
			// A dismissal's result is kept while its warning is up.
			if w, ok := strings.CutPrefix(id, "key-"); ok && slices.ContainsFunc(b.state.Warnings, func(x stepUpWarning) bool { return x.ID == w && x.Seen == 0 }) {
				continue
			}
			if b.state.Challenges[id] == nil {
				delete(r, id)
				changed = true
			}
		}
		if len(r) == 0 {
			delete(b.results, device)
		}
	}
	for device, k := range b.state.Keys {
		if k.Offered != "" && b.blockedLocked(k.OfferedPlatform, k.OfferedProof) {
			// Put up before its platform was blocked, or before the platform
			// was recorded: no fingerprint can make it an approver now. The
			// device may offer again, and is then told why not (offer).
			platform := k.OfferedPlatform
			b.withdrawLocked(&k, now)
			if k.PublicKey == "" {
				delete(b.state.Keys, device)
			} else {
				b.state.Keys[device] = k
			}
			changed = true
			why := "the Apple host is not yet made an approver"
			if platform == "" {
				why = "it says nothing of its platform and has no attestation"
			}
			log.Printf("step-up: device %s's offered key is withdrawn: %s", device, why)
			continue
		}
		if k.Challenge == "" {
			continue
		}
		if c := b.state.Challenges[k.Challenge]; c == nil || (c.Status != "pending" && c.Status != "approved") {
			// The offer was refused or lapsed. The device may offer again.
			k.Offered, k.OfferedAt, k.OfferedProof, k.OfferedSerials, k.OfferedAttest, k.OfferedPlatform, k.Challenge = "", 0, "", "", "", "", ""
			if k.PublicKey == "" {
				delete(b.state.Keys, device)
			} else {
				b.state.Keys[device] = k
			}
			changed = true
		}
	}
	kept := slices.DeleteFunc(slices.Clone(b.state.Warnings), func(w stepUpWarning) bool { return w.Seen != 0 && ms-w.Seen >= stepUpWarningKeep.Milliseconds() })
	if len(kept) != len(b.state.Warnings) {
		b.state.Warnings = kept
		changed = true
	}
	return changed
}

// sweep is sweepLocked from the watcher: it commits and tells the pads.
func (b *stepUpBook) sweep() {
	b.mu.Lock()
	changed := b.sweepLocked(b.now())
	// A change that could not be saved is saved again here, so a drop does
	// not wait on some other change to reach the disk.
	if changed || b.unsaved {
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
	}
	b.mu.Unlock()
	if changed {
		b.notify()
	}
}

// noteLocked records why this device's approval of a challenge was not
// taken, for its step_up_result row. The caller holds b.mu.
func (b *stepUpBook) noteLocked(device, id, problem string) {
	if b.results[device][id] == problem {
		return
	}
	if b.results[device] == nil {
		b.results[device] = map[string]string{}
	}
	b.results[device][id] = problem
	b.version++
}

// errStepUpUnavailable: no enrolled device can approve. errStepUpBusy: too
// many challenges wait or were just made, which passes with time.
var (
	errStepUpUnavailable = errors.New("no device is enrolled to approve with a fingerprint")
	errStepUpBusy        = errors.New("too many approvals are waiting or were asked for in the last few minutes")
)

// snapshotLocked is the book as it stands, as a function that puts it
// back: for a change that must not stand in memory when it cannot be kept
// on disk. It is the whole of the kept state (stepUpState.clone), not a
// list of the fields a caller is known to change, with what the book holds
// beside it that a decision changes too. The caller holds b.mu, and puts it
// back at most once.
func (b *stepUpBook) snapshotLocked() func() {
	state, made, problems, knocks := b.state.clone(), slices.Clone(b.made), maps.Clone(b.problems), maps.Clone(b.knocks)
	return func() { b.state, b.made, b.problems, b.knocks = state, made, problems, knocks }
}

// makeLocked makes a pending challenge. The caller holds b.mu and commits.
func (b *stepUpBook) makeLocked(action, subject, summary string, detail []StepUpLine, ttl time.Duration, enrols string) (*stepUpRecord, error) {
	now := b.now()
	if len(b.approversLocked(enrols)) == 0 {
		return nil, errStepUpUnavailable
	}
	waiting := 0
	for _, c := range b.state.Challenges {
		if c.Status == "pending" {
			waiting++
		}
	}
	b.made = slices.DeleteFunc(b.made, func(t time.Time) bool { return now.Sub(t) >= stepUpWindow })
	if waiting >= stepUpWaiting || len(b.made) >= stepUpBurst {
		return nil, errStepUpBusy
	}
	if ttl <= 0 {
		ttl = stepUpTTL
	}
	ttl = min(ttl, stepUpMaxTTL)
	c := StepUpChallenge{Action: action, Subject: subject, Summary: summary, Detail: stepUpDetailDigest(detail), Nonce: rand.Text(), Expires: now.Add(ttl).UnixMilli()}
	if err := c.valid(); err != nil {
		return nil, err
	}
	r := &stepUpRecord{ID: c.Nonce, Action: action, Subject: subject, Summary: summary, Detail: detail, DetailDigest: c.Detail, Text: c.Text(),
		Expires: c.Expires, Status: "pending", At: now.UnixMilli(), Enrols: enrols}
	b.state.Challenges[r.ID] = r
	b.made = append(b.made, now)
	return r, nil
}

// stepUpAskedBy is the label of the line the service puts first on every
// local request's card: who asked, as the request said it. The words are not
// checked (any process of the owner's can claim any name), and say so; what
// the line gives is that a request cannot leave it out, or write its own.
const stepUpAskedBy = "Asked by (not checked)"

// stepUpAskedLine is that line.
func stepUpAskedLine(from string) StepUpLine {
	if strings.TrimSpace(from) == "" {
		from = "Not said"
	}
	return StepUpLine{Label: stepUpAskedBy, Text: from}
}

// stepUpDetail says a requester's detail can stand on a card. A host draws
// at most sixteen lines, and one is the service's own.
func stepUpDetail(detail []StepUpLine) error {
	if len(detail) > 15 {
		return errors.New("a step-up request has at most 15 lines of detail")
	}
	for _, d := range detail {
		if strings.HasPrefix(outboundLookalike(d.Label), outboundLookalike("Asked by")) {
			return errors.New("the line that says who asked is the service's: label yours something else")
		}
		if !stepUpValue(d.Label, 64) || !stepUpValue(d.Text, 512) || d.Block != "" || d.Image != "" {
			return errors.New("a line of detail is a label of up to 64 bytes and a text of up to 512, each on one line")
		}
	}
	return nil
}

// stepUpDrawn says why a detail cannot be drawn by a host before the
// fingerprint ("" when it can): the rule both hosts hold for what they are
// handed (StepUp.java and StepUpChallenge.swift, lines). At most sixteen
// lines, each a label on one line with exactly one of a text on one line, a
// block of words that show whole, or a picture's bytes in base64.
func stepUpDrawn(detail []StepUpLine) string {
	if len(detail) > 16 {
		return "more than 16 lines"
	}
	for _, d := range detail {
		kinds := 0
		for _, v := range []string{d.Text, d.Block, d.Image} {
			if v != "" {
				kinds++
			}
		}
		switch {
		case !stepUpValue(d.Label, 64):
			return "a label that is not one line of up to 64 bytes"
		case kinds != 1:
			return "a line that is not exactly one of text, block and image"
		case d.Text != "" && !stepUpValue(d.Text, 512):
			return "a text that is not one line of up to 512 bytes"
		case d.Block != "" && !stepUpBlock(d.Block):
			return "a block that cannot be shown whole"
		case d.Image != "":
			if raw, err := base64.StdEncoding.DecodeString(d.Image); err != nil || len(raw) == 0 || len(raw) > stepUpImageBytes {
				return "a picture that is not base64 of at most 256 KiB"
			}
		}
	}
	return ""
}

// request is a local requester asking for an approval. Every request is a
// challenge of its own, with a secret only its requester is given: words can
// be worked out by anyone, and an approval must not go to whoever asks for it
// with the same ones. The same request byte for byte (action, subject,
// summary and detail) takes the place of the one still waiting, so a
// requester that was killed and asks again leaves one card and not two. One
// already approved stays its own requester's. A refusal stands for
// stepUpStands, whatever the words.
func (b *stepUpBook) request(action, subject, summary string, detail []StepUpLine, ttl time.Duration) (stepUpRecord, error) {
	if action == stepUpRunOnMac || action == stepUpEnrolKey || action == stepUpDismiss || stepUpTrustAction(action) || action == stepUpSendMessage || action == stepUpVerifyContact || action == stepUpSignalApprovers {
		return stepUpRecord{}, errors.New("that action is the service's own")
	}
	if err := (StepUpChallenge{Action: action, Subject: subject, Summary: summary, Detail: stepUpDetailDigest(nil), Nonce: "0000000000000000", Expires: 1}).valid(); err != nil {
		return stepUpRecord{}, err
	}
	if why := stepUpDrawn(detail); why != "" {
		return stepUpRecord{}, errors.New("a step-up's detail cannot be shown: " + why)
	}
	secret := rand.Text()
	wanted := stepUpDetailDigest(detail)
	b.mu.Lock()
	now := b.now()
	swept := b.sweepLocked(now)
	if at, ok := b.state.Refused[stepUpPair(action, subject)]; ok {
		if swept {
			_ = b.commitLocked()
		}
		b.mu.Unlock()
		if swept {
			b.notify()
		}
		return stepUpRecord{Action: action, Subject: subject, Status: "refused", At: at}, nil
	}
	restore := b.snapshotLocked()
	for _, c := range b.state.Challenges {
		if c.Status == "pending" && c.SecretHash != "" && c.Action == action && c.Subject == subject && c.Summary == summary && c.DetailDigest == wanted {
			c.Status, c.At, c.Detail = "cancelled", now.UnixMilli(), nil
		}
	}
	r, err := b.makeLocked(action, subject, summary, detail, ttl, "")
	if err != nil {
		// The one that waits stands: nothing takes its place.
		restore()
	} else {
		r.SecretHash = digest(secret)
		// A challenge that could not be kept is not made: the snapshot puts
		// back the challenge, and the entry in made that counts toward the
		// burst, which deleting the challenge by hand left behind.
		if err = b.commitLocked(); err != nil {
			restore()
		}
	}
	if err != nil && swept {
		_ = b.commitLocked()
	}
	var made stepUpRecord
	if err == nil {
		made = *r
		made.secret = secret
		log.Printf("step-up %s (%s): asked, waiting until %s", stepUpRef(r.ID), action, time.UnixMilli(r.Expires).Format(time.TimeOnly))
	}
	b.mu.Unlock()
	if err == nil || swept {
		b.notify()
	}
	return made, err
}

// stepUpRef is a challenge in the log: enough to follow one through it, and
// not its id.
func stepUpRef(id string) string { return digest(id)[:8] }

// held says a local request may act on a challenge: it gives the secret its
// requester was given. A challenge the service made itself has none, and
// only its status may be read (own).
func (b *stepUpBook) held(id, secret string, own bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.state.Challenges[id]
	switch {
	case c == nil:
		return false
	case c.SecretHash == "":
		return own && (c.Enrols != "" || c.Pairs != "" || c.Forgets != "")
	}
	return subtle.ConstantTimeCompare([]byte(digest(secret)), []byte(c.SecretHash)) == 1
}

// status is how a challenge stands now.
func (b *stepUpBook) status(id string) (stepUpRecord, bool) {
	b.sweep()
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.state.Challenges[id]
	if c == nil {
		return stepUpRecord{}, false
	}
	return *c, true
}

// redeem spends an approval: it answers true once, for an approved
// challenge that has not lapsed. The spending is kept before it is
// answered, so a requester never acts on an approval that could be spent
// again.
func (b *stepUpBook) redeem(id string) (bool, string) {
	b.sweep()
	b.mu.Lock()
	c := b.state.Challenges[id]
	if c == nil {
		b.mu.Unlock()
		return false, "expired"
	}
	if c.Status != "approved" || c.Redeemed || b.now().UnixMilli() >= c.Expires {
		status := c.Status
		if c.Status == "approved" {
			status = "spent"
		}
		b.mu.Unlock()
		return false, status
	}
	c.Redeemed = true
	if err := b.commitLocked(); err != nil {
		c.Redeemed = false
		b.mu.Unlock()
		log.Printf("step-up %s: the approval could not be recorded as spent, so it was not given out: %v", stepUpRef(id), err)
		return false, "unrecorded"
	}
	log.Printf("step-up %s (%s): approval spent", stepUpRef(id), c.Action)
	b.mu.Unlock()
	b.notify()
	return true, "approved"
}

// cancel withdraws a waiting challenge, as its requester may.
func (b *stepUpBook) cancel(id string) bool {
	b.mu.Lock()
	c := b.state.Challenges[id]
	ok := c != nil && c.Status == "pending" && c.Enrols == "" && c.Pairs == ""
	if ok {
		c.Status, c.At, c.Detail = "cancelled", b.now().UnixMilli(), nil
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
		log.Printf("step-up %s (%s): withdrawn by its requester", stepUpRef(id), c.Action)
	}
	b.mu.Unlock()
	if ok {
		b.notify()
	}
	return ok
}

// answer is a device's decision on a challenge, as its row says. A refusal
// from any pad the caller admits refuses. An approval is taken only with a
// signature of the device's enrolled key over the challenge's own text. It
// answers why an approval was not taken ("" when it was, or when there was
// nothing to decide). challenge is the pad's own challenge for a decision
// the owner starts there (seen, the Dismiss of a warning); "" otherwise.
func (b *stepUpBook) answer(device, id, decision, challenge, signature string) string {
	if decision == "seen" {
		return b.dismiss(device, id, challenge, signature)
	}
	b.mu.Lock()
	now := b.now()
	swept := b.sweepLocked(now)
	if swept {
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
	}
	c := b.state.Challenges[id]
	if c == nil || c.Status != "pending" {
		// Settled already, by this device or another, or never known:
		// nothing to decide. An expired one says so.
		problem := ""
		if c != nil && c.Status == "expired" && decision == "approve" {
			problem = "That request had already lapsed. Nothing was approved."
			b.noteLocked(device, id, problem)
		}
		b.mu.Unlock()
		if swept || problem != "" {
			b.notify()
		}
		return problem
	}
	problem := ""
	// persist: the decision is a problem to the approver, and still changes
	// the book (an offer withdrawn), so it is kept all the same.
	persist := false
	// As it stood, the whole of it, to put back if the decision cannot be
	// kept.
	restore := b.snapshotLocked()
	switch decision {
	case "refuse":
		c.Status, c.By, c.At, c.Detail = "refused", device, now.UnixMilli(), nil
		b.pairingRefusedLocked(c)
		if k := b.state.Keys[c.Enrols]; c.Enrols != "" && k.Challenge == id && k.Offered != "" {
			// Of the key, whatever attestation it is next presented with.
			b.state.Refused[stepUpEnrolRefusal(c.Enrols, k.Offered)] = now.UnixMilli()
		}
		// A refusal stands, of a key as of a request: the same key from
		// the same device is not put up again until it has (offer).
		b.state.Refused[stepUpPair(c.Action, c.Subject)] = now.UnixMilli()
		log.Printf("step-up %s (%s): refused on device %s", stepUpRef(id), c.Action, device)
	case "approve":
		key, signs := b.signerLocked(device)
		// The offered key's chain was checked when it was offered, and may
		// have been revoked in the minutes or days since: it is checked
		// again before an approval enrols it.
		chainWhy := b.offeredChainWhyNot(c, id)
		// A pairing or a key the challenge names may have changed since it
		// was asked: an approval is of what was asked, or of nothing.
		trustWhy := b.trustWhyNotLocked(c)
		switch {
		case !signs:
			problem = "This device is not enrolled to approve. Nothing was approved."
		case c.Enrols == device:
			problem = "A device cannot approve its own new key. Approve it on another device."
		case c.Pairs == device:
			problem = "A device cannot approve its own pairing. Approve it on another device."
		case !stepUpVerify(key.PublicKey, c.Text, signature):
			problem = "The fingerprint approval did not verify with this device's enrolled key. Nothing was approved."
		case chainWhy != "":
			// The key is not put up again: the offer is withdrawn, and the
			// device's next key is checked afresh when it offers one.
			k := b.state.Keys[c.Enrols]
			b.withdrawLocked(&k, now)
			b.state.Keys[c.Enrols] = k
			b.problems[c.Enrols] = "This device's fingerprint key was not taken: " + chainWhy + "."
			problem = "That key was not enrolled: " + chainWhy + ". Nothing was approved."
			persist = true
		case trustWhy != "":
			c.Status, c.At, c.Detail = "cancelled", now.UnixMilli(), nil
			problem = trustWhy + " Nothing was approved."
			persist = true
		default:
			c.Status, c.By, c.At, c.Detail = "approved", device, now.UnixMilli(), nil
			log.Printf("step-up %s (%s): approved on device %s (key %.12s)", stepUpRef(id), c.Action, device, stepUpKeyName(key.PublicKey))
			if c.Enrols != "" {
				// The approval is of that key for that device: the subject
				// names both, and the offer must still be that key.
				k := b.state.Keys[c.Enrols]
				if k.Challenge == id && k.Offered != "" && c.Subject == stepUpEnrolSubject(c.Enrols, k.Offered, k.OfferedAttest) {
					log.Printf("step-up: device %s's key %.12s enrolled, approved on device %s", c.Enrols, stepUpKeyName(k.Offered), device)
					proof := k.OfferedProof
					if proof == "" {
						proof = "approved"
					}
					// A device's first key, and its first after a forget, is a
					// new approver: the owner is told, though a fingerprint
					// approved it. A changed key that replaces an enrolled one
					// is not.
					if _, after := b.state.Forgotten[c.Enrols]; after || k.PublicKey == "" {
						b.warnLocked(stepUpWarning{Device: c.Enrols, Key: stepUpKeyName(k.Offered), Kind: "enrolled", After: after, Proof: proof, By: b.name(device)})
					}
					b.state.Keys[c.Enrols] = stepUpKey{PublicKey: k.Offered, EnrolledAt: now.UnixMilli(), Proof: proof, Serials: k.OfferedSerials, Platform: k.OfferedPlatform}
					delete(b.state.Forgotten, c.Enrols)
					delete(b.problems, c.Enrols)
				}
				c.Redeemed = true
			}
			b.trustApprovedLocked(c, device, signature)
		}
		if problem != "" {
			log.Printf("step-up %s (%s): an approval from device %s was not taken: %s", stepUpRef(id), c.Action, device, problem)
		}
	default:
		b.mu.Unlock()
		if swept {
			b.notify()
		}
		return ""
	}
	if problem != "" {
		b.noteLocked(device, id, problem)
	}
	if problem == "" || persist {
		if err := b.commitLocked(); err != nil {
			// Not kept is not approved: a restart must never find a decision
			// the file does not hold.
			log.Printf("step-up %s: the decision could not be kept: %v", stepUpRef(id), err)
			// Everything the decision changed, not only the status: a key it
			// enrolled is not enrolled, and a refusal does not stand. (c is of
			// the book that was put aside: it is not read again.)
			restore()
			problem = "The Mac could not record the decision. Try again."
			b.noteLocked(device, id, problem)
		}
	}
	b.mu.Unlock()
	b.notify()
	return problem
}

// offeredChainWhyNot says why the key a challenge would enrol, if it came
// with an attestation, no longer stands on it: a certificate of its chain
// is now revoked, or the list cannot be checked ("" when it still stands,
// the key came with no attestation, or the challenge enrols no key). The
// caller holds b.mu.
func (b *stepUpBook) offeredChainWhyNot(c *stepUpRecord, id string) string {
	if c.Enrols == "" {
		return ""
	}
	k := b.state.Keys[c.Enrols]
	if k.Challenge != id || k.Offered == "" || k.OfferedSerials == "" {
		return ""
	}
	why, _, err := b.policy.status.revoked(strings.Split(k.OfferedSerials, ","))
	if err != nil {
		return err.Error()
	}
	return why
}

// stepUpEnrolSubject is what an approval of a device's offered key signs
// for: the device, the key (the SHA-256 of its public key) and the digest
// of the attestation it came with ("none" for a key with no proof). An
// approval is of that key with that proof, and of no other.
func stepUpEnrolSubject(device, publicKey, attest string) string {
	if attest == "" {
		attest = "none"
	}
	return "device=" + device + ";key=" + stepUpKeyName(publicKey) + ";attest=" + attest
}

// stepUpEnrolRefusal is what a refusal of a device's offered key stands
// under: the device and the key, not the attestation, so the same key
// presented with another chain is not put up again while it stands.
func stepUpEnrolRefusal(device, publicKey string) string {
	return stepUpPair(stepUpEnrolKey, "device="+device+";key="+stepUpKeyName(publicKey))
}

// stepUpAttestDigest is the SHA-256 (hex) of an attestation chain exactly
// as the device presented it, or "" for none.
func stepUpAttestDigest(chain []string) string {
	if len(chain) == 0 {
		return ""
	}
	return digest(strings.Join(chain, "\n"))
}

// askLocked is the challenge a device's next key must be made for, made on
// first need. The caller holds b.mu; it reports whether it made one (the
// caller commits).
func (b *stepUpBook) askLocked(device string) (string, bool) {
	if ask := b.state.Asks[device]; ask != "" {
		return ask, false
	}
	b.state.Asks[device] = rand.Text()
	return b.state.Asks[device], true
}

// subject is what a dismissal of this warning signs for: this warning, of
// this key, and no other.
func (w stepUpWarning) subject() string {
	if w.Pairing != "" {
		return "warning=" + w.ID + ";pairing=" + w.Pairing + ";kind=" + w.Kind
	}
	if w.Key == "" {
		return "warning=" + w.ID + ";kind=" + w.Kind
	}
	return "warning=" + w.ID + ";key=" + w.Key + ";kind=" + w.Kind
}

// about is what a warning is of, for the log: a device's key by the start
// of its hash, a pairing, or fingerprint approval itself.
func (w stepUpWarning) about() string {
	switch {
	case w.Key != "":
		return fmt.Sprintf("device %s's key %.12s", w.Device, w.Key)
	case w.Device != "":
		return "device " + w.Device + "'s chat"
	}
	return "fingerprint approval"
}

// prompt is the line the fingerprint prompt shows for a dismissal of this
// warning: the device, the key by the start of its hash, and what changed.
func (w stepUpWarning) prompt() string {
	name := stepUpShownName(w.Name)
	if name == "" {
		name = "a paired device"
	}
	key := w.Key
	if len(key) > 16 {
		key = key[:16]
	}
	if w.Kind == "forgotten" {
		return "Dismiss the warning that " + name + "'s key " + key + " was forgotten on the Mac"
	}
	if w.Kind == "revoked" {
		return "Dismiss the warning that " + name + "'s key " + key + " was dropped as revoked"
	}
	if prompt := w.trustPrompt(name); prompt != "" {
		return prompt
	}
	return "Dismiss the warning that " + name + " can now approve with key " + key
}

// stepUpNameBytes is the longest device name a fingerprint prompt shows: the
// registry's own limit for a name.
const stepUpNameBytes = 96

// stepUpShownName is a device's name when it can stand in the line a
// fingerprint prompt shows, else "": one line of up to stepUpNameBytes, with
// no control or format character and no space at either end.
func stepUpShownName(name string) string {
	if !stepUpValue(name, stepUpNameBytes) {
		return ""
	}
	return name
}

// cannotDismissLocked says why this device's fingerprint does not dismiss
// the warning ("" when it does). A warning is dismissed with the fingerprint
// of an enrolled device, and not the one it is about while another can: a
// device that got itself enrolled must not be the one to take down the
// notice of it. The caller holds b.mu.
func (b *stepUpBook) cannotDismissLocked(device string, w stepUpWarning) string {
	// The card on a device that cannot dismiss has no button: its first
	// words are where to go, by the name of each device that can.
	if k, signs := b.signerLocked(device); !signs {
		why := "has no fingerprint key enrolled"
		if k.PublicKey != "" && b.blockedLocked(k.Platform, k.Proof) {
			why = "has a key that cannot approve yet"
		}
		if all := b.approversLocked(""); len(all) > 0 {
			return "Dismiss this on " + b.eitherLocked(all) + ". It takes the fingerprint of a device that approves, and this device " + why + "."
		}
		return "This cannot be dismissed yet. It takes the fingerprint of a device that approves, and none has a fingerprint key enrolled. " +
			"Open Jevons on a device named to approve (jevons stepup keys on the Mac says which, and why one has no key)."
	}
	if others := b.approversLocked(device); device == w.Device && len(others) > 0 {
		return "Dismiss this on " + b.eitherLocked(others) + ". The warning is about this device, so it is not this one's to dismiss."
	}
	return ""
}

// eitherLocked is the devices by name as a choice of one: "Fold", "Fold or
// Pippa". The caller holds b.mu.
func (b *stepUpBook) eitherLocked(ids []string) string {
	var names []string
	for _, id := range ids {
		if name := b.name(id); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, " or ")
}

// dismiss is the owner's Dismiss of a warning on a pad: its row names the
// warning as key-<id> and carries the pad's own challenge for it, signed
// after a fingerprint. It is taken only when the device is enrolled and may
// dismiss this one (cannotDismissLocked), the challenge is the exact form,
// names this action, this warning (subject) and this prompt (summary), has
// no detail, has not lapsed nor lives longer than a tap's, and carries the
// enrolled key's signature. Nothing on the Mac dismisses one: there is no
// command for it, and a row with no signature that verifies is not one. It
// answers why a dismissal was not taken ("" when it was, or when there was
// nothing to dismiss).
func (b *stepUpBook) dismiss(device, id, text, signature string) string {
	warning, ok := strings.CutPrefix(id, "key-")
	if !ok {
		return ""
	}
	b.mu.Lock()
	i := slices.IndexFunc(b.state.Warnings, func(w stepUpWarning) bool { return w.ID == warning && w.Seen == 0 })
	if i < 0 {
		b.mu.Unlock()
		return ""
	}
	w, now := b.state.Warnings[i], b.now()
	problem := b.cannotDismissLocked(device, w)
	if problem == "" {
		c, err := ParseStepUp(text)
		expires := time.UnixMilli(c.Expires)
		switch {
		case text == "" && signature == "":
			problem = "Dismissing this takes your fingerprint. Update Jevons on this device and tap Dismiss again."
		case err != nil || c.Action != stepUpDismiss || c.Subject != w.subject() || c.Summary != w.prompt() || c.Detail != stepUpDetailDigest(nil):
			problem = "The fingerprint approval was not for this warning, so it was not dismissed. Tap Dismiss again."
		case !now.Before(expires) || expires.Sub(now) > stepUpRunLife:
			problem = "The fingerprint approval had lapsed, so the warning was not dismissed. Tap Dismiss again."
		case !stepUpVerify(b.state.Keys[device].PublicKey, text, signature):
			problem = "The fingerprint approval did not verify with this device's enrolled key, so the warning was not dismissed."
		}
	}
	if problem == "" {
		b.state.Warnings[i].Seen, b.state.Warnings[i].SeenBy = now.UnixMilli(), b.name(device)
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
			b.state.Warnings[i].Seen, b.state.Warnings[i].SeenBy = 0, ""
			problem = "The Mac could not record the dismissal. Try again."
		} else {
			log.Printf("step-up: the warning about %s (%s) was dismissed with a fingerprint on device %s (key %.12s)",
				w.about(), w.Kind, device, stepUpKeyName(b.state.Keys[device].PublicKey))
			delete(b.results[device], id)
		}
	}
	if problem != "" {
		if b.results[device][id] != problem {
			log.Printf("step-up: a dismissal of the warning about %s from device %s was not taken: %s", w.about(), device, problem)
		}
		b.noteLocked(device, id, problem)
	}
	b.mu.Unlock()
	b.notify()
	return problem
}

// warnLocked records a change to whose fingerprint approves that no
// fingerprint approved. The caller holds b.mu and commits.
func (b *stepUpBook) warnLocked(w stepUpWarning) {
	w.ID, w.Name, w.At = rand.Text(), b.name(w.Device), b.now().UnixMilli()
	b.state.Warnings = append(b.state.Warnings, w)
	if n := len(b.state.Warnings) - stepUpWarnings; n > 0 {
		b.state.Warnings = slices.Clone(b.state.Warnings[n:])
	}
}

// offer is a device presenting its step-up key, as its host's own fact
// says. A key is enrolled without a fingerprint only when the device has
// none and its secure hardware attests this one: made there for the
// challenge this service chose, and signing only after a biometric match
// (stepup_attest.go). Every such enrolment raises a warning on every pad.
// Any other key (a different key from an enrolled device, or a key with no
// attestation, as an iPhone's or iPad's) is not taken: it waits for another
// enrolled device's fingerprint.
func (b *stepUpBook) offer(device string, o stepUpOffer) {
	if _, err := stepUpPublicKey(o.PublicKey); err != nil {
		return
	}
	b.mu.Lock()
	if !b.listed(device) {
		b.mu.Unlock()
		return
	}
	now := b.now()
	// As it stood, to put back if what is decided here cannot be kept.
	restore := b.snapshotLocked()
	old, have := b.state.Keys[device]
	k := old
	wasProblem := b.problems[device]
	problem := ""
	ask, asked := b.askLocked(device)
	switch {
	case o.Platform == stepUpApple && !b.appleApproves:
		problem = stepUpAppleNotYet
		if wasProblem != problem {
			log.Printf("step-up: device %s runs the Apple host, which is not yet made an approver; its key %.12s is not put up", device, stepUpKeyName(o.PublicKey))
		}
		// Nor does a key of its that is in the book already: one put up
		// before this rule is taken down, and one enrolled is marked as what
		// it is, which keeps it out of every approval (signerLocked).
		if k.Offered != "" {
			b.withdrawLocked(&k, now)
			log.Printf("step-up: device %s's key that waited for approval is withdrawn", device)
		}
		if k.PublicKey == o.PublicKey && k.Platform != stepUpApple {
			k.Platform = stepUpApple
			log.Printf("step-up: device %s's enrolled key %.12s is the Apple host's: it approves nothing until that host is made an approver", device, stepUpKeyName(k.PublicKey))
		}
	case have && k.PublicKey == o.PublicKey:
		if k.Offered != "" {
			// It went back to the enrolled key: the offer is withdrawn.
			b.withdrawLocked(&k, now)
		}
		if k.Platform == "" {
			// What the device is, for a key kept before that was recorded.
			// Said once: a key marked as the Apple host's is not made
			// another's by what its device says later.
			k.Platform = stepUpPlatform(o.Platform)
		}
	case k.Offered == o.PublicKey && b.state.Challenges[k.Challenge] != nil && b.state.Challenges[k.Challenge].Status == "pending":
		// Already waiting for another device's approval.
	default:
		proof, serials := "", ""
		if len(o.Attestation) > 0 {
			attested, err := b.policy.verify(o.Attestation, o.PublicKey, ask)
			if err != nil {
				// A proof that does not hold is not a key with no proof: it
				// is not offered to anyone.
				problem = "This device's fingerprint key was not taken: " + err.Error() + "."
				if wasProblem != problem {
					log.Printf("step-up: device %s offers key %.12s, and its attestation is not taken: %v", device, stepUpKeyName(o.PublicKey), err)
				}
				break
			}
			proof, serials = attested.Level, strings.Join(attested.Serials, ",")
			stale := int64(0)
			if attested.Checked.Stale {
				stale = attested.Checked.Fetched.UnixMilli()
				log.Printf("step-up: device %s's attestation was checked against an out-of-date revocation list (fetched %s; %s)",
					device, attested.Checked.Fetched.Format("2006-01-02 15:04"), attested.Checked.Failed)
			}
			if k.PublicKey == "" && len(b.approversLocked(device)) == 0 {
				// The device's first key, on its hardware's word: taken so
				// only while no other device approves. Once one does, a new
				// approver is that device's to approve, attested or not.
				_, after := b.state.Forgotten[device]
				if c := b.state.Challenges[k.Challenge]; c != nil && c.Status == "pending" {
					c.Status, c.At, c.Detail = "cancelled", now.UnixMilli(), nil
				}
				k = stepUpKey{PublicKey: o.PublicKey, EnrolledAt: now.UnixMilli(), Proof: proof, Serials: serials, Platform: stepUpPlatform(o.Platform)}
				delete(b.state.Forgotten, device)
				b.warnLocked(stepUpWarning{Device: device, Key: stepUpKeyName(o.PublicKey), Kind: "enrolled", After: after, Proof: proof, StaleList: stale})
				log.Printf("step-up: device %s enrolled its key %.12s on its attestation (%s, app %s signed by %.12s; after a forget: %v)",
					device, stepUpKeyName(o.PublicKey), proof, attested.Package, attested.Signer, after)
				break
			}
		}
		// It waits for another enrolled device's fingerprint.
		attest := stepUpAttestDigest(o.Attestation)
		subject := stepUpEnrolSubject(device, o.PublicKey, attest)
		if at, refused := b.state.Refused[stepUpEnrolRefusal(device, o.PublicKey)]; refused && now.UnixMilli()-at < stepUpStands.Milliseconds() {
			// The owner refused this key on another device. It is not put
			// up again at every sync: the refusal stands, as a request's does.
			problem = "This device's fingerprint key was refused on another device. It can be offered again half an hour after that."
			break
		}
		name, key := stepUpShownName(b.name(device)), stepUpKeyName(o.PublicKey)
		if name == "" {
			// Its card and prompt would name the device, and cannot: this
			// does not pass with time, so it is said once and not retried.
			problem = "This device's fingerprint key cannot be put up for approval: the name this device has on the Mac cannot be shown at a fingerprint prompt " +
				"(it has to be one plain line, with no character that does not print and no space at either end). Pair it again under a plain name."
			if wasProblem != problem {
				log.Printf("step-up: device %s offers key %.12s, and its name cannot be shown at a prompt: it is not put up for approval", device, key)
			}
			break
		}
		b.withdrawLocked(&k, now)
		// The name is the device's own choice: the pairing's id, which the
		// Mac gave it, is what tells two devices of one name apart at the
		// prompt.
		summary := "Trust a new fingerprint key for " + name + " (pairing " + device + ")"
		how := "The device's secure hardware attests it: made there, and it signs only after a fingerprint or face match."
		if proof == "" && o.Platform == stepUpApple {
			how = "None. This device cannot prove where its key is kept (an iPhone or iPad cannot). Approve it only if you have just set up this device, or changed its Face ID or Touch ID."
		} else if proof == "" {
			// Not an iPhone or iPad by its own account, and no attestation:
			// Jevons on Android always sends one.
			how = "None. This device sent no proof of where its key is kept, which Jevons on an Android device always sends. Approve it only if you know why this one did not."
		}
		why := "It made a new key, as a device does when a fingerprint or face is added to it."
		if old.PublicKey == "" {
			why = "It is this device's first key."
		}
		detail := []StepUpLine{{Label: "Device", Text: name}, {Label: "Pairing", Text: device}, {Label: "Key", Text: key[:16]},
			{Label: "Proof", Text: how}, {Label: "Why", Text: why}}
		c, err := b.makeLocked(stepUpEnrolKey, subject, summary, detail, stepUpMaxTTL, device)
		if err != nil {
			// Not held as offered. What passes with time is tried again the
			// next time the device presents the key (another device may have
			// enrolled, or the rate eased); anything else is said as it is.
			switch {
			case errors.Is(err, errStepUpUnavailable):
				problem = "This device's fingerprint key needs approving on another enrolled device, and there is none."
			case errors.Is(err, errStepUpBusy):
				problem = "This device's fingerprint key could not be put up for approval yet. It is tried again."
			default:
				problem = "This device's fingerprint key cannot be put up for approval: " + err.Error() + "."
			}
			if wasProblem != problem {
				log.Printf("step-up: device %s offers key %.12s, which no other device can be asked to approve: %v", device, key, err)
			}
			break
		}
		k.Offered, k.OfferedAt, k.OfferedProof, k.OfferedSerials, k.OfferedAttest, k.Challenge = o.PublicKey, now.UnixMilli(), proof, serials, attest, c.ID
		k.OfferedPlatform = stepUpPlatform(o.Platform)
		log.Printf("step-up: device %s offers key %.12s (proof: %q); waiting for another device's approval (step-up %s)", device, key, proof, stepUpRef(c.ID))
	}
	changed := asked || k != old
	if k != (stepUpKey{}) {
		b.state.Keys[device] = k
	} else if have {
		delete(b.state.Keys, device)
	}
	if changed {
		if err := b.commitLocked(); err != nil {
			// Not kept is not taken: an enrolment, a warning or an offer that
			// the file does not hold must not stand until the next restart.
			log.Printf("step-up: device %s's key %.12s could not be recorded, so nothing of it stands: %v", device, stepUpKeyName(o.PublicKey), err)
			restore()
			problem = "The Mac could not record this device's fingerprint key, so it was not taken. It is tried again."
		}
	}
	if problem != wasProblem {
		if problem == "" {
			delete(b.problems, device)
		} else {
			b.problems[device] = problem
		}
		b.version++
	}
	b.mu.Unlock()
	if changed || problem != wasProblem {
		b.notify()
	}
}

// forget drops a device's key, so its next is its first: made for a new
// challenge, and enrolled only on its attestation or another device's
// approval. Any process of the owner's on the Mac can ask for this, so it
// raises a warning on every pad, as the enrolment after it does. It reports
// whether there was a key and, if the drop could not be saved, an error: the
// key stays dropped in memory (it fails closed) and the save is tried again
// with the next commit, but a restart before then would bring the key back.
func (b *stepUpBook) forget(device string) (bool, error) {
	var err error
	b.mu.Lock()
	ok := b.forgetLocked(device, "")
	if ok {
		if err = b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
	}
	b.mu.Unlock()
	if ok {
		b.notify()
	}
	return ok, err
}

// forgetLocked is forget's change to the book: by is the device whose
// fingerprint approved it, by name ("" when none did). The caller holds
// b.mu, commits and tells the pads.
func (b *stepUpBook) forgetLocked(device, by string) bool {
	k, ok := b.state.Keys[device]
	if ok {
		if c := b.state.Challenges[k.Challenge]; c != nil && c.Status == "pending" {
			c.Status, c.At, c.Detail = "cancelled", b.now().UnixMilli(), nil
		}
		delete(b.state.Keys, device)
		delete(b.state.Asks, device)
		delete(b.problems, device)
		if k.PublicKey != "" {
			b.state.Forgotten[device] = b.now().UnixMilli()
			b.warnLocked(stepUpWarning{Device: device, Key: stepUpKeyName(k.PublicKey), Kind: "forgotten", Proof: k.Proof, By: by})
		}
		log.Printf("step-up: device %s's key forgotten", device)
	}
	return ok
}

// recheck drops every enrolled key whose attestation chain Google's list
// now revokes (stepup_revoked.go), with a warning on every pad. It is run
// when the service starts and whenever a new copy of the list arrives. The
// device's next key is refused the same way while its chain stays revoked,
// and says so.
func (b *stepUpBook) recheck() {
	b.mu.Lock()
	changed := false
	for device, k := range b.state.Keys {
		if k.PublicKey == "" || k.Serials == "" {
			continue
		}
		why, _, err := b.policy.status.revoked(strings.Split(k.Serials, ","))
		if err != nil || why == "" {
			continue
		}
		if c := b.state.Challenges[k.Challenge]; c != nil && c.Status == "pending" {
			c.Status, c.At, c.Detail = "cancelled", b.now().UnixMilli(), nil
		}
		delete(b.state.Keys, device)
		delete(b.state.Asks, device)
		b.problems[device] = "This device's fingerprint key was dropped: " + why + "."
		b.warnLocked(stepUpWarning{Device: device, Key: stepUpKeyName(k.PublicKey), Kind: "revoked", Why: why, Proof: k.Proof})
		log.Printf("step-up: device %s's key %.12s is dropped: %s", device, stepUpKeyName(k.PublicKey), why)
		changed = true
	}
	if changed {
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
	}
	b.mu.Unlock()
	if changed {
		b.notify()
	}
}

// prune drops the keys of devices that may no longer approve.
func (b *stepUpBook) prune() {
	b.mu.Lock()
	changed := false
	for device := range b.state.Keys {
		if !b.listed(device) {
			delete(b.state.Keys, device)
			delete(b.state.Asks, device)
			delete(b.problems, device)
			changed = true
			log.Printf("step-up: device %s is no longer listed and paired; its key is dropped", device)
		}
	}
	if changed {
		if err := b.commitLocked(); err != nil {
			log.Printf("step-up: not kept: %v", err)
		}
	}
	b.mu.Unlock()
}

// verifyRun says why a pad's own challenge for a tap on Run on Mac does
// not approve running that block ("" when it does): the device is
// enrolled, the challenge is the exact form, names this action, this block
// (subject), this prompt (summary) and this request (nonce), has not
// lapsed nor outlives the tap, and carries the enrolled key's signature.
// The request id's single use is the terminal ledger's.
func (b *stepUpBook) verifyRun(device, text, signature, subject, summary string, detail []StepUpLine, nonce string, at, now time.Time) string {
	b.mu.Lock()
	key, signs := b.signerLocked(device)
	b.mu.Unlock()
	if !signs {
		return "This device is not enrolled to approve with a fingerprint, so the command was not run."
	}
	c, err := ParseStepUp(text)
	if err != nil || c.Action != stepUpRunOnMac || c.Nonce != nonce {
		return "The fingerprint approval was not for this tap, so the command was not run."
	}
	// A tap's detail is the command whole, as the service wrote it for the
	// device to draw: a challenge over none, or over another, was shown
	// something else.
	if len(detail) == 0 || c.Subject != subject || c.Summary != summary || c.Detail != stepUpDetailDigest(detail) {
		return "The fingerprint approval was for a different command, so this one was not run. Look at it again and tap again."
	}
	expires := time.UnixMilli(c.Expires)
	if !now.Before(expires) || expires.Sub(at) > stepUpRunLife {
		return "The fingerprint approval had lapsed, so the command was not run. Tap again."
	}
	if !stepUpVerify(key.PublicKey, text, signature) {
		return "The fingerprint approval did not verify with this device's enrolled key, so the command was not run."
	}
	return ""
}

// verifyPad says why a pad's own challenge does not approve action with
// exactly this subject, summary and detail ("" when it does), for an action
// the owner starts on the pad with words the service wrote (an outbound
// message, outbound.go): the device is enrolled, the challenge is the exact
// form, names this action and these words, has not lapsed nor outlives a
// tap, and carries the enrolled key's signature. Single use is the
// caller's.
func (b *stepUpBook) verifyPad(device, text, signature, action, subject, summary string, detail []StepUpLine, now time.Time) string {
	b.mu.Lock()
	key, signs := b.signerLocked(device)
	b.mu.Unlock()
	if !signs {
		return "This device is not enrolled to approve with a fingerprint, so nothing was done."
	}
	c, err := ParseStepUp(text)
	if err != nil || c.Action != action {
		return "The fingerprint approval was not for this, so nothing was done."
	}
	if c.Subject != subject || c.Summary != summary || c.Detail != stepUpDetailDigest(detail) {
		return "The fingerprint approval was for something else: what is here has changed. Read it again and approve again."
	}
	expires := time.UnixMilli(c.Expires)
	if !now.Before(expires) || expires.Sub(now) > stepUpRunLife {
		return "The fingerprint approval had lapsed, so nothing was done. Try again."
	}
	if !stepUpVerify(key.PublicKey, text, signature) {
		return "The fingerprint approval did not verify with this device's enrolled key, so nothing was done."
	}
	return ""
}

// stepUpView is what one device's rows are written from.
type stepUpView struct {
	version int
	records []stepUpRecord
	// state is enrolled; waiting (listed, and no key of its has been taken);
	// approval (its first key waits for another device's approval); changed
	// (it offers a different key, which waits likewise); or off.
	state     string
	key       string
	approvers string
	// ask is the challenge this device's next key must be made for, and
	// problem why the key it offers was not taken.
	ask, problem string
	results      map[string]string
	warnings     []stepUpWarning
	// dismissals is, for each warning still up, what this device signs to
	// dismiss it, or why it cannot.
	dismissals []stepUpDismissal
}

// stepUpDismissal is one warning as a device may dismiss it: the subject
// and prompt its challenge must hold, and Cannot, why this device's
// fingerprint does not dismiss it ("" when it does).
type stepUpDismissal struct {
	ID, Subject, Prompt, Cannot string
}

func (b *stepUpBook) view(device string) stepUpView {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := stepUpView{results: maps.Clone(b.results[device]), state: "off", warnings: slices.Clone(b.state.Warnings)}
	for _, c := range b.state.Challenges {
		v.records = append(v.records, *c)
	}
	slices.SortFunc(v.records, func(a, c stepUpRecord) int { return strings.Compare(a.ID, c.ID) })
	if device != "" && b.listed(device) {
		k := b.state.Keys[device]
		blocked := k.PublicKey != "" && b.blockedLocked(k.Platform, k.Proof)
		switch {
		case blocked:
			// Enrolled, and its fingerprint approves nothing: the pad offers
			// no approval, and says why (below).
			v.state = "waiting"
		case k.PublicKey == "" && k.Offered != "":
			v.state = "approval"
		case k.PublicKey == "":
			v.state = "waiting"
		case k.Offered != "":
			v.state, v.key = "changed", stepUpKeyName(k.PublicKey)
		default:
			v.state, v.key = "enrolled", stepUpKeyName(k.PublicKey)
		}
		var made bool
		if v.ask, made = b.askLocked(device); made {
			if err := b.commitLocked(); err != nil {
				log.Printf("step-up: not kept: %v", err)
			}
		}
		v.problem = b.problems[device]
		if blocked && v.problem == "" {
			v.problem = stepUpAppleNotYet
			if k.Platform == "" {
				v.problem = stepUpPlatformUnsaid
			}
		}
	}
	var names []string
	for _, id := range b.approversLocked("") {
		names = append(names, b.name(id))
	}
	v.approvers = strings.Join(names, ", ")
	for _, w := range v.warnings {
		if w.Seen == 0 {
			v.dismissals = append(v.dismissals, stepUpDismissal{ID: w.ID, Subject: w.subject(), Prompt: w.prompt(), Cannot: b.cannotDismissLocked(device, w)})
		}
	}
	v.version = b.version
	return v
}

// stepUpTopics is the waiting challenges as topics, raised and cleared with
// them, and the warnings. A challenge's topic says only that an approval
// waits: what is asked (the requester's words, which may hold the very
// terms a publish is held for) is on the card and nowhere else, so it does
// not reach a notification or the list of topics.
func stepUpTopics(records []stepUpRecord, warnings []stepUpWarning) map[string]contextTopic {
	items := map[string]contextTopic{}
	for _, c := range records {
		if c.Status == "pending" {
			items[stepUpTopicPrefix+c.ID] = contextTopic{Title: "Approval needed", Badge: "Approve?", Summary: "Your fingerprint is asked for.",
				Purpose: "answer", Severity: "warning", Action: "stepup", Raised: c.At}
		}
	}
	for _, w := range warnings {
		if w.Seen != 0 {
			continue
		}
		items[stepUpTopicPrefix+"key-"+w.ID] = contextTopic{Title: "Fingerprint approval", Badge: "Check this", Summary: w.words(),
			Purpose: "warning", Severity: "warning", Action: "stepup", Raised: w.At}
	}
	return items
}

// words is the warning as the owner reads it: the device, the key by the
// start of its hash, and what to do if it was not them.
func (w stepUpWarning) words() string {
	key := w.Key
	if len(key) > 16 {
		key = key[:16]
	}
	if w.Kind == "forgotten" && w.By != "" {
		return w.Name + "'s fingerprint key " + key + " was forgotten (jevons stepup forget on the Mac, approved with a fingerprint on " + w.By + "). " +
			"Its next key is enrolled as its first. If you did not approve that, find out what was approved on " + w.By + "."
	}
	if w.Kind == "forgotten" {
		return w.Name + "'s fingerprint key " + key + " was forgotten on the Mac (jevons stepup forget). " +
			"Its next key is enrolled as its first. If that was not you, something on the Mac did it: do not approve anything until you know what."
	}
	if said := w.trustWords(); said != "" {
		return said
	}
	if w.Kind == "revoked" {
		return w.Name + "'s fingerprint key " + key + " no longer approves: " + w.Why + ". " +
			"A new key from the same hardware is not taken either. If anything was approved on " + w.Name + " that you did not approve yourself, find out what."
	}
	how := "its secure hardware attested the key (" + w.Proof + ")"
	if w.Proof == "software" {
		how = "it is a lab emulator's software key"
	}
	first := "the first key from this device"
	if w.After {
		first = "the first since its key was forgotten on the Mac"
	}
	if w.By != "" {
		return w.Name + " can now approve with its fingerprint: key " + key + ", " + first + ", approved with a fingerprint on " + w.By + ". " +
			"If you did not just set this up, run jevons stepup forget " + w.Device + " on the Mac and find out what did."
	}
	said := w.Name + " can now approve with its fingerprint: key " + key + ", " + first + ", taken with no fingerprint because " + how + ". " +
		"If you did not just set this up, run jevons stepup forget " + w.Device + " on the Mac and find out what did."
	if w.StaleList != 0 {
		said += " Google's list of revoked hardware keys could not be refreshed, so it was checked against the copy of " +
			time.UnixMilli(w.StaleList).Format("2 January 2006") + "."
	}
	return said
}
