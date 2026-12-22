#!/usr/bin/env python3
# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Mutation check for what a speech provider is told (recognition.go,
credential.go), and for what a device's credentials can take: the keys it
holds and the dictation allowance they hold (credential.go, warm.go).

The rule: only text the system authored, or vetted as boring, ever leaves
for a provider; free-form owner or agent text never does. Each mutation
below breaks that rule, or the wiring that carries the brief to a
provider, in a copy of HEAD; the Go tests must fail for every one. The
security review of 2026-12-14 found eight such mutations that passed.

Usage: scripts/context_mutations.py   (from the repo; tests HEAD, so commit first)

The checks are independent. Each one gets its own copy of the tree and
they run together. The build cache and temporary files are private to
this run, under the scratch task directory, and are removed when it
ends. One check deadlocks the caller that already holds the session
lock and waits out the test timeout; the other copies overlap that wait.
A change under padmod/bundle is checked by the pad tests that hold that
file (PAD_SUITES). The Go packages are not rebuilt for those.

Exits 0 when the unmutated copy passes and every mutation is caught; 1
otherwise, naming the mutation that survived or no longer applies.
"""

import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor

PACKAGES = ["./service", "./voice"]

# name, file under internal/, text to find (exactly once), replacement.
MUTATIONS = [
    ("detail-sent", "service/recognition.go",
     '{"ask", "Question: "},',
     '{"ask", "Question: "}, {"detail", "Detail: "},'),
    ("relay-wiring", "service/http.go",
     "\t\t\tnext.session = l\n", ""),
    ("store-brief", "service/http.go",
     "\t\tdefer l.storeBrief()\n", ""),
    ("lab-selected", "service/topics.go",
     "\t\t\tl.labSelected = r.Text(0)\n", ""),
    ("lab-grant-nil", "service/lab.go",
     'live.grant(r.Context(), "lab", &req, words, chosen, l)',
     'live.grant(r.Context(), "lab", &req, words, chosen, nil)'),
    ("lab-context-nil", "service/lab.go",
     "sendStart(w, live.briefFor(l))",
     "sendStart(w, live.briefFor(nil))"),
    ("soniox-open-drops-context", "voice/soniox.go",
     "start, err := json.Marshal(sonioxStartFor(brief))\n\tif err == nil {",
     "start, err := json.Marshal(sonioxStartFor(Brief{Terms: brief.Terms}))\n\tif err == nil {"),
    ("soniox-grant-drops-context", "voice/grant.go",
     "sonioxStartFor(args.Brief)",
     "sonioxStartFor(Brief{Terms: args.Brief.Terms})"),
    ("no-net-on-the-way-out", "voice/soniox.go",
     "return MaskSecrets(s) == s // guard:no-net-on-the-way-out",
     "return true // guard:no-net-on-the-way-out"),
    ("topic-unvetted", "service/recognition.go",
     "\t\tif !voice.Boring(s) {\n\t\t\treturn \"\"\n\t\t}",
     "\t\tif s == \"\" {\n\t\t\treturn \"\"\n\t\t}"),
    ("terms-unvetted", "service/recognition.go",
     "!(authoredTerms()[t] || voice.Boring(t))",
     "false"),
    ("owner-words-back", "service/recognition.go",
     "\tb := l.dictationBrief(terms, topic)\n",
     "\tb := l.dictationBrief(terms, topic)\n\tfor _, m := range l.messages {\n"
     "\t\tif s, _ := m[\"text\"].(string); m[\"from\"] == \"owner\" {\n"
     "\t\t\tb.Topic += \"\\n\" + s\n\t\t}\n\t}\n"),
    ("brief-under-lock", "service/recognition.go",
     "\tif l != nil {\n\t\tbase = l.brief.Load()\n",
     "\tif l != nil {\n\t\tl.mu.Lock()\n\t\tdefer l.mu.Unlock()\n\t\tbase = l.brief.Load()\n"),
    ("context-unpaced", "service/credential.go",
     '\tif !s.grants.take(dev.ID, "context") {',
     '\tif false {'),
    ("relay-unpaced", "service/voice.go",
     "90 * time.Millisecond * time.Duration(n)", "0 * time.Millisecond * time.Duration(n)"),
    ("relay-skip-replay", "service/voice.go",
     "for _, pcm := range s.replay {", "for _, pcm := range s.replay[:0] {"),
    ("relay-append-replay", "service/voice.go",
     's.text, s.tokens, s.replay = "", nil, nil', 's.tokens, s.replay = nil, nil'),
    # The dictation allowance and the keys a device holds (rounds 5 and 6):
    # what a stolen pad token can take, whatever its host reports.
    ("key-cap-removed", "service/credential.go",
     "} else if live >= maxLiveKeys {",
     "} else if false {"),
    ("key-cap-trusts-reports", "service/credential.go",
     "\t\tdelete(u.Grants, r.Grant)\n",
     "\t\tdelete(u.Grants, r.Grant)\n\t\tdelete(u.Keys, r.Grant)\n"),
    ("key-life-short", "service/credential.go",
     "const keyLife = voice.GrantOpenWindow + maxDictationSeconds*time.Second",
     "const keyLife = maxDictationSeconds * time.Second / 2"),
    ("warm-start-stale", "service/credential.go",
     "g.ID, g.Body, g.Warm = id, start, true",
     "g.ID, g.Warm = id, true\n\t\t\t\t_ = start"),
    ("warm-key-twice", "service/warm.go",
     "\tdelete(w.keys, device)\n", ""),
    # Settling is written once by a write, never on a read; grants made ahead with no hold are waived.
    ("legacy-charged", "service/server.go",
     "\t\tif h.Held.IsZero() {\n\t\t\tif u.Waived == nil {",
     "\t\tif h.Held.IsZero() {\n\t\t\tu.Samples += h.Seconds * voice.SampleRate\n\t\t\tif u.Waived == nil {"),
    ("settled-on-read", "service/server.go",
     "\t// once, by the next write (settle), never on a read.\n\treturn u, nil",
     "\t// once, by the next write (settle), never on a read.\n\tfor _, n := range u.settle(now) {\n\t\tlog.Print(n)\n\t}\n\treturn u, nil"),
    ("waiver-unrecorded", "service/server.go",
     "\t\t\tu.Waived[id] = waivedGrant{", "\t\t\t_ = waivedGrant{"),
    ("logged-before-save", "service/server.go",
     "\tnotes := u.settle(now)\n\tif err := save(s.usagePath(), u); err != nil {",
     "\tnotes := u.settle(now)\n\tfor _, n := range notes {\n\t\tlog.Print(n)\n\t}\n\tnotes = nil\n\tif err := save(s.usagePath(), u); err != nil {"),
    ("waivers-never-pruned", "service/server.go",
     "\t\tif now.Sub(w.Settled) >= waiverKept {", "\t\tif w.Settled.IsZero() {"),
    ("report-charges-no-hold", "service/credential.go",
     "h.Device != device || h.Held.IsZero() || h.expired(now) {", "h.Device != device || h.expired(now) {"),
    ("expired-report-gives-back", "service/credential.go",
     "h.Device != device || h.Held.IsZero() || h.expired(now) {", "h.Device != device || h.Held.IsZero() {"),
    ("paced-refusal-keeps-hold", "service/credential.go",
     "\t\tif !s.grants.take(device, kind) {\n\t\t\ts.release(id)\n",
     "\t\tif !s.grants.take(device, kind) {\n"),
    ("hold-after-the-key", "service/credential.go",
     "\t\tif err != nil {\n\t\t\ts.release(id)\n",
     "\t\tif err != nil {\n"),
    # The old shape: the seconds left read, then the hold taken later.
    ("hold-unlocked", "service/credential.go",
     "\tseconds = min(longest, s.config.DailySeconds-u.Samples/voice.SampleRate)\n",
     "\tseconds = min(longest, s.config.DailySeconds-u.Samples/voice.SampleRate)\n"
     "\ts.meter.Unlock()\n\ttime.Sleep(50 * time.Millisecond)\n\ts.meter.Lock()\n\tu, _ = s.usageAt(time.Now())\n"),
    # What a provider is told: digit codes in a topic, secrets in a spoken reply.
    ("boring-digits", "voice/brief.go",
     "\tif digits >= maxBoringDigits {", "\tif false {"),
    ("spoken-junk-pairs", "voice/words.go",
     "if w != \"\" && !notWords[w] {", "if w != \"\" {"),
    # The spoken allowlist, round 5 (2026-12-21): a whole-unit veto, the
    # unit's character allowlist, HTML anywhere, and a scan of the whole
    # reply's letters for secret stems. Each rule, view and table entry is
    # removed alone; each stem is taken out of the list alone.
    ('spoken-veto-bad-token', 'voice/spoken.go',
     '\t\tcase bad:\n\t\t\treturn nil, "a word not on the list"\n', '\t\tcase bad:\n\t\t\tsaid[i] = ""\n\t\t\tcontinue\n'),
    ('spoken-veto-two-numbers', 'voice/spoken.go',
     'return nil, "two numbers side by side" // "492 817": two numbers are a code', 'lastNumber = false'),
    ('spoken-veto-short-capitals', 'voice/spoken.go',
     'return nil, "two short names in capitals side by side" // "OK AI": two short capitals are a code', 'lastCapital = false'),
    ('spoken-veto-short-run', 'voice/spoken.go',
     'if shortRun++; shortRun > maxShortRun {', 'if shortRun++; false {'),
    ('spoken-veto-calendar-day', 'voice/spoken.go',
     'return "", bad // "Feb 31, 2026"', 'return lead + said + trail, dateYear'),
    ('spoken-veto-marks-alone', 'voice/spoken.go',
     'if !any {', 'if !any && false {'),
    ('spoken-numbers-four-digits', 'voice/spoken.go',
     'const n3 = `(?:0|[1-9]\\d{0,2})`', 'const n3 = `(?:0|[1-9]\\d{0,3})`'),
    ('spoken-long-decimals', 'voice/spoken.go',
     'decimal.MatchString(core) && digitCount(core) <= 4', 'decimal.MatchString(core)'),
    ('spoken-years-anywhere', 'voice/spoken.go',
     'return core, yearLead[strings.ToLower(prev)] ||', 'return core, true ||'),
    ('spoken-capitals-are-words', 'voice/spoken.go',
     'if strings.ContainsAny(core[1:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {', 'if false {'),
    ('spoken-balance-off', 'voice/spoken.go',
     'if !balanced(unit) {', 'if false {'),
    ('spoken-unit-unicode-blank', 'voice/paragraph.go',
     'return strings.Trim(line, " \\t\\r") == ""', 'return strings.TrimSpace(line) == ""'),
    ('spoken-unit-ff-blank', 'voice/paragraph.go',
     'return strings.Trim(line, " \\t\\r") == ""', 'return strings.Trim(line, " \\t\\r\\f\\v") == ""'),
    ('spoken-unit-indented-code', 'voice/paragraph.go',
     'if len(lines) == 0 && strings.HasPrefix(line, "    ") {', 'if false {'),
    ('spoken-unit-list', 'voice/paragraph.go',
     'if listLine.MatchString(trim) {', 'if false {'),
    ('spoken-unit-first-line-only', 'voice/paragraph.go',
     '\t\tlines = append(lines, trim)\n', '\t\tlines = append(lines, trim)\n\t\tbreak\n'),
    ('spoken-unit-past-blank', 'voice/paragraph.go',
     '\t\t\tif len(lines) > 0 {\n\t\t\t\tbreak\n\t\t\t}\n', '\t\t\tif len(lines) > 0 {\n\t\t\t\tcontinue\n\t\t\t}\n'),
    ('spoken-chars-off', 'voice/spoken.go',
     '\t\tcase strings.ContainsRune(unitMarks, r):\n\t\tdefault:\n\t\t\treturn false\n', '\t\tcase strings.ContainsRune(unitMarks, r):\n\t\tdefault:\n'),
    ('spoken-chars-letters', 'voice/spoken.go',
     "case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ':", 'case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsSpace(r):'),
    ('spoken-chars-emphasis', 'voice/spoken.go',
     'const unitMarks = ".,;:!?\'\\"()-‘’“”–—"', 'const unitMarks = ".,;:!?\'\\"()-‘’“”–—*_"'),
    ('spoken-chars-code', 'voice/spoken.go',
     'const unitMarks = ".,;:!?\'\\"()-‘’“”–—"', 'const unitMarks = ".,;:!?\'\\"()-‘’“”–—`"'),
    ('spoken-chars-links', 'voice/spoken.go',
     'const unitMarks = ".,;:!?\'\\"()-‘’“”–—"', 'const unitMarks = ".,;:!?\'\\"()-‘’“”–—[]<>/"'),
    ('spoken-chars-escapes', 'voice/spoken.go',
     'const unitMarks = ".,;:!?\'\\"()-‘’“”–—"', 'const unitMarks = ".,;:!?\'\\"()-‘’“”–—\\\\&#|="'),
    ('spoken-html-off', 'voice/spoken.go',
     'if hiddenMarkup(reply) {', 'if false {'),
    ('spoken-html-entities', 'voice/naming.go',
     '|&(?:#[0-9]+|#[xX][0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);`', '`'),
    ('spoken-naming-off', 'voice/spoken.go',
     '\tif namesSecret(reply) {', '\tif namesSecret(reply) && false {'),
    ('spoken-naming-no-leet', 'voice/naming.go',
     '[]bool{false, true}', '[]bool{false}'),
    ('spoken-naming-no-nfkc', 'voice/naming.go',
     '\treply = folded(reply)\n', ''),
    ('spoken-naming-confusables', 'voice/naming.go',
     'if c, ok := confusables[r]; ok {', 'if c, ok := confusables[r]; ok && false {'),
    ('spoken-naming-letter-symbols', 'voice/naming.go',
     '[]rune{0x1F130, 0x1F150, 0x1F170, 0x1F1E6}', '[]rune{}'),
    ('spoken-naming-wild-letters', 'voice/naming.go',
     'if c == 0 && hasASCII {', 'if false {'),
    ('spoken-naming-wild-symbols', 'voice/naming.go',
     'if hasLetter && r >= 0x80 && (unicode.IsSymbol(r) || unicode.IsNumber(r)) {', 'if hasLetter && r >= 0x80 && unicode.IsNumber(r) {'),
    ('spoken-naming-wild-windows', 'voice/naming.go',
     'if wildMatch(s.letters[i:i+len(b)], b) {', 'if false {'),
    ('spoken-naming-i-or-l', 'voice/naming.go',
     " && !(c == iOrL && (stem[i] == 'i' || stem[i] == 'l'))", ''),
    ('spoken-naming-digit-words', 'voice/naming.go',
     "if leet && (r >= '0' && r <= '9' || ", 'if leet && ('),
    ('spoken-naming-bang-anywhere', 'voice/naming.go',
     'between(rs, i)))', 'between(rs, i) || true))'),
    ('spoken-naming-accents-wild', 'voice/naming.go',
     "\t\tif d >= 'a' && d <= 'z' {\n", '\t\tif false {\n'),
    ('spoken-naming-cross-word', 'voice/naming.go',
     'if s.tokOf[i+len(stem)-1] != t ||', 'if false ||'),
    ('spoken-naming-excused-off', 'voice/naming.go',
     'if len(word) <= maxExcused && excused[stem][string(word)] {', 'if false {'),
    ('spoken-naming-excused-any', 'voice/naming.go',
     'if len(word) <= maxExcused && excused[stem][string(word)] {', 'if true {'),
    ('spoken-naming-ping-off', 'voice/naming.go',
     'return stem == "pin" &&', 'return false &&'),
    ('spoken-render-destination', 'voice/naming.go',
     "\t\t\tb.WriteByte(']')\n\t\t\tb.WriteRune(foldMark)\n\t\t\ti = paren[i+1]\n\t\t\tcontinue\n", "\t\t\tb.WriteByte(']')\n"),
    ('spoken-render-escape', 'voice/naming.go',
     "\tparen = make([]int, len(s))\n\tvar ps []int\n\tfor i := 0; i < len(s); i++ {\n\t\tswitch s[i] {\n\t\tcase '\\\\':\n\t\t\ti++\n", "\tparen = make([]int, len(s))\n\tvar ps []int\n\tfor i := 0; i < len(s); i++ {\n\t\tswitch s[i] {\n\t\tcase '\\\\':\n"),
    ('spoken-render-space', 'voice/naming.go',
     '\t\t\tps = ps[:0]\n', ''),
    ('spoken-render-nesting', 'voice/naming.go',
     "\t\t\tps = append(ps, i)\n\t\tcase ')':\n\t\t\tif len(ps) > 0 {\n\t\t\t\tparen[ps[len(ps)-1]] = i\n\t\t\t\tps = ps[:len(ps)-1]\n\t\t\t}\n\t\tcase ' '", "\t\t\tps = append(ps[:0], i)\n\t\tcase ')':\n\t\t\tif len(ps) > 0 {\n\t\t\t\tparen[ps[len(ps)-1]] = i\n\t\t\t\tps = ps[:len(ps)-1]\n\t\t\t}\n\t\tcase ' '"),
    ('spoken-quadratic', 'voice/naming.go',
     'for i := max(next, w-len(b)+1); i <= w', 'for i := max(next-next, 0); i <= w'),
    ('spoken-stem-pass', 'voice/naming.go',
     '"pass", "pwd",', '"pwd",'),
    ('spoken-stem-pwd', 'voice/naming.go',
     '"pwd",', ''),
    ('spoken-stem-pin', 'voice/naming.go',
     '"pin",', ''),
    ('spoken-stem-otp', 'voice/naming.go',
     '"otp",', ''),
    ('spoken-stem-mfa', 'voice/naming.go',
     '"mfa",', ''),
    ('spoken-stem-cvv', 'voice/naming.go',
     '"cvv",', ''),
    ('spoken-stem-cvc', 'voice/naming.go',
     '"cvc",', ''),
    ('spoken-stem-puk', 'voice/naming.go',
     '"puk",', ''),
    ('spoken-stem-key', 'voice/naming.go',
     '"key",', ''),
    ('spoken-stem-code', 'voice/naming.go',
     '"code",', ''),
    ('spoken-stem-token', 'voice/naming.go',
     '"token",', ''),
    ('spoken-stem-secret', 'voice/naming.go',
     '"secret",', ''),
    ('spoken-stem-credential', 'voice/naming.go',
     '"credential",', ''),
    ('spoken-stem-login', 'voice/naming.go',
     '"login",', ''),
    ('spoken-stem-signin', 'voice/naming.go',
     '"signin",', ''),
    ('spoken-stem-seed', 'voice/naming.go',
     '"seed",', ''),
    ('spoken-stem-mnemonic', 'voice/naming.go',
     '"mnemonic",', ''),
    ('spoken-stem-recovery', 'voice/naming.go',
     '"recovery",', ''),
    ('spoken-stem-backup', 'voice/naming.go',
     '"backup",', ''),
    ('spoken-stem-wallet', 'voice/naming.go',
     '"wallet",', ''),
    ('spoken-stem-vault', 'voice/naming.go',
     '"vault",', ''),
    ('spoken-stem-cookie', 'voice/naming.go',
     '"cookie",', ''),
    ('spoken-stem-bearer', 'voice/naming.go',
     '"bearer",', ''),
    ('spoken-stem-authoriz', 'voice/naming.go',
     '"authoriz",', ''),
    ('spoken-stem-authoris', 'voice/naming.go',
     '"authoris",', ''),
    ('spoken-stem-combination', 'voice/naming.go',
     '"combination",', ''),
    # Round 6 (2026-12-21), after Gemini's review of 2778a2b7d.
    ('spoken-stem-creds', 'voice/naming.go',
     '"creds",', ''),
    ('spoken-stem-twofactor', 'voice/naming.go',
     ' "twofactor",', ''),
    ('spoken-2fa-off', 'voice/naming.go',
     'if names2FA(view) {', 'if false {'),
    ('spoken-2fa-factor', 'voice/naming.go',
     'if bytes.HasPrefix(rest, []byte("2factor")) {', 'if false {'),
    ('spoken-2fa-plural', 'voice/naming.go',
     ' || len(rest) > 3 && rest[3] == \'s\' && end[i+3]', ''),
    ('spoken-2fa-any-end', 'voice/naming.go',
     '(end[i+2] ||', '(true ||'),
    # Round 7: any non-letter, non-digit ends the word "2FA" stands in.
    ('spoken-2fa-space-end', 'voice/naming.go',
     "\t\t\tif len(end) > 0 {", "\t\t\tif len(end) > 0 && unicode.IsSpace(r) {"),
    ('spoken-2fa-view-end', 'voice/naming.go',
     "\n\tif len(end) > 0 {\n\t\tend[len(end)-1] = true\n\t}\n", "\n"),
    ('spoken-naming-no-raw', 'voice/naming.go',
     '[]string{reply, rendered(reply), stripped(reply, true), stripped(reply, false)}', '[]string{rendered(reply), stripped(reply, true), stripped(reply, false)}'),
    ('spoken-naming-no-rendered', 'voice/naming.go',
     '[]string{reply, rendered(reply), stripped(reply, true), stripped(reply, false)}', '[]string{reply, stripped(reply, true), stripped(reply, false)}'),
    ('spoken-strip-alt-gone', 'voice/naming.go',
     '[]string{reply, rendered(reply), stripped(reply, true), stripped(reply, false)}', '[]string{reply, rendered(reply), stripped(reply, false)}'),
    ('spoken-strip-images-kept', 'voice/naming.go',
     '[]string{reply, rendered(reply), stripped(reply, true), stripped(reply, false)}', '[]string{reply, rendered(reply), stripped(reply, true)}'),
    ('spoken-strip-tail', 'voice/naming.go',
     "case s[i] == '(' && paren[i] > 0 && after:", 'case false:'),
    ('spoken-strip-label', 'voice/naming.go',
     "(after || s[i+1] == '^' ||", "(s[i+1] == '^' ||"),
    ('spoken-strip-footnote', 'voice/naming.go',
     "(after || s[i+1] == '^' ||", '(after ||'),
    ('spoken-strip-image', 'voice/naming.go',
     " || !alt && i > 0 && s[i-1] == '!'):", '):'),
    ('spoken-strip-angle', 'voice/naming.go',
     "if last == '(' && !noClose {", "if last == '(' && !noClose && false {"),
    ('spoken-quadratic-angle', 'voice/naming.go',
     "if last == '(' && !noClose {", "if last == '(' && (noClose || !noClose) {"),
    ('spoken-strip-escape', 'voice/naming.go',
     "\t\tcase '\\\\':\n\t\t\ti++\n\t\tcase '<':", "\t\tcase '\\\\':\n\t\tcase '<':"),
    ('spoken-strip-nesting', 'voice/naming.go',
     "\t\t\tps = append(ps, i)\n\t\tcase ')':\n\t\t\tif len(ps) > 0 {\n\t\t\t\tparen[ps[len(ps)-1]] = i\n\t\t\t\tps = ps[:len(ps)-1]\n\t\t\t}\n\t\t}\n\t\tif i < len(s)", "\t\t\tps = append(ps[:0], i)\n\t\tcase ')':\n\t\t\tif len(ps) > 0 {\n\t\t\t\tparen[ps[len(ps)-1]] = i\n\t\t\t\tps = ps[:len(ps)-1]\n\t\t\t}\n\t\t}\n\t\tif i < len(s)"),
    ('spoken-excused-impure', 'voice/naming.go',
     ' || !s.pure[t] {', ' {'),
    ('spoken-excused-bare-marks', 'voice/naming.go',
     'const pureMarks = leadMarks + trailMarks + "*_`"', 'const pureMarks = leadMarks + trailMarks'),
    ('spoken-excused-no-possessive', 'voice/naming.go',
     'core = strings.TrimSuffix(strings.TrimSuffix(core, "\'s"), "’s")\n', ''),
    ('spoken-excused-ping-nonword', 'voice/naming.go',
     'return stem == "pin" && words()[string(word)] &&\n', 'return stem == "pin" &&\n'),
    # Round 8 (2026-12-22): ordinary words and joined words. No phrase is
    # excused, and an excuse fails towards silence on any mark or boundary.
    ('spoken-joined-off', 'voice/naming.go',
     '!s.joinedAt(stem, i)', 'true'),
    ('spoken-joined-any-start', 'voice/naming.go',
     ' || i == s.starts[first] {', ' {'),
    ('spoken-joined-not-adjacent', 'voice/naming.go',
     'if last != first+1 || ', 'if last == first || '),
    ('spoken-joined-any-space', 'voice/naming.go',
     '!s.spaced[last] || ', ''),
    ('spoken-joined-marked-second', 'voice/naming.go',
     '!bareWord(b) || ', ''),
    ('spoken-joined-nonword-first', 'voice/naming.go',
     '!words()[a] || ', ''),
    ('spoken-joined-nonword-second', 'voice/naming.go',
     ' || !words()[b] {', ' {'),
    ('spoken-joined-any-in', 'voice/naming.go',
     'return beforeIn[a]', 'return true'),
    ('spoken-joined-ends-word', 'voice/naming.go',
     '{"": true, "s": true,', '{"s": true,'),
    ('spoken-joined-plural', 'voice/naming.go',
     '{"": true, "s": true,', '{"": true,'),
    ('spoken-fold-unmarked', 'voice/naming.go',
     '(isAlnum(f) || f == \' \') {', 'false {'),
    ('spoken-fold-space-unmarked', 'voice/naming.go',
     '(isAlnum(f) || f == \' \') {', 'isAlnum(f) {'),
    ('spoken-hidden-label-unmarked', 'voice/naming.go',
     '\t\t\tb.WriteRune(foldMark)\n\t\t\ti = bracket[i]', '\t\t\ti = bracket[i]'),
    ('spoken-excused-odd-capitals', 'voice/naming.go',
     'return core[1:] == strings.ToLower(core[1:]) || core == strings.ToUpper(core)', 'return true'),
    ('spoken-prefix-any', 'voice/words.go',
     'return ok && prefixes[a] && ', 'return ok && listed(a) && '),
    ('spoken-prefix-numbers', 'voice/words.go',
     '!numberWords[strings.TrimSuffix(b, "s")] && ', ''),
    ('spoken-prefix-short', 'voice/words.go',
     'len(b) >= 3 && !numberWords', '!numberWords'),
    ('spoken-more-short', 'voice/words.go',
     'if len(w) < 6 || notWords[w] {', 'if notWords[w] {'),
    ('spoken-more-anything', 'voice/words.go',
     'return inflected(w) || inMore(w)', 'return true'),
    ('spoken-inflected-any-end', 'voice/words.go',
     "b[n-1] != 'e' ||", 'false ||'),
    ('spoken-inflected-any-base', 'voice/words.go',
     'return len(b) >= 4 && (words()[b] || extraWords[b])', 'return len(b) >= 1'),
    ('spoken-naming-ligatures', 'voice/naming.go',
     'if two, ok := ligatures[r]; ok {', 'if two, ok := ligatures[r]; ok && false {'),
    ('spoken-naming-wild-numbers', 'voice/naming.go',
     '(unicode.IsSymbol(r) || unicode.IsNumber(r))', 'unicode.IsSymbol(r)'),
    ('spoken-naming-punct-lookalikes', 'voice/naming.go',
     ' ¡i §s ¶p"', '"'),
    ('spoken-leet-two', 'voice/naming.go',
     "\tcase '2':\n\t\treturn 'z'\n", ''),
    ('spoken-between-digits', 'voice/naming.go',
     "ok || r >= '0' && r <= '9' || r == '!' || r == '|' {", "ok || r == '!' || r == '|' {"),
    ('spoken-between-bangs', 'voice/naming.go',
     "ok || r >= '0' && r <= '9' || r == '!' || r == '|' {", "ok || r >= '0' && r <= '9' {"),
    ('spoken-between-look-past', 'voice/naming.go',
     "if !(r == '*' || r == '_' || r == '~' || unicode.Is(unicode.Cf, r) || unicode.IsMark(r)) {", 'if true {'),
    ('spoken-bold-off', 'voice/spoken.go',
     'unit := unbold(raw)', 'unit := raw'),
    ('spoken-bold-triple', 'voice/spoken.go',
     "if at(i+1) != '*' || at(i+2) == '*' {", "if at(i+1) != '*' {"),
    ('spoken-bold-open-midword', 'voice/spoken.go',
     "if !(before == ' ' || strings.ContainsRune(leadMarks, before)) || after == ' ' {", "if after == ' ' {"),
    ('spoken-bold-open-space', 'voice/spoken.go',
     "|| strings.ContainsRune(leadMarks, before)) || after == ' ' {", "|| strings.ContainsRune(leadMarks, before)) {"),
    ('spoken-bold-close-space', 'voice/spoken.go',
     "} else if before == ' ' || !(after == ' ' ||", "} else if !(after == ' ' ||"),
    ('spoken-bold-close-midword', 'voice/spoken.go',
     "} else if before == ' ' || !(after == ' ' || strings.ContainsRune(trailMarks, after)) {", "} else if before == ' ' {"),
    ('spoken-bold-left-open', 'voice/spoken.go',
     '\tif open {\n\t\treturn unit\n\t}\n', ''),
    ("pass-whitespace", "voice/brief.go",
     r"\bpass\s*", r"\bpass[ \t]*"),
    ("secrets-pass-colon", "voice/brief.go",
     "(?:=[^\\n]*|:\\s*\\S+[ \\t]*$)", "=[^\\n]*"),
    ("secrets-pass-prose", "voice/brief.go",
     "|[a-z0-9_-]pass\\b|pass[_-]|", "|pass|"),
    ("provider-refusal-all-quiet", "service/credential.go",
     "\t\t\tif voice.Transient(err) {", "\t\t\tif true {"),
    ("warm-expiry-ignored", "service/warm.go",
     " || time.Until(k.grant.Expires) < minOpenLeft {", " {"),
    ("key-life-no-margin", "service/credential.go",
     "maxDictationSeconds*time.Second + keyLifeMargin", "maxDictationSeconds*time.Second"),
    ("cap-logged-every-time", "service/credential.go",
     "if s.told.once(\"cap \"+device, now, keyLife) {", "if true {"),
    ("key-handed-unlogged", "service/credential.go",
     "\t\t\t\tlog.Printf(\"voice: key %s handed to device %s (warm, %d s)\", id, device, seconds)\n", ""),
    ("warm-at-cap", "service/warm.go",
     "if s.liveKeys(device) < maxLiveKeys {", "if true {"),
    # Soniox refusing keys: quiet at the tap, a pause for warm keys, one log line per run.
    ("provider-refusal-loud", "service/credential.go",
     "return 502, quiet(err.Error())", "return 502, err.Error()"),
    ("warm-no-backoff", "service/warm.go",
     " || (refused && now.Sub(failed) < warmBackoff) {", " || (refused && failed.IsZero()) {"),
    ("warm-refusal-logged-each-time", "service/warm.go",
     "\t\tif _, already := w.failed[device]; !already {", "\t\tif true {"),
    ("warm-whole-window", "service/warm.go",
     "const warmFresh = voice.GrantOpenWindow - minOpenLeft", "const warmFresh = voice.GrantOpenWindow"),
    # Round 8: a provider is told only a corroborated word. Each line is one
    # guard, and the tests fail when that line is the one removed.
    ("reply-no-boring", "service/recognition.go",
     "!voice.Boring(part) { // guard:reply-no-boring",
     "false { // guard:reply-no-boring"),
    ("reply-needs-two", "service/recognition.go",
     "h.n < minReplyUses &&", "false &&"),
    ("reply-needs-authored", "service/recognition.go",
     " && !authored[key]", ""),
    # An empty turn must not take a slot. Replacing the condition with true
    # spends the slot on a reply that contributes nothing.
    ("reply-empty-uses-slot", "service/recognition.go",
     "if tainted || turnContributes(parts)", "if true"),
    # A tainted turn must still take a slot. Dropping that half lets the
    # answer to a secret question make room for an older term.
    ("reply-taint-uses-slot", "service/recognition.go",
     "if tainted || turnContributes(parts)", "if turnContributes(parts)"),
    # What a correction teaches (docs/design/learned-terms.md). Each guard on
    # what becomes a learned word is removed alone.
    ("corr-needs-context", "service/recognition_learning.go",
     "unchanged < minUnchangedWords || ", ""),
    ("corr-mostly-stands", "service/recognition_learning.go",
     " || unchanged*2 < len(before)", ""),
    ("corr-needs-similar", "service/recognition_learning.go",
     "return similarWords(was, term)", "return true"),
    ("corr-masked-heard", "service/recognition_learning.go",
     "voice.MaskSecrets(heard) != heard || ", ""),
    ("corr-masked-written", "service/recognition_learning.go",
     " || voice.MaskSecrets(written) != written", ""),
    ("corr-boring-heard", "service/recognition_learning.go",
     "!boringAround(rawBefore, at, len(s.old)) || ", "at < 0 || "),
    ("corr-boring-written", "service/recognition_learning.go",
     " || !boringAround(rawAfter, to, 1)", " || to < 0"),
    # A window too long to vet is refused, not passed.
    ("corr-boring-long", "service/recognition_learning.go",
     "return len(window) <= voice.MaxPlainChars && voice.Boring(window)",
     "return len(window) > voice.MaxPlainChars || voice.Boring(window)"),
    # ...and not narrowed to fit, which would miss a secret word at its edge.
    ("corr-boring-narrows", "service/recognition_learning.go",
     "window := strings.Join(words[max(0, i-vetWords):min(len(words), i+n+vetWords)], \" \")",
     "window := \"\"\n\tfor reach := vetWords; reach >= 2; reach /= 2 {\n"
     "\t\twindow = strings.Join(words[max(0, i-reach):min(len(words), i+n+reach)], \" \")\n"
     "\t\tif len(window) <= voice.MaxPlainChars { break }\n\t}"),
    ("corr-lookalike-label", "service/recognition_learning.go",
     "if r > unicode.MaxASCII && ", "if false && r > unicode.MaxASCII && "),
    ("corr-word-shape", "service/recognition_learning.go",
     "!termShape(term) || ", ""),
    ("corr-heard-letters", "service/recognition_learning.go",
     "if !learnedWord.MatchString(w) {", "if !learnedWord.MatchString(w) && false {"),
    ("corr-only-dictated", "service/recognition_learning.go",
     "if !dictated[strings.ToLower(w)] {", "if !dictated[strings.ToLower(w)] && false {"),
    # No record of what was said is not "all of it was said" (the rule of
    # 1b506b996 read it that way).
    ("corr-said-blank", "service/recognition_learning.go",
     "if !dictated[strings.ToLower(w)] {", 'if strings.TrimSpace(said) != "" && !dictated[strings.ToLower(w)] {'),
    # A join is vetted as what was said (security review of 1b506b996).
    ("corr-hex", "service/recognition_learning.go",
     "if hexWord(term) || ", "if "),
    ("corr-written-spells-secret", "service/recognition_learning.go",
     "spellsSecret(letters(term), join) || ", ""),
    ("corr-heard-spells-secret", "service/recognition_learning.go",
     " || spellsSecret(letters(was), join) {", " {"),
    ("corr-join-ordinary", "service/recognition_learning.go",
     "if !plausibleName(term) || a == b {", "if !plausibleName(term) {"),
    ("corr-join-sound", "service/recognition_learning.go",
     "return soundKey(a) == soundKey(b)", "return true"),
    ("corr-join-glossary", "service/recognition_learning.go",
     "if !known {", "if !known || join {"),
    ("corr-glossary-case", "service/recognition_learning.go",
     "if strings.EqualFold(word, term) {", "if word == term {"),
    ("corr-plausible", "service/recognition_learning.go",
     "!plausibleName(term) || ", ""),
    ("corr-compound", "service/recognition_learning.go",
     "passwordCompound(b) || ", ""),
    ("corr-name-case", "service/recognition_learning.go",
     "if !capitalizedName.MatchString(word) {", "if false {"),
    ("corr-name-vowels", "service/recognition_learning.go",
     "min(vowels, len(word)-vowels)*lettersPerVowelOrConsonant >= len(word)", "true"),
    ("corr-two-words", "service/recognition_learning.go",
     "leftWord && rightWord || ", ""),
    ("corr-number-suffix", "service/recognition_learning.go",
     " || leftWord && numberWord(right)", ""),
    ("corr-number-prefix", "service/recognition_learning.go",
     " || rightWord && numberWord(left)", ""),
    ("corr-letter-run", "service/recognition_learning.go",
     " || letterRun(b)", ""),
    ("corr-password-list", "service/recognition_learning.go",
     " || commonPasswords()[b]", ""),
    ("corr-term-cap", "service/recognition_learning.go",
     "minTermLetters, maxTermLetters = 3, 12",
     "minTermLetters, maxTermLetters = 3, 32"),
    ("corr-not-common", "service/recognition_learning.go",
     "commonWord(term) { // guard:corr-not-common", "false { // guard:corr-not-common"),
    ("corr-heard-span", "service/recognition_learning.go",
     "len(old) > maxHeardSpan || ", ""),
    ("corr-few-a-message", "service/recognition_learning.go",
     "if len(pairs) > maxCorrectionsPerMessage {", "if false {"),
    ("corr-revet-pair", "service/recognition_learning.go",
     " && pairTeaches(heard, word) && ", " && (heard != nil || pairTeaches(heard, word)) && "),
    ("corr-revet-boring", "service/recognition_learning.go",
     " && voice.Boring(word) {", " {"),
    ("corr-needs-two", "service/recognition_learning.go",
     "ORDER BY uses DESC, corrected_at DESC, folded`, minLearnedUses)",
     "ORDER BY uses DESC, corrected_at DESC, folded`, 1)"),
    ("corr-list-cap", "service/recognition_learning.go",
     "len(keep) < maxLearnedTerms && ", ""),
    ("corr-forgets-old", "service/recognition_learning.go",
     "DELETE FROM learned_evidence WHERE corrected_at < ?",
     "DELETE FROM learned_evidence WHERE corrected_at < ? AND corrected_at > corrected_at"),
    ("corr-row-cap", "service/recognition_learning.go",
     "WHERE pk NOT IN (", "WHERE 0 AND pk NOT IN ("),
    # A removed word stays out: evidence from before the removal is refused,
    # the evidence it had goes, and the removal names the row it was shown.
    ("corr-removal-holds", "service/recognition_learning.go",
     "WHERE NOT EXISTS (SELECT 1 FROM learned_removal", "WHERE 1 OR NOT EXISTS (SELECT 1 FROM learned_removal"),
    ("corr-removal-row", "service/recognition_learning.go",
     "SELECT folded FROM learned_term WHERE pk = ? AND learned_at = ?`, pk, learnedAt)",
     "SELECT folded FROM learned_term WHERE pk = ? AND ? = ?`, pk, learnedAt, learnedAt)"),
    ("recognition-db-private", "service/recognition_learning.go",
     "os.Chmod(path, 0o600)", "os.Chmod(path, 0o666)"),
    ("term-unchanged", "voice/soniox.go",
     "!unchanged(term) ||", "false ||"),
    ("term-single-token", "voice/soniox.go",
     'strings.ContainsAny(term, " \\t\\n\\r")', "false"),
    ("term-budget", "voice/brief.go",
     "if left -= len(t); left < 0 {\n\t\t\tleft = 0\n\t\t\tbreak\n\t\t}",
     "if left -= len(t); left < 0 {\n\t\t\tleft = 0\n\t\t}"),
    # Round 3. Each guard on what leaves is removed alone. The two slot
    # mutations above find the same line; each one is applied to the original.
    ("reply-once", "service/recognition.go",
     "\t\tseen := map[string]bool{}\n"
     "\t\tfor _, part := range unpackParts(reply) {\n"
     "\t\t\tfor _, word := range replyWords(part) {\n"
     "\t\t\t\tkey := strings.ToLower(word)\n"
     "\t\t\t\tif seen[key] { // not-guard: a word already counted in this reply\n"
     "\t\t\t\t\tcontinue\n"
     "\t\t\t\t}\n"
     "\t\t\t\tseen[key] = true\n",
     "\t\tfor _, part := range unpackParts(reply) {\n"
     "\t\t\tfor _, word := range replyWords(part) {\n"
     "\t\t\t\tkey := strings.ToLower(word)\n"),
    ("reply-only-agent", "service/recognition.go",
     '\t\tif m["from"] != "agent" { // guard:reply-only-agent\n\t\t\tcontinue\n\t\t}\n',
     ""),
    ("reply-once-per-run", "service/recognition.go",
     "run != openRun", "run == openRun"),
    ("reply-skip-truncated", "service/recognition.go",
     '!truncatedRow(m) { // guard:reply-skip-truncated', 'true { // guard:reply-skip-truncated'),
    ("reply-skip-edited", "service/recognition.go",
     'm["edited"] != true &&', 'true &&'),
    ("reply-owner-taint", "service/recognition.go",
     '!voice.NamesSecret(text) // guard:reply-owner-taint', 'true // guard:reply-owner-taint'),
    ("corr-one-row", "service/recognition_learning.go",
     "removed_at >= ?)\nON CONFLICT(device_id, message_id, folded) DO NOTHING", "removed_at >= ?)"),
    ("corr-unique-row", "service/recognition_learning.go",
     "    UNIQUE (device_id, message_id, folded)\n", ""),
    ("corr-distinct-message", "service/recognition_learning.go",
     "PARTITION BY folded, message_id",
     "PARTITION BY folded, device_id, message_id"),
    ("corr-future-clock", "service/recognition_learning.go",
     "\t\tnow := time.Now().UnixMilli()\n\t\tif at > now {\n\t\t\tat = now\n\t\t}\n",
     ""),
    ("reply-three-letters", "voice/brief.go",
     "{2,}", "{1,}"),
    ("secret-camel", "voice/brief.go",
     "secretWord.MatchString(splitCamel(s))", "secretWord.MatchString(s)"),
    ("secret-nouns", "voice/brief.go",
     "|recovery|seeds?|mnemonics?|cvc|mfa|totp|cookies?|vaults?|keychains?|combinations?",
     ""),
    ("reply-stop-starters", "voice/brief.go",
     " this that done here should your", ""),
    ("pad-cancel-edit", "padmod/bundle/turn.luau",
     'st.handed = if trim(c.draft or "") == "" then nil else ed.handed',
     "st.handed = nil"),
    ("pad-open-edit", "padmod/bundle/turn.luau",
     "\tst.note = nil\n\tst.handed = nil\n\tforget_said(st)\n\tc.error = nil\n",
     "\tst.note = nil\n\tc.error = nil\n"),
    ("pad-empty-draft", "padmod/bundle/turn.luau",
     "\t\t\t\tst.handed = nil\n\t\t\t\tforget_said(st)\n", ""),
    # Every turn dictated into the box is what was said, not the last alone.
    ("pad-said-all-turns", "padmod/bundle/turn.luau",
     'st.said_base, st.said_turn = st.said or "", id', 'st.said_base, st.said_turn = "", id'),
    # An emptied box has nothing said in it.
    ("pad-said-emptied", "padmod/bundle/turn.luau",
     "\tst.note, st.handed, st.dictation = nil, nil, nil\n\tforget_said(st)\n",
     "\tst.note, st.handed, st.dictation = nil, nil, nil\n"),
    # An edit of a message that was typed, or dictated elsewhere, is no evidence.
    ("pad-edit-dictated", "padmod/bundle/turn.luau",
     "\tif dictated ~= nil then\n", "\tif true then\n"),
    ("pad-no-address", "padmod/bundle/chat.luau",
     "\tif string.find(heard, \"@\", 1, true) or string.find(written, \"@\", 1, true) then\n"
     "\t\treturn false\n"
     "\tend\n",
     ""),
    ("pad-digit-run", "padmod/bundle/chat.luau",
     "\tif string.find(heard, run) or string.find(written, run) then\n\t\treturn false\n\tend\n", ""),
    ("pad-short-message", "padmod/bundle/chat.luau",
     "\tif correction_words(heard) < 3 or correction_words(written) < 3 then\n\t\treturn false\n\tend\n", ""),
    ("pad-mostly-stands", "padmod/bundle/chat.luau",
     "return same * 2 >= all", "return true"),
    ("pad-hides-removed", "padmod/bundle/learned.luau",
     " and not removed[key] then", " then"),
    ("pad-removal-names-row", "padmod/bundle/learned.luau",
     "{ tonumber(pk), tonumber(learned_at), now }", "{ tonumber(pk), 0, now }"),
    ("pad-prune-open", "padmod/bundle/chat.luau",
     "\tfacts.when_ready(function()\n\t\tprune_or_report()\n",
     "\tfacts.when_ready(function()\n"),
    ("pad-prune-send", "padmod/bundle/chat.luau",
     'turn.on("sent", function(_e: any)\n\tprune_or_report()\nend)\n\n'
     'turn.on("post", function(e: any)\n\tprune_or_report()\n',
     'turn.on("sent", function(_e: any)\nend)\n\n'
     'turn.on("post", function(e: any)\n'),
    ("pad-prune-quiet", "padmod/bundle/chat.luau",
     'host.event("client.error", "could not drop old dictation corrections", {})', ''),
    ("pad-prune-age", "padmod/bundle/chat.luau",
     "WHERE corrected_at < ?",
     "WHERE corrected_at < ? AND corrected_at > corrected_at"),
    ("pad-prune-cap", "padmod/bundle/chat.luau",
     "ORDER BY corrected_at DESC, pk DESC LIMIT ?",
     "ORDER BY corrected_at DESC, pk DESC LIMIT 100000"),
    # Names below are the // guard: comments in outbound functions.
    # TestOutboundGuardsAreMutated reads those comments from the code and
    # fails this run when a condition has none, or a name has no entry here.
    ("taint-agent-turn", "service/recognition.go",
     'if from == "agent" ||', 'if false ||'),
    ("taint-revision", "service/recognition.go",
     'from == "revision" { // guard:taint-revision', 'false { // guard:taint-revision'),
    ("taint-skip-live", "service/recognition.go",
     'if m["live"] == true { // guard:taint-skip-live',
     'if false { // guard:taint-skip-live'),
    ("taint-named-run", "service/recognition.go",
     'if run != "" && other == run { // guard:taint-named-run guard:taint-same-run',
     'if other == run { // guard:taint-named-run guard:taint-same-run'),
    ("taint-same-run", "service/recognition.go",
     'other == run { // guard:taint-named-run guard:taint-same-run',
     'other == run && false { // guard:taint-named-run guard:taint-same-run'),
    ("taint-no-owner-in-window", "service/recognition.go",
     'return !sawOwner // guard:taint-no-owner-in-window', 'return false'),
    ("taint-row", "service/recognition.go",
     'if !ordinaryOwnerRow(m) {', 'if false {'),
    ("taint-truncated", "service/recognition.go",
     'truncatedRow(m) ||', 'false ||'),
    ("taint-pictures", "service/recognition.go",
     'm["pictures"] != nil ||', 'false ||'),
    ("taint-attachments", "service/recognition.go",
     'm["attachments"] != nil ||', 'false ||'),
    ("taint-owner-text", "service/recognition.go",
     '!ordinaryOwnerText(m["text"]) {', 'false {'),
    ("taint-owner", "service/recognition.go",
     'm["from"] == "owner" ||', 'false ||'),
    ("taint-edit-text", "service/recognition.go",
     'm["from"] == "edit" &&', 'true &&'),
    ("taint-original", "service/recognition.go",
     'ordinaryOwnerText(m["original"])', 'true'),
    ("taint-unreadable", "service/recognition.go",
     'strings.TrimSpace(text) != "" &&', 'true &&'),
    ("taint-text-type", "service/recognition.go",
     'text, _ := value.(string)', 'text := fmt.Sprint(value)'),
    ("taint-page-edge", "service/recognition.go",
     'return !sawOwner ||', 'return false ||'),
    ("taint-thread-start", "service/recognition.go",
     'messages[0]["position"] != 0', 'false'),
    ("taint-history-gap", "service/recognition.go",
     'if !l.messageGap {', 'if true {'),
    ("taint-drops-reply", "service/recognition.go",
     'if !tainted && // guard:taint-drops-reply', 'if true && // guard:taint-drops-reply'),
    ("taint-refresh", "service/server.go",
     "l.storeBrief() // guard:taint-refresh", ""),
    ("history-cursor", "service/messages.go",
     "Whole: page.EarlierPosition == nil", "Whole: true"),
    ("history-retry", "service/messages.go",
     "next.Whole = v.Whole", "next.Whole = true"),
    ("history-overlap", "service/messages.go",
     "v.Items[len(v.Items)-1].Position >= next.Floor", "true"),
    ("history-retained", "service/messages.go",
     "len(v.Items) >= messageKeep", "len(v.Items) > messageKeep"),
    ("history-empty", "service/messages.go",
     "if len(page.Items) == 0 ||", "if len(page.Items) == 0 { v.Whole = true; return }; if"),
    ("history-progress", "service/messages.go",
     "page.Items[len(page.Items)-1].Position >= before", "page.Items[len(page.Items)-1].Position > before"),
    ("history-start", "service/messages.go",
     "v.Whole = page.EarlierPosition == nil", "v.Whole = false"),
    ("taint-unprojected", "service/server.go",
     'case i.Type == "user_message": // guard:taint-unprojected', 'case false:'),
    ("taint-pad-label", "service/server.go",
     'if privatePadLabel(i.Text, own.Body) {', 'if false {'),
    ("taint-projection", "service/recognition.go",
     'if rows == nil { // guard:taint-projection', 'if true {'),
    ("label-device", "service/recognition.go",
     'if !ok { // guard:label-device\n\t\treturn false', 'if !ok {\n\t\treturn voice.NamesSecret(header)'),
    ("label-body", "service/recognition.go",
     'voice.NamesSecret(name) ||', 'false && voice.NamesSecret(name) ||'),
    ("label-value", "service/recognition.go",
     'voice.NamesSecret(label) // guard:label-value', 'false'),
    ("truncated-present", "service/recognition.go",
     'present && value != false', '(present || true) && value != false'),
    ("truncated-value", "service/recognition.go",
     'present && value != false', 'present && value == true'),
    ("secret-normalized", "voice/brief.go",
     'normalizedSecret(s, plain) // guard:secret-normalized', 'false && normalizedSecret(s, plain)'),
    ("boring-normalized", "voice/brief.go",
     'normalizedSecret(s, plain) ||', 'false ||'),
    ("taint-page-gap", "service/server.go",
     'l.messageGap = !page.Whole', 'l.messageGap = false'),
    ("taint-page-attachments", "service/server.go",
     'if len(i.Attachments) != 0 {', 'if false {'),
    ("reply-skip-live", "service/recognition.go",
     'if m["live"] == true { // guard:reply-skip-live',
     'if false { // guard:reply-skip-live'),
    ("reply-empty-run", "service/recognition.go",
     'run == "" || run != openRun',
     "run != openRun"),
    ("reply-term-cap", "service/recognition.go",
     "if len(kept) > maxReplyTerms { // guard:reply-term-cap\n\t\tkept = kept[:maxReplyTerms]\n\t}",
     ""),
    ("vocab-boring", "service/recognition.go",
     "if !voice.Boring(s) { // guard:vocab-boring",
     "if false { // guard:vocab-boring"),
    ("boring-length", "voice/brief.go",
     "len(s) > MaxPlainChars || // guard:boring-length\n",
     "// guard:boring-length\n"),
    ("boring-utf8", "voice/brief.go",
     "!utf8.ValidString(s) { // guard:boring-utf8",
     "false { // guard:boring-utf8"),
    ("boring-empty", "voice/brief.go",
     "plain == \"\" || // guard:boring-empty\n",
     "// guard:boring-empty\n"),
    ("boring-prose", "voice/brief.go",
     "Prose(s) != plain { // guard:boring-prose",
     "false { // guard:boring-prose"),
    ("boring-symbols", "voice/brief.go",
     "strings.ContainsAny(plain, \"@`$=|<>{}[]\") || // guard:boring-symbols\n",
     "// guard:boring-symbols\n"),
    ("boring-secret-word", "voice/brief.go",
     "hasSecretWord(plain) || // guard:boring-secret-word\n",
     "// guard:boring-secret-word\n"),
    ("boring-capitals", "voice/brief.go",
     "capitalsRun.MatchString(plain) || // guard:boring-capitals\n",
     "// guard:boring-capitals\n"),
    ("boring-path", "voice/brief.go",
     "pathLike.MatchString(plain) { // guard:boring-path",
     "false { // guard:boring-path"),
    ("boring-count", "voice/brief.go",
     "if unicode.IsDigit(r) { // guard:boring-count",
     "if unicode.IsDigit(r) && false { // guard:boring-count"),
    ("boring-mixed-letter", "voice/brief.go",
     "strings.IndexFunc(word, unicode.IsLetter) >= 0 && // guard:boring-mixed-letter\n",
     "// guard:boring-mixed-letter\n"),
    ("boring-mixed-digit", "voice/brief.go",
     "strings.IndexFunc(word, unicode.IsDigit) >= 0 { // guard:boring-mixed-digit",
     "false { // guard:boring-mixed-digit"),
    ("secret-word", "voice/brief.go",
     "hasSecretWord(s) || // guard:secret-word\n",
     "false || // guard:secret-word\n"),
    ("secret-utf8", "voice/brief.go",
     '!utf8.ValidString(s) || // guard:secret-utf8', 'false || // guard:secret-utf8'),
    ("secret-digits", "voice/brief.go",
     'privateDigits(s) ||', 'false ||'),
    ("secret-masked", "voice/brief.go",
     'MaskSecrets(s) != s || // guard:secret-masked', 'false || // guard:secret-masked'),
    ("boring-private-digits", "voice/brief.go",
     'if privateDigits(plain) {', 'if false {'),
    ("reply-word-shape", "voice/brief.go",
     "if !vocabularyWord.MatchString(w) { // guard:reply-word-shape",
     "if false { // guard:reply-word-shape"),
    ("reply-capital", "voice/brief.go",
     "!unicode.IsUpper(r) || // guard:reply-capital",
     "false && !unicode.IsUpper(r) || // guard:reply-capital"),
    ("reply-stopword", "voice/brief.go",
     "replyStopwords[strings.ToLower(w)] || // guard:reply-stopword\n",
     "// guard:reply-stopword\n"),
    ("reply-word-boring", "voice/brief.go",
     "!Boring(w) { // guard:reply-word-boring",
     "false { // guard:reply-word-boring"),
    ("fact-budget", "voice/brief.go",
     "if left -= len(f.Key) + len(f.Value); left < 0 {\n\t\t\tleft = 0\n\t\t\tbreak\n\t\t}",
     "if left -= len(f.Key) + len(f.Value); left < 0 {\n\t\t\tleft = 0\n\t\t}"),
    ("topic-line-masked", "voice/soniox.go",
     "masked[i] == line && // guard:topic-line-masked",
     "i < len(original) && // guard:topic-line-masked"),
    ("fact-key-net", "voice/soniox.go",
     "unchanged(f.Key) && // guard:fact-key-net\n",
     "// guard:fact-key-net\n"),
    ("fact-value-net", "voice/soniox.go",
     "unchanged(f.Value) { // guard:fact-value-net",
     "true { // guard:fact-value-net"),
    ("glossary-term-net", "voice/soniox.go",
     "if unchanged(t) { // guard:glossary-term-net",
     "if true { // guard:glossary-term-net"),
    ("similar-four", "service/recognition_learning.go",
     "d <= 4 && // guard:similar-four\n",
     "true && // guard:similar-four\n"),
    ("similar-third", "service/recognition_learning.go",
     "d*3 <= n // guard:similar-third",
     "n >= 0 // guard:similar-third"),
]


# A pure timeout is a catch only for the mutation that deadlocks on
# purpose. Any other timeout is a slow run: the tests did not fail, so it
# is run again alone, where a real failure still prints --- FAIL and a
# passing run is a survivor. Counting every timeout as a catch would hide
# a guard that merely ran past 90s on a busy machine.
DEADLOCK = "brief-under-lock"
PRINT_LOCK = threading.Lock()


def worker_count():
    # Each test is about one core. Leave the other half of the machine
    # alone; the cvfile floor is this work across every core, and half of
    # them already overlaps the deadlock wait.
    return max(2, (os.cpu_count() or 4) // 2)


def failure_names(output):
    names = []
    for line in output.splitlines():
        if line.startswith("--- FAIL"):
            parts = line.split()
            if len(parts) >= 3:
                names.append(parts[2])
        elif line.startswith("FAIL "):
            # The pad suite prints "FAIL  <name>" and the name may contain spaces.
            names.append(line[4:].strip())
    return names


def clear_test_binaries(internal):
    for dirpath, _, files in os.walk(internal):
        for name in files:
            if name.endswith(".test"):
                os.remove(os.path.join(dirpath, name))


# The full baseline runs first. Most of a full service run is unrelated
# to speech (cv 6256 spent 1,658s on 141 mutations). Try the tests beside
# these guards first. A pass here never decides a mutation: every possible
# survivor still goes through both complete packages.
def guard_tests(internal, rel):
    service = Path(internal, "service")
    if rel == "service/recognition_learning.go":
        files = list(service.glob("recognition*_test.go"))
    elif rel.startswith("voice/"):
        files = list(Path(internal, "voice").glob("*_test.go"))
        files.extend([service / "ahead_test.go", service / "context_guard_test.go"])
    else:
        files = [service / (name + "_test.go") for name in (
            "ahead", "context_guard", "credential", "recognition", "usage")]
    names = [name for path in files for name in re.findall(r"(?m)^func (Test\w+)\(", path.read_text())]
    return "^(" + "|".join(names) + ")$"


def run_go(internal, env, *flags):
    # 90s is several times the unmutated run. A guard that takes the session
    # lock deadlocks the caller that already holds it; the timeout is the
    # failure, and a compile error still has neither this text nor a FAIL line.
    result = subprocess.run(
        ["go", "test", *PACKAGES, "-count=1", "-timeout", "90s", *flags],
        cwd=internal, env=env, capture_output=True, text=True)
    output = result.stdout + result.stderr
    return result.returncode == 0, failure_names(result.stdout), "test timed out" in output, output


# The pad suites that hold each bundle file. voice_test.mjs takes about
# twenty seconds, so only the file it holds waits for it.
PAD_SUITES = {
    "padmod/bundle/turn.luau": ["jevons_test.mjs", "voice_test.mjs"],
    "padmod/bundle/learned.luau": ["learned_test.mjs"],
}
ALL_PAD_SUITES = ["jevons_test.mjs", "voice_test.mjs", "learned_test.mjs"]


def run_pad(internal, rel=None):
    ok, failed, output = True, [], ""
    for suite in (ALL_PAD_SUITES if rel is None else PAD_SUITES.get(rel, ["jevons_test.mjs"])):
        result = subprocess.run(
            ["node", "webpad/luau/" + suite],
            cwd=internal, capture_output=True, text=True)
        names = failure_names(result.stdout)
        if result.returncode != 0 and not names:
            # A suite that stops at its first failed assertion names it there;
            # node's own runner says "not ok N - name" or "✖ name".
            for line in (result.stdout + result.stderr).splitlines():
                line = line.strip()
                for mark in ("AssertionError", "not ok", "✖"):
                    if line.startswith(mark):
                        names.append(suite + ": " + line[len(mark):].strip(" -:[]")[:80].replace(" ", "_"))
        ok = ok and result.returncode == 0
        failed += names
        output += result.stdout + result.stderr
    return ok, failed, False, output


def run_tests(internal, env, rel):
    try:
        if rel is not None and rel.endswith(".luau"):
            return run_pad(internal, rel)
        if rel is None:
            ok, failed, timed_out, output = run_go(internal, env)
            pad_ok, pad_failed, _, pad_output = run_pad(internal)
            return ok and pad_ok, failed + pad_failed, timed_out, output + pad_output
        focused = run_go(internal, env, "-run", guard_tests(internal, rel), "-failfast")
        if not focused[0]:
            return focused
        # Only a behavioral failure can catch a mutation. Editing a condition
        # can itself invalidate the source annotations checked on the baseline.
        return run_go(internal, env, "-skip", "^TestOutboundGuardsAreMutated$")
    finally:
        clear_test_binaries(internal)


def check_one(internal, mutation, env):
    name, rel, find, replace = mutation
    path = os.path.join(internal, rel)
    started = time.monotonic()
    with open(path) as f:
        original = f.read()
    found = original.count(find)
    if found != 1:
        return {"name": name, "rel": rel, "kind": "absent", "found": found,
                "how": "", "output": "", "seconds": 0.0}
    with open(path, "w") as f:
        f.write(original.replace(find, replace))
    try:
        ok, failed, timed_out, output = run_tests(internal, env, rel)
    finally:
        with open(path, "w") as f:
            f.write(original)
        clear_test_binaries(internal)
    # Under load the speech timing bound can trip even with an unrelated
    # edit (cv 6319 credited it for removing the dictionary check). Only
    # the quadratic mutation can claim this as its witness.
    if not name.startswith("spoken-quadratic") and "TestSpeechIsLinear" in failed:
        failed.remove("TestSpeechIsLinear")
        if not failed and not timed_out:
            return {"name": name, "rel": rel, "kind": "slow", "found": found, "how": "",
                    "output": output, "seconds": time.monotonic() - started}
    how = " ".join(failed)
    if timed_out:
        how = (how + " timeout").strip()
    if ok:
        kind = "survived"
    elif failed or (timed_out and name == DEADLOCK):
        kind = "caught"
    elif timed_out:
        kind = "slow"
    else:
        kind = "broken"
    return {"name": name, "rel": rel, "kind": kind, "found": found, "how": how,
            "output": output, "seconds": time.monotonic() - started}


def report(result):
    name = result["name"]
    kind = result["kind"]
    seconds = result["seconds"]
    with PRINT_LOCK:
        if kind == "absent":
            print(f"MUTATION {name}: NOT APPLIED ({result['rel']} has {result['found']} matches)", flush=True)
        elif kind == "survived":
            print(f"MUTATION {name}: SURVIVED (no test failed) in {seconds:.1f}s", flush=True)
        elif kind == "caught":
            print(f"MUTATION {name}: caught by {result['how']} in {seconds:.1f}s", flush=True)
        elif kind == "slow":
            print(f"MUTATION {name}: timed out with no failure; running it again alone ({seconds:.1f}s)", flush=True)
        else:
            tail = result["output"][-2000:]
            print(f"MUTATION {name}: BROKEN (no test ran) in {seconds:.1f}s\n{tail}", flush=True)


def run_queue(internal, mutations, env):
    results = []
    for mutation in mutations:
        try:
            result = check_one(internal, mutation, env)
        except Exception as exc:
            result = {"name": mutation[0], "rel": mutation[1], "kind": "broken",
                      "found": 0, "how": "", "output": str(exc), "seconds": 0.0}
        report(result)
        results.append(result)
    return results


def make_slot(work, tree, index):
    # A whole copy of the tree: tests read files beside internal (the iOS
    # header the pad's SQL policy is taken from; AGENTS.md marks the root).
    slot = os.path.join(work, f"slot-{index}")
    shutil.copytree(tree, slot, symlinks=True)
    return os.path.join(slot, "internal")


def assignments(slots, mutations):
    deadlock = [m for m in mutations if m[0] == DEADLOCK]
    rest = [m for m in mutations if m[0] != DEADLOCK]
    queues = [[] for _ in slots]
    # The deadlock occupies a worker for the whole timeout. The other
    # checks must not wait behind it.
    queues[0].extend(deadlock)
    others = len(slots) - 1 or 1
    for i, mutation in enumerate(rest):
        queues[1 + (i % others) if len(slots) > 1 else 0].append(mutation)
    return [(slot, queue) for slot, queue in zip(slots, queues) if queue]


def main():
    repo = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True).stdout.strip()
    root = subprocess.run(["scratch-root"], capture_output=True, text=True).stdout.strip() or tempfile.gettempdir()
    work = tempfile.mkdtemp(prefix="jevons-context-mutations-", dir=root)
    env = dict(os.environ, GOWORK="off",
               GOCACHE=os.path.join(work, "gocache"),
               GOTMPDIR=os.path.join(work, "gotmp"))
    os.makedirs(env["GOCACHE"], exist_ok=True)
    os.makedirs(env["GOTMPDIR"], exist_ok=True)
    started = time.monotonic()
    try:
        # The whole of HEAD, not internal alone: tests read files beside it.
        tree = os.path.join(work, "tree")
        os.mkdir(tree)
        archive = subprocess.run(["git", "-C", repo, "archive", "HEAD"], capture_output=True, check=True).stdout
        subprocess.run(["tar", "-x", "-C", tree], input=archive, check=True)
        # vendor holds submodules: the archive has their empty directories,
        # and the checkouts are the repo's. Each is linked inside a real
        # vendor directory, so a test that walks the tree still sees one.
        shutil.rmtree(os.path.join(tree, "vendor"), ignore_errors=True)
        os.mkdir(os.path.join(tree, "vendor"))
        for name in os.listdir(os.path.join(repo, "vendor")):
            os.symlink(os.path.join(repo, "vendor", name), os.path.join(tree, "vendor", name))
        internal = os.path.join(tree, "internal")
        # git archive omits the gitignored Luau bridge. The pad tests load it
        # from the working tree; the source they run is the archived bundle.
        bridge = os.path.join(repo, "internal", "webpad", "app")
        for name in ("luau.js", "luau.wasm"):
            src = os.path.join(bridge, name)
            if not os.path.isfile(src):
                print(f"BASELINE: missing {src}", flush=True)
                return 1
            shutil.copy2(src, os.path.join(internal, "webpad", "app", name))
        baseline_started = time.monotonic()
        ok, _, _, output = run_tests(internal, env, None)
        if not ok:
            print(output, flush=True)
            print("BASELINE: the unmutated tests fail", flush=True)
            return 1
        print(f"baseline: pass in {time.monotonic() - baseline_started:.1f}s", flush=True)
        by_name = {m[0]: m for m in MUTATIONS}
        slots = [make_slot(work, tree, i) for i in range(worker_count())]
        pairs = assignments(slots, MUTATIONS)
        results = []
        with ThreadPoolExecutor(max_workers=len(pairs)) as pool:
            for batch in pool.map(lambda pair: run_queue(pair[0], pair[1], env), pairs):
                results.extend(batch)
        # A slow check is rerun on the clean tree, after the pool is idle,
        # so load from the other checks cannot turn a pass into a timeout.
        settled = []
        for result in results:
            if result["kind"] != "slow":
                settled.append(result)
                continue
            again = check_one(internal, by_name[result["name"]], env)
            if again["kind"] == "slow":
                again["kind"] = "broken"
                again["output"] = "timed out again with no failing test\n" + again["output"]
            report(again)
            settled.append(again)
        missed = sum(1 for result in settled if result["kind"] != "caught")
        print(f"{len(MUTATIONS) - missed} of {len(MUTATIONS)} mutations caught", flush=True)
        print(f"wall {time.monotonic() - started:.0f}s", flush=True)
        return 1 if missed else 0
    finally:
        subprocess.run(["go", "clean", "-cache"], env=env, capture_output=True)
        shutil.rmtree(work, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
