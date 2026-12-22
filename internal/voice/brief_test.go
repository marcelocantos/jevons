// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSonioxContextIsTheTopicAndTerms(t *testing.T) {
	topic := "Selected topic: KTR 2.14\nTitle: Kite trainer release\nSummary: Waiting on the Kestrel build."
	c := sonioxContextOf(Brief{Topic: topic, Terms: []string{"Jevons"}})
	if c.Text != topic || len(c.Terms) != 1 {
		t.Fatalf("the topic is not the context's text: %+v", c)
	}
	if got := sonioxContextOf(Brief{Terms: []string{"Jevons"}}); got.Text != "" || len(got.Terms) != 1 {
		t.Fatalf("no topic must leave the context as it was: %+v", got)
	}
	if sonioxContextOf(Brief{}) != nil {
		t.Fatal("an empty brief must send no context")
	}
	// A line a caller failed to vet goes whole, and the rest stays.
	c = sonioxContextOf(Brief{Topic: "Title: Kite trainer release\nSummary: token: abc123def456"})
	if c.Text != "Title: Kite trainer release" {
		t.Fatalf("a line with a secret was not left out whole: %q", c.Text)
	}
}

func TestFittedCutsTheTopicLast(t *testing.T) {
	b := Brief{Topic: "Title: x\n" + strings.Repeat("detail ", 2000), Terms: []string{"Jevons"}, Facts: []Fact{{Key: "topic", Value: "x"}}}
	got := b.Fitted()
	if !strings.HasPrefix(got.Topic, "Title: x\n") || len(got.Topic)+len("Jevons")+len("topic")+len("x") > BriefChars || len(got.Terms) != 1 || len(got.Facts) != 1 {
		t.Fatalf("a huge topic was not cut at its end: %d bytes, %+v", len(got.Topic), got.Terms)
	}
}

// Every secret in this table was shown to get past the first masker. None
// may reach a provider, by the masker alone and through Prose, and
// through the Soniox context whichever field it is put in.
var leaks = []struct{ name, in, secret string }{
	{"json password", `{"password": "MySecret99!", "api_key": "k9m2p4q8r1s5t7"}`, "MySecret99"},
	{"json api key", `{"password": "MySecret99!", "api_key": "k9m2p4q8r1s5t7"}`, "k9m2p4q8r1s5t7"},
	{"markdown bold key", `**Password**: MyP@ss123!`, "MyP@ss123"},
	{"markdown code key", "`token`: abc123def456", "abc123def456"},
	{"digit in name quoted", `T3_TOKEN="abc123def4567890"`, "abc123def4567890"},
	{"digit in name colon", `T3_TOKEN: abc123def4567890`, "abc123def4567890"},
	{"oauth2 token", `OAUTH2_TOKEN: abc123def4567890`, "abc123def4567890"},
	{"s3 secret", `S3_SECRET=abc123def45`, "abc123def45"},
	{"basic auth", `Authorization: Basic YWRtaW46c2VjcmV0MTIz`, "YWRtaW46c2VjcmV0MTIz"},
	{"token auth", `Authorization: Token 9944b09199c62bcf9418ad`, "9944b09199c62bcf9418ad"},
	{"passphrase", `password: correct horse battery staple`, "battery"},
	{"dsn", `postgres://deploy:Tr0ub4dor&3@db.internal:5432/prod`, "Tr0ub4dor"},
	{"url userinfo", `https://alice:S3cr3tPass!@ci.example.com/hook`, "S3cr3tPass"},
	{"url user only", `https://ghp1234abcd@github.com/x/y`, "ghp1234abcd"},
	{"query key", `https://api.example.com/v1?key=a1b2c3d4e5f6g7h8`, "a1b2c3d4e5f6g7h8"},
	{"pairing code", `Pairing code: K7M3P9Q2W4`, "K7M3P9Q2W4"},
	{"pairing json", `{"JEVONS_PAIRING_CODE": "K7M3P9Q2W4"}`, "K7M3P9Q2W4"},
	{"bare pairing code", `One use within five minutes: K7M3P9Q2W4`, "K7M3P9Q2W4"},
	{"hyphen pairing code", `code=K7M3P-9Q2W4`, "9Q2W4"},
	{"keychain add", `security add-generic-password -s com.canticode.jevons.soniox -a soniox -w 'v1.a1b2c3d4e5f6g7h8.9i0j1k2l3m4n5o6p'`, "a1b2c3d4e5f6g7h8"},
	{"curl user", `curl -u admin:Tr0ub4dor!9 https://api.example.com`, "Tr0ub4dor"},
	{"sendgrid", `SG.a1b2c3d4e5f6g7h8i9j0k1.l2m3n4o5p6q7r8s9t0u1v2`, "a1b2c3d4e5f6g7h8i9j0k1"},
	{"asia key", `ASIA1234567890ABCDEF`, "ASIA1234567890ABCDEF"},
	{"stripe key", "sk_" + "live_abcdefghijklmnopqrstuvwx", "abcdefghijklmnopqrstuvwx"},
	{"all letters token", `ABCDEFGHJKLMNPQRSTUVWXYZAB`, "ABCDEFGHJKLMNPQRSTUVWXYZAB"},
	{"pgp key", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nlQOYBF8abcdefgh\n-----END PGP PRIVATE KEY BLOCK-----", "lQOYBF8abcdefgh"},
	{"ssh2 key", "-----BEGIN SSH2 ENCRYPTED PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEA\n-----END SSH2 ENCRYPTED PRIVATE KEY-----", "b3BlbnNzaC1rZXktdjEA"},
	{"colon hex", `00:c1:a4:9b:22:7f:8e:10:4c:5d:aa:01:fe:93:12:bc`, "9b:22:7f"},
	{"earlier shapes", "use sk-abcdefghijklmnop1234 and ghp_abcdefghijklmnopqrstuvwxyz0123 and AKIAABCDEFGHIJKLMNOP", "abcdefghijklmnop1234"},
	{"bearer", `Authorization: Bearer abcdefgh12345678`, "abcdefgh12345678"},
	{"jwt", `eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.abc_def-ghi`, "eyJhbGciOiJIUzI1"},
	{"commit hash", `68afa82b9f1c2d3e4a5b6c7d8e9f001122334455`, "68afa82b9f1c"},
	// "pass" given a value (once held by MaskSpoken's tests, before the
	// spoken allowlist stopped calling MaskSecrets).
	{"pass colon", "pass: hunter2", "hunter2"},
	{"user and pass", "user: admin, pass: hunter2", "hunter2"},
	{"glued pass", "dbpass=hunter2", "hunter2"},
	{"glued pass colon", "rootpass: hunter2", "hunter2"},
}

func TestMaskSecretsCoversTheReviewedLeaks(t *testing.T) {
	for _, c := range leaks {
		if out := MaskSecrets(c.in); strings.Contains(out, c.secret) {
			t.Errorf("%s: MaskSecrets let %q through: %q", c.name, c.secret, out)
		}
		if out := Prose(c.in); strings.Contains(out, c.secret) {
			t.Errorf("%s: Prose let %q through: %q", c.name, c.secret, out)
		}
		// Whatever field a caller puts it in, it is left out on the way out.
		got := sonioxContextOf(Brief{
			Facts: []Fact{{Key: "topic", Value: c.in}}, Topic: c.in, Terms: []string{c.in},
			LearnedTerms: []string{"sk_" + "live_abcdefghijklmnopqrstuvwx"},
			ReplyTerms:   []string{"correct horse battery staple"},
		})
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), c.secret) {
			t.Errorf("%s: the Soniox context carried %q: %s", c.name, c.secret, raw)
		}
	}
}

func TestMaskSecretsLeavesWordsAlone(t *testing.T) {
	for _, in := range []string{"Where shall we start with the Kestrel T3 Code build?", "Soniox stt-rt-v6 on :13741", "a token budget of three", "Shipping: next week", "KTR 2.14 release", "Quoxbridge and Pennyfeather", "Tests pass: all green.", "All 59 mutations pass:\nthe gate is green.", "This is the fourth pass: 63 mutations."} {
		if out := MaskSecrets(in); out != in {
			t.Errorf("masked plain words: %q -> %q", in, out)
		}
	}
}

func TestProseDropsWhatIsNotSentences(t *testing.T) {
	in := "The deploy is stuck on Quoxbridge.\n```\nexport FOO=bar\n```\nSee https://ci.example.com/run/1 and `cat /etc/hosts` first.\n$ make gate\nrun with --force to retry\n{\"a\": 1}\nThen ask Pennyfeather."
	if got, want := Prose(in), "The deploy is stuck on Quoxbridge. See and first. Then ask Pennyfeather."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFittedDropsFactsPastTheBudget(t *testing.T) {
	facts := make([]Fact, 40)
	for i := range facts {
		facts[i] = Fact{Key: "k", Value: strings.Repeat("x", MaxFactChars)}
	}
	got := Brief{Facts: facts}.Fitted()
	if len(got.Facts) >= len(facts) {
		t.Fatalf("facts past the brief budget were kept: %d", len(got.Facts))
	}
}

func TestASecretFactKeyIsLeftOut(t *testing.T) {
	key := "sk-" + strings.Repeat("a", 20)
	c := sonioxContextOf(Brief{Facts: []Fact{{Key: key, Value: "note"}}})
	if c != nil {
		for _, f := range c.General {
			if strings.Contains(f.Key, "sk-") || strings.Contains(f.Value, "sk-") {
				t.Fatalf("a secret fact key was sent: %+v", f)
			}
		}
	}
}

func TestASecretTopicLineIsLeftOut(t *testing.T) {
	secret := "sk-" + strings.Repeat("b", 20)
	c := sonioxContextOf(Brief{Topic: "The note is " + secret})
	if c != nil && strings.Contains(c.Text, secret) {
		t.Fatalf("a secret topic line was sent: %q", c.Text)
	}
}

func TestFittedCapsFactsAndCountsBytes(t *testing.T) {
	long := strings.Repeat("x", 5000)
	got := Brief{Facts: []Fact{{Key: strings.Repeat("k", 500), Value: long}}, Topic: "t"}.Fitted()
	if n := utf8.RuneCountInString(got.Facts[0].Value); n != MaxFactChars || utf8.RuneCountInString(got.Facts[0].Key) != MaxFactKeyChars {
		t.Fatalf("fact not capped: %d, %d", n, utf8.RuneCountInString(got.Facts[0].Key))
	}
	// Multi-byte text is counted in bytes, so it cannot be over the token limit.
	wide := strings.Repeat("語", 4000)
	got = Brief{Topic: wide}.Fitted()
	if len(got.Topic) > BriefChars || !utf8.ValidString(got.Topic) {
		t.Fatalf("topic of %d bytes, valid=%v", len(got.Topic), utf8.ValidString(got.Topic))
	}
}

// Boring is all or nothing, and denies by default: every row here is a
// shape the security review of 2026-12-14 saw get past a masker, as a
// topic field, a glossary term or a correction's written form.
func TestBoringRefusesWhatCouldBeASecret(t *testing.T) {
	for _, in := range []string{
		"Waiting for you to enter Play code 492817 on the Fold.",
		"Lab login is admin with password hunter2 until Friday.",
		"Use token abc123def456ghi789 or mint a new one?",
		"Use hunter2 as the password",
		"Pair KQZRTWXMPL",
		"Rotate key a8Kd92LmQx71ZpT4",
		"a8Kd92LmQx71ZpT4",
		"password hunter2",
		"492817",
		"492 817",
		"the password is correct horse battery staple",
		"my pin is 4921",
		"Play says G-492817",
		"pair with KQZR-TW7M-PL",
		"try ssh deploy at the build box",
		"ring Tamsin on 0412 345 678",
		"mail tamsin@example.com",
		"open example.com/reset now",
		"the hook is at hooks example dot com slash T01",
		"card 4111 1111 1111 1111",
		// The confirming review's shapes (2026-12-15): punctuated and
		// full-width digit codes.
		"Enter 492.817 on the Fold",
		"Enter 492, 817 on the Fold",
		"Enter ４９２８１７ on the Fold",
		"Enter 49 28 on the Fold",
		"Release in 2026",
		"recovery codes are on the fridge",
		"the wifi passphrase is on the fridge",
		"wifiPassword is on the fridge",
		"Write the recovery phrase on paper.",
		"Store the seed in the drawer today.",
		"The mnemonic sits in the book today.",
		"Turn on mfa for the account today.",
		"The totp sits in the app today.",
		"The cvc is not written here.",
		"The cookie jar is full today.",
		"The vault holds the papers today.",
		"The keychain holds the fob today.",
		"The combination opens the shed today.",
		"SONIOX_API_KEY=abc",
		"run `make gate` first",
		"The API key is on the fridge",
		strings.Repeat("plain words ", 40),
		"",
	} {
		if Boring(in) {
			t.Errorf("Boring let %q through", in)
		}
	}
	for _, in := range []string{"Kite trainer release", "KTR 2.14", "Ship to the Pippa pad?", "Hold for Tamsin", "Waiting on the Brindlemoor build.", "Wispr Flow", "Canticode", "Codex", "Pixel Fold", "The keyboard works today.", "Canticode ships tomorrow.", "Seedling grows in the window.", "What did the review say about the sketch yesterday?"} {
		if !Boring(in) {
			t.Errorf("Boring refused plain words %q", in)
		}
	}
}

func TestBoringRejectsTheUnstrippedReply(t *testing.T) {
	for _, in := range []string{
		"The layout is ready.\n~~~\nHiddenFence sits here\n~~~",
		"See ``password is swordfish`` please.",
		"The layout is ready.\ncurl \\\nHiddenFence sits here",
		"The api_key is fine today.",
		"The db_secret lives in the lab.",
		"AUTH_TOKEN is not a name.",
	} {
		if Boring(in) || ReplyProse(in) != "" {
			t.Errorf("accepted %q (%q)", in, ReplyProse(in))
		}
	}
	if got := ReplyProse("Nymetra confirmed the sketch."); got != "Nymetra confirmed the sketch." {
		t.Fatalf("plain reply: %q", got)
	}
	if VocabularyWord("staple") != "" || VocabularyWord("Nymetra") != "Nymetra" || VocabularyWord("The") != "" || VocabularyWord("Password") != "" {
		t.Fatal("vocabulary words were not limited to proper nouns")
	}
	for _, in := range []string{"Mail sam@home today.", "The label is ABCDEF today.", "Meet in room A1 today.", "git status now please", string([]byte{0xff})} {
		if Boring(in) {
			t.Errorf("Boring let %q through", in)
		}
	}
	for _, w := range []string{"This", "That", "Done", "Here", "Should", "Your", "Ab"} {
		if VocabularyWord(w) != "" {
			t.Errorf("VocabularyWord(%q) = %q", w, VocabularyWord(w))
		}
	}
	if NamesSecret("what is the wifi password?") != true || NamesSecret("the code is 1234") != true || NamesSecret("Ring me on 0412 345 678") != true {
		t.Fatal("a secret or a digit run was not named")
	}
	if NamesSecret("What did the review say about the sketch yesterday?") {
		t.Fatal("an ordinary question was named a secret")
	}
	if NamesSecret("wifiPassword") != true {
		t.Fatal("a camel-case secret was not named")
	}
}

func TestSonioxContextCapsReplyTerms(t *testing.T) {
	replies := make([]string, 400)
	for i := range replies {
		b := []byte("N" + strings.Repeat("a", 19))
		n := i
		for k := len(b) - 1; k >= 1; k-- {
			b[k] = byte('a' + n%26)
			n /= 26
		}
		replies[i] = string(b)
	}
	c := sonioxContextOf(Brief{Topic: "Title: short", Terms: []string{"Jevons"}, ReplyTerms: replies})
	if c == nil || len(c.Terms) < 50 || len(c.Terms) > 350 {
		n := 0
		if c != nil {
			n = len(c.Terms)
		}
		t.Fatalf("reply terms were not capped by the brief budget: %d", n)
	}
}

func TestNamesSecretRefusesUnreadableAndPrivateValues(t *testing.T) {
	for _, s := range []string{"\xff", "sk-" + strings.Repeat("a", 16), "４８２１", "1.2.3.4", "١ ２,3.۴"} {
		if !NamesSecret(s) {
			t.Errorf("NamesSecret(%q) = false", s)
		}
	}
	for _, s := range []string{"Meet at 1.2.3", strings.Repeat("ordinary question ", MaxPlainChars)} {
		if NamesSecret(s) {
			t.Error("ordinary text was refused")
		}
	}
}

func TestSplitPassLabel(t *testing.T) {
	for _, s := range []string{"pass: Huntertwo\nMore words", "pass\n: Huntertwo\nMore words", "pass\n: Huntertwo", "pass\r: Huntertwo", "pass:\nHuntertwo", "pass\u2003: Huntertwo"} {
		if Boring(s) {
			t.Errorf("allowed provider field %q", s)
		}
		if !NamesSecret(s) {
			t.Errorf("allowed reply to %q", s)
		}
	}
	if !Boring("The tests pass: all green") || NamesSecret("The tests pass: all green") {
		t.Error("refused ordinary prose")
	}
}
