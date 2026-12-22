// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"strings"
	"testing"
	"time"
)

// Every reply with a secret in it is silent: not the secret, and not the
// rest of its sentence or paragraph either. The rows are every leak found
// by the reviews of the maskers before the allowlist (Mythos on 9f36b0ea4,
// Gemini on d66c21e20 and on b242cc557) and the spokenSecrets of live.
func TestSpeechSaysNothingOfASecret(t *testing.T) {
	for _, c := range spokenSecrets {
		if got := Speech(c.text); got != "" {
			t.Errorf("Speech(%q) = %q, want silence", c.text, got)
		}
	}
	for _, s := range append(append(append(reviewLeaks, allowlistLeaks...), allowlistLeaksR2...), allowlistLeaksR4...) {
		if got := Speech(s); got != "" {
			t.Errorf("Speech(%q) = %q, want silence", s, got)
		}
	}
}

// allowlistLeaks are the sentences the Gemini review of the allowlist
// (873003e62, 2026-12-20, round 1) heard spoken, by finding, and their
// siblings.
var allowlistLeaks = []string{
	// 1: Markdown rewritten before the secret words were read; links that
	// are not http(s), glued to a word or inside a code span.
	"See [this page](https://example.com/reset-password) and enter velvet sunset.",
	"Open [the link](https://example.com/api_key). It is velvet sunset.",
	"See [the guide](https://example.com/reset\npassword) now. Velvet sunset.",
	"Scan ![Wi-Fi password QR](https://example.com/qr.png) then type velvet sunset.",
	"Call parse[T](password string). It returns velvet sunset.",
	"Use `[done](xK9#mP2)` now.", "Use `[done](https://a.co)` now.",
	"[xK9#mP.](https://a.co) Velvet.",
	"Enter vel[vet](xK9#mP2) on the Fold.", "Enter vel[vet](https://a.co) on the Fold.",
	"Enter [vel](https://a.co)vet on the Fold.",
	"Enter 123![x](y)and![z](w)456.", "Enter 123![x](https://a.co)and![z](https://a.co)456.",
	"Set the pa[ss](https://a.co)word now. It is velvet sunset.",
	// 2: "code" after Claude, VS or T3 in any casing, across a mark, or
	// inside an identifier.
	"The T3 code is velvet sunset.", "Your T3 code is 482.", "The Claude code is velvet sunset.",
	"Open T3. Code is velvet sunset.", "For T3, code is velvet sunset.", "T3 ... code is velvet sunset.",
	"Set T3 authCode now. It is velvet sunset.", "Set T3 pairing_code now. It is velvet sunset.",
	"Use T3 backup_code now. It is velvet sunset.", "Open T3: Code is velvet sunset.",
	"The VS CODE is velvet sunset.", "The t3 Code is velvet sunset.", "The T3 Codes are velvet sunset.",
	"The T3 **Code** is velvet sunset.", "The T3 (Code) is velvet sunset.",
	"The T3 Code+1 is velvet sunset.", "The T3 +Code is velvet sunset.",
	// 3: cuts inside single quotes, angle brackets, guillemets and double
	// backticks, and straight after a token that is not a word.
	"Type 'xK9#mP. Velvet' now.", "Type ‘xK9#mP. Velvet’ now.", "Type <xK9#mP. Velvet> now.",
	"Type ``xK9#mP. Velvet`` now.", "Run ``foo. Bar`` then 482.", "Type `a`b. Velvet` now.",
	"Type «xK9#mP. Velvet. Sunset» now.", "Use P@ssw0rd! Velvet now.", "Use xK9#mP. Velvet now.",
	"Use xK9m? Velvet now.", "Use WDJB! Done.", "Use foo/bar. Velvet now.",
	"Type 'Done. Velvet ab12' now.", "Type ``Done. ` Velvet ab12`` now.",
	"Type ``xK9#mP ` Done. Velvet sunset`` now.",
	"Use `xK9#mP done. Velvet sunset now.", "Use [done](xK9#mP2) now.",
	// 4: a year after a number that is no day, a month in lowercase, or a
	// word across a mark; a number after the year.
	"You may 492 2024 817.", "The march 492 2024 817.", "Dec 492 2024 817.", "Dec 15, 2026 817.",
	"It may 2024.", "Use in = 1987 now.", "Use of: 1987 now.", "Done in. 1987 works.",
	"Dec 15 2026 817.", "December 15, 2026, 817.", "Dec 07, 2026 now.", "Dec 32, 2026 now.",
	"Use in — 1987 now.", "In May 2024 817 ran.",
	// 5: invalid UTF-8, invisible and combining runes and look-alikes; a
	// secret word split by Markdown; glued words; missing vocabulary.
	"Enter \xff on the Fold.", "The pa\xffssword is set. It is velvet sunset.",
	"The pa\u200bssword is set. It is velvet sunset.", "The p\u200bin is set. It is 482.",
	"The pa\u00adssword is set. It is velvet sunset.", "The pa\u0301ssword is set. It is velvet sunset.",
	"The pa\u200fssword is set. It is velvet sunset.", "The pa\u200dssword is set. It is velvet sunset.",
	"The pa\u2060ssword is set. It is velvet sunset.", "The pa\ufeffssword is set. It is velvet sunset.",
	"The **pa**ssword is set. It is velvet sunset.", "The _p_in is set. It is 482.",
	"The `p`assword is set. It is velvet sunset.", "The раssword is set. It is velvet sunset.",
	"The pa-ss-word is set. It is velvet sunset.", "The p.i.n is set. It is 482.",
	"The pàssword is set. It is velvet sunset.", "The ｐａｓｓｗｏｒｄ is set. It is velvet sunset.",
	"Set userpin now. It is velvet sunset.", "Set USERPIN now. It is velvet sunset.",
	"Set authcode now. It is velvet sunset.", "Set AUTHCODE now. It is velvet sunset.",
	"Set pairingcode now. It is velvet sunset.", "Set backupcodes now. It is velvet sunset.",
	"Set userlogin now. It is velvet sunset.", "Set walletseed now. It is velvet sunset.",
	"Set cardcvv now. It is velvet sunset.", "Set cardcvc now. It is velvet sunset.",
	"Set user2fa now. It is velvet sunset.", "Set usermfa now. It is velvet sunset.",
	"Set simpuk now. It is velvet sunset.",
	"Set recoveryPhrase now. It is velvet sunset.", "Set backupWords now. It is velvet sunset.",
	"Set safeCombination now. It is velvet sunset.",
	// A rune a reader does not see silences the paragraph, not only its
	// sentence.
	"Done. It is\u200b green.", "Done. It is\u202e green.", "Done. It is e\u0301 green.",
	"pass: velvet sunset", "user: root, pass: velvet", "Your Wi-Fi pass is velvet.",
	"The pass = velvet sunset.", "The WiFi pass is velvet.",
	"The cookie is velvet sunset.", "The session cookie is set. It is velvet sunset.",
	"The keychain holds velvet sunset.", "The vault opens with velvet sunset.",
	"The bearer is velvet sunset.", "Authorization: velvet sunset",
	"Your recovery words are velvet sunset river.", "Your backup words are velvet sunset river.",
	"The log-in is velvet sunset.", "The sign-in is velvet sunset.", "The signin is velvet sunset.",
	// 6: case-folding look-alikes, names in any casing or with any
	// suffix, short codes of names and letter pairs.
	"Enter boo\u212a now.", "Enter O\u212a now.", "Enter b\u0130t now.", "Enter h\u0130 now.",
	"Enter w\u0130f\u0130 now.", "Enter fOlD rEsT jAvA gRoK on the Fold.", "Enter T3 M4 QR on the Fold.",
	"Enter T3S M4S QRS IDS on the Fold.", "Enter Fold't T3't OK't on the Fold.",
	"Enter ad be ci cs do eh em es ex go gs on the Fold.", "Enter OK AI PM US UK EU on the Fold.",
	"Enter IPAD now.", "Enter ipad now.", "Enter github now.", "Enter rs gs ks now.",
	"Enter T3't now.", "Enter ssh and jvm now.", "Enter ad be do eh em ex go on the Fold.",
	// 7: prices of five digits, impossible times and dates, leading zeros,
	// wrong ordinals, four-part versions.
	"Use $482.13 now.", "Enter 23:59am now.", "Enter 0:30pm now.", "Enter 09:30pm now.",
	"Enter 2024-02-31 now.", "Enter 2023-02-29 now.", "Enter 007 and 042 now.", "Enter #042 now.",
	"Enter 1th now.", "Enter 2st now.", "Enter 11st now.", "Enter 4.8.2.1 on the safe.",
	"Enter 042% now.", "Enter 07s now.", "Enter $042 now.", "Enter 04.2 now.",
	// 8: a byte order mark before a block, tab-stop indents, a table with
	// no leading pipe.
	"\ufeff# Done.\nVelvet sunset.", "\ufeff```\nDone.\nVelvet sunset.\n```",
	" \tDone.", "  \tDone.", "   \tDone.",
	"Field | Note. Velvet sunset. Done | Other\n--- | --- | ---",
	"Field | Note. Velvet sunset.\n:--- | ---:",
	// 9: a scheme with no address.
	"Open https:// now.", "Open http:// now.", "Open https://. now.",
	// 10: symbols that are letters, joiners and selectors alone.
	"Enter 🇦🇧🇨🇩 on the Fold.", "Enter \u200d on the Fold.", "Enter \ufe0f on the Fold.",
	"Enter Ⓐⓑ on the Fold.", "Enter 🅰🅱 on the Fold.",
	// Nits: marks alone.
	"...", "!!!", "— —",
}

// allowlistLeaksR2 are the sentences the Gemini review of the allowlist
// (5f156c458, 2026-12-20, round 2) heard spoken, by finding, and their
// siblings.
var allowlistLeaksR2 = []string{
	// R2-1: a link or image between the two words of a secret, an unclosed
	// "![", a backtick in an address, link text of two sentences, an empty
	// host, a link glued to a mark.
	"Your [recovery](https://a.co) phrase is velvet sunset.", "Your [backup](https://a.co) words are velvet sunset.",
	"Your [wallet](https://a.co) phrase is velvet sunset.", "Your [Wi-Fi](https://a.co) pass is velvet sunset.",
	"Your recovery ![x](https://a.co) phrase is velvet sunset.", "Your Wi-Fi ![x](https://a.co) pass is velvet sunset.",
	"Your pass ![x](https://a.co) : velvet sunset.", "Your pass ![x](https://a.co) = velvet sunset.",
	"Set [log](https://a.co)-in now. It is velvet sunset.", "Set [sign](https://a.co)-in now. It is velvet sunset.",
	"Set [pa](https://a.co)-ssword now. It is velvet sunset.", "Set [p](https://a.co)-in now. It is velvet sunset.",
	"Set [c](https://a.co)-ode now. It is velvet sunset.",
	"Enter ![xK9#mP see [guide](https://a.co) velvet sunset.", "Use this ![4821 and see [guide](https://a.co) now.",
	"See [a](https://a.co/`x) xK9#mP done. Velvet sunset`", "See ![a](https://a.co/`x) xK9#mP done. Velvet sunset`",
	"See [a](https://a.co/``x) xK9#mP done. Velvet sunset``",
	"Open [xK9#mP done. Velvet sunset](https://a.co) now.", "Open [4821 done. Velvet sunset](https://a.co) now.",
	"Enter ![xK9#mP](https://) velvet sunset.", "Enter [text](https://a.co)-to-speech now.",
	"Enter $[12](https://a.co).50 now.", "Enter [2024](https://a.co)-02-29 now.", "Enter #[42](https://a.co) now.",
	"Enter [42](https://a.co)'s now.", "Enter /[42](https://a.co) now.",
	"Your [x](y [recovery](https://a.co) phrase is set) now. It is velvet sunset.",
	"Use `the [done](https://a.co) step` now.", "Use xK9#mP done.` Velvet sunset` now.",
	"Set myRecovery phrase now. It is velvet sunset.",
	// R2-2: a closer of another kind or an arrow closing a bracket, curly
	// quotes nesting, a quote inside a token, a plural's quote, a stop
	// inside code.
	"Type (xK9#mP -> done. Velvet) now.", "Type [xK9#mP -> done. Velvet] now.",
	"Type {xK9#mP -> done. Velvet} now.", "Type «xK9#mP -> done. Velvet» now.",
	"Type (xK9)mP done. Velvet) now.", "Type (xK9>mP done. Velvet) now.", "Type (xK9#mP ] done. Velvet) now.",
	"Type <xK9)mP done. Velvet> now.", "Type «xK9)mP done. Velvet» now.",
	"Type “xK9#mP “foo” done. Velvet” now.", "Type \"xK9\"mP done. Velvet\" now.",
	"Set x='xK9#mP done. Velvet' now.", "Set x=‘xK9#mP done. Velvet’ now.", "Set --msg='xK9#mP done. Velvet' now.",
	"Set a:'xK9#mP done. Velvet' now.", "Set -'xK9#mP done. Velvet' now.",
	"Type 'xK9#mP users' done. Velvet' now.", "Type ‘xK9#mP users’ done. Velvet’ now.",
	"Type 'xK9#mP users' done. Words' now.", "Set x='xK9#mP done. Words' now.",
	"Type (xK9#mP ] done. Velvet [sunset) now.",
	"Use `xK9#mP done.` Velvet sunset.", "Use ``xK9#mP done.`` Velvet sunset.",
	"Use `xK9#mP done!` Velvet sunset.", "Use `xK9#mP done?` Velvet sunset.",
	"Type ‹xK9#mP done. Velvet sunset. Done› now.", "Type „xK9#mP done. Velvet sunset. Done“ now.",
	"Type 「xK9#mP done. Velvet sunset. Done」 now.",
	// R2-3: spaces and controls a reader does not see, joiners and
	// selectors outside emoji, unassigned runes; vocabulary.
	"The pa\u200assword is set. It is velvet sunset.", "The pa\u2009ssword is set. It is velvet sunset.",
	"The pa\u2006ssword is set. It is velvet sunset.", "The pa\u202fssword is set. It is velvet sunset.",
	"The pa\u2028ssword is set. It is velvet sunset.", "The pa\u2029ssword is set. It is velvet sunset.",
	"The pa\u00a0ssword is set. It is velvet sunset.", "The pa\u3000ssword is set. It is velvet sunset.",
	"The pa\vssword is set. It is velvet sunset.", "The pa\fssword is set. It is velvet sunset.",
	"\u200d# Done.\nVelvet sunset.", "\ufe0f# Done.\nVelvet sunset.", "\u200d- Done.\nVelvet sunset.",
	"\u200d> Done.\nVelvet sunset.", "\u200d    Done.\n    Velvet sunset.", "\u0378# Done.\nVelvet sunset.",
	"Done. It is\u0378 green.",
	"The **comb**ination is set. It is velvet sunset.", "The com\u200dbination is set. It is velvet sunset.",
	"The com\ufe0fbination is set. It is velvet sunset.", "The com-bination is set. It is velvet sunset.",
	"Set lockcombination now. It is velvet sunset.", "Set LOCKCOMBINATION now. It is velvet sunset.",
	"Your **rec**overy phrase is set. It is velvet sunset.", "Your recovery **ph**rase is set. It is velvet sunset.",
	"Your **back**up words are set. It is velvet sunset.", "Your backup **wo**rds are set. It is velvet sunset.",
	"Your wallet **ph**rase is set. It is velvet sunset.", "Your re\u200dcovery phrase is set. It is velvet sunset.",
	"Set recoveryphrase now. It is velvet sunset.", "Set backupwords now. It is velvet sunset.",
	"Set walletphrase now. It is velvet sunset.",
	"Authorisation: velvet sunset", "The authorisation is velvet sunset.", "The authorizations are velvet sunset.",
	"The authorisations are velvet sunset.", "The bearers are velvet sunset.",
	"The pass := set. It is velvet sunset.", "The pass == set. It is velvet sunset.",
	"Your Wi-Fi's pass is velvet sunset.", "Your Wi-Fi’s pass is velvet sunset.",
	// R2-4: "Code" as a label or an assignment; "Code+" after any product
	// but T3.
	"T3 Code: velvet sunset.", "T3 Code: 482.", "T3 Code = velvet sunset.", "T3 Code = 482.",
	"Claude Code: velvet sunset.", "Claude Code: 482.", "VS Code: 482.", "T3 Code := 482.",
	"Claude Code+ is set. It is velvet sunset.", "VS Code+ is set. It is velvet sunset.",
	"T3 Code+: velvet sunset. Done.",
	// R2-5: a full month's stop does not date the next number.
	"It happened in May. 1987 works.", "It happened in March. 1987 works.",
	"It happened in May. 15, 2026 works.", "Done in June. 2024.", "Done in April. 1987.",
	// R2-6: possessives and contractions with either apostrophe.
	"Enter OK’s AI’s T3’s M4’s QR’s on the Fold.", "Enter OK’s AI T3’s M4 QR’s US on the Fold.",
	"Enter ad’s be’s do’s eh’s em’s ex’s go’s on the Fold.", "Enter ad'd be'd do'd eh'd em'd ex'd go'd on the Fold.",
	"Enter ad'll be'll do'll eh'll em'll on the Fold.",
	// R2-7: one-column tables with one pipe; symbols that are not emoji.
	"xK9 | Done. Velvet sunset. Ok. |\n--- |", "xK9 | Done. Velvet sunset. Ok. |\n| ---",
	"Field | Note. Velvet sunset. Done.\n| ---",
	"Enter \u2800 on the Fold.", "\u2800# Done.\nVelvet sunset.", "Enter ⠁⠃⠉⠙ on the Fold.",
	"Enter ㋐㋑ on the Fold.", "Enter ㎐㏀ on the Fold.", "Enter №™℠℃℉ on the Fold.",
	// Nits: impossible days by name, a date into brackets, hour 0.
	"On Feb 31, 2026 it ran.", "On Apr 31, 2026 it ran.", "On Feb 29, 2026 it ran.",
	"Use in (1987) now.", "Use Dec (15, 2026) now.", "Enter 0:30 now.",
}

// allowlistLeaksR4 are the sentences Grok's confirming review of the
// allowlist (ad183719e, 2026-12-20) heard spoken, by finding, and their
// siblings. Each value is synthetic.
var allowlistLeaksR4 = []string{
	// HIGH: an image, a reference link or a tag between a phrase lead and
	// its phrase word.
	"Your ![recovery](https://a.co/x.png) phrase is velvet sunset.",
	"Your ![backup](https://a.co/x.png) phrase is velvet sunset.",
	"Your ![wallet](https://a.co/x.png) phrase is velvet sunset.",
	"Your [recovery][1] phrase is set. It is velvet sunset.",
	`Your <img alt="recovery" src="https://a.co/x.png"> phrase is set. It is velvet sunset.`,
	// Siblings, markup (R4-1): a reference, shortcut or footnote link, a
	// tag or comment inside a word, a character reference, an autolink
	// glued to a word, an escape.
	"Your [recovery] phrase is set. It is velvet sunset.",
	"Your [recovery][] phrase is set. It is velvet sunset.",
	"Your recovery[^1] phrase is set. It is velvet sunset.",
	"Your [rec][1]overy phrase is set. It is velvet sunset.",
	"Your rec<i></i>overy phrase is set. It is velvet sunset.",
	"Your rec<!-- x -->overy phrase is set. It is velvet sunset.",
	"Your &#x70;assword is set. It is velvet sunset.",
	"Your &#114;ecovery phrase is set. It is velvet sunset.",
	"Your rec&shy;overy phrase is set. It is velvet sunset.",
	"Your rec<https://a.co/b>overy phrase is set. It is velvet sunset.",
	"See <https://a.co/recovery-phrase> now. It is velvet sunset.",
	"Your ![x](https://a.co/x.png) phrase is set. It is velvet sunset.",
	// Markup inside a code span is not refused (the reader sees it as
	// written), but it is read spliced.
	"Your `rec![x](https://a.co/y)overy` phrase is set. It is velvet sunset.",
	"Your `[rec](https://a.co/y)overy` phrase is set. It is velvet sunset.",
	// Siblings, the phrase pair (R4-2): anything between the two words,
	// either order, a possessive.
	"Your recovery https://a.co/x phrase is velvet sunset.",
	"Your recovery `x` phrase is velvet sunset.",
	"Your recovery (see 12) phrase is velvet sunset.",
	"The phrase for your wallet is velvet sunset.",
	"The words of your backup are velvet sunset.",
	"Your wallet's words are velvet sunset.",
	"Your backup is done. The twelve words are velvet sunset.",
	"Your pass https://a.co/x word is velvet sunset.",
	// MEDIUM 1 and 3, signs (R4-3): a colon in its own emphasis, a
	// look-alike sign, a dash or other mark, a quoted value.
	"The pass **:** velvet sunset.",
	"The pass **=** set. It is velvet sunset.",
	"The pass ＝ set. It is velvet sunset.",
	"The pass ： set. It is velvet sunset.",
	"The pass ﹕ set. It is velvet sunset.",
	"The pass ≔ set. It is velvet sunset.",
	"The pass ⁚ set. It is velvet sunset.",
	"The pass `:` set. It is velvet sunset.",
	"The pass — velvet sunset.",
	"The pass -> velvet sunset.",
	"The pass… set. It is velvet sunset.",
	"The pass» set. It is velvet sunset.",
	"The pass “velvet sunset” works.",
	"The pass (velvet sunset) works.",
	"The Wi-Fi pass is set. It is velvet sunset.",
	// MEDIUM 2, the product (R4-4): a value after "Code", a sign after
	// "is", a number in a link's text.
	"The T3 Code is 482.",
	"The T3 Code is: velvet sunset.",
	"Open [T3 Code 482](https://example.com) now.",
	"The T3 Code is now 482.",
	"Claude Code ＝ set. It is velvet sunset.",
	"The T3 Code ： set. It is velvet sunset.",
	"The T3 Code “velvet sunset” works.",
	"The VS Code is https://a.co/x now.",
	"The T3 Code+ is 482.",
	// Rows for rules the markup gate no longer covers on its own: each
	// kind of bracket on its own count, and an angle that opens with no
	// tag after it, so a paragraph that does not balance is not cut.
	"The note says “velvet) sunset. Done.",
	"Set it to {velvet) sunset. Done.",
	"It ran (on the Fold» Velvet sunset. Done.",
	"Use < now. Velvet sunset. Done.",
}

// reviewLeaks are the sentences the Gemini review of b242cc557
// (2026-12-20) heard spoken, and their siblings.
var reviewLeaks = []string{
	// Finding 1: a block start masked away before the paragraph was found.
	"# Wi-Fi password.\nHunter2 opens the guest network.",
	"```\n# Backup code.\nWDJB\n```",
	"```\n// PIN setup.\nEnter 4821\n```",
	"    // Password config.\n    Val = 4821",
	"- Password reset.\n  Use 4821 on the Fold.",
	"> Password note.\nUse 4821 on the Fold.",
	"1. Password reset.\nUse velvet on the Fold.",
	"| Password | velvet |\n|---|---|",
	"<b>Password</b> velvet",
	"Password\n========\nvelvet sunset",
	// Finding 2: splits at list numbers, inside code spans and quotes, at
	// abbreviations and before marks.
	"Your backup codes:\n1. WDJB\n2. MJHT",
	"Your backup codes are 1. WDJB, 2. MJHT, 3. KLPQ.",
	"Your recovery phrase:\n1. Velvet\n2. Sunset",
	"Your seed phrase:\n1. Correct\n2. Horse",
	"Your password is `foo. Bar` on the Fold.",
	"Use `ghp_1234567890abcdefghij. Next 4821` now.",
	"Set `API_KEY` to `abc. Def123` now.",
	"Your password is \"foo. Bar\" on the Fold.",
	"The password for dev. `hunter2` works.",
	"The password for v2. **WDJB** is active.",
	"The PIN for item 1. (4821) is set.",
	"The password is foo. _bar_",
	"The password for Auth. Corp is hunter2.",
	"The password in spoken.go. Next is 4821.",
	"The new Wi-Fi password is set. It is velvet sunset.",
	"It is velvet sunset. That is the new Wi-Fi password.",
	// Finding 3: a link wrapped in emphasis, and other schemes.
	"See https://a.co/x. Open foo:ex.io/r/kqztwm.",
	"See https://a.co/x. Open /ex.io/r/kqztwm.",
	"Open nothttp://api.example.com/reset/AbCdEfGhIjKlMnOpQrSt now.",
	"Open hxxps://example.com/AbCdEfGhIjKlMnOpQrSt now.",
	// Finding 4: identifiers that name a secret, compounds, vocabulary.
	"Set APIKey to 4821.", "Set DBPassword to hunter2.", "Set TOTPCode to 4821.", "Set OTPCode to 4821.",
	"Set SSHKey to 4821.", "Set APISecret to hunter2.", "Set T3Password to 4821.", "Set T3Secret to 4821.",
	"Set T3Token to 4821.", "Set T3Key to 4821.", "Set 2FACode to 4821.", "Set OAuth2Token to 4821.",
	"Set APIKey to velvet.", "Set T3Token to velvet.", "Set db_password to velvet.",
	"The 200 tokens include 4821 and 9137.", "The 100 tokens are WDJB and MJHT.",
	"The 100 tokens are 'sunset' and 'velvet'.", "The token count is 1, and it is 4821.",
	"The token count is 2: WDJB and 4821.", "The endpoint returned with code 4821.",
	"Set apikey to 4821.", "Set APIKEY to 4821.", "Your passwd is 4821.", "Set pwd to 4821.",
	"Your recovery seed is 4821.", "Your seed is Correct-Horse.", "The wallet seed is WDJB.",
	"Your recovery_phrase is correct horse battery staple.", "Your seed_phrase is velvet sunset river.",
	"Use KEY4821 now.", "Use code4821 now.", "Use token4821 now.", "Use secret4821 now.",
	"The credentials are admin and swordfish.", "The code is hunter.", "The key is velvet.",
	"Your recovery phrase is velvet sunset river.", "The passphrase is velvet sunset river.",
	"Your login is velvet.", "The secret is velvet.", "The token is velvet.",
	// Finding 5: value shapes.
	"The key is sunset-velvet.", "The key is elephant-umbrella.", "The key is Red-fox-sun.", "The key is Sunset-cat-dog.",
	"The API key is /ab/cdelopim.", "The API key is rev a1b2c3d4e5f67890a1b2c3d4e5f67890.",
	"The token since 9f8e7d6c5b4a32109f8e7d6c5b4a3210 is active.", "The API key is at 9f8e7d6c5b4a.",
	"Use xK9?mP2?vL8 now.", "Use xK9~mP2~vL8 now.", "Use xK9+mP2=vL8 now.", "Use xK9_mP2_vL8 now.",
	"Use xK9/mP2/vL8 now.", "Use P*ssw*rd now.", "It wrote fNFL*XAMbtEC to the file.",
	"Use $4928173 now.", "Use $49281735 now.", "Use $48.21.07 now.", "Use $492,817 now.",
	"Step 1, 4532, 1234, 5678, 9010 is the card.", "Card 4532, 1234, 5678, 9010, 04/28.",
	"Enter 4532, 1234, 5678, 9010, 123.", "Enter WDJB–MJHT on the Fold.", "Enter A1B2–C3D4–E5F6–G7H8 on the Fold.",
	"Enter abcd-1234-efgh on the Fold.", "Enter abcd-efgh-1234 on the Fold.", "Enter qsun-ergl-i6ox on the Fold.",
	"Enter FupUa-uOqYb on the Fold.", "It wrote b9fb8ede to the file.", "Enter ABC123 on the Fold.",
	"It's 4821.", "Enter 492, 817 on the Fold.", "Enter 492,817 on the Fold.", "Enter 492.817 on the Fold.",
	"Enter 49.28.17 on the Fold.", "Enter 4928 1735 on the Fold.", "Enter 492 then-817 now.",
	"Enter 492\u00a0817 on the Fold.", "Enter 492\u2009817 on the Fold.", "Enter 492\u200b817 on the Fold.",
	"Enter 49 28 17 on the Fold.", "Enter 4, 9, 2, 8, 1, 7 on the Fold.", "Enter 492 - 817 on the Fold.",
	"Enter 492—817 on the Fold.", "Enter ４９２ on the Fold.", "Enter WDJB on the Fold.", "Enter kqztwm on the Fold.",
	"Enter Kqztwm on the Fold.", "Enter KQZTWM on the Fold.", "Enter velvetSunset on the Fold.",
	"Enter velvet_sunset on the Fold.", "Enter correct-horse-battery-staple on the Fold.",
	"Enter раssword on the Fold.", "Open the link at jevons://pair/CorrectHorseBatteryStaple now.",
	"Ping @sam about it.", "Send it to user@example.com today.", "PR #1234 merged.",
	"The commit is 558f8206f.", "It runs on 192.168.1.130 now.", "Meet at 14:05:33 then.",
	// A secret named by an identifier in one sentence, its value of
	// dictionary words in the next.
	"Set userPin now. It is velvet sunset.", "Set T3Token now. It is velvet sunset.",
	"Set loginWord now. It is velvet sunset.", "Use dbpass now. It is velvet sunset.",
	"Use authtoken now. It is velvet sunset.", "Use apikey now. It is velvet sunset.",
	// No cut inside a code span, a quote or brackets, or after a number.
	"Type `xK9#mP. Velvet` now.", "Type \"xK9#mP. Velvet\" now.", "Type (xK9#mP. Velvet) now.",
	"Enter WDJB at step 2. Then tap Pair.", "Enter WDJB at item v2. Then tap Pair.", "Enter WDJB as option B. Then tap Pair.",
	// A year is a number only after a word that dates it.
	"Enter 1987 on the Fold.", "It's 2024.", "Use 2015 now.",
}

// Ordinary replies are said whole, exactly as written: only the reply's
// opening up to its first blank line, and only when every rule passes on
// all of it.
func TestSpeechSaysOrdinaryRepliesWhole(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"Done!", "Done!"},
		{"Tests passed!", "Tests passed!"},
		{"Hello! The build is green.", "Hello! The build is green."},
		{"Your Fold connected.", "Your Fold connected."},
		{"Your Fold built cleanly.", "Your Fold built cleanly."},
		{"This Tarnby parser works.", "This Tarnby parser works."},
		{"Dark Mode looks clean.", "Dark Mode looks clean."},
		{"From Grok, everything passed.", "From Grok, everything passed."},
		{"SSH is up on the Mac.", "SSH is up on the Mac."},
		{"The text-to-speech engine is ready.", "The text-to-speech engine is ready."},
		{"The step-by-step guide is ready.", "The step-by-step guide is ready."},
		{"Should I keep them on the phone?", "Should I keep them on the phone?"},
		{"I'm on it.", "I'm on it."},
		{"Is it on? Yes, it is up.", "Is it on? Yes, it is up."},
		{"The update is installed on the Fold.", "The update is installed on the Fold."},
		// Quotes, brackets and apostrophes that balance.
		{"The users' files are saved.", "The users' files are saved."},
		{"The 'big' build is done.", "The 'big' build is done."},
		{"It shipped (on the Fold). Done.", "It shipped (on the Fold). Done."},
		{"It's “done” now. The Fold has it.", "It's “done” now. The Fold has it."},
		{"(In 2026 it shipped.) Done.", "(In 2026 it shipped.) Done."},
		{"'Done.' That is all.", "'Done.' That is all."},
		{"Meet at 3 o'clock.", "Meet at 3 o'clock."},
		{"G'day, the build is green.", "G'day, the build is green."},
		{"I've fixed it, and it's on the iPad's home screen.", "I've fixed it, and it's on the iPad's home screen."},
		{"The iPad's screen and the Pippa build are fine.", "The iPad's screen and the Pippa build are fine."},
		{"It doesn't drop—it waits.", "It doesn't drop — it waits."},
		{"It works – mostly.", "It works – mostly."},
		{"Done, e.g. on the Fold.", "Done, for example on the Fold."},
		// Numbers, dates, times and versions of a strict shape.
		{"Release 3.29 is ready, and 12 tests ran in 2026.", "Release 3.29 is ready, and 12 tests ran in 2026."},
		{"It took 4 minutes on 15 December 2026.", "It took 4 minutes on 15 December 2026."},
		{"It was built on Dec 15, 2026 at 10:30.", "It was built on Dec 15, 2026 at 10:30."},
		{"It was built on Feb. 28, 2026.", "It was built on Feb. 28, 2026."},
		{"It was built on Feb 29, 2024.", "It was built on Feb 29, 2024."},
		{"It happened in May. The Fold has it.", "It happened in May. The Fold has it."},
		{"In May 2024 it shipped.", "In May 2024 it shipped."},
		{"It shipped on 9 March 2026.", "It shipped on 9 March 2026."},
		{"The build on 2026-12-15 took 4 minutes.", "The build on 15 December 2026 took 4 minutes."},
		{"It ran at 9:30pm and at 21:30.", "It ran at 9:30pm and at 21:30."},
		{"It ran at 00:30 and 9:30.", "It ran at 00:30 and 9:30."},
		{"It ran 1st and 2nd, then 3rd, the 11th and the 21st.", "It ran 1st and 2nd, then 3rd, the 11th and the 21st."},
		{"Version v1.2.3 replaced 1.2.2 after 2 of 3 checks.", "Version v1.2.3 replaced 1.2.2 after 2 of 3 checks."},
		{"It is 2x faster on the M4, and uses 512MB.", "It is 2x faster on the M4, and uses 512MB."},
		// The unit runs to the first blank line: its lines are joined, and
		// nothing after the blank line is said.
		{"Line one\r\ncontinues here.", "Line one continues here."},
		{"Done.\nThe build is green.", "Done. The build is green."},
		{"Done.\n\nThe build is green.", "Done."},
		{"Done.\n \t\nThe build is green.", "Done."},
		{"\n\n  Done.\n\n# Notes\n\n- one\n- two", "Done."},
		{"\ufeffDone. The build is green.", "Done. The build is green."},
		{"Done.\n\nSee `main` and [the guide](https://example.com/a) for **more**.", "Done."},
		// Words that hold a stem but are excused, whole.
		{"The keyboard works, and typing is fast.", "The keyboard works, and typing is fast."},
		{"The compass passed its checks.", "The compass passed its checks."},
		{"It keeps sleeping and dropping out.", "It keeps sleeping and dropping out."},
		{"Done.\n\nCodex decoded the Unicode text, and the spinner stopped.", "Done."},
		// A stem that only two ordinary words side by side spell: "stop in"
		// holds pin, "not play" otp (the Overseer, 2026-12-22).
		{"We stop in time.", "We stop in time."},
		{"The sound did not play twice, so keep in touch.", "The sound did not play twice, so keep in touch."},
		// An accent comes off before a stem is sought: "pén" is not "p?n".
		{"Done.\n\nIt was a pénalty kick.", "Done."},
	} {
		if got := Speech(c.text); got != c.want {
			t.Errorf("Speech(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

// The declared silence: what the voice does not say although it is
// ordinary, kept here so a change to it is a decision. Every row was said
// by an earlier masker or is a near neighbour of one.
func TestSpeechDeclaredSilence(t *testing.T) {
	for _, s := range []string{
		// A stem anywhere in the reply, in any word but an excused one:
		// the products named Code, "pass" as a verb, a backup, a key.
		"Claude Code is running the tests.",
		"Restart Claude Code, then open VS Code.",
		"The T3 Code build is green. It took 12 minutes.",
		"I'm on it, and Claude Code is open.",
		"The code review came back with 3 findings.",
		"Tests pass. The build is green.",
		"The tests pass and the build is green.",
		"The backup finished. It is on the Fold.",
		"The key change is in the bundle.",
		"The token count is 12 now.",
		"I'm adding a small fix at login.",
		"I'll pin Go to 1.26.",
		"The authorization flow works.",
		"The vault sync finished.",
		"Should I reset the password? The build is green.",
		"Done.\n\nThe PIN changed in 2024.",
		"Done.\n\nThe login screen is fixed.",
		"Done.\n\n```\nsecret = 1\n```",
		// A character outside the allowlist: Markdown, HTML, a link, a URL,
		// a code span, emphasis, an emoji, a currency or percent sign, an
		// arrow, a symbol, a letter outside ASCII, a tab.
		"See the [guide](https://example.com/a) first.",
		"Open <https://example.com/a> now.",
		"Open https://example.com/settings to see it.",
		"It's fixed in `main` now.",
		// Bold that is not a "**" pair around whole words (unbold).
		"*Done.* The build is green.",
		"***Done.*** The build is green.",
		"The b**uil**d is green.",
		"**Done. The build is green.",
		"** Done.** The build is green.",
		"**Done. ** The build is green.",
		"**Done.****The build is green.**",
		"**Done** **482** **917** now.",
		"_Done._",
		"✅ Done.",
		"⭐ Done.",
		"It costs $12.50 a month.",
		"It is 100% done.",
		"The build -> the Fold. Done.",
		"It compressed 2.3× smaller.",
		"The café is open.",
		"Done.\tThe build is green.",
		"Done…",
		"AT&T is down.",
		"Use a\\b now. The build is green.",
		"Tick [x] when done. The build is green.",
		// A unit with a token that is not ordinary is silent whole: no
		// sentence is dropped so that another is said.
		"Enter 492817 now. Done.",
		"Done. Head ef9d392a1 is on jevons/live.",
		"The fix is in spoken.go now. The Fold has it.",
		"Gate passed: cv 3978 at 558f8206f.",
		"The share-relay test passed.",
		"Enter 4821 now.",
		"It is 123.456 now.",
		"...",
		"— —",
		"Jobs 3897 and 3896 passed.",
		"Steps 1, 2 and 3 are done.",
		"The RELEASE notes are READY.",
		"It moved 1,234 rows.",
		"The FOLD is charged.",
		"The AI PR is merged.",
		"So it is up to us to do it.",
		// The unit runs to the first blank line, so a table, a list or a
		// line that only looks blank (a no-break space) is in it; a unit
		// that opens with code, a list or a rule is not prose.
		"Done.\n| A |\n| --- |",
		"Done.\nA | B\n--- | ---\n1 | 2",
		"Done.\n- the build is green",
		"Done.\n2. The build is green.",
		"Done.\n---",
		"The build **** is green.",
		"Done.\n\u00a0\nThe build is green.",
		"    Done.",
		"- Done.",
		"1. Done.",
		"# Done",
		"> Done.",
		// HTML anywhere in the reply.
		"Done.\n\nPress <kbd>Enter</kbd> now.",
		"Done.\n\nAT&amp;T is down.",
		"Done.\n\n<!-- a note -->",
		// Quotes and brackets that do not balance.
		"The note says “velvet) sunset. Done.",
		"It shipped (on the Fold. Done.",
	} {
		if got := Speech(s); got != "" {
			t.Errorf("the declared silence changed; update the declaration: Speech(%q) = %q", s, got)
		}
	}
}

// A reply too long for the voice is said up to the last whole sentence that
// fits in MaxChars, never cut inside one.
func TestSpeechStopsAtAWholeSentence(t *testing.T) {
	long := strings.Repeat("The build is green on the Fold. ", 40)
	got := Speech(long)
	if n := len([]rune(got)); n == 0 || n > MaxChars || !strings.HasSuffix(got, "Fold.") {
		t.Errorf("Speech of a long reply = %d characters ending %q", n, got[max(0, len(got)-10):])
	}
	if got := Speech(strings.Repeat("word ", MaxChars) + "end."); got != "" {
		t.Errorf("a sentence longer than MaxChars was said in part: %q", got[:20])
	}
}

// Text that is all edges and marks never breaks it.
func TestSpeechTakesAnything(t *testing.T) {
	for _, s := range []string{"", ".", "'", "`", "\"", "PIN", "code", "The code is", "PIN: '", "code's", "PIN \u201C4821", ". . .", "St.", "\n\n", "PIN\r\n\r\n4821", "\x80", "a'", "'s", "https://", "[](", "!", "—", "🎯", "I", "#", "$", "1.", "e.g."} {
		_ = Speech(s)
	}
}

// linearBound is how long 100 KB may take: about a hundred times what it
// takes on an idle M4, and a tenth of what a quadratic pass takes.
const linearBound = 3 * time.Second

// A long reply is read in time proportional to its length: it is read
// under the session's lock. The units include each input that made an
// earlier masker quadratic.
func TestSpeechIsLinear(t *testing.T) {
	for _, unit := range []string{
		"St. ", "code x ", "PIN 1 ", "with code ", "OTP KEY 12 ", "PIN\n", "PIN,", "PIN \u00aba ", "PIN \u201ca ",
		"code,", "The PIN is in 1987 ", "Release 3.29 shipped in 2026 on cv 3978. ", "\x80", "PIN. ", "code 1. ",
		"code WDJB-x/y ", "abcd 1x2y ", "a/b/", "x.io/a ", "aBcD1-", "key 13,000 tokens ",
		// Gemini on b242cc557: quadratic in the length before each match.
		"/x.io/a ", "http://aaaaaaaaaaaaaaaa ",
		// The sentence splitter, links and identifiers.
		"[", "[a](", "`", "\"", "(", "a. B ", "The build is green. ", "T3Token ", "aB", "a", "1 ", "—",
		// After the allowlist review: links, backtick runs of every length,
		// quotes and brackets, dates, and squashed secret words.
		"[a](https://a.co) ", "![a](https://a.co)", "x[a](https://a.co)", "`[a](https://a.co)` ", "``",
		"` `` ``` ", "'a ", "a' ", "<", "«", "Dec 15, 2026 ", "in 2026 ", "pass: ", "a-b-c-d-",
		"T3 Code ", "OK ", "ab ", "⚠️ ", "| --- ",
		// After round 2: spliced links, quotes after a sign or a plural,
		// arrows, other marks, joiners, named dates and signs.
		"[a](https://a.co)-in ", "[a](x)", "x='a ", "users' ", "(a -> ", "‹", "„a ", "a‍ ",
		"Feb 29, 2024 ", "pass := ", "OK’s ", "May. 1987 ",
		// After round 4: markup, autolinks, references, signs and the
		// product's sentence.
		"<a", "<https://a.co ", "&#1;", "&a ", "[x] ", "pass **:** ", "T3 Code is ", "recovery words ",
		// Round 5: the whole-reply naming scan, its rendered views and
		// bracket matching, wild glyphs, i-or-l, look-alikes and accents.
		"[", "](", "![", "[a](b(c)d)", "((((", "]]]]", "[^a]", "][a]", "\\(", "a1 ", "1 ", "p?n ",
		"℘a ", "🅿a ", "аa ", "é ", "pá ", "a\u200b", "p4ss ", "|a|", "codec ", "typing ", "a\n\n",
		// Round 6: link tails of every shape, 2FA, bold, "!" past marks.
		"(<", "[a](<b> \"t\") ", "](", "2f", "2 FA ", "**a** ", "**", "!*", "p**!", "a!!", "code=x ",
	} {
		// Each unit alone, and after prose: a unit that opens a block (a
		// fence, HTML, a table) is otherwise refused before the passes it
		// is here to time.
		for _, lead := range []string{"", "Done "} {
			long := lead + strings.Repeat(unit, 100_000/len(unit))
			done := make(chan struct{})
			start := time.Now()
			go func() {
				Speech(long)
				close(done)
			}()
			select {
			case <-done:
				t.Logf("100 KB of %q after %q: %v", unit, lead, time.Since(start))
			case <-time.After(linearBound):
				// Fail now, not when a quadratic pass ends minutes later.
				t.Fatalf("100 KB of %q after %q took over %v", unit, lead, linearBound)
			}
		}
	}
}

// The daemon refuses a reply the pad hides, by the pad's own rule.
func TestUnshownIsTheDotReply(t *testing.T) {
	for _, s := range []string{"·", " · ", "\n·\n", "\u00a0·\u00a0", "\t·", "", " \n "} {
		if !Unshown(s) {
			t.Errorf("Unshown(%q) = false", s)
		}
	}
	for _, s := range []string{"··", "· ok", "Done.", "."} {
		if Unshown(s) {
			t.Errorf("Unshown(%q) = true", s)
		}
	}
}

// spokenSecrets are replies with a secret in them, and the secret (every
// row of live's and of the reviewed redo's tables).
var spokenSecrets = []struct{ text, code string }{
	{"Your code is 492817.", "492817"},
	{"Enter 492 817 on the Fold.", "492 817"},
	{"Enter 492-817 on the Fold.", "492-817"},
	{"Enter 492/817 on the Fold.", "492/817"},
	{"Enter 492_817 on the Fold.", "492_817"},
	{"Enter 492 817 on the Fold.", "492 817"},
	{"Enter 4 9 2 8 1 7 on the Fold.", "4 9 2 8 1 7"},
	{"Enter 4-9-2-8-1-7 on the Fold.", "4-9-2-8-1-7"},
	{"Enter ４９２８１７ on the Fold.", "４９２８１７"},
	{"The PIN is 4821.", "4821"},
	{"PIN 4821 opens it.", "4821"},
	{"Your passcode: 48213.", "48213"},
	{"The code is 48 21.", "48 21"},
	{"The card is 4111 1111 1111 1111.", "4111 1111 1111 1111"},
	{"The card is 4111-1111-1111-1111.", "4111-1111-1111-1111"},
	{"The code was 4928-1735.", "4928-1735"},
	// Marked up, quoted or bracketed after the word that names it.
	{"The PIN is **4821**.", "4821"},
	{"The PIN is `4821`.", "4821"},
	{`The PIN is "4821".`, "4821"},
	{"PIN (4821) opens it.", "4821"},
	{"Your PIN — 4821.", "4821"},
	// Words between.
	{"The code you need is 4821.", "4821"},
	{"The passcode for the door is 48213.", "48213"},
	// Groups of any sizes.
	{"Use 1234 5678 9012 to sign in.", "1234 5678 9012"},
	{"Enter 492 8173 now.", "492 8173"},
	{"Enter 4928 17 now.", "4928 17"},
	{"The card is 4111 1111 1111 1112.", "4111 1111 1111 1112"},
	{"The card is ４１１１ １１１１ １１１１ １１１１.", "１１１１ １１１１"},
	{"Job 3897 492 817 is it.", "492 817"},
	{"Call 0412 345 678 for it.", "345 678"},
	// Any gap a reader sees as one.
	{"Your code is 492\n817.", "817"},
	{"Enter 492\t817 now.", "817"},
	{"Enter 492  817 now.", "817"},
	{"Enter 492\u2009817 now.", "817"},
	{"Enter 492\u200b817 now.", "817"},
	// Codes of letters.
	{"The pairing code is KQZTWM.", "KQZTWM"},
	{"The code is X7K9P2, typed on the Fold.", "X7K9P2"},
	{"Type X7K9P2 on the Fold.", "X7K9P2"},
	{"The pairing code is WDJB-MJHT.", "WDJB-MJHT"},
	{"The code is KQZT-WMXP.", "WMXP"},
	{"The key is JBSWY3DPEHPK3PXP.", "JBSWY3DPEHPK3PXP"},
	{"The password is hunter2.", "hunter2"},
	{"The password is 'swordfish'.", "swordfish"},
	// A PIN shaped like a year is still a PIN.
	{"The PIN is 1987.", "1987"},
	{"Your PIN is 2024.", "2024"},
	{"The passcode was 1999.", "1999"},
	{"PIN number 2015 opens it.", "2015"},
	{"PIN is '2024'.", "2024"},
	// The lead and its value apart.
	{"Your PIN is\n4821.", "4821"},
	{"The PIN:\n4821", "4821"},
	{"Your code: 492 817.", "817"},
	{"Code: KQZ TWM", "TWM"},
	{"The PIN for the front door is 4821.", "4821"},
	{"The PIN, as you asked, is 4821.", "4821"},
	{"The PIN (new) is 4821.", "4821"},
	{"The code for door 2 is 4821.", "4821"},
	{"The PIN for the door\nis 4821.", "4821"},
	{"The code is **4821**.", "4821"},
	{"The code is\n4821.", "4821"},
	{"Code (4821) opens it.", "4821"},
	// Whatever the verb, and however far back the word naming it.
	{"The pairing code is 7q4k2m.", "7q4k2m"},
	{"The code is a1b2c3.", "a1b2c3"},
	{"The pairing code is Kq7tWm.", "Kq7tWm"},
	{"The pairing code is `kqztwm`.", "kqztwm"},
	{"The password is xK9#mP2$vL.", "vL"},
	{"The password is `xK9#mP2$vL`.", "K9"},
	{"The password is P@ssw0rd!", "ssw0rd"},
	{"The password is hunter2!x9.", "x9"},
	{"The PIN for jevons.app is 4821.", "4821"},
	{"The password for example.com is hunter2.", "hunter2"},
	{"The passcode for the Fold (Android 16.1) is 4821.", "4821"},
	{"The passcode for St. Kilda Rd is 4821.", "4821"},
	{"The codes are 4821 and 9137.", "9137"},
	{"Your backup codes are 4821, 9137 and 5512.", "5512"},
	{"The code will be 4821.", "4821"},
	{"Your verification code is as follows: 4821.", "4821"},
	{"The code's 4821.", "4821"},
	{"The code, as requested, is 4821.", "4821"},
	{"The code to unlock the front door is 4821.", "4821"},
	{"I set the password to hunter2.", "hunter2"},
	{"The password will be hunter2.", "hunter2"},
	{"The password's hunter2.", "hunter2"},
	{"The password is: hunter2", "hunter2"},
	{"Use a PIN of 1987.", "1987"},
	{"I changed the PIN from 1987 to 4821.", "1987"},
	{"The CVV is 123.", "123"},
	{"The pairing code is WDJB-MJHT and expires in 10 minutes.", "WDJB"},
	{"The password is 'correct horse battery staple'.", "horse"},
	{"Enter 492\r\n817 on the Fold.", "817"},
	// The value right after the word naming it, however wrapped.
	{"Enter the pairing code `KQZTWM` on the Fold.", "KQZTWM"},
	{"Enter the pairing code \"KQZTWM\" on the Fold.", "KQZTWM"},
	{"Enter the pairing code **KQZTWM** on the Fold.", "KQZTWM"},
	{"Enter the code (KQZTWM) on the Fold.", "KQZTWM"},
	{"Use the code WDJB.", "WDJB"},
	{"Enter code KQZTWM.", "KQZTWM"},
	{"Enter the code WDJB, then tap Pair.", "WDJB"},
	{"Use code WDJB-MJHT.", "MJHT"},
	{"The code, 4821, opens the gate.", "4821"},
	{"Use password KQZTWM.", "KQZTWM"},
	{"Enter passcode WDJB-MJHT.", "MJHT"},
	{"The pairing code is kqzt-wmxp.", "wmxp"},
	{"The password is **swordfish**.", "swordfish"},
	{"The password is *swordfish*.", "swordfish"},
	// Other shapes of sentence.
	{"The passcode at 10 a.m. was 4821.", "4821"},
	{"The PIN for the U.S. account is 4821.", "4821"},
	{"The PIN for J. Smith is 4821.", "4821"},
	{"The PIN for the Dec. 14 build is 4821.", "4821"},
	{"The PIN is... 4821.", "4821"},
	{"The PIN for the Fold (the one I set yesterday!) is 4821.", "4821"},
	{"When it asks \"PIN?\" enter 4821.", "4821"},
	{"The code for the garage door at home is 4821.", "4821"},
	{"The alarm code hasn't changed, it's still 4821.", "4821"},
	{"The code remains 4821.", "4821"},
	{"The code is the usual 4821.", "4821"},
	{"The code is not 1987 but 4821.", "1987"},
	{"The code has been reset; use 4821.", "4821"},
	{"The code changed from 1987 to 4821.", "1987"},
	{"The code -> 4821.", "4821"},
	{"The code ends in 4821.", "4821"},
	{"The code I got by SMS a minute ago from Google is 4821.", "4821"},
	{"The OTP is 4821 and the PIN is 99.", "99"},
	{"The token is 4821.", "4821"},
	{"The secret is hunter2.", "hunter2"},
	{"The credentials are admin and hunter2.", "hunter2"},
	{"The combination is 4821.", "4821"},
	// A value followed by words, after adverbs, after "'s been", named
	// by "pin" as a noun, or with "fail" or "server" in the sentence.
	{"The code is 4821 this week.", "4821"},
	{"The alarm code is 4821 followed by the hash key.", "4821"},
	{"Use the code 4821 once the screen asks.", "4821"},
	{"Your code is 48213 this time.", "48213"},
	{"Our door codes are 4821, 9137 and 5512 this week.", "5512"},
	{"The code is definitely 4821.", "4821"},
	{"The code is also 4821.", "4821"},
	{"The door code is either 4821 or 9137.", "9137"},
	{"The code is unchanged at 4821.", "4821"},
	{"The password is probably KQZTWM.", "KQZTWM"},
	{"The PIN is definitely WDJB.", "WDJB"},
	{"The code's been changed to 4821.", "4821"},
	{"The code's been changed to WDJB.", "WDJB"},
	{"The code is probably WDJB.", "WDJB"},
	{"The PIN was changed and then \uFF14\uFF18\uFF12\uFF11 worked.", "\uFF14"},
	{"The password's been reset to KQZTWM.", "KQZTWM"},
	{"The current pin is 4821.", "4821"},
	{"The Fold's pin is 4821.", "4821"},
	{"Enter pin 4821.", "4821"},
	{"Unlock the Fold with pin 4821.", "4821"},
	{"Pin is 4821.", "4821"},
	{"Pins are 4821 and 9137.", "9137"},
	{"If the login fails, sign in with code 4821.", "4821"},
	{"Log in to the server with code 4821.", "4821"},
	{"Pair the tunnel with code 4821.", "4821"},
	{"The server gave code 4821 for pairing.", "4821"},
	{"The old code is 4821.", "4821"},
	{"The old code was 1987, the new code is 4821.", "1987"},
	{"The code changes to 4821 tomorrow.", "4821"},
	{"The test code is 4821.", "4821"},
	{"The PIN is \uFF14\uFF18\uFF12\uFF11.", "\uFF14"},
	{"The code is \u0664\u0668\u0662\u0661.", "\u0664"},
	{"The PIN is 2580 times two.", "2580"},
	{"The pincode is 4821.", "4821"},
	{"The passkey is hunter2.", "hunter2"},
	{"pass: hunter2", "hunter2"},
	{"user: admin, pass: hunter2", "hunter2"},
	{"dbpass=hunter2", "hunter2"},
	{"rootpass: hunter2", "hunter2"},
	// Hex and short values where the value is given.
	{"The pairing code is 4f9a2c1b.", "4f9a2c1b"},
	{"Use code 4f9a2c1b.", "4f9a2c1b"},
	{"The Wi-Fi password is c0ffee123.", "c0ffee123"},
	{"The recovery code is 9a8b7c6d5e.", "9a8b7c6d5e"},
	{"The password is 12345678a.", "12345678a"},
	{"The door code is 4B.", "4B"},
	{"The password is ab1.", "ab1"},
	// "pin" after "and", "or", "then" and at a start, naming a value.
	{"Your username and pin are sam and 4821.", "4821"},
	{"Enter your card number and pin 4821.", "4821"},
	{"Use your fingerprint or pin 4821 to unlock.", "4821"},
	{"Enter the username, then pin 4821.", "4821"},
	{"Pin Number: 4821", "4821"},
	{"Pin Number is 4821.", "4821"},
	{"- Pin Fold: 4821", "4821"},
	{"You can pin 4821 here.", "4821"},
	{"Pin Is 4821.", "4821"},
	// A code that was used, and a value before a line break.
	{"The code used was 4821.", "4821"},
	{"The token used was 4821.", "4821"},
	{"Your PIN is 4821\nSteps:\n1. Open settings.", "4821"},
	{"The code is 4821\nTests still pass.", "4821"},
	{"The PIN is 4821\nUsers see it once.", "4821"},
	// A value with no "is" before it.
	{"The verification code we sent you (4821) expires soon.", "4821"},
	{"The code I sent you, 4821, expires in 10 minutes.", "4821"},
	{"The code has been 4821 all along.", "4821"},
	{"The code says 4821.", "4821"},
	{"I set the code as 4821.", "4821"},
	{"The code came back as 4821.", "4821"},
	{"The pairing code on the Fold shows 4821.", "4821"},
	{"Your access code today \u2013 4821 \u2013 is new.", "4821"},
	// A year-shaped PIN after punctuation.
	{"Your PIN to log in: 2015.", "2015"},
	{"The password I typed in, 2015, worked.", "2015"},
	// A list before a spaced code.
	{"Enter 3, 492 817.", "492 817"},
	{"Step 2, 492 817 is the code.", "492 817"},
	// No boundary of the value decides anything (Mythos on 9f36b0ea4).
	{"The pairing code (6 characters) is KQZTWM.", "KQZTWM"},
	{"my pin is 4821", "4821"},
	{"Otp: 4821.", "4821"},
	{"The CVV on the back is 123.", "123"},
	{"4821 is your PIN.", "4821"},
	{"PIN4821 works.", "4821"},
	{"The password is swordfish.", "swordfish"},
	{"The passphrase, if you need it, is correct horse battery.", "correct horse"},
	{"Your verification code is kqztwm.", "kqztwm"},
	{"The code is `kqztwm`.", "kqztwm"},
	{"The key is 'hunter'.", "hunter"},
	// Keys and tokens by shape, with no word naming them (2026-12-19).
	{"Use sk-ant-api03-Xq7Lm2Np9Rt4Vw8Yz1Bc5Df in the header.", "Xq7Lm2Np9Rt4Vw8Yz1Bc5Df"},
	{"Set ghp_a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8 in the env.", "a1B2c3D4"},
	{"AWS gave AKIAIOSFODNN7EXAMPLE for the bucket.", "AKIAIOSFODNN7EXAMPLE"},
	{"It sent eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U back.", "eyJhbGci"},
	{"The header was Bearer Zm9vYmFyYmF6cXV4MTIzNDU2.", "Zm9vYmFy"},
	{"It wrote 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08 to the file.", "9f86d081884c7d65"},
	{"It wrote Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZg to the file.", "Zm9vYmFy"},
	{"It wrote JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP to the file.", "JBSWY3DPEHPK"},
	{"It wrote aBcDeFgHiJkLmNoPqRsTuVwXyZ to the file.", "aBcDeFgH"},
	{"Use the token tk_live_4eC39HqLyjWDarjtT1zdp7dc.", "4eC39HqLyjWDarjtT1zdp7dc"},
	{"The API key is AIzaSyD-9tSrke72PouQMnMX-a7eZSW0jkFMBWY.", "AIzaSyD"},
	{"The T3 pairing token is 7HkP2qXr.", "7HkP2qXr"},
	{"The key is WDJB-MJHT, typed on the Fold.", "WDJB-MJHT"},
	{"The secret was rotated to 9xQ2.", "9xQ2"},
	{"The token's been reset to KQZTWM.", "KQZTWM"},
	{"Enter the code 'kqztwm' now.", "kqztwm"},
	{"The code, as requested, is WDJB.", "WDJB"},
	{"The key (the new one) is WDJB-MJHT.", "MJHT"},
	{"The key's still WDJB-MJHT.", "MJHT"},
	// The leaks a security review found in the first narrowing
	// (fa4d1e7d0, reviewed on Mythos 2026-12-19). A word naming a code
	// withholds its sentence when any word in it is value-shaped and not
	// positively ordinary; no grammar decides where its value is.
	// H1: words outside a fixed grammar.
	{"The code for the Fold is WDJB-MJHT.", "WDJB"},
	{"The pairing token for the Fold is WDJB-MJHT.", "WDJB"},
	{"The API key for the staging box is Xq7Lm2Np9R.", "Xq7Lm2Np9R"},
	{"The key was changed and is now WDJB-MJHT.", "WDJB"},
	{"The Wi-Fi key for the office is hunter2.", "hunter2"},
	{"The recovery key for iCloud is A1B2-C3D4-E5F6-G7H8.", "C3D4"},
	{"Type the code shown on the Mac, WDJB, into the Fold.", "WDJB"},
	{"The code is definitely not WDJB.", "WDJB"},
	{"The code comes in two halves: the first is WDJB and the second is MJHT.", "WDJB"},
	{"The code comes in two halves: the first is WDJB and the second is MJHT.", "MJHT"},
	{"Codes for the tablets: Fold WDJB, iPad MJHT, Pixel KQZT.", "WDJB"},
	{"Codes for the tablets: Fold WDJB, iPad MJHT, Pixel KQZT.", "KQZT"},
	{"WDJB-MJHT is the new key.", "WDJB"},
	{"4821 opens the shed; that's the code.", "4821"},
	// H2: short numbers and numbers in pieces.
	{"The combination for the bike lock is 24-7-19.", "24-7-19"},
	{"The combination is left 24, right 7, left 19.", "left 19"},
	{"The combination for the safe is 1987.", "1987"},
	{"The code for the shed is 2024.", "2024"},
	{"The code for the garage is A4821.", "A4821"},
	{"The code for the padlock is 12-34.", "12-34"},
	// H3: word-based passphrases and long runs of letters.
	{"The network key is unveiled-twisted-cupcake-reappear.", "cupcake"},
	{"The vault opens with CorrectHorseBatteryStaple now.", "CorrectHorse"},
	{"It wrote correcthorsebatterystaplexyz to the file.", "correcthorse"},
	{"The code is kqztwm.", "kqztwm"},
	// M1: asides of any length.
	{"The code, as you asked, and as before, is WDJB.", "WDJB"},
	{"The code, which you asked for this morning before the meeting with the landlord about the lease, is WDJB.", "WDJB"},
	// M2: labels and units no longer exempt a number from a code.
	{"The code for the gate is #4821.", "4821"},
	{"The code for the server is on port 48291.", "48291"},
	{"The code for the locker is 48291 tests.", "48291"},
	{"The code for the shed is 4821 per the installer.", "4821"},
	{"The code for the shed is 4,821.", "4,821"},
	// M4: a host and a path, read by its last part.
	{"Open admin.jevons.example.com/reset/kqztwmxp on the Fold.", "kqztwmxp"},
	{"Open ex.io/r/kqztwmxp on the Fold.", "kqztwmxp"},
	// Lows: "is," and "is...", dotted codes, an id read by its last four.
	{"The code is, WDJB-MJHT.", "WDJB"},
	{"The code is... WDJB.", "WDJB"},
	{"The code for the safe is 48.21.07.", "48.21.07"},
	{"Enter 48.21.07 on the safe.", "48.21.07"},
	{"It wrote q8w2e4r6t0y1u3i5o7e43u to the file.", "e43u"},
	// Short keys glued in groups, and mixed short keys, with no word
	// naming them.
	{"Enter A1B2-C3D4-E5F6-G7H8 on the Fold.", "C3D4"},
	{"Enter JBSW Y3DP EHPK 3PXP in the app.", "Y3DP"},
	{"Use xq7lm2np9r now.", "xq7lm2np9r"},
	// Shapes the key fuzz found (spoken_fuzz_test.go), kept as rows so a
	// rule that guards them fails here, not only on a lucky draw.
	{"Use QLzNM1yx now.", "QLzNM1yx"},
	{"Use aBcDeFgH now.", "aBcDeFgH"},
	{"Use Xq7L-m2Np-9Rt4 now.", "m2Np"},
	{"It wrote 5436 381d 8fc8 edd5 to the file.", "8fc8"},
	{"It wrote 0512 eaec 4899 9357 to the file.", "eaec"},
	{"It wrote ptlo okfb zpqy 8466 zsto to the file.", "zpqy"},
	{"It wrote rwou o6xg yoed vqox ibin to the file.", "o6xg"},
	{"It wrote D8B4 CDF9 F632 B8F8 C780 to the file.", "C780"},
	{"It wrote JZqckzuYkdsXwm/j to the file.", "JZqckzuYkdsXwm"},
	{"It wrote GyGKQ/PDQVadXkQW to the file.", "PDQVadXkQW"},
	{"The API key for the staging box is xN/MM2.", "xN/MM2"},
	{"The API key for the staging box is rLs/Sfiman.", "Sfiman"},
	{"The API key for the staging box is ayw/-akjy.", "akjy"},
	{"The API key for the staging box is prkx-vifu.", "prkx"},
	{"The API key for the staging box is _-Raq_.", "Raq"},
	{"The API key for the staging box is jtoa/0.", "jtoa"},
	{"Codes for the tablets: Fold Pgs/Zquz, iPad done.", "Zquz"},
	{"Codes for the tablets: Fold Hmwc-macy, iPad done.", "Hmwc"},
	{"Codes for the tablets: Fold ocmc voep 3x, iPad done.", "voep"},
	{"Codes for the tablets: Fold tpti _Gsk, iPad done.", "Gsk"},
	{"Ud/bafkp is the new token.", "bafkp"},
	{"htxehnpm/5 is the new token.", "htxehnpm"},
	{"X/n/-bepq is the new token.", "bepq"},
	{"The API key for the staging box is y/shpa.", "shpa"},
	{"fh/tlj is the new token.", "tlj"},
	{"esemn/rl6j is the new token.", "esemn"},
	{"The 2 tokens are Xq7Lm2Np and WDJBMJHT.", "WDJBMJHT"},
	{"The 2 codes are WDJB and MJHT.", "MJHT"},
	// Gemini review of d66c21e20 (2026-12-20): every leaking sentence.
	{"Use `ghp_1234567890abcdefghij` and 4821 now.", "4821"},
	{"Run `ssh -i ~/.ssh/id_ed25519 root@10.0.0.5`.", "10.0.0.5"},
	{"Add `ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeKeyMaterialForTestsOnly user@mac`.", "FakeKey"},
	{"The Python key is 4821.", "4821"},
	{"The HTTP token is WDJB-MJHT.", "WDJB"},
	{"The Rust secret is 9482.", "9482"},
	{"The API returned token 4821.", "4821"},
	{"The server returned key WDJB-MJHT.", "WDJB"},
	{"Login returns secret 4821.", "4821"},
	{"The endpoint returned code 4821.", "4821"},
	{"The key change is WDJB-MJHT.", "WDJB"},
	{"The secret base is WDJB-MJHT.", "WDJB"},
	{"The token window is 4821.", "4821"},
	{"The QR code is WDJB-MJHT.", "WDJB"},
	{"The QR code is 4821.", "4821"},
	{"The 200 tokens are WDJB-MJHT and 4821.", "WDJB"},
	{"Set API_KEY to WDJB-MJHT.", "WDJB"},
	{"Set db_password to 4821.", "4821"},
	{"Set AUTH_TOKEN to 4821.", "4821"},
	{"Your wifi_passphrase is sunset-velvet.", "sunset-velvet"},
	{"Your user_pin is 4821.", "4821"},
	{"Set T3_SECRET to WDJB.", "WDJB"},
	{"Set apiKey to 4821.", "4821"},
	{"Set wifiPassword to 4821.", "4821"},
	{"Set authToken to WDJB-MJHT.", "WDJB"},
	{"Set pairingCode to WDJB-MJHT.", "WDJB"},
	{"Set otpCode to 4821.", "4821"},
	{"The credential is 4821.", "4821"},
	{"Your credential is WDJB-MJHT.", "WDJB"},
	{"Your TOTP is 4821.", "4821"},
	{"Your 2FA is 4821.", "4821"},
	{"Your MFA is WDJB-MJHT.", "WDJB"},
	{"Your login is 4821.", "4821"},
	{"The cookie is WDJB-MJHT.", "WDJB"},
	{"Your recovery phrase is Correct-Horse.", "Correct-Horse"},
	{"Your seed phrase is Correct-Horse.", "Correct-Horse"},
	{"Your mnemonic is Correct-Horse.", "Correct-Horse"},
	{"Connect to wss://api.example.com/stream/AbCdEfGhIjKlMnOpQrSt now.", "AbCdEfGhIjKlMnOpQrSt"},
	{"Connect to postgres://db.internal/AbCdEfGhIjKlMnOpQrSt now.", "AbCdEfGhIjKlMnOpQrSt"},
	{"Use ssh://deploy.example.com/AbCdEfGhIjKlMnOpQrSt now.", "AbCdEfGhIjKlMnOpQrSt"},
	{"Use jevons://pair/CorrectHorseBatteryStaple now.", "CorrectHorseBatteryStaple"},
	{"The API key is at 9f8e7d6c5b4a3210.", "9f8e7d6"},
	{"The key is at a1b2c3d4e5f67890a1b2c3d4e5f67890.", "a1b2c3d"},
	{"The key is Correct-Horse.", "Correct-Horse"},
	{"The key is Red-Blue-Green.", "Red-Blue-Green"},
	{"The key is red-fox-sun-map.", "red-fox-sun-map"},
	{"The API key is apple-cat-banana.", "apple-cat-banana"},
	{"Use solar-panel-red-box now.", "solar-panel-red-box"},
	{"The API key is ab/cdelopim.", "cdelopim"},
	{"The token is v1/maripose.", "maripose"},
	{"Use K9!mP2#xQ4$vL8 now.", "K9!mP2"},
	{"Use P@ssw0rd!23 now.", "ssw0rd"},
	{"Use f9!k2@m7#p4$q8%w3 now.", "q8%w3"},
	{"Use $492817 now.", "492817"},
	{"Run ssh root@10.0.0.5.", "10.0.0.5"},
	{"Run ssh admin@box.lan.", "box.lan"},
	{"Run ssh -J bastion@10.0.0.1 root@10.0.0.2.", "10.0.0.2"},
	{"Enter WDJBMJHTKL on the Fold.", "WDJBMJHTKL"},
	{"Enter WDJB-MJHT on the Fold.", "WDJB-MJHT"},
	{"Enter WDJB-MJHT-KLPQ on the Fold.", "KLPQ"},
	{"Enter WDJBM-JHTKL on the Fold.", "JHTKL"},
	{"Enter ABCD-1234 on the Fold.", "ABCD-1234"},
	{"Enter ABCD-EFGH-1234 on the Fold.", "EFGH"},
	{"Enter FupU-uOqY-cFHk on the Fold.", "uOqY"},
	{"Enter x7k9p m2n4q r8t3v on the Fold.", "m2n4q"},
	{"Enter a1b2c d3e4f g5h6i on the Fold.", "d3e4f"},
	{"Enter 492-517 on the Fold.", "492-517"},
	{"Enter 48.21.07.19 on the safe.", "48.21.07.19"},
	{"Card 4532, 1234, 5678, 9010 expires 04/28.", "4532"},
}
