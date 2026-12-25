// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What tidying makes of a dictation's words (phrase.luau, tidy). The owner,
// 2026-12-25: the recogniser writes "uh" for "a" and "um" for "an", and
// leaves fillers and doubled words in the draft. Their own corrections, as
// the research counted them: a doubled "a" deleted three times, "uh" made
// "a", "uh" deleted, "the the" made "the". Three narrow rules; whatever they
// are not sure of is left byte for byte, and nothing in quotes or code moves.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = readFileSync(new URL('../../padmod/bundle/phrase.luau', import.meta.url), 'utf8')
const vm = await createVM({ hostNames: [], host: () => null })
vm.load({
  phrase: source,
  probe: `local phrase = require("phrase")
return { tidy = function(s) local text, changes = phrase.tidy(s) return { text = text, changes = changes or false } end, version = function() return phrase.TIDY end }`,
}, 'probe')
const tidy = (s) => vm.call('tidy', s)

// [as the recogniser wrote it, as it is left]
const changed = [
  // The owner's own corrections.
  ['I think we need the the smaller one.', 'I think we need the smaller one.'],
  ['Add a a button to the card', 'Add a button to the card'],
  ['It was a a bit slow', 'It was a bit slow'],
  ['There is an an error in the log', 'There is an error in the log'],
  ['I need uh hammer for that', 'I need a hammer for that'],
  ['So, uh, we should merge it', 'So, we should merge it'],
  // A doubled determiner: once, whatever the capital, with the second's marks.
  ['The the card is wrong', 'The card is wrong'],
  ['put it on the the the list', 'put it on the list'],
  ['Is that the the?', 'Is that the?'],
  // A hesitation with its own punctuation, or at the end.
  ['Uh, I think so', 'I think so'],
  ['Um, so the build failed', 'So the build failed'],
  ['Well, um, not really', 'Well, not really'],
  ['I was uh... thinking about it', 'I was thinking about it'],
  ['I think so, um.', 'I think so.'],
  ['Let me check, uh.', 'Let me check.'],
  ['That works uh', 'That works'],
  ['Yes. Um. Carry on', 'Yes. Carry on'],
  // Before a word no article goes before, or after one none follows.
  ['I think uh we should go', 'I think we should go'],
  ['and uh then it crashed', 'and then it crashed'],
  ['open the uh settings page', 'open the settings page'],
  ['I uh forgot the name', 'I forgot the name'],
  ['we should uh merge it today', 'we should merge it today'],
  ['the uh the thing', 'the thing'],
  ['so uh um it works', 'so it works'],
  // An article slot before a noun the lists know: "a" or "an" by the sound.
  ['there is uh problem with the relay', 'there is a problem with the relay'],
  ['it has um issue with pairing', 'it has an issue with pairing'],
  ['give me uh hour', 'give me an hour'],
  ['Uh quick question', 'A quick question'],
  ['that is uh good idea', 'that is a good idea'],
  ['I have uh question about it', 'I have a question about it'],
  ['wait uh second', 'wait a second'],
  ['it took uh few minutes', 'it took a few minutes'],
  ['there was uh lot of noise', 'there was a lot of noise'],
  ['take uh look at the log', 'take a look at the log'],
  ['we need uh new worker', 'we need a new worker'],
  ['make um update to the card', 'make an update to the card'],
  ['with uh different key', 'with a different key'],
  // Line breaks around a hesitation stay.
  ['first line\nuh, second line', 'first line\nsecond line'],
]
for (const [said, want] of changed) {
  const got = tidy(said)
  assert.equal(got.text, want, JSON.stringify(said))
  assert.ok(Array.isArray(got.changes) && got.changes.length > 0, 'changes are named: ' + JSON.stringify(said))
  // Tidied text is settled: a second pass finds nothing.
  assert.equal(tidy(got.text).text, got.text, 'stable: ' + JSON.stringify(got.text))
}

// What was changed is named, for the line under the draft.
assert.deepEqual(tidy('I need uh hammer').changes, [{ was: 'uh', now: 'a' }])
assert.deepEqual(tidy('So, uh, we go').changes, [{ was: 'uh', now: '' }])
assert.deepEqual(tidy('on the the list').changes, [{ was: 'the the', now: 'the' }])
assert.deepEqual(tidy('Uh, it has um issue').changes, [{ was: 'Uh', now: '' }, { was: 'um', now: 'an' }])

// Left exactly as written.
const untouched = [
  // Repeats that are the owner's.
  'I had had enough of it',
  'I know that that is wrong',
  'it is is broken',
  'very very slow',
  'grade A A batteries',
  'THE THE band',
  'the. The next one',
  // Not sure it is an article: left, never guessed.
  'I need uh help with this',
  'we have uh time for that',
  'for uh example the relay',
  'by uh default it is off',
  'I want to uh check the logs',
  'let us uh test that',
  'it is uh broken',
  'it looks uh good.',
  'so uh widget time',
  'it is uh really good idea',
  'call uh 110 number',
  // Words that only begin like a filler, or hold one.
  'the umbrella is uhh-ok',
  'uh-huh, that works',
  'um-hum',
  // Quotes and code are the owner's, as written.
  'he said "uh, the the thing" twice',
  'type “um uh” into the box',
  'run uh git_status now',
  'open uh iPhone settings',
  'the uh() function',
  // Nothing, or one word.
  '', '   ', 'uh', 'Um.', 'the',
]
for (const said of untouched) {
  const got = tidy(said)
  assert.equal(got.text, said, JSON.stringify(said))
  assert.equal(got.changes, false, 'nothing is named as changed: ' + JSON.stringify(said))
}

// "a" or "an" goes by the sound, not the letter.
for (const [said, want] of [
  ['it is uh hour away', 'it is an hour away'],
  ['there is uh honest answer', 'there is uh honest answer'], // "honest" is not in the lists: left
  // Capitals said as letters go by the letter's name; ones that may be a word are left.
  ['we need uh MCP server', 'we need an MCP server'],
  ['add uh URL field', 'add a URL field'],
  ['it is uh API key', 'it is an API key'],
  ['send uh NASA link', 'send uh NASA link'],
  ['that is uh SQL question', 'that is uh SQL question'],
  ['we need uh 8 hour window', 'we need uh 8 hour window'],
  ['I have uh unique problem', 'I have uh unique problem'], // "unique" is not in the lists: left
  ['we need uh option', 'we need an option'],
  ['we need uh example', 'we need an example'],
  ['I have uh idea', 'I have an idea'],
  ['we have um problem', 'we have a problem'],
  ['add uh existing file', 'add an existing file'],
  ['add uh new file', 'add a new file'],
  ['it is uh easy fix', 'it is an easy fix'],
  ['it is uh old bug', 'it is an old bug'],
]) assert.equal(tidy(said).text, want, JSON.stringify(said))

// Long text is left alone, not scanned.
const long = 'the the '.repeat(1200)
assert.equal(tidy(long).text, long)

assert.equal(vm.call('version'), 1, 'the rules have a version, written on every dictation they ran over')
console.log('Tidy: doubled determiners, hesitations and misheard articles are put right; what is unsure, quoted or code is left as written')
